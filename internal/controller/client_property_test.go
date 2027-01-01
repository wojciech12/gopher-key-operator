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
// its answers.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"hegel.dev/go/hegel"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/wojciech12/gopher-key-operator/api/v2alpha1"
	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

var drawnClients atomic.Int64

const (
	secretUnreadable = "unreadable"
	// The feature as Keycloak 26.8.4 names it without its version.
	unversionedFeature = "client-admin-api"
	displayNameField   = "displayName"
)

// What the fake does with a PUT or a DELETE.
const (
	serverDoes    = "does it"
	serverRefuses = "refuses it"
	serverSilent  = "drops it unanswered"
	answerLost    = "does it and drops the answer"
)

// clientMachine drives one client resource against the fake, beside a model of
// what the server should hold.
type clientMachine struct {
	ht  hegel.TestCase
	rig *clientRig
	res *v2alpha1.KeycloakOIDCClient
	// name is the client's ID and the name of its Secret.
	name string

	created, deleted, gone bool
	// What the resource and its Keycloak ask for now.
	displayName, secret, takeOver, feature string
	ready                                  bool
	writes                                 string
	// owned says that the resource has its finalizer, pending that what it asks
	// for now was not written yet, and written that a write was recorded.
	owned, pending, written bool
	// unmarked is set by the fake if a PUT that makes a client comes without the
	// finalizer.
	unmarked atomic.Bool
}

func (m *clientMachine) must(err error) {
	if err != nil {
		m.ht.Errorf("%v", err)
	}
}

// edit changes the resource as the API server has it now.
func (m *clientMachine) edit(change func(*v2alpha1.KeycloakOIDCClient)) {
	ctx := context.Background()
	m.must(k8sClient.Get(ctx, client.ObjectKeyFromObject(m.res), m.res))
	change(m.res)
	m.must(k8sClient.Update(ctx, m.res))
}

func (m *clientMachine) annotate(res *v2alpha1.KeycloakOIDCClient) {
	if res.Annotations == nil {
		res.Annotations = map[string]string{}
	}
	res.Annotations[takeOverAnnotation] = m.takeOver
}

func (m *clientMachine) RuleCreate(ht hegel.TestCase) {
	ht.Assume(!m.created)
	m.res = m.rig.resource(m.name)
	m.res.Spec.Client.DisplayName = new(m.displayName)
	m.res.Spec.Client.Auth.SecretRef.Name = m.name
	m.annotate(m.res)
	m.must(k8sClient.Create(context.Background(), m.res))
	m.created, m.pending = true, true
}

func (m *clientMachine) RuleRename(ht hegel.TestCase) {
	ht.Assume(m.created && !m.deleted)
	name := hegel.Draw(ht, hegel.SampledFrom([]string{"first", "second", "third"}))
	m.pending = m.pending || name != m.displayName
	m.displayName = name
	m.edit(func(res *v2alpha1.KeycloakOIDCClient) { res.Spec.Client.DisplayName = new(name) })
}

func (m *clientMachine) RuleRotateSecret(ht hegel.TestCase) {
	value := hegel.Draw(ht, hegel.SampledFrom([]string{"first-secret", "second-secret"}))
	m.pending = m.pending || value != m.secret
	m.secret = value
	secret := &corev1.Secret{}
	m.must(k8sClient.Get(context.Background(), client.ObjectKey{Namespace: m.rig.namespace, Name: m.name}, secret))
	secret.Data[secretKey] = []byte(value)
	m.must(k8sClient.Update(context.Background(), secret))
}

func (m *clientMachine) RuleTakeOverAnnotation(ht hegel.TestCase) {
	ht.Assume(!m.deleted)
	m.takeOver = hegel.Draw(ht, takeOverValues())
	if m.created {
		m.edit(m.annotate)
	}
}

func takeOverValues() hegel.Generator[string] {
	return hegel.SampledFrom([]string{"", "false", "TRUE", trueValue})
}

// RuleHandEdit changes the client on the server, or makes one there.
func (m *clientMachine) RuleHandEdit(ht hegel.TestCase) {
	note := hegel.Draw(ht, hegel.SampledFrom([]string{"by hand", "by another hand"}))
	m.rig.fake.do(func() {
		// A client on the server always has a protocol.
		c := map[string]any{idField: m.name, protocolField: oidcProtocol}
		if old, ok := m.rig.fake.clients["apps/"+m.name]; ok {
			c = maps.Clone(old)
		}
		c[descriptionField] = note
		m.rig.fake.store("apps", c)
	})
}

