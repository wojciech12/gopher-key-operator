//go:build e2e
// +build e2e

/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"

	"github.com/wojciech12/gopher-key-operator/test/utils"
)

// The stand-in answers the health checks where Keycloak does. Any two images
// with a shell and httpd do for an image change.
const (
	standIn  = "standin"
	oldImage = "busybox:1.37.0"
	newImage = "busybox:1.38.0"
)

// keycloakSettings is what the specs change of the stand-in Keycloak.
type keycloakSettings struct {
	image   string
	broken  bool
	service string
}

// manifest is a Keycloak of two stand-in servers. The first takes 10 seconds to
// stop and the second none, so that an operator that does not wait for every
// old pod runs both images together.
func (s keycloakSettings) manifest() string {
	return fmt.Sprintf(`
apiVersion: k8s.keycloak.org/v2beta1
kind: Keycloak
metadata:
  name: %s
spec:
  instances: 2
  image: %s
  hostname:
    hostname: keycloak.example.com
  http:
    httpEnabled: true
    serviceName: %s
  db:
    vendor: postgres
    host: postgres
    passwordSecret:
      name: standin-db
      key: password
  resources:
    requests:
      memory: 16Mi
    limits:
      memory: 64Mi
  unsupported:
    podTemplate:
      spec:
        securityContext:
          runAsNonRoot: true
          runAsUser: 1000
          seccompProfile:
            type: RuntimeDefault
        containers:
        - securityContext:
            allowPrivilegeEscalation: false
            capabilities:
              drop: [ALL]
          imagePullPolicy: IfNotPresent
          env:
          - name: BROKEN
            value: "%t"
          command:
          - sh
          - -c
          - |
            [ "$BROKEN" = true ] && exit 1
            trap 'case $HOSTNAME in *-0) sleep 10;; esac; exit 0' TERM
            mkdir -p /tmp/www/health
            touch /tmp/www/health/ready /tmp/www/health/live /tmp/www/health/started
            httpd -p 9000 -h /tmp/www
            while true; do sleep 1 & wait; done
          readinessProbe:
            periodSeconds: 1
            httpGet:
              path: /health/ready
              port: 9000
`, standIn, s.image, s.service, s.broken)
}

// kubectl runs a command in the operator's namespace, the one it watches.
func kubectl(args ...string) (string, error) {
	return utils.Run(exec.Command("kubectl", append([]string{"-n", namespace}, args...)...))
}

func mustKubectl(args ...string) string {
	output, err := kubectl(args...)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return output
}

func apply(manifest string) {
	cmd := exec.Command("kubectl", "-n", namespace, "apply", "-f", "-")
	cmd.Stdin = strings.NewReader(manifest)
	_, err := utils.Run(cmd)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
}

// field returns one field of an object, or "" if there is no such object.
func field(object, path string) string {
	output, err := kubectl("get", object, "--ignore-not-found", "-o", "jsonpath="+path)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return output
}

func condition(kind, value string) string {
	return field("keycloak/"+standIn, fmt.Sprintf(`{.status.conditions[?(@.type=="%s")].%s}`, kind, value))
}

func serverPods(g Gomega) []corev1.Pod {
	output, err := kubectl("get", "pods", "-l", "app.kubernetes.io/instance="+standIn, "-o", "json")
	g.Expect(err).NotTo(HaveOccurred())
	list := &corev1.PodList{}
	g.Expect(json.Unmarshal([]byte(output), list)).To(Succeed())
	return list.Items
}

