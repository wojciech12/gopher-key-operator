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

package controller

// Each of these intents is from the accepted plan of the client resources,
// with its answers: an existing client is refused unless the resource asks to
// take it over, and the server is written only on a new generation, a changed
// client secret or a missing client.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/wojciech12/gopher-key-operator/api/v2alpha1"
	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
	"github.com/wojciech12/gopher-key-operator/internal/builders"
)

// Names and values that several specs use.
const (
	appSecret        = "app-client"
	appRedirect      = "https://app.example.com/a"
	secretKey        = "secret"
	secretMethod     = "client-secret"
	idField          = "clientId"
	redirectField    = "redirectUris"
	methodField      = "method"
	enabledField     = "enabled"
	protocolField    = "protocol"
	webApp           = "web-app"
	keyField         = "key"
	secretFound      = "found"
	secretNotText    = "not text"
	descriptionField = "description"
	appsRealm        = "apps"
	uuidField        = "uuid"
	firstUUID        = "uuid-1"
	handMade         = "made by hand"
)

const clientSecret = "s3cret-of-the-client"

// clientRig is a Keycloak with a ready server, played by a fake, and the
// Secrets a client resource needs.
type clientRig struct {
	namespace string
	keycloak  *v2beta1.Keycloak
	fake      *fakeKeycloak
	// dialed holds the addresses the operator connected to.
	dialed []string
}

// newClientRig builds it all in a new namespace. edit changes the Keycloak
// before it is created.
func newClientRig(fake *fakeKeycloak, edit func(*v2beta1.Keycloak)) (*clientRig, error) {
	namespace, err := newNamespace()
	if err != nil {
		return nil, err
	}
	rig := &clientRig{namespace: namespace, fake: fake, keycloak: &v2beta1.Keycloak{
		Name: "kc", Namespace: namespace,
		Spec: v2beta1.KeycloakSpec{
			HTTP:     &v2beta1.HTTPSpec{TLSSecret: new("tls")},
			Features: &v2beta1.FeatureSpec{Enabled: []string{"client-admin-api:v2"}},
		},
	}}
	if edit != nil {
		edit(rig.keycloak)
	}
	ctx := context.Background()
	if err := k8sClient.Create(ctx, rig.keycloak); err != nil {
		return nil, err
	}
	owner := []metav1.OwnerReference{*metav1.NewControllerRef(rig.keycloak, v2beta1.GroupVersion.WithKind("Keycloak"))}
	service := builders.Service(rig.keycloak)
	service.OwnerReferences = owner
	labels := map[string]string{"app": "the-server"}
	sts := &appsv1.StatefulSet{Name: "kc", Namespace: namespace, OwnerReferences: owner,
		Spec: appsv1.StatefulSetSpec{Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "main", Image: "the-server"}}}}}}
	secrets := []*corev1.Secret{
		{Name: "tls", Namespace: namespace, Data: map[string][]byte{corev1.TLSCertKey: fake.certificate()}},
		{Name: "kc-admin", Namespace: namespace,
			StringData: map[string]string{adminClientIDKey: fakeAccountID, adminClientSecretKey: fakeAccountSecret}},
		{Name: appSecret, Namespace: namespace, Labels: map[string]string{clientSecretKindLabel: oidcKindName},
			StringData: map[string]string{secretKey: clientSecret}},
	}
	for _, obj := range []client.Object{service, sts, secrets[0], secrets[1], secrets[2]} {
		if err := k8sClient.Create(ctx, obj); err != nil {
			return nil, err
		}
	}
	return rig, rig.ready(1)
}

// ready plays the StatefulSet controller, which envtest does not run.
func (rig *clientRig) ready(replicas int32) error {
	sts := &appsv1.StatefulSet{}
	key := client.ObjectKey{Namespace: rig.namespace, Name: "kc"}
	if err := k8sClient.Get(context.Background(), key, sts); err != nil {
		return err
	}
	sts.Status = appsv1.StatefulSetStatus{Replicas: replicas, ReadyReplicas: replicas}
	return k8sClient.Status().Update(context.Background(), sts)
}