func (m *clientMachine) RuleHandDelete(ht hegel.TestCase) {
	ht.Assume(m.rig.fake.client(m.name) != nil)
	m.rig.fake.do(func() { delete(m.rig.fake.clients, "apps/"+m.name) })
}

func (m *clientMachine) RuleServerWrites(ht hegel.TestCase) {
	m.writes = hegel.Draw(ht, hegel.SampledFrom([]string{serverDoes, serverRefuses, serverSilent, answerLost}))
}

func (m *clientMachine) RuleReadiness(ht hegel.TestCase) {
	m.ready = hegel.Draw(ht, hegel.Booleans())
	replicas := int32(0)
	if m.ready {
		replicas = 1
	}
	m.must(m.rig.ready(replicas))
}

func (m *clientMachine) RuleFeature(ht hegel.TestCase) {
	m.setFeature(hegel.Draw(ht, hegel.SampledFrom([]string{"v2", previewFeature, "none", "disabled"})))
}

func (m *clientMachine) setFeature(feature string) {
	m.feature = feature
	spec := &v2beta1.FeatureSpec{Enabled: []string{clientAdminFeature}}
	switch feature {
	case previewFeature:
		spec.Enabled = []string{previewFeature}
	case "none":
		spec.Enabled = nil
	case "disabled":
		// Keycloak 26.8.4's Profile.java refuses a versioned name here.
		spec.Enabled, spec.Disabled = []string{previewFeature}, []string{unversionedFeature}
	}
	kc := &v2beta1.Keycloak{}
	m.must(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(m.rig.keycloak), kc))
	kc.Spec.Features = spec
	m.must(k8sClient.Update(context.Background(), kc))
}

func (m *clientMachine) RuleDelete(ht hegel.TestCase) {
	ht.Assume(m.created && !m.deleted)
	m.must(k8sClient.Delete(context.Background(), m.res))
	m.deleted, m.gone = true, !m.owned
}

// fault sets up the fake for one pass.
func (m *clientMachine) fault() {
	m.rig.fake.do(func() {
		clear(m.rig.fake.fail)
		clear(m.rig.fake.lose)
		for _, method := range []string{"PUT", "DELETE"} {
			switch m.writes {
			case serverRefuses:
				m.rig.fake.fail[method] = failure{500, "down"}
			case serverSilent:
				m.rig.fake.fail[method] = failure{}
			case answerLost:
				m.rig.fake.lose[method] = true
			}
		}
	})
}

// wanted is the client as a write of what the resource asks for leaves it.
func (m *clientMachine) wanted() map[string]any {
	return map[string]any{idField: m.name, protocolField: oidcProtocol, enabledField: true,
		displayNameField: m.displayName, redirectField: []any{appRedirect},
		"auth": map[string]any{methodField: secretMethod, secretKey: m.secret}}
}

// sent counts the requests of that method, also those the server refused.
func (m *clientMachine) sent(method string) (n int) {
	m.rig.fake.do(func() {
		for _, call := range m.rig.fake.calls {
			if strings.HasPrefix(call, method+" ") && strings.HasSuffix(call, "/"+m.name) {
				n++
			}
		}
	})
	return n
}

// prediction is what the plan says a pass does: the client afterwards, whether
// the resource shows an error, the writes sent and when the next pass comes.
type prediction struct {
	want          map[string]any
	problem       bool
	puts, deletes int
	again         time.Duration
}

func (m *clientMachine) on() bool { return m.feature == "v2" || m.feature == previewFeature }

// deletion moves the model through a pass over a deleted resource.
func (m *clientMachine) deletion(before map[string]any) prediction {
	out := prediction{want: before}
	switch {
	case !m.on():
		m.owned, m.gone = false, true
		return out
	case !m.ready:
		out.problem = true
		return out
	case before == nil:
		// The client is looked up first, and one that is not there needs no
		// deletion.
		m.owned, m.gone = false, true
		return out
	}
	out.deletes = 1
	if m.writes == serverRefuses || m.writes == serverSilent {
		out.problem = true
		return out
	}
	out.want = nil
	if m.writes == answerLost {
		out.problem = true
	} else {
		m.owned, m.gone = false, true
	}
	return out
}

