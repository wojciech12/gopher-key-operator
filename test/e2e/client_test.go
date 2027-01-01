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

// The client resources against a real Keycloak. The specs read and set up the
// server through Keycloak's Admin REST API, which the operator does not use.

import (
	"bufio"
	"cmp"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/wojciech12/gopher-key-operator/test/utils"
)

const (
	realServer    = "real"
	clientRealm   = "apps"
	otherRealm    = "other"
	accountID     = "operator-account"
	accountSecret = "e2e-account-secret-value"
	firstSecret   = "e2e-first-client-secret-value"
	secondSecret  = "e2e-second-client-secret-value"
	redirect      = "https://app.example.com/callback"
	newRedirect   = "https://app.example.com/changed"
)

// realKeycloak asks clients of its HTTPS port for a certificate, so that the
// operator must send the one of spec.admin.tlsSecret.
const realKeycloak = `
apiVersion: k8s.keycloak.org/v2beta1
kind: Keycloak
metadata:
  name: real
spec:
  instances: 1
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
  features:
    enabled: [client-admin-api:v2]
  admin:
    tlsSecret: real-client-tls
  truststores:
    client-ca:
      secret:
        name: real-client-ca
  additionalOptions:
  - name: https-client-auth
    value: required
  # The management port inherits it, and the kubelet's probes have no certificate.
  - name: https-management-client-auth
    value: none
`

func clientManifest(name, realm, redirectURI, extra string) string {
	return fmt.Sprintf(`
apiVersion: k8s.keycloak.org/v2alpha1
kind: KeycloakOIDCClient
metadata:
  name: %s
spec:
  keycloakCRName: real
  realm: %q
  client:
    enabled: true
    redirectUris: [%q]
    loginFlows: [STANDARD]
    auth:
      method: client-secret
      secretRef:
        name: web-app-secret
        key: secret
%s`, name, realm, redirectURI, extra)
}

func secretManifest(name, extra string, data map[string]string) string {
	out := fmt.Sprintf("apiVersion: v1\nkind: Secret\nmetadata:\n  name: %s\n%sstringData:\n", name, extra)
	for key, value := range data {
		encoded, err := json.Marshal(value)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		out += fmt.Sprintf("  %s: %s\n", key, encoded)
	}
	return out
}

func clientSecretManifest(value string) string {
	return secretManifest("web-app-secret", "  labels:\n    operator.keycloak.org/kind: KeycloakOIDCClient\n",
		map[string]string{"secret": value})
}

// clientCertificate is a self-signed certificate that serves as its own CA.
func clientCertificate() (cert, key []byte) {
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	Expect(err).NotTo(HaveOccurred())
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "operator"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &private.PublicKey, private)
	Expect(err).NotTo(HaveOccurred())
	encoded, err := x509.MarshalPKCS8PrivateKey(private)
	Expect(err).NotTo(HaveOccurred())
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded})
}

// adminAPI is the Admin REST API, reached through a port forward with the
// bootstrap admin.
type adminAPI struct {
	address string
	http    *http.Client
}

func (a *adminAPI) token() string {
	password, err := base64.StdEncoding.DecodeString(field("secret/real-initial-admin", "{.data.password}"))
	ExpectWithOffset(2, err).NotTo(HaveOccurred())
	username, err := base64.StdEncoding.DecodeString(field("secret/real-initial-admin", "{.data.username}"))
	ExpectWithOffset(2, err).NotTo(HaveOccurred())
	res, err := a.http.PostForm(a.address+"/realms/master/protocol/openid-connect/token", url.Values{
		"grant_type": {"password"}, "client_id": {"admin-cli"},
		"username": {string(username)}, "password": {string(password)},
	})
	ExpectWithOffset(2, err).NotTo(HaveOccurred())
	defer func() { _ = res.Body.Close() }()
	var answer struct {
		Token string `json:"access_token"`
	}
	ExpectWithOffset(2, json.NewDecoder(res.Body).Decode(&answer)).To(Succeed())
	ExpectWithOffset(2, answer.Token).NotTo(BeEmpty())
	return answer.Token
}

// call sends one request under /admin/realms and decodes the answer into into.
func (a *adminAPI) call(method, path string, body, into any) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		reader = strings.NewReader(string(encoded))
	}
	req, err := http.NewRequest(method, a.address+"/admin/realms"+path, reader)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	req.Header.Set("Authorization", "Bearer "+a.token())
	req.Header.Set("Content-Type", "application/json")
	res, err := a.http.Do(req)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	defer func() { _ = res.Body.Close() }()
	answer, err := io.ReadAll(res.Body)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, res.StatusCode/100).To(Equal(2), "%s %s: %s %s", method, path, res.Status, answer)
	if into != nil {
		ExpectWithOffset(1, json.Unmarshal(answer, into)).To(Succeed())
	}
}