func (rig *clientRig) resource(name string) *v2alpha1.KeycloakOIDCClient {
	return &v2alpha1.KeycloakOIDCClient{
		Name: name, Namespace: rig.namespace,
		Spec: v2alpha1.KeycloakOIDCClientSpec{
			ClientReference: v2alpha1.ClientReference{KeycloakCRName: "kc", Realm: appsRealm},
			Client: v2alpha1.OIDCClient{
				Enabled:      new(true),
				RedirectURIs: []string{appRedirect},
				Auth: &v2alpha1.OIDCClientAuth{Method: new(secretMethod),
					SecretRef: &corev1.SecretKeySelector{Name: appSecret, Key: secretKey}},
			},
		},
	}
}

func (rig *clientRig) reconcile(res *v2alpha1.KeycloakOIDCClient) (ctrl.Result, error) {
	r := &KeycloakOIDCClientReconciler{Client: k8sClient, Scheme: scheme.Scheme, Dial: rig.fake.dial}
	return r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(res)})
}

// selfSigned returns a certificate for client authentication and its key.
func selfSigned() (cert *x509.Certificate, certPEM, keyPEM []byte) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	Expect(err).NotTo(HaveOccurred())
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "operator"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	Expect(err).NotTo(HaveOccurred())
	cert, err = x509.ParseCertificate(der)
	Expect(err).NotTo(HaveOccurred())
	keyDER, err := x509.MarshalECPrivateKey(key)
	Expect(err).NotTo(HaveOccurred())
	return cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