// writing moves the model through a pass over a resource that stays.
func (m *clientMachine) writing(before map[string]any) prediction {
	out := prediction{want: before}
	switch {
	case !m.on() || !m.ready:
		out.problem = true
	case !m.owned && before != nil && !strings.EqualFold(m.takeOver, trueValue):
		out.problem = true
	case !m.owned || before == nil || m.pending:
		out.problem = m.writes != serverDoes
		// A client that is there is claimed once written. One that is not is
		// claimed before the write, and given back if the server refuses a
		// resource that did not own it or never wrote it.
		if before == nil {
			m.owned = m.writes != serverRefuses || m.owned && m.written
		} else {
			m.owned = m.owned || !out.problem
		}
		out.puts = 1
		if m.writes == serverDoes || m.writes == answerLost {
			out.want = m.wanted()
		}
		if m.writes == serverDoes {
			m.pending, m.written = false, true
		}
	}
	return out
}

// RuleReconcileAgain makes passes common enough for a sequence to hold several.
func (m *clientMachine) RuleReconcileAgain(ht hegel.TestCase) { m.RuleReconcile(ht) }

// RuleReconcile runs a pass and compares the server with what the plan says.
func (m *clientMachine) RuleReconcile(ht hegel.TestCase) {
	ht.Assume(m.created && !m.gone)
	m.fault()
	before := m.rig.fake.client(m.name)
	puts, deletes := m.sent("PUT"), m.sent("DELETE")

	step := m.writing
	if m.deleted {
		step = m.deletion
	}
	p := step(before)
	// The plan: again after 60 s, after 10 s on an error, and no more once the
	// resource is let go.
	switch {
	case p.problem:
		p.again = 10 * time.Second
	case !m.gone:
		p.again = time.Minute
	}

	result, err := m.rig.reconcile(m.res)
	m.must(err)

	if result.RequeueAfter != p.again {
		ht.Errorf("the next pass comes after %s, want %s", result.RequeueAfter, p.again)
	}
	puts, deletes = m.sent("PUT")-puts, m.sent("DELETE")-deletes
	if puts != p.puts || deletes != p.deletes {
		ht.Errorf("%d PUT and %d DELETE, want %d and %d", puts, deletes, p.puts, p.deletes)
	}
	if m.unmarked.Load() {
		ht.Errorf("a PUT made a client before the finalizer")
	}
	got := m.rig.fake.client(m.name)
	// The server gives the identifier.
	without := func(c map[string]any) map[string]any {
		c = maps.Clone(c)
		delete(c, "uuid")
		return c
	}
	if diff := cmp.Diff(without(p.want), without(got)); diff != "" {
		ht.Errorf("the server's client (-want +got):\n%s", diff)
	}
	current := &v2alpha1.KeycloakOIDCClient{}
	err = k8sClient.Get(context.Background(), client.ObjectKeyFromObject(m.res), current)
	if apierrors.IsNotFound(err) != m.gone {
		ht.Errorf("the resource is gone: want %v, read %v", m.gone, err)
	}
	if m.gone {
		return
	}
	m.must(err)
	var finalizers []string
	if m.owned {
		finalizers = []string{oidcFinalizer}
	}
	if !slices.Equal(current.Finalizers, finalizers) {
		ht.Errorf("finalizers %v, want %v", current.Finalizers, finalizers)
	}
	conditions := current.Status.Conditions
	if len(conditions) != 1 || conditions[0].Type != v2beta1.ConditionHasErrors ||
		isTrue(conditions, "HasErrors") != p.problem {
		ht.Errorf("want HasErrors %v: %v", p.problem, conditions)
	}
	if !p.problem && !m.deleted && (current.Status.UUID == nil || *current.Status.UUID != got["uuid"]) {
		ht.Errorf("status.uuid %v, the client has %v", current.Status.UUID, got["uuid"])
	}
}

