//go:build e2e
// +build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/wojciech12/gopher-key-operator/test/utils"
)

// The Keycloak config/samples name, here with two real servers.
const sample = "keycloak-sample"

// The metrics are on for the cluster's size. The memory is below the operator's
// defaults, so that two servers and an import fit a small machine.
const realServers = `
apiVersion: k8s.keycloak.org/v2beta1
kind: Keycloak
metadata:
  name: keycloak-sample
spec:
  instances: 2
  db:
    vendor: postgres
    host: postgres
    usernameSecret:
      name: keycloak-db
      key: username
    passwordSecret:
      name: keycloak-db
      key: password
  http:
    tlsSecret: keycloak-tls
  hostname:
    hostname: keycloak.example.com
  additionalOptions:
  - name: metrics-enabled
    value: "true"
  resources:
    requests:
      memory: 1Gi
    limits:
      memory: 1536Mi
`

// Signs jane of the imported realm in, one request at a time, and prints one
// line for each: the status, after curl's own message if the request failed.
// Nothing is retried. The pause only sets the pace.
const signIns = `
apiVersion: v1
kind: Pod
metadata:
  name: sign-ins
spec:
  terminationGracePeriodSeconds: 0
  restartPolicy: Never
  volumes:
  - name: ca
    configMap:
      name: sign-ins-ca
  containers:
  - name: curl
    image: curlimages/curl:8.24.0
    volumeMounts:
    - name: ca
      mountPath: /ca
    command:
    - sh
    - -c
    - |
      while true; do
        echo $(curl -sS -o /dev/null -w '%{http_code}' --max-time 10 --cacert /ca/both.crt \
          --connect-to keycloak.example.com:8443:keycloak-sample-service:8443 \
          -d grant_type=password -d client_id=example-cli -d username=jane -d password=jane-password \
          https://keycloak.example.com:8443/realms/example/protocol/openid-connect/token 2>&1)
        sleep 0.2
      done
`

func psql(statement string) string {
	return mustKubectl("exec", "deployment/postgres", "--",
		"psql", "-U", "keycloak", "-d", "keycloak", "-v", "ON_ERROR_STOP=1", "-tAc", statement)
}

// certificate makes a self-signed certificate for the server's hostname, as
// hack/kind/setup.sh does, and returns it and its key.
func certificate() (string, string) {
	dir := GinkgoT().TempDir()
	crt, key := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	_, err := utils.Run(exec.Command("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "30",
		"-subj", "/CN=keycloak.example.com", "-addext", "subjectAltName=DNS:keycloak.example.com",
		"-keyout", key, "-out", crt))
	Expect(err).NotTo(HaveOccurred())
	read := func(path string) string {
		content, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		return string(content)
	}
	return read(crt), read(key)
}

func patchSecret(name string, data map[string]string) {
	patch, err := json.Marshal(map[string]any{"stringData": data})
	Expect(err).NotTo(HaveOccurred())
	mustKubectl("patch", "secret", name, "-p", string(patch))
}

// expectRolledOut waits until both servers are ready, none of them one of those
// replaced, and returns their UIDs.
func expectRolledOut(replaced []string) []string {
	var uids []string
	EventuallyWithOffset(1, func(g Gomega) {
		uids = make([]string, 0, 2)
		for _, pod := range podsOf(g, sample) {
			g.Expect(pod.DeletionTimestamp).To(BeNil())
			g.Expect(replaced).NotTo(ContainElement(string(pod.UID)))
			g.Expect(pod.Status.ContainerStatuses).To(HaveLen(1))
			g.Expect(pod.Status.ContainerStatuses[0].Ready).To(BeTrue(), pod.Name+" is not ready")
			uids = append(uids, string(pod.UID))
		}
		g.Expect(uids).To(HaveLen(2))
	}, 8*time.Minute, time.Second).Should(Succeed())
	return uids
}

func signInLines() []string {
	return utils.GetNonEmptyLines(mustKubectl("logs", "sign-ins"))
}

// expectNoFailedSignIn waits for the servers there are now to have answered,
// and then expects every request since the first to have succeeded.
func expectNoFailedSignIn() {
	before := len(signInLines())
	var lines []string
	EventuallyWithOffset(1, func() int {
		lines = signInLines()
		return len(lines)
	}).Should(BeNumerically(">", before+20))
	failed := slices.DeleteFunc(slices.Clone(lines), func(line string) bool { return line == "200" })
	ExpectWithOffset(1, failed).To(BeEmpty(), "%d of %d requests failed", len(failed), len(lines))
	_, _ = fmt.Fprintf(GinkgoWriter, "%d requests, none failed\n", len(lines))
}