var _ = Describe("KeycloakOIDCClient Controller", func() {
	ctx := context.Background()
	var (
		fake *fakeKeycloak
		rig  *clientRig
		res  *v2alpha1.KeycloakOIDCClient
		edit func(*v2beta1.Keycloak)
		ca   *x509.Certificate
	)

	BeforeEach(func() { edit, ca = nil, nil })
	JustBeforeEach(func() {
		fake = newFakeKeycloak(ca)
		DeferCleanup(fake.server.Close)
		var err error
		rig, err = newClientRig(fake, edit)
		Expect(err).NotTo(HaveOccurred())
		res = rig.resource(webApp)
	})

	create := func() { ExpectWithOffset(1, k8sClient.Create(ctx, res)).To(Succeed()) }
	// pass runs one reconcile, reads the resource back and returns the wait.
	pass := func() time.Duration {
		result, err := rig.reconcile(res)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		ExpectWithOffset(1, client.IgnoreNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(res), res))).To(Succeed())
		return result.RequeueAfter
	}
	problem := func() string {
		ExpectWithOffset(1, res.Status.Conditions).To(HaveLen(1))
		c := res.Status.Conditions[0]
		ExpectWithOffset(1, c.Type).To(Equal("HasErrors"))
		if c.Status == metav1.ConditionFalse {
			ExpectWithOffset(1, message(c)).To(BeEmpty())
		}
		return message(c)
	}
	gone := func() bool {
		return apierrors.IsNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(res), &v2alpha1.KeycloakOIDCClient{}))
	}
	remove := func() { ExpectWithOffset(1, k8sClient.Delete(ctx, res)).To(Succeed()) }
	secretOf := func(name string) *corev1.Secret {
		secret := &corev1.Secret{}
		ExpectWithOffset(1, k8sClient.Get(ctx, client.ObjectKey{Namespace: rig.namespace, Name: name}, secret)).To(Succeed())
		return secret
	}
	handEdit := func() {
		fake.do(func() { fake.clients["apps/"+webApp][redirectField] = []any{"https://elsewhere.example.com"} })
	}

	It("marks the resource as owner before it creates the client, and reports it", func() {
		var finalizers []string
		fake.onPut = func() {
			current := &v2alpha1.KeycloakOIDCClient{}
			if k8sClient.Get(ctx, client.ObjectKeyFromObject(res), current) == nil {
				finalizers = current.Finalizers
			}
		}
		create()
		Expect(pass()).To(Equal(time.Minute))

		Expect(finalizers).To(Equal([]string{"keycloakoidcclients.k8s.keycloak.org/finalizer"}))
		Expect(fake.client(webApp)).To(Equal(map[string]any{
			uuidField: firstUUID, idField: webApp, protocolField: oidcProtocol, "enabled": true,
			redirectField: []any{appRedirect},
			"auth":        map[string]any{methodField: secretMethod, secretKey: clientSecret},
		}))
		Expect(problem()).To(BeEmpty())
		Expect(res.Status.UUID).To(HaveValue(Equal(firstUUID)))
		Expect(res.Status.ObservedGeneration).To(HaveValue(Equal(res.Generation)))
		Expect(res.Annotations[secretVersionAnnotation]).To(Equal(secretOf(appSecret).ResourceVersion))
	})

	It("leaves a hand edit until the resource or its secret changes", func() {
		create()
		pass()
		handEdit()
		written := res.ResourceVersion
		pass()
		pass()
		Expect(fake.puts).To(Equal(1))
		Expect(fake.client(webApp)).To(HaveKeyWithValue(redirectField, []any{"https://elsewhere.example.com"}))
		Expect(res.ResourceVersion).To(Equal(written), "a pass with no change wrote the resource")

		res.Spec.Client.DisplayName = new("Web")
		Expect(k8sClient.Update(ctx, res)).To(Succeed())
		pass()
		Expect(fake.puts).To(Equal(2))
		Expect(fake.client(webApp)).To(And(HaveKeyWithValue("displayName", "Web"),
			HaveKeyWithValue(redirectField, []any{appRedirect})))
		Expect(res.Status.ObservedGeneration).To(HaveValue(Equal(res.Generation)))

		handEdit()
		secret := secretOf(appSecret)
		secret.Data[secretKey] = []byte("another-secret")
		Expect(k8sClient.Update(ctx, secret)).To(Succeed())
		pass()
		Expect(fake.puts).To(Equal(3))
		Expect(fake.client(webApp)).To(HaveKeyWithValue("auth", HaveKeyWithValue("secret", "another-secret")))
	})

	It("makes a missing client again", func() {
		create()
		pass()
		fake.do(func() { delete(fake.clients, "apps/"+webApp) })
		pass()
		Expect(fake.client(webApp)).To(HaveKeyWithValue("uuid", "uuid-2"))
		Expect(res.Status.UUID).To(HaveValue(Equal("uuid-2")))
	})

	It("refuses a client it did not make, until asked to take it over", func() {
		theirs := map[string]any{idField: webApp, descriptionField: handMade}
		fake.do(func() { fake.store("apps", theirs) })
		create()
		Expect(pass()).To(Equal(10 * time.Second))
		Expect(problem()).To(ContainSubstring("operator.keycloak.org/take-over"))
		Expect(res.Finalizers).To(BeEmpty())
		Expect(res.Status.ObservedGeneration).To(BeNil())

		// Deleting the refused resource leaves their client.
		remove()
		Expect(gone()).To(BeTrue())
		Expect(fake.client(webApp)).To(HaveKeyWithValue(descriptionField, handMade))
		Expect(fake.puts + fake.deletes).To(BeZero())

		res = rig.resource(webApp)
		res.Annotations = map[string]string{"operator.keycloak.org/take-over": trueValue}
		create()
		pass()
		Expect(problem()).To(BeEmpty())
		Expect(fake.client(webApp)).NotTo(HaveKey(descriptionField))
		Expect(res.Status.UUID).To(HaveValue(Equal(firstUUID)))
		Expect(res.Finalizers).NotTo(BeEmpty())
	})

	It("deletes the client with the resource, keeping it while the server refuses", func() {
		create()
		pass()
		fake.fail["DELETE"] = failure{403, `{"error":"no right to delete"}`}
		remove()
		Expect(pass()).To(Equal(10 * time.Second))
		Expect(problem()).To(ContainSubstring("no right to delete"))
		Expect(gone()).To(BeFalse())
		Expect(res.Status.UUID).To(HaveValue(Equal(firstUUID)))

		fake.do(func() { delete(fake.fail, "DELETE") })
		pass()
		Expect(gone()).To(BeTrue())
		Expect(fake.client(webApp)).To(BeNil())
	})

	It("counts a client that is already gone as deleted", func() {
		create()
		pass()
		fake.do(func() { delete(fake.clients, "apps/"+webApp) })
		remove()
		pass()
		Expect(gone()).To(BeTrue())
	})

	It("waits to delete while the server is down", func() {
		create()
		pass()
		Expect(rig.ready(0)).To(Succeed())
		remove()
		pass()
		Expect(problem()).To(ContainSubstring("waiting for a ready replica"))
		Expect(gone()).To(BeFalse())
	})

	It("lets the resource go, and leaves the client, once the feature is off or the Keycloak gone", func() {
		create()
		pass()
		other := rig.resource("other-app")
		Expect(k8sClient.Create(ctx, other)).To(Succeed())
		_, err := rig.reconcile(other)
		Expect(err).NotTo(HaveOccurred())

		rig.keycloak.Spec.Features = nil
		Expect(k8sClient.Update(ctx, rig.keycloak)).To(Succeed())
		remove()
		pass()
		Expect(gone()).To(BeTrue())

		Expect(k8sClient.Delete(ctx, rig.keycloak)).To(Succeed())
		res = other
		remove()
		pass()
		Expect(gone()).To(BeTrue())
		Expect(fake.deletes).To(BeZero())
		Expect(fake.client(webApp)).NotTo(BeNil())
	})

	It("does nothing while the Keycloak is paused", func() {
		rig.keycloak.Annotations = map[string]string{"operator.keycloak.org/pause": "true"}
		Expect(k8sClient.Update(ctx, rig.keycloak)).To(Succeed())
		create()
		Expect(pass()).To(Equal(time.Minute))
		Expect(fake.calls).To(BeEmpty())
		Expect(res.Finalizers).To(BeEmpty())
		Expect(res.Status.Conditions).To(BeEmpty())
	})

	DescribeTable("says why it cannot write, and sends the client nowhere",
		func(spoil func(), reason string) {
			spoil()
			create()
			Expect(pass()).To(Equal(10 * time.Second))
			Expect(problem()).To(ContainSubstring(reason))
			Expect(res.Status.ObservedGeneration).To(BeNil())
			Expect(res.Finalizers).To(BeEmpty())
			Expect(fake.calls).NotTo(ContainElement(HavePrefix("PUT")))
		},
		Entry("the Keycloak is not there", func() { res.Spec.KeycloakCRName = "nope" }, "there is no Keycloak nope"),
		Entry("the feature is not enabled", func() {
			rig.keycloak.Spec.Features = &v2beta1.FeatureSpec{Enabled: []string{unversionedFeature}}
			Expect(k8sClient.Update(ctx, rig.keycloak)).To(Succeed())
		}, "does not enable the feature client-admin-api:v2"),
		// Keycloak 26.8.4's Profile.java takes only the unversioned name here.
		Entry("the feature is disabled", func() {
			rig.keycloak.Spec.Features = &v2beta1.FeatureSpec{Enabled: []string{previewFeature},
				Disabled: []string{unversionedFeature}}
			Expect(k8sClient.Update(ctx, rig.keycloak)).To(Succeed())
		}, "does not enable the feature client-admin-api:v2"),
		Entry("no replica is ready", func() { Expect(rig.ready(0)).To(Succeed()) }, "waiting for a ready replica"),
		Entry("the client's Secret has no label", func() {
			secret := secretOf(appSecret)
			secret.Labels = nil
			Expect(k8sClient.Update(ctx, secret)).To(Succeed())
		}, "no Secret app-client with the label operator.keycloak.org/kind: KeycloakOIDCClient"),
		Entry("the client's Secret lacks the key", func() { res.Spec.Client.Auth.SecretRef.Key = "elsewhere" },
			"has no key elsewhere"),
		Entry("the account's Secret is not there", func() {
			Expect(k8sClient.Delete(ctx, secretOf("kc-admin"))).To(Succeed())
		}, "could not read Secret kc-admin"),
		Entry("the server has another certificate", func() {
			secret := secretOf("tls")
			_, other, _ := selfSigned()
			secret.Data[corev1.TLSCertKey] = other
			Expect(k8sClient.Update(ctx, secret)).To(Succeed())
		}, "not the one in tls.crt"),
		Entry("the Service is someone else's", func() {
			service := &corev1.Service{}
			Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: rig.namespace, Name: "kc-service"}, service)).To(Succeed())
			service.OwnerReferences = nil
			Expect(k8sClient.Update(ctx, service)).To(Succeed())
		}, "was not made for Keycloak kc"),
	)

	It("shows no secret, even one the server repeats", func() {
		fake.fail["PUT"] = failure{400, `{"error":"bad secret ` + clientSecret + `"}`}
		create()
		pass()
		Expect(problem()).To(ContainSubstring("answered 400"))
		Expect(problem()).NotTo(ContainSubstring(clientSecret))
		Expect(res.Status.ObservedGeneration).To(BeNil())
	})

	// A claim on a client that was never written would let the resource
	// overwrite and delete one made later by someone else.
	It("gives up its claim when its first write is refused", func() {
		fake.fail["PUT"] = failure{400, `{"error":"bad client"}`}
		create()
		pass()
		Expect(res.Finalizers).To(BeEmpty())

		fake.do(func() {
			delete(fake.fail, "PUT")
			fake.store("apps", map[string]any{idField: webApp, descriptionField: handMade})
		})
		pass()
		Expect(problem()).To(ContainSubstring("operator.keycloak.org/take-over"))
		Expect(fake.client(webApp)).To(HaveKeyWithValue(descriptionField, handMade))
	})

	// The server may have done the write, so the claim stays.
	It("keeps its claim when the first write gets no answer", func() {
		fake.onPut = func() { panic(http.ErrAbortHandler) }
		create()
		pass()
		Expect(problem()).To(ContainSubstring("could not write the client"))
		Expect(res.Finalizers).NotTo(BeEmpty())
	})

	// The operator cannot take a claim back from a resource edited during the
	// write, so a client that is there must not be claimed before it is written.
	It("claims no client it could not take over, even when edited during the write", func() {
		fake.do(func() { fake.store("apps", map[string]any{idField: webApp, descriptionField: handMade}) })
		res.Annotations = map[string]string{"operator.keycloak.org/take-over": trueValue}
		create()
		fake.onPut = func() {
			current := &v2alpha1.KeycloakOIDCClient{}
			if k8sClient.Get(ctx, client.ObjectKeyFromObject(res), current) == nil {
				current.Spec.Client.DisplayName = new("Web")
				_ = k8sClient.Update(ctx, current)
			}
			panic(http.ErrAbortHandler)
		}
		pass()
		Expect(problem()).To(ContainSubstring("could not write the client"))
		Expect(res.Finalizers).To(BeEmpty())
		Expect(res.Spec.Client.DisplayName).To(HaveValue(Equal("Web")))
	})

	Context("with an HTTP path and a Service port of its own", func() {
		BeforeEach(func() {
			edit = func(kc *v2beta1.Keycloak) {
				kc.Spec.HTTP.ServiceHTTPSPort = new(int32(9443))
				kc.Spec.AdditionalOptions = []v2beta1.ValueOrSecret{{Name: "http-relative-path", Value: new("/auth/")}}
			}
		})

		It("calls the server there", func() {
			create()
			r := &KeycloakOIDCClientReconciler{Client: k8sClient, Scheme: scheme.Scheme, Dial: func(
				ctx context.Context, network, address string) (net.Conn, error) {
				rig.dialed = append(rig.dialed, address)
				return fake.dial(ctx, network, address)
			}}
			_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(res)})
			Expect(err).NotTo(HaveOccurred())
			Expect(slices.Compact(rig.dialed)).To(Equal([]string{"kc-service." + rig.namespace + ".svc:9443"}))
			Expect(fake.calls).To(ContainElement("PUT /auth/admin/api/apps/clients/v2/web-app"))
			Expect(fake.calls).To(ContainElement("POST /auth/realms/master/protocol/openid-connect/token"))
		})

		// A path written in the Keycloak is no secret, and hiding it would hide
		// most refusals.
		It("shows a refusal that has the letters of the path", func() {
			fake.fail["PUT"] = failure{400, `{"error":"unauthorized_client"}`}
			create()
			pass()
			Expect(problem()).To(ContainSubstring("unauthorized_client"))
		})
	})

	Context("with an HTTP path from a Secret", func() {
		BeforeEach(func() {
			edit = func(kc *v2beta1.Keycloak) {
				kc.Spec.AdditionalOptions = []v2beta1.ValueOrSecret{{Name: "http-relative-path",
					Secret: &corev1.SecretKeySelector{Name: "path", Key: keyField}}}
			}
		})
		JustBeforeEach(func() {
			Expect(k8sClient.Create(ctx, &corev1.Secret{Name: "path", Namespace: rig.namespace,
				StringData: map[string]string{keyField: "/hidden-path/"}})).To(Succeed())
			create()
		})

		It("calls the server there, and shows the path in no error", func() {
			fake.fail["PUT"] = failure{400, `{"error":"nothing at /hidden-path"}`}
			pass()
			Expect(problem()).To(ContainSubstring("answered 400"))
			Expect(problem()).NotTo(ContainSubstring("hidden-path"))
			Expect(fake.calls).To(ContainElement("PUT /hidden-path/admin/api/apps/clients/v2/web-app"))
		})
	})

	Context("with an optional HTTP path Secret", func() {
		BeforeEach(func() {
			edit = func(kc *v2beta1.Keycloak) {
				kc.Spec.AdditionalOptions = []v2beta1.ValueOrSecret{{Name: relativePathOption,
					Secret: &corev1.SecretKeySelector{Name: "absent-path", Key: keyField, Optional: new(true)}}}
			}
		})

		DescribeTable("calls the server at the default path", func(secret *corev1.Secret) {
			if secret != nil {
				secret.Namespace = rig.namespace
				Expect(k8sClient.Create(ctx, secret)).To(Succeed())
			}
			create()
			pass()
			Expect(problem()).To(BeEmpty())
			Expect(fake.calls).To(ContainElement("PUT /admin/api/apps/clients/v2/web-app"))
		},
			Entry("without the Secret", nil),
			Entry("without the key", &corev1.Secret{Name: "absent-path"}),
		)
	})

	Context("with a server that asks for a client certificate", func() {
		var certPEM, keyPEM []byte
		BeforeEach(func() {
			ca, certPEM, keyPEM = selfSigned()
			edit = func(kc *v2beta1.Keycloak) { kc.Spec.Admin = &v2beta1.AdminSpec{TLSSecret: new("mtls")} }
		})
		JustBeforeEach(func() {
			Expect(k8sClient.Create(ctx, &corev1.Secret{Name: "mtls", Namespace: rig.namespace,
				Type: corev1.SecretTypeTLS, Data: map[string][]byte{corev1.TLSCertKey: certPEM, corev1.TLSPrivateKeyKey: keyPEM}})).To(Succeed())
			create()
		})

		It("presents the one of spec.admin.tlsSecret", func() {
			pass()
			Expect(problem()).To(BeEmpty())
			Expect(fake.puts).To(Equal(1))
		})

		It("is refused without spec.admin.tlsSecret", func() {
			rig.keycloak.Spec.Admin = nil
			Expect(k8sClient.Update(ctx, rig.keycloak)).To(Succeed())
			pass()
			Expect(problem()).To(ContainSubstring("certificate required"))
			Expect(fake.puts).To(BeZero())
		})
	})
})