// From the plan: the server is written on a new generation, a changed client
// secret or a missing client; a client the resource does not own is written and
// deleted only if it asks to take it over, and owned once that write succeeded;
// the finalizer is there before the write that makes a client; nothing is written without the feature and a ready replica; a refused
// or unanswered write or deletion is tried again. A refused write gives the
// claim on a new client back; an unanswered one keeps it, as the client may
// have been made.
func TestPropertyClientSequences(t *testing.T) {
	t.Parallel()
	fake := newFakeKeycloak(nil)
	t.Cleanup(fake.server.Close)
	rig, err := newClientRig(fake, nil)
	if err != nil {
		t.Fatal(err)
	}
	hegel.Test(t, func(ht *hegel.T) {
		m := &clientMachine{ht: ht, rig: rig, name: fmt.Sprintf("client-%d", drawnClients.Add(1)),
			displayName: "first", secret: "first-secret", takeOver: hegel.Draw(ht, takeOverValues()),
			ready: true, writes: serverDoes}
		m.must(rig.ready(1))
		m.setFeature("v2")
		m.must(k8sClient.Create(context.Background(), &corev1.Secret{Name: m.name, Namespace: rig.namespace,
			Labels: map[string]string{clientSecretKindLabel: oidcKindName},
			Data:   map[string][]byte{secretKey: []byte(m.secret)}}))
		fake.do(func() {
			fake.onPut = func() {
				if _, there := fake.clients["apps/"+m.name]; there {
					return
				}
				current := &v2alpha1.KeycloakOIDCClient{}
				key := client.ObjectKey{Namespace: rig.namespace, Name: m.name}
				if k8sClient.Get(context.Background(), key, current) != nil ||
					!slices.Contains(current.Finalizers, oidcFinalizer) {
					m.unmarked.Store(true)
				}
			}
		})
		hegel.RunStateful(ht, m, hegel.WithStatefulStepCount(20))
	}, hegel.WithTestCases(cases))
}

// drawClient draws the client of a manifest: each field there or not.
func drawClient(ht *hegel.T) map[string]any {
	text := hegel.Text().MaxSize(12)
	out := map[string]any{}
	maybe := func() bool { return hegel.Draw(ht, hegel.Booleans()) }
	for _, field := range []string{"displayName", descriptionField, "appUrl"} {
		if maybe() {
			out[field] = hegel.Draw(ht, text)
		}
	}
	if maybe() {
		out[enabledField] = maybe()
	}
	list := func(values hegel.Generator[string]) []any {
		drawn := hegel.Draw(ht, hegel.Lists(values).MaxSize(3))
		items := make([]any, len(drawn))
		for i, v := range drawn {
			items[i] = v
		}
		return items
	}
	for _, field := range []string{redirectField, "roles", "webOrigins", "serviceAccountRoles"} {
		if maybe() {
			out[field] = list(text)
		}
	}
	if maybe() {
		out["loginFlows"] = list(hegel.SampledFrom([]string{"CIBA", "DEVICE", "DIRECT_GRANT", "IMPLICIT",
			"SERVICE_ACCOUNT", "STANDARD", "TOKEN_EXCHANGE"}))
	}
	if maybe() {
		auth := map[string]any{}
		for _, field := range []string{methodField, "certificate"} {
			if maybe() {
				auth[field] = hegel.Draw(ht, text)
			}
		}
		if maybe() {
			auth["secretRef"] = map[string]any{"name": appSecret, keyField: secretKey}
		}
		out["auth"] = auth
	}
	return out
}