// What only real servers show. It needs a cluster of its own, and its specs
// build on each other.
var _ = Describe("Two real servers", Label("real-servers"), Ordered, func() {
	var servers []string
	var oldCrt, newCrt, newKey string

	SetDefaultEventuallyTimeout(2 * time.Minute)
	SetDefaultEventuallyPollingInterval(time.Second)

	BeforeAll(func() {
		By("setting up PostgreSQL and the Secrets of the samples")
		_, err := utils.Run(exec.Command("hack/kind/setup.sh"))
		Expect(err).NotTo(HaveOccurred())

		By("deploying the operator")
		_, err = utils.Run(exec.Command("make", "install"))
		Expect(err).NotTo(HaveOccurred())
		_, err = utils.Run(exec.Command("make", "deploy", "IMG="+managerImage))
		Expect(err).NotTo(HaveOccurred())
		mustKubectl("rollout", "status", "deployment/gopher-key-operator-controller-manager", "--timeout=2m")

		By("starting two Keycloak servers")
		apply(realServers)
	})

	// The cluster is thrown away with everything in it, so nothing is deleted.
	AfterEach(func() {
		if !CurrentSpecReport().Failed() {
			return
		}
		for _, args := range [][]string{
			{"get", "keycloak,keycloakrealmimport,statefulset,job,pod,poddisruptionbudget", "-o", "yaml"},
			{"logs", "deployment/gopher-key-operator-controller-manager", "--tail=100"},
			{"logs", sample + "-0", "--tail=100"},
			{"logs", sample + "-1", "--tail=100"},
			{"logs", "sign-ins", "--tail=100"},
		} {
			out, _ := kubectl(args...)
			_, _ = fmt.Fprintln(GinkgoWriter, out)
		}
	})

	It("joins both into one cluster", func() {
		Eventually(func(g Gomega) {
			for _, pod := range []string{sample + "-0", sample + "-1"} {
				metrics, err := kubectl("get", "--raw",
					fmt.Sprintf("/api/v1/namespaces/%s/pods/https:%s:9000/proxy/metrics", namespace, pod))
				g.Expect(err).NotTo(HaveOccurred())
				var sizes []string
				for line := range strings.Lines(metrics) {
					if strings.HasPrefix(line, "vendor_cluster_size{") {
						sizes = append(sizes, strings.Fields(line)[1])
					}
				}
				g.Expect(sizes).To(Equal([]string{"2.0"}), "cluster size that %s sees", pod)
			}
			// The servers' first start is part of this wait.
		}, 10*time.Minute).Should(Succeed())
		Eventually(func() string {
			return field("keycloak/"+sample, `{.status.conditions[?(@.type=="Ready")].status}`)
		}).Should(Equal("True"))
		servers = expectRolledOut(nil)
	})

	It("imports a realm, which then answers", func() {
		mustKubectl("create", "secret", "generic", "example-realm", "--from-literal=password=jane-password")
		mustKubectl("apply", "-f", "config/samples/v2beta1_keycloakrealmimport.yaml")
		Eventually(func() string {
			return field("keycloakrealmimport/keycloakrealmimport-sample",
				`{.status.conditions[?(@.type=="Done")].status}`)
		}, 5*time.Minute).Should(Equal("True"))

		// Both certificates, the one in use and the one it is rotated to, as a
		// client needs for a rotation it is to notice nothing of.
		oldCrt = mustKubectl("get", "secret", "keycloak-tls", "-o", `go-template={{index .data "tls.crt" | base64decode}}`)
		newCrt, newKey = certificate()
		ca, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "ConfigMap",
			"metadata": map[string]string{"name": "sign-ins-ca"},
			"data":     map[string]string{"both.crt": oldCrt + newCrt, "new.crt": newCrt}})
		Expect(err).NotTo(HaveOccurred())
		apply(string(ca))
		apply(signIns)
		// The realm answers: its user gets a token. The first request is not
		// counted against a rotation before it succeeds.
		mustKubectl("wait", "--for=condition=Ready", "pod/sign-ins", "--timeout=2m")
		Eventually(signInLines).ShouldNot(BeEmpty())
		Expect(signInLines()[0]).To(Equal("200"))
	})

	It("restarts the servers for a rotated database Secret, with no failed request", func() {
		// A second role with the rights of the first, so that the servers still
		// running keep a login that works until they are replaced.
		psql("CREATE ROLE keycloak_next LOGIN PASSWORD 'next-password' IN ROLE keycloak")
		patchSecret("keycloak-db", map[string]string{"username": "keycloak_next", "password": "next-password"})
		servers = expectRolledOut(servers)
		Eventually(func() string {
			return psql("SELECT DISTINCT usename FROM pg_stat_activity " +
				"WHERE datname = 'keycloak' AND backend_type = 'client backend' AND application_name <> 'psql'")
		}).Should(Equal("keycloak_next\n"))
		expectNoFailedSignIn()
	})

	It("restarts the servers for a rotated TLS Secret, with no failed request", func() {
		patchSecret("keycloak-tls", map[string]string{"tls.crt": newCrt, "tls.key": newKey})
		servers = expectRolledOut(servers)
		expectNoFailedSignIn()
		// With the new certificate as the only one trusted.
		mustKubectl("exec", "sign-ins", "--", "curl", "-sSf", "-o", "/dev/null", "--cacert", "/ca/new.crt",
			"--connect-to", "keycloak.example.com:8443:keycloak-sample-service:8443",
			"https://keycloak.example.com:8443/realms/example")
	})

	It("refuses the second of two evictions at once", func() {
		// Until the budget has counted both servers, it would refuse the first too.
		Eventually(func() string {
			return field("poddisruptionbudget/keycloak-sample-disruption-budget", "{.status.currentHealthy}")
		}).Should(Equal("2"))
		Expect(evict(sample + "-0")).To(Succeed())
		Expect(evict(sample + "-1")).To(MatchError(ContainSubstring("disruption budget")))
	})
})