// expectServers waits for two ready pods of the image, none of them one of
// those replaced, and returns their UIDs.
func expectServers(image string, replaced []string, within time.Duration) []string {
	var uids []string
	EventuallyWithOffset(1, func(g Gomega) {
		uids = make([]string, 0, 2)
		for _, pod := range serverPods(g) {
			g.Expect(pod.DeletionTimestamp).To(BeNil())
			g.Expect(pod.Spec.Containers[0].Image).To(Equal(image))
			g.Expect(pod.Status.ContainerStatuses).To(HaveLen(1))
			g.Expect(pod.Status.ContainerStatuses[0].Ready).To(BeTrue())
			g.Expect(replaced).NotTo(ContainElement(string(pod.UID)))
			uids = append(uids, string(pod.UID))
		}
		g.Expect(uids).To(HaveLen(2))
		g.Expect(condition("Ready", "status")).To(Equal("True"))
	}, within).Should(Succeed())
	return uids
}

// evict asks for the pod to be evicted, as kubectl drain does.
func evict(pod string) error {
	cmd := exec.Command("kubectl", "create", "--raw",
		fmt.Sprintf("/api/v1/namespaces/%s/pods/%s/eviction", namespace, pod), "-f", "-")
	cmd.Stdin = strings.NewReader(fmt.Sprintf(
		`{"apiVersion":"policy/v1","kind":"Eviction","metadata":{"name":%q,"namespace":%q}}`, pod, namespace))
	_, err := utils.Run(cmd)
	return err
}

// nudge changes only an annotation, which makes the operator run a pass now and
// the next one a minute later.
var nudges int

func nudge() {
	nudges++
	mustKubectl("annotate", "keycloak", standIn, "--overwrite", "test/nudge="+strconv.Itoa(nudges))
	time.Sleep(2 * time.Second)
}

// output collects what a running command writes.
type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

// events returns the watch events so far, each as type, pod name and image.
func (o *output) events() [][]string {
	o.mu.Lock()
	defer o.mu.Unlock()
	var events [][]string
	for line := range strings.Lines(o.b.String()) {
		if f := strings.Fields(line); len(f) == 3 && strings.HasSuffix(line, "\n") {
			events = append(events, f)
		}
	}
	return events
}