// From the plan: the server gets every value the resource sets, the secret in
// place of its reference, the resource's name as the ID, a disabled client
// unless enabled, and no null, which it fails on. A failed read and a value
// that is not text are always errors. A Secret that is missing, lacks the
// kind's label or lacks the key is one unless the reference is optional.
func TestPropertyClientRepresentation(t *testing.T) {
	t.Parallel()
	namespace := testNamespace(t)
	hegel.Test(t, func(ht *hegel.T) {
		drawn := drawClient(ht)
		secret := hegel.Draw(ht, hegel.Text().MaxSize(20))
		refName := hegel.Draw(ht, hegel.SampledFrom([]string{appSecret, "another-secret"}))
		refKey := hegel.Draw(ht, hegel.SampledFrom([]string{secretKey, "password"}))
		optional := hegel.Draw(ht, hegel.Booleans())
		found := hegel.Draw(ht, hegel.SampledFrom([]string{secretFound, "no Secret", "no label", "another kind", "no key",
			secretUnreadable, secretNotText}))
		auth, _ := drawn["auth"].(map[string]any)
		_, referred := auth["secretRef"]
		if referred {
			auth["secretRef"] = map[string]any{"name": refName, keyField: refKey, "optional": optional}
		}

		name := fmt.Sprintf("client-%d", drawnClients.Add(1))
		res := &v2alpha1.KeycloakOIDCClient{Name: name, Namespace: namespace}
		manifest, err := json.Marshal(drawn)
		if err != nil {
			ht.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(manifest))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&res.Spec.Client); err != nil {
			ht.Fatalf("the type does not take %s: %v", manifest, err)
		}
		store := secretReader{name: refName, Secret: corev1.Secret{ResourceVersion: "7",
			Labels: map[string]string{clientSecretKindLabel: oidcKindName},
			Data:   map[string][]byte{refKey: []byte(secret)}}}
		switch found {
		case "no Secret":
			store.name = ""
		case "no label":
			store.Secret.Labels = nil
		case "another kind":
			store.Secret.Labels[clientSecretKindLabel] = "KeycloakSAMLClient"
		case secretUnreadable:
			store.err = apierrors.NewServiceUnavailable("try later")
		case "no key":
			store.Secret.Data = nil
		case secretNotText:
			store.Secret.Data[refKey] = []byte{0xff, 0xfe}
		}

		desired, err := oidcKind{}.desired(context.Background(), store, res)
		if referred && (found == secretNotText || found == secretUnreadable || found != secretFound && !optional) {
			if err == nil {
				ht.Fatalf("a secret that cannot be read (%s) gave %s", found, desired.body)
			}
			return
		}
		if err != nil {
			ht.Fatal(err)
		}
		var sent map[string]any
		if err := json.Unmarshal(desired.body, &sent); err != nil {
			ht.Fatal(err)
		}

		want := map[string]any{idField: name, protocolField: oidcProtocol, enabledField: false}
		for field, value := range drawn {
			// A list with nothing in it reads as one that is not there.
			if list, ok := value.([]any); ok && len(list) == 0 {
				continue
			}
			want[field] = value
		}
		version := ""
		if auth != nil {
			auth = maps.Clone(auth)
			delete(auth, "secretRef")
			if referred && found == secretFound {
				version = "7"
				// The server refuses a missing secret as it does an empty one.
				if secret != "" {
					auth[secretKey] = secret
				}
			}
			want["auth"] = auth
		}
		if !reflect.DeepEqual(want, sent) {
			ht.Fatalf("sent (-want +got):\n%s", cmp.Diff(want, sent))
		}
		if desired.secretVersion != version {
			ht.Fatalf("secret version %q, want %q", desired.secretVersion, version)
		}
	}, hegel.WithTestCases(cases))
}

// secretReader has one Secret, under name.
type secretReader struct {
	client.Reader
	name   string
	Secret corev1.Secret
	err    error
}

func (r secretReader) Get(_ context.Context, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	if r.err != nil {
		return r.err
	}
	if key.Name != r.name {
		return apierrors.NewNotFound(corev1.Resource("secrets"), key.Name)
	}
	r.Secret.DeepCopyInto(obj.(*corev1.Secret))
	return nil
}

// drawSAMLClient draws the client of a manifest: each field of the official
// resource there or not, with the values its definition allows.
func drawSAMLClient(ht *hegel.T) map[string]any {
	text := hegel.Text().MaxSize(12)
	out := map[string]any{}
	maybe := func() bool { return hegel.Draw(ht, hegel.Booleans()) }
	for _, field := range []string{"displayName", descriptionField, "appUrl", "signatureCanonicalizationMethod",
		"signingCertificate"} {
		if maybe() {
			out[field] = hegel.Draw(ht, text)
		}
	}
	for _, field := range []string{enabledField, "forceNameIdFormat", "includeAuthnStatement", "signDocuments",
		"signAssertions", "clientSignatureRequired", "forcePostBinding", "frontChannelLogout", "allowEcpFlow"} {
		if maybe() {
			out[field] = maybe()
		}
	}
	for _, field := range []string{redirectField, "roles"} {
		if maybe() {
			drawn := hegel.Draw(ht, hegel.Lists(text).MaxSize(3))
			items := make([]any, len(drawn))
			for i, v := range drawn {
				items[i] = v
			}
			out[field] = items
		}
	}
	if maybe() {
		out["nameIdFormat"] = hegel.Draw(ht, hegel.SampledFrom(nameIDFormats))
	}
	if maybe() {
		out["signatureAlgorithm"] = hegel.Draw(ht, hegel.SampledFrom(signatureAlgorithms))
	}
	return out
}