var _ = Describe("KeycloakOIDCClient CRD", func() {
	ctx := context.Background()
	create := func(name, realm string) error {
		res := (&clientRig{namespace: "default"}).resource(name)
		res.Spec.Realm = realm
		err := k8sClient.Create(ctx, res)
		if err == nil {
			DeferCleanup(func() { Expect(k8sClient.Delete(ctx, res)).To(Succeed()) })
		}
		return err
	}

	It("refuses realm master", func() {
		for i, realm := range []string{"master", "Master", "master ", "mäster", "mas\x01ter"} {
			Expect(create("in-master-"+string(rune('a'+i)), realm)).To(
				MatchError(Or(ContainSubstring("realm master is not allowed"),
					ContainSubstring("realm must be printable ASCII"))), "%q", realm)
		}
		for _, realm := range []string{".", ".."} {
			Expect(create("dots", realm)).To(MatchError(ContainSubstring("realm cannot be . or ..")), "%q", realm)
		}
		Expect(create("masters", "masters")).To(Succeed())
	})

	It("refuses the names of built-in clients", func() {
		for _, name := range []string{"account", "account-console", "admin-cli", "broker", "realm-management",
			"security-admin-console", "admin-permissions"} {
			Expect(create(name, "apps")).To(MatchError(ContainSubstring("built into Keycloak")), name)
		}
		Expect(create("accounts", "apps")).To(Succeed())
	})

	It("keeps the Keycloak and realm as created", func() {
		res := (&clientRig{namespace: "default"}).resource("kept")
		Expect(k8sClient.Create(ctx, res)).To(Succeed())
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, res)).To(Succeed()) })
		for field, change := range map[string]func(*v2alpha1.KeycloakOIDCClientSpec){
			"realm is immutable":          func(s *v2alpha1.KeycloakOIDCClientSpec) { s.Realm = "moved" },
			"keycloakCRName is immutable": func(s *v2alpha1.KeycloakOIDCClientSpec) { s.KeycloakCRName = "moved" },
		} {
			changed := res.DeepCopy()
			change(&changed.Spec)
			err := k8sClient.Update(ctx, changed)
			Expect(err).To(MatchError(ContainSubstring(field)))
		}
	})
})