// client returns the client of the realm, or nil.
func (a *adminAPI) client(realm, id string) map[string]any {
	var found []map[string]any
	a.call(http.MethodGet, "/"+realm+"/clients?clientId="+url.QueryEscape(id), nil, &found)
	if len(found) == 0 {
		return nil
	}
	return found[0]
}

func (a *adminAPI) secretOf(realm, uuid string) string {
	var secret struct {
		Value string `json:"value"`
	}
	a.call(http.MethodGet, "/"+realm+"/clients/"+uuid+"/client-secret", nil, &secret)
	return secret.Value
}

// forward opens a port forward to the server's Service and returns its address
// and how to close it.
func forward() (string, func()) {
	cmd := exec.Command("kubectl", "-n", namespace, "port-forward", "service/real-service", ":8443")
	out, err := cmd.StdoutPipe()
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	ExpectWithOffset(1, cmd.Start()).To(Succeed())
	stop := func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	lines := bufio.NewReader(out)
	line, err := lines.ReadString('\n')
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	go func() { _, _ = io.Copy(io.Discard, lines) }()
	// "Forwarding from 127.0.0.1:49152 -> 8443"
	words := strings.Fields(line)
	ExpectWithOffset(1, len(words)).To(BeNumerically(">", 2), line)
	return "https://" + words[2], stop
}