// From the plan: a SAML client has the fields of the official resource. The
// server gets every value the resource sets, false ones too, the resource's name
// as the ID, a disabled client unless enabled, and no null, which it fails on.
// No Secret is read for it.
func TestPropertySAMLClientRepresentation(t *testing.T) {
	t.Parallel()
	hegel.Test(t, func(ht *hegel.T) {
		drawn := drawSAMLClient(ht)
		name := fmt.Sprintf("client-%d", drawnClients.Add(1))
		res := &v2alpha1.KeycloakSAMLClient{Name: name, Namespace: appsRealm}
		manifest, err := json.Marshal(drawn)
		if err != nil {
			ht.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(manifest))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&res.Spec.Client); err != nil {
			ht.Fatalf("the type does not take %s: %v", manifest, err)
		}

		// A nil reader fails the test if anything is read.
		desired, err := samlKind{}.desired(context.Background(), nil, res)
		if err != nil {
			ht.Fatal(err)
		}
		var sent map[string]any
		if err := json.Unmarshal(desired.body, &sent); err != nil {
			ht.Fatal(err)
		}

		want := map[string]any{idField: name, protocolField: samlProtocol, enabledField: false}
		for field, value := range drawn {
			// A list with nothing in it reads as one that is not there.
			if list, ok := value.([]any); ok && len(list) == 0 {
				continue
			}
			want[field] = value
		}
		if !reflect.DeepEqual(want, sent) {
			ht.Fatalf("sent (-want +got):\n%s", cmp.Diff(want, sent))
		}
		if desired.secret != "" || desired.secretVersion != "" {
			ht.Fatalf("a secret %q of version %q", desired.secret, desired.secretVersion)
		}
	}, hegel.WithTestCases(cases))
}

// From the plan: the server fills the SAML fields a resource leaves unset and
// makes a signing certificate, so a change keeps each single value the resource
// does not set. A list it does not set is empty, and the resource's own values
// win.
func TestPropertySAMLClientUpdate(t *testing.T) {
	t.Parallel()
	hegel.Test(t, func(ht *hegel.T) {
		name := fmt.Sprintf("client-%d", drawnClients.Add(1))
		res := &v2alpha1.KeycloakSAMLClient{Name: name, Namespace: appsRealm}
		manifest, err := json.Marshal(drawSAMLClient(ht))
		if err != nil {
			ht.Fatal(err)
		}
		if err := json.Unmarshal(manifest, &res.Spec.Client); err != nil {
			ht.Fatal(err)
		}
		desired, err := samlKind{}.desired(context.Background(), nil, res)
		if err != nil {
			ht.Fatal(err)
		}
		// The client as the server answers it: any of the fields, and what the
		// server alone gives.
		found := drawSAMLClient(ht)
		maps.Copy(found, map[string]any{idField: name, protocolField: samlProtocol, uuidField: firstUUID,
			"createdTimestamp": 1798781008576, "updatedTimestamp": 1798781008749})
		answer, err := json.Marshal(found)
		if err != nil {
			ht.Fatal(err)
		}

		body, err := desired.update(answer)
		if err != nil {
			ht.Fatal(err)
		}

		var want, sent map[string]any
		if err := json.Unmarshal(desired.body, &want); err != nil {
			ht.Fatal(err)
		}
		if err := json.Unmarshal(body, &sent); err != nil {
			ht.Fatal(err)
		}
		for field, value := range found {
			_, set := want[field]
			_, list := value.([]any)
			server := field == "uuid" || field == "createdTimestamp" || field == "updatedTimestamp"
			if !set && !list && !server {
				want[field] = value
			}
		}
		if !reflect.DeepEqual(want, sent) {
			ht.Fatalf("sent (-want +got):\n%s", cmp.Diff(want, sent))
		}
	}, hegel.WithTestCases(cases))
}
