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

// Each of these intents is from the accepted plan of the client resources and
// its answers. The loop is the one of KeycloakOIDCClient, whose specs and
// properties cover its rules; these cover what the SAML kind gives it.

import (
	"context"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/wojciech12/gopher-key-operator/api/v2alpha1"
)

// The values the official resource definition allows.
var (
	nameIDFormats       = []string{"email", "persistent", "transient", "username"}
	signatureAlgorithms = []string{"DSA_SHA1", "RSA_SHA1", "RSA_SHA256", "RSA_SHA256_MGF1", "RSA_SHA512",
		"RSA_SHA512_MGF1"}
)

func samlResource(namespace, name string) *v2alpha1.KeycloakSAMLClient {
	return &v2alpha1.KeycloakSAMLClient{
		Name: name, Namespace: namespace,
		Spec: v2alpha1.KeycloakSAMLClientSpec{
			ClientReference: v2alpha1.ClientReference{KeycloakCRName: "kc", Realm: appsRealm},
			Client:          v2alpha1.SAMLClient{Enabled: new(true), RedirectURIs: []string{appRedirect}},
		},
	}
}

var _ = Describe("KeycloakSAMLClient Controller", func() {
	ctx := context.Background()
	var (
		fake *fakeKeycloak
		rig  *clientRig
		res  *v2alpha1.KeycloakSAMLClient
	)

	BeforeEach(func() {
		fake = newFakeKeycloak(nil)
		DeferCleanup(fake.server.Close)
		var err error
		rig, err = newClientRig(fake, nil)
		Expect(err).NotTo(HaveOccurred())
		res = samlResource(rig.namespace, webApp)
	})

	pass := func() {
		r := &KeycloakSAMLClientReconciler{Client: k8sClient, Scheme: scheme.Scheme, Dial: fake.dial}
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(res)})
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		ExpectWithOffset(1, client.IgnoreNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(res), res))).To(Succeed())
	}

	// The first write may have made the client, so the resource keeps its claim;
	// a KeycloakOIDCClient of its name can make one afterwards.
	It("leaves a client of the other kind when it is deleted with its claim", func() {
		fake.onPut = func() { panic(http.ErrAbortHandler) }
		Expect(k8sClient.Create(ctx, res)).To(Succeed())
		pass()
		Expect(res.Finalizers).NotTo(BeEmpty())
		fake.do(func() {
			fake.onPut = nil
			fake.store(appsRealm, map[string]any{idField: webApp, protocolField: oidcProtocol})
		})

		Expect(k8sClient.Delete(ctx, res)).To(Succeed())
		pass()
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(res), res))).To(BeTrue())
		Expect(fake.client(webApp)).NotTo(BeNil())
		Expect(fake.deletes).To(BeZero())
	})

	It("creates, changes and deletes a SAML client", func() {
		Expect(k8sClient.Create(ctx, res)).To(Succeed())
		pass()
		Expect(fake.client(webApp)).To(Equal(map[string]any{
			uuidField: firstUUID, idField: webApp, protocolField: samlProtocol, enabledField: true,
			redirectField: []any{appRedirect},
		}))
		Expect(res.Finalizers).To(Equal([]string{"keycloaksamlclients.k8s.keycloak.org/finalizer"}))
		Expect(res.Status.UUID).To(HaveValue(Equal(firstUUID)))
		Expect(res.Status.ObservedGeneration).To(HaveValue(Equal(res.Generation)))
		Expect(res.Annotations).NotTo(HaveKey(secretVersionAnnotation))

		fake.do(func() { fake.clients["apps/"+webApp][descriptionField] = handMade })
		pass()
		Expect(fake.puts).To(Equal(1))
		Expect(fake.client(webApp)).To(HaveKeyWithValue(descriptionField, handMade))
		fake.do(func() { delete(fake.clients["apps/"+webApp], descriptionField) })

		// The certificate stands for what the server makes for a new client.
		fake.do(func() { fake.clients["apps/"+webApp]["signingCertificate"] = "made-by-the-server" })
		res.Spec.Client.SignAssertions = new(false)
		Expect(k8sClient.Update(ctx, res)).To(Succeed())
		pass()
		Expect(fake.client(webApp)).To(And(HaveKeyWithValue("signAssertions", false),
			HaveKeyWithValue("signingCertificate", "made-by-the-server"), Not(HaveKey(descriptionField))))

		Expect(k8sClient.Delete(ctx, res)).To(Succeed())
		pass()
		Expect(fake.client(webApp)).To(BeNil())
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(res), res))).To(BeTrue())
	})
})

// An OIDC client's representation holds its secret, which a write over it must
// not carry into a refusal.
var _ = Describe("keepUnset", func() {
	It("keeps nothing of a client of another protocol", func() {
		body := []byte(`{"clientId":"web-app","protocol":"saml"}`)
		found := []byte(`{"clientId":"web-app","protocol":"openid-connect","auth":{"secret":"s3cret"}}`)
		Expect(keepUnset(body, found)).To(Equal(body))
	})
})

var _ = Describe("KeycloakSAMLClient CRD", func() {
	ctx := context.Background()
	create := func(res *v2alpha1.KeycloakSAMLClient) error {
		err := k8sClient.Create(ctx, res)
		if err == nil {
			DeferCleanup(func() { Expect(k8sClient.Delete(ctx, res)).To(Succeed()) })
		}
		return err
	}

	It("refuses realm master and the names of built-in clients", func() {
		in := samlResource("default", "saml-in-master")
		in.Spec.Realm = "master"
		Expect(create(in)).To(MatchError(ContainSubstring("realm master is not allowed")))
		for _, name := range []string{"account", "account-console", "admin-cli", "broker", "realm-management",
			"security-admin-console", "admin-permissions"} {
			Expect(create(samlResource("default", name))).To(
				MatchError(ContainSubstring("built into Keycloak")), name)
		}
	})

	It("takes the name ID formats and signature algorithms of the official resource, and no others", func() {
		res := samlResource("default", "saml-values")
		Expect(create(res)).To(Succeed())
		for _, format := range nameIDFormats {
			res.Spec.Client.NameIDFormat = new(format)
			Expect(k8sClient.Update(ctx, res)).To(Succeed(), format)
		}
		for _, algorithm := range signatureAlgorithms {
			res.Spec.Client.SignatureAlgorithm = new(algorithm)
			Expect(k8sClient.Update(ctx, res)).To(Succeed(), algorithm)
		}
		res.Spec.Client.NameIDFormat = new("unspecified")
		res.Spec.Client.SignatureAlgorithm = new("RSA_SHA384")
		Expect(k8sClient.Update(ctx, res)).To(MatchError(And(
			ContainSubstring("spec.client.nameIdFormat"), ContainSubstring("spec.client.signatureAlgorithm"))))
	})
})