// The live loop: what only a cluster with its controllers shows. Each spec
// starts from the running server the one before left.
func describeKeycloak() {
	Context("Keycloak", func() {
		settings := keycloakSettings{image: oldImage, service: standIn + "-service"}
		database := func(password string) string {
			return "apiVersion: v1\nkind: Secret\nmetadata:\n  name: standin-db\nstringData:\n  password: " + password
		}
		adminPassword := func() string { return field("secret/standin-initial-admin", "{.data.password}") }
		var admin string
		var servers []string

		AfterEach(func() {
			if !CurrentSpecReport().Failed() {
				return
			}
			for _, args := range [][]string{
				{"get", "keycloak,statefulset,service,pod", "-o", "yaml"},
				{"logs", "deployment/gopher-key-operator-controller-manager"},
			} {
				out, _ := kubectl(args...)
				_, _ = fmt.Fprintln(GinkgoWriter, out)
			}
		})

		AfterAll(func() {
			_, _ = kubectl("delete", "keycloak", standIn, "--ignore-not-found")
			_, _ = kubectl("delete", "service", "theirs", "--ignore-not-found")
			_, _ = kubectl("delete", "poddisruptionbudget", "theirs", "--ignore-not-found")
			_, _ = kubectl("delete", "secret", "standin-db", "--ignore-not-found")
			_, _ = kubectl("delete", "serviceaccount", "standin-account", "--ignore-not-found")
		})

		It("reports a missing Secret and notices it once created", func() {
			apply(settings.manifest())
			Eventually(func() string { return condition("HasErrors", "message") }).Should(
				ContainSubstring("The following Secrets are missing: standin-db"))

			apply(database("first"))
			servers = expectServers(oldImage, nil, 2*time.Minute)
			Expect(condition("HasErrors", "message")).NotTo(ContainSubstring("missing"))
		})

		It("creates a random admin password and keeps it", func() {
			admin = adminPassword()
			// 32 hex digits, in base64. All zeros is what an unfilled buffer gives.
			Expect(admin).To(HaveLen(44))
			Expect(admin).NotTo(Equal("MDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDA="))
		})

		It("refuses to evict both servers at once", func() {
			Eventually(func() string {
				return field("poddisruptionbudget/standin-disruption-budget", "{.status.disruptionsAllowed}")
			}).Should(Equal("1"))
			uid := field("pod/standin-0", "{.metadata.uid}")
			// This one takes 10 seconds to stop.
			Expect(evict(standIn + "-0")).To(Succeed())
			Expect(evict(standIn + "-1")).To(MatchError(ContainSubstring("disruption budget")))
			servers = expectServers(oldImage, []string{uid}, 2*time.Minute)
		})

		It("brings back the objects that are deleted", func() {
			for _, object := range []string{
				"service/standin-service", "service/standin-discovery", "ingress/standin-ingress",
				"networkpolicy/standin-network-policy", "poddisruptionbudget/standin-disruption-budget",
				"statefulset/standin",
			} {
				uid := field(object, "{.metadata.uid}")
				// The reread is a minute away, so only a watch brings it back in time.
				nudge()
				mustKubectl("delete", object)
				Eventually(func() string { return field(object, "{.metadata.uid}") }, 20*time.Second).Should(
					And(Not(BeEmpty()), Not(Equal(uid))), object)
			}
			// The pods of the deleted StatefulSet go with it.
			servers = expectServers(oldImage, servers, 2*time.Minute)
		})

		It("rewrites nothing in a pass with no change", func() {
			versions := func() (out []string) {
				for _, object := range []string{
					"statefulset/standin", "service/standin-service", "service/standin-discovery",
					"ingress/standin-ingress", "networkpolicy/standin-network-policy", "secret/standin-initial-admin",
				} {
					out = append(out, object+" "+field(object, "{.metadata.resourceVersion}"))
				}
				return out
			}
			// Until the cluster's own controllers are done writing.
			time.Sleep(10 * time.Second)
			before := versions()
			nudge()
			keycloak := field("keycloak/"+standIn, "{.metadata.resourceVersion}")
			Consistently(func(g Gomega) {
				g.Expect(versions()).To(Equal(before))
				g.Expect(field("keycloak/"+standIn, "{.metadata.resourceVersion}")).To(Equal(keycloak))
			}, 5*time.Second).Should(Succeed())
		})

		It("changes nothing while paused", func() {
			mustKubectl("annotate", "keycloak", standIn, "operator.keycloak.org/pause=true")
			mustKubectl("delete", "ingress", "standin-ingress")
			Consistently(func() string { return field("ingress/standin-ingress", "{.metadata.uid}") },
				5*time.Second).Should(BeEmpty())
			mustKubectl("annotate", "keycloak", standIn, "operator.keycloak.org/pause-")
			Eventually(func() string { return field("ingress/standin-ingress", "{.metadata.uid}") }).ShouldNot(BeEmpty())
		})

		It("rolls the pods when a Secret is rotated", func() {
			apply(database("second"))
			servers = expectServers(oldImage, servers, 3*time.Minute)
			Expect(adminPassword()).To(Equal(admin))
		})

		It("replaces a broken pod once the setting is corrected", func() {
			settings.broken = true
			apply(settings.manifest())
			Eventually(func() string { return condition("Ready", "message") }, time.Minute).Should(
				ContainSubstring("CrashLoopBackOff"))

			settings.broken = false
			apply(settings.manifest())
			Eventually(func(g Gomega) {
				for _, pod := range serverPods(g) {
					g.Expect(pod.Spec.Containers[0].Env).To(ContainElement(corev1.EnvVar{Name: "BROKEN", Value: "false"}))
				}
			}, time.Minute).Should(Succeed())
			servers = expectServers(oldImage, nil, time.Minute)
		})

		It("never runs two images together", func() {
			watched := &output{}
			watch := exec.Command("kubectl", "-n", namespace, "get", "pods", "-l", "app.kubernetes.io/instance="+standIn,
				"--watch", "--output-watch-events", "-o",
				`jsonpath={.type} {.object.metadata.name} {.object.spec.containers[0].image}{"\n"}`)
			watch.Stdout, watch.Stderr = watched, GinkgoWriter
			Expect(watch.Start()).To(Succeed())
			defer func() {
				_ = watch.Process.Kill()
				_ = watch.Wait()
			}()
			Eventually(watched.events).Should(HaveLen(2))

			settings.image = newImage
			apply(settings.manifest())
			servers = expectServers(newImage, servers, 3*time.Minute)

			running := map[string]string{}
			var gone []string
			for _, event := range watched.events() {
				kind, name, image := event[0], event[1], event[2]
				if kind == "DELETED" {
					delete(running, name)
					if image == oldImage {
						gone = append(gone, name)
					}
					continue
				}
				running[name] = image
				for other, its := range running {
					Expect(its).To(Equal(image), "%s runs %s beside %s of %s", name, image, other, its)
				}
			}
			// Without one pod stopping after the other, the check above proves little.
			Expect(gone).To(Equal([]string{standIn + "-1", standIn + "-0"}))
		})

		It("makes way for a disruption budget of the user's own", func() {
			ours := func() string {
				return field("poddisruptionbudget/standin-disruption-budget", "{.metadata.uid}")
			}
			// The reread is a minute away, so only a watch is this quick.
			nudge()
			mustKubectl("create", "poddisruptionbudget", "theirs", "--max-unavailable=1",
				"--selector=app.kubernetes.io/instance="+standIn)
			Eventually(ours, 20*time.Second).Should(BeEmpty())
			nudge()
			mustKubectl("delete", "poddisruptionbudget", "theirs")
			Eventually(ours, 20*time.Second).ShouldNot(BeEmpty())
		})

		// Only a real StatefulSet controller writes the refusal down.
		It("says why a server pod is refused, until it exists", func() {
			mustKubectl("patch", "keycloak", standIn, "--type=merge", "-p",
				`{"spec":{"unsupported":{"podTemplate":{"spec":{"serviceAccountName":"standin-account"}}}}}`)
			Eventually(func() string { return field("statefulset/standin", "{.spec.template.spec.serviceAccountName}") }).
				Should(Equal("standin-account"))
			// A new StatefulSet has every pod to create.
			mustKubectl("delete", "statefulset", standIn, "--cascade=foreground")
			Eventually(func() string { return condition("Ready", "message") }, time.Minute).Should(
				ContainSubstring(`standin-0: FailedCreate: pods "standin-0" is forbidden`))

			mustKubectl("create", "serviceaccount", "standin-account")
			// The StatefulSet controller tries again ever more rarely.
			servers = expectServers(settings.image, servers, 5*time.Minute)
			Expect(condition("Ready", "message")).To(BeEmpty())
		})

		It("leaves a Service that someone else made", func() {
			mustKubectl("create", "service", "clusterip", "theirs", "--tcp=80")
			made := field("service/theirs", "{.metadata.resourceVersion}")

			settings.service = "theirs"
			apply(settings.manifest())
			Eventually(func() string { return condition("HasErrors", "message") }).Should(
				ContainSubstring("Service theirs exists and was not made by the operator"))
			Expect(field("service/theirs", "{.metadata.resourceVersion}")).To(Equal(made))

			// The garbage collector would take a Service the Keycloak owned.
			mustKubectl("delete", "keycloak", standIn)
			Eventually(func() string { return field("statefulset/standin", "{.metadata.uid}") }).Should(BeEmpty())
			Eventually(func() string {
				return field("poddisruptionbudget/standin-disruption-budget", "{.metadata.uid}")
			}).Should(BeEmpty())
			Expect(slices.Contains(strings.Fields(mustKubectl("get", "services", "-o",
				"jsonpath={.items[*].metadata.name}")), "theirs")).To(BeTrue())
		})
	})
}