func describeClients() {
	Context("KeycloakOIDCClient", func() {
		var api *adminAPI
		var accountUUID, manageClients string
		var role map[string]any
		var accountUser string
		stop := func() {}
		var keyLine string
		var pair tls.Certificate
		connectTest := func() {
			var address string
			address, stop = forward()
			api = &adminAPI{address: address, http: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
				// This is the test's own reading of a throwaway server.
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true, Certificates: []tls.Certificate{pair}},
			}}}
		}
		ready := func() {
			EventuallyWithOffset(1, func() string {
				return field("keycloak/real", `{.status.conditions[?(@.type=="Ready")].status}`)
			}, 10*time.Minute, 5*time.Second).Should(Equal("True"))
		}
		patchKeycloak := func(patch string) {
			mustKubectl("patch", "keycloak", realServer, "--type=merge", "-p", patch)
		}

		status := func(name, path string) string { return field("keycloakoidcclient/"+name, path) }
		problem := func(name string) string {
			return status(name, `{.status.conditions[?(@.type=="HasErrors")].message}`)
		}
		hasErrors := func(name string) string {
			return status(name, `{.status.conditions[?(@.type=="HasErrors")].status}`)
		}
		// The client resources as they were while they existed, for the search
		// for secrets; the steps delete them all before it.
		var resources strings.Builder
		keep := func() {
			resources.WriteString(mustKubectl("get", "keycloakoidcclient", "-o", "yaml"))
		}
		written := func(name string) {
			EventuallyWithOffset(1, func(g Gomega) {
				g.Expect(hasErrors(name)).To(Equal("False"), problem(name))
				g.Expect(status(name, "{.status.observedGeneration}")).To(
					Equal(status(name, "{.metadata.generation}")))
			}, 3*time.Minute).Should(Succeed())
			keep()
		}

		BeforeAll(func() {
			// The throwaway PostgreSQL does not meet the restricted policy.
			mustKubectl("label", "--overwrite", "namespace", namespace, "pod-security.kubernetes.io/enforce=baseline")
			// The script takes no kubeconfig for granted; kind writes to the default one.
			home, err := os.UserHomeDir()
			Expect(err).NotTo(HaveOccurred())
			kubeconfig := cmp.Or(os.Getenv("KUBECONFIG"), filepath.Join(home, ".kube", "config"))
			_, err = utils.Run(exec.Command("env", "KUBECONFIG="+kubeconfig, "bash", "hack/kind/setup.sh"))
			Expect(err).NotTo(HaveOccurred())

			cert, key := clientCertificate()
			apply(secretManifest("real-client-tls", "type: kubernetes.io/tls\n",
				map[string]string{"tls.crt": string(cert), "tls.key": string(key)}))
			apply(secretManifest("real-client-ca", "", map[string]string{"ca.crt": string(cert)}))
			// A line of the key, to search for later.
			keyLine = strings.Split(string(key), "\n")[1]
			apply(realKeycloak)
			ready()

			pair, err = tls.X509KeyPair(cert, key)
			Expect(err).NotTo(HaveOccurred())
			connectTest()

			api.call(http.MethodPost, "", map[string]any{"realm": clientRealm, "enabled": true}, nil)
			api.call(http.MethodPost, "", map[string]any{"realm": otherRealm, "enabled": true}, nil)

			// The narrow account of the README.
			api.call(http.MethodPost, "/master/clients", map[string]any{"clientId": accountID, "secret": accountSecret,
				"serviceAccountsEnabled": true, "standardFlowEnabled": false, "fullScopeAllowed": true}, nil)
			accountUUID = api.client("master", accountID)["id"].(string)
			var scopes []map[string]any
			api.call(http.MethodGet, "/master/client-scopes", nil, &scopes)
			for _, scope := range scopes {
				if scope["name"] == "kc-admin-api" {
					api.call(http.MethodPut, fmt.Sprintf("/master/clients/%s/default-client-scopes/%s",
						accountUUID, scope["id"]), nil, nil)
				}
			}
			var user map[string]any
			api.call(http.MethodGet, "/master/clients/"+accountUUID+"/service-account-user", nil, &user)
			accountUser = user["id"].(string)
			manageClients = api.client("master", clientRealm+"-realm")["id"].(string)
			api.call(http.MethodGet, "/master/clients/"+manageClients+"/roles/manage-clients", nil, &role)
			api.call(http.MethodPost, "/master/users/"+accountUser+"/role-mappings/clients/"+manageClients,
				[]any{role}, nil)

			apply(secretManifest("real-admin", "",
				map[string]string{"client-id": accountID, "client-secret": accountSecret}))
			apply(clientSecretManifest(firstSecret))
		})

		AfterEach(func() {
			if !CurrentSpecReport().Failed() {
				return
			}
			for _, args := range [][]string{
				{"get", "keycloakoidcclient,keycloak,pod", "-o", "yaml"},
				{"events"},
				{"describe", "statefulset/real"},
			} {
				out, _ := kubectl(args...)
				_, _ = fmt.Fprintln(GinkgoWriter, out)
			}
		})

		AfterAll(func() {
			stop()
			// Before the server, which the operator needs to delete them.
			_, _ = kubectl("delete", "keycloakoidcclient", "--all", "--timeout=2m")
			_, _ = kubectl("delete", "keycloak", realServer, "--ignore-not-found")
		})

		It("creates a client", func() {
			apply(clientManifest("web-app", clientRealm, redirect, ""))
			written("web-app")

			got := api.client(clientRealm, "web-app")
			Expect(got).NotTo(BeNil())
			Expect(got["id"]).To(Equal(status("web-app", "{.status.uuid}")))
			Expect(got["redirectUris"]).To(Equal([]any{redirect}))
			Expect(got["enabled"]).To(BeTrue())
			Expect(api.secretOf(clientRealm, got["id"].(string))).To(Equal(firstSecret))
		})

		It("writes a changed resource and a changed client secret", func() {
			apply(clientManifest("web-app", clientRealm, newRedirect, ""))
			written("web-app")
			got := api.client(clientRealm, "web-app")
			Expect(got["redirectUris"]).To(Equal([]any{newRedirect}))

			apply(clientSecretManifest(secondSecret))
			Eventually(func() string { return api.secretOf(clientRealm, got["id"].(string)) }, 2*time.Minute,
				5*time.Second).Should(Equal(secondSecret))
		})

		It("leaves a hand edit, and makes a deleted client again", func() {
			got := api.client(clientRealm, "web-app")
			got["description"] = "edited by hand"
			api.call(http.MethodPut, "/"+clientRealm+"/clients/"+got["id"].(string), got, nil)
			// Longer than one reread.
			Consistently(func() any { return api.client(clientRealm, "web-app")["description"] }, 75*time.Second,
				5*time.Second).Should(Equal("edited by hand"))

			api.call(http.MethodDelete, "/"+clientRealm+"/clients/"+got["id"].(string), nil, nil)
			Eventually(func() map[string]any { return api.client(clientRealm, "web-app") }, 2*time.Minute,
				5*time.Second).ShouldNot(BeNil())
			written("web-app")
		})

		It("cannot reach the server without its client certificate", func() {
			patchKeycloak(`{"spec":{"admin":null}}`)
			Eventually(func() string { return problem("web-app") }, 2*time.Minute).Should(
				ContainSubstring("certificate required"))
			keep()
			patchKeycloak(`{"spec":{"admin":{"tlsSecret":"real-client-tls"}}}`)
			written("web-app")
		})

		It("refuses a client that exists, until asked to take it over", func() {
			api.call(http.MethodPost, "/"+clientRealm+"/clients",
				map[string]any{"clientId": "theirs", "description": "made by hand"}, nil)
			apply(clientManifest("theirs", clientRealm, redirect, ""))
			Eventually(func() string { return problem("theirs") }).Should(ContainSubstring("take-over"))
			keep()
			Expect(api.client(clientRealm, "theirs")["description"]).To(Equal("made by hand"))
			Expect(status("theirs", "{.metadata.finalizers}")).To(BeEmpty())

			mustKubectl("annotate", "keycloakoidcclient", "theirs", "operator.keycloak.org/take-over=true")
			written("theirs")
			Expect(api.client(clientRealm, "theirs")["redirectUris"]).To(Equal([]any{redirect}))
		})

		It("refuses realm master and built-in client names", func() {
			for _, refused := range []struct{ manifest, message string }{
				{clientManifest("in-master", "master", redirect, ""), "realm master is not allowed"},
				{clientManifest("admin-cli", clientRealm, redirect, ""), "ID of a client built into Keycloak"},
			} {
				cmd := exec.Command("kubectl", "-n", namespace, "apply", "-f", "-")
				cmd.Stdin = strings.NewReader(refused.manifest)
				_, err := utils.Run(cmd)
				Expect(err).To(MatchError(ContainSubstring(refused.message)))
			}
		})

		It("does no more than its account may", func() {
			apply(clientManifest("elsewhere", otherRealm, redirect, ""))
			Eventually(func() string { return problem("elsewhere") }).Should(ContainSubstring("403"))
			keep()
			Expect(api.client(otherRealm, "elsewhere")).To(BeNil())
			Expect(status("elsewhere", "{.metadata.finalizers}")).To(BeEmpty())

			// A new service account starts with the realm's default role, which
			// an account that may not map roles cannot take away.
			serviceAccount := func(name, extra string) {
				apply(strings.Replace(clientManifest(name, clientRealm, redirect, extra), "[STANDARD]",
					"[SERVICE_ACCOUNT]", 1))
			}
			serviceAccount("no-roles", "")
			serviceAccount("more-roles",
				"    serviceAccountRoles: [default-roles-apps, offline_access]\n")
			serviceAccount("default-role", "    serviceAccountRoles: [default-roles-apps]\n")
			for _, name := range []string{"no-roles", "more-roles"} {
				Eventually(func() string { return problem(name) }, time.Minute).Should(ContainSubstring("403"), name)
				Expect(api.client(clientRealm, name)).To(BeNil())
			}
			written("default-role")
			mustKubectl("delete", "keycloakoidcclient", "elsewhere", "no-roles", "more-roles", "default-role",
				"--timeout=2m")
		})

		It("keeps a resource while the server refuses the deletion, then deletes the client", func() {
			mappings := "/master/users/" + accountUser + "/role-mappings/clients/" + manageClients
			api.call(http.MethodDelete, mappings, []any{role}, nil)
			mustKubectl("delete", "keycloakoidcclient", "web-app", "--wait=false")
			Eventually(func() string { return problem("web-app") }).Should(ContainSubstring("403"))
			keep()
			Expect(api.client(clientRealm, "web-app")).NotTo(BeNil())

			api.call(http.MethodPost, mappings, []any{role}, nil)
			Eventually(func() string { return status("web-app", "{.metadata.name}") }, 2*time.Minute).Should(BeEmpty())
			Expect(api.client(clientRealm, "web-app")).To(BeNil())

		})

		It("lets go of a resource once the feature is off, and leaves its client", func() {
			patchKeycloak(`{"spec":{"features":{"enabled":null}}}`)
			mustKubectl("delete", "keycloakoidcclient", "theirs", "--timeout=2m")

			patchKeycloak(`{"spec":{"features":{"enabled":["client-admin-api:v2"]}}}`)
			// The pods are replaced, and the port forward goes with the old one.
			Eventually(func() string { return field("keycloak/real", `{.status.observedGeneration}`) }).Should(
				Equal(field("keycloak/real", `{.metadata.generation}`)))
			time.Sleep(10 * time.Second)
			ready()
			stop()
			connectTest()
			Expect(api.client(clientRealm, "theirs")).NotTo(BeNil())
		})

		It("shows no secret in a status, an event or the log", func() {
			Expect(resources.String()).To(And(
				ContainSubstring("type: HasErrors"), ContainSubstring("certificate required")))
			log := mustKubectl("logs", "deployment/gopher-key-operator-controller-manager")
			// The log is there to be searched.
			Expect(log).To(ContainSubstring("web-app"))
			shown := resources.String() + mustKubectl("get", "keycloak", "-o", "yaml") +
				mustKubectl("get", "events", "-o", "yaml") + log
			for _, secret := range []string{accountSecret, firstSecret, secondSecret, keyLine} {
				Expect(shown).NotTo(ContainSubstring(secret))
				Expect(shown).NotTo(ContainSubstring(base64.StdEncoding.EncodeToString([]byte(secret))))
			}
		})
	})
}
