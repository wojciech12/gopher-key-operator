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

// The properties of step 3 of the implementation plan, numbered as in its
// section 4. They run the reconciler against the envtest API server.

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"hegel.dev/go/hegel"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

const cases = 1000

var drawnKeycloaks atomic.Int64

// referencedObject is a Secret or ConfigMap, as the drawn spec refers to it or
// not. The list is the test's own account of the references, apart from the
// reconciler's.
type referencedObject struct {
	configMap  bool
	name       string
	referenced bool
}

func drawName(ht *hegel.T, names ...string) string {
	return hegel.Draw(ht, hegel.SampledFrom(names))
}

// drawSpec draws a spec the API server accepts, with Secrets and ConfigMaps
// whose names start with prefix, and returns what it refers to.
func drawSpec(ht *hegel.T, prefix string) (v2beta1.KeycloakSpec, []referencedObject) {
	set := func() bool { return hegel.Draw(ht, hegel.Booleans()) }
	var spec v2beta1.KeycloakSpec
	var objects []referencedObject
	refer := func(configMap bool, name string) string {
		o := referencedObject{configMap: configMap, name: prefix + name, referenced: true}
		if !slices.Contains(objects, o) {
			objects = append(objects, o)
		}
		return o.name
	}
	optional := func() *bool {
		if !set() {
			return nil
		}
		return new(set())
	}
	selector := func(secret, key string) *corev1.SecretKeySelector {
		return &corev1.SecretKeySelector{Name: refer(false, secret), Key: key}
	}

	if set() {
		spec.Instances = new(hegel.Draw(ht, hegel.Integers[int32](0, 3)))
	}
	if set() {
		h := &v2beta1.HTTPSpec{}
		if set() {
			h.TLSSecret = new(refer(false, "tls"))
		}
		if set() {
			h.HTTPEnabled = new(set())
		}
		if set() {
			h.Labels = map[string]string{"team": drawName(ht, "a", "b")}
			h.Annotations = map[string]string{"note": drawName(ht, "a", "b")}
		}
		spec.HTTP = h
	}
	if set() {
		spec.DB = &v2beta1.DatabaseSpec{
			Vendor:         new("postgres"),
			Host:           new(drawName(ht, "postgres", "postgres-ha")),
			UsernameSecret: selector(drawName(ht, "db", "shared"), "username"),
			PasswordSecret: selector("db", "password"),
		}
	}
	if set() {
		spec.Hostname = &v2beta1.HostnameSpec{Hostname: new(drawName(ht, "a.example.com", "https://b.example.com"))}
	}
	if set() {
		spec.Features = &v2beta1.FeatureSpec{Enabled: []string{drawName(ht, "token-exchange", "multi-site")}}
	}
	for _, name := range []string{metricsOption, logLevelOption, relativePathOption} {
		if !set() {
			continue
		}
		value := map[string]string{metricsOption: trueValue, logLevelOption: "debug", relativePathOption: relativePath}[name]
		option := v2beta1.ValueOrSecret{Name: name, Value: &value}
		if set() {
			option = v2beta1.ValueOrSecret{Name: name, Secret: selector("options", name)}
		}
		spec.AdditionalOptions = append(spec.AdditionalOptions, option)
	}
	if set() {
		spec.Truststores = map[string]v2beta1.Truststore{}
		if set() {
			spec.Truststores["one"] = v2beta1.Truststore{Secret: &v2beta1.TruststoreSource{Name: refer(false, "trust"), Optional: optional()}}
		}
		if set() {
			spec.Truststores["two"] = v2beta1.Truststore{ConfigMap: &v2beta1.TruststoreSource{Name: refer(true, "ca"), Optional: optional()}}
		}
	}
	if set() {
		spec.Cache = &v2beta1.CacheSpec{ConfigMapFile: &corev1.ConfigMapKeySelector{
			Name: refer(true, "cache"), Key: "cache.xml", Optional: optional(),
		}}
	}
	if set() {
		i := &v2beta1.IngressSpec{}
		if set() {
			i.Enabled = new(set())
		}
		if set() {
			i.ClassName = new(drawName(ht, "nginx", "other"))
		}
		if set() {
			i.Annotations = map[string]string{"note": drawName(ht, "a", "b")}
		}
		spec.Ingress = i
	}
	if set() {
		spec.NetworkPolicy = &v2beta1.NetworkPolicySpec{Enabled: new(set())}
	}
	if set() {
		spec.Resources = &corev1.ResourceRequirements{Limits: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse(drawName(ht, "2Gi", "3Gi")),
		}}
	}
	if set() {
		spec.BootstrapAdmin = &v2beta1.BootstrapAdminSpec{}
		if set() {
			spec.BootstrapAdmin.User = &v2beta1.BootstrapAdminUser{Secret: new(refer(false, "admin-user"))}
		}
		if set() {
			spec.BootstrapAdmin.Service = &v2beta1.BootstrapAdminService{Secret: new(refer(false, "admin-service"))}
		}
	}
	if set() {
		spec.Unsupported = &v2beta1.UnsupportedSpec{PodTemplate: &corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Env: []corev1.EnvVar{{
				Name: "EXTRA", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: selector("template", "password")},
			}}}},
		}}}
	}
	if set() {
		spec.Image = new(drawName(ht, "registry.example.com/keycloak:one", "registry.example.com/keycloak:two"))
	}
	if set() {
		spec.StartOptimized = new(set())
	}
	return spec, objects
}

// missing returns those of more that known does not hold.
func missing(known, more []referencedObject) []referencedObject {
	var out []referencedObject
	for _, o := range more {
		if !slices.Contains(known, o) {
			out = append(out, o)
		}
	}
	return out
}

// cluster is one Keycloak of a test case, in a namespace the cases share.
type cluster struct {
	ht         hegel.TestCase
	reconciler *KeycloakReconciler
	kc         *v2beta1.Keycloak
	prefix     string
}

func newCluster(ht hegel.TestCase, namespace string) *cluster {
	n := drawnKeycloaks.Add(1)
	return &cluster{
		ht:         ht,
		reconciler: newReconciler(),
		kc:         &v2beta1.Keycloak{Name: fmt.Sprintf("kc-%d", n), Namespace: namespace},
		prefix:     fmt.Sprintf("s%d-", n),
	}
}

func (c *cluster) must(err error) {
	if err != nil {
		c.ht.Errorf("%v", err)
	}
}

func (c *cluster) key(name string) client.ObjectKey {
	return client.ObjectKey{Namespace: c.kc.Namespace, Name: name}
}

func (c *cluster) createObjects(objects []referencedObject) {
	// Every key any option may ask for, so that nothing is left unbuildable.
	data := map[string]string{
		"username": "keycloak", "password": firstPassword, "cache.xml": "<infinispan/>",
		metricsOption: trueValue, logLevelOption: "info", relativePathOption: relativePath,
		"tls.crt": "certificate", "tls.key": "key",
		"client-id": "operator", "client-secret": "secret",
	}
	for _, o := range objects {
		if o.configMap {
			c.must(k8sClient.Create(context.Background(), &corev1.ConfigMap{Name: o.name, Namespace: c.kc.Namespace, Data: data}))
			continue
		}
		c.must(k8sClient.Create(context.Background(), &corev1.Secret{Name: o.name, Namespace: c.kc.Namespace, StringData: data}))
	}
}

// report plays the StatefulSet controller, which envtest does not run.
func (c *cluster) report(ready int32, revision string) {
	sts := &appsv1.StatefulSet{}
	c.must(k8sClient.Get(context.Background(), c.key(c.kc.Name), sts))
	sts.Status = appsv1.StatefulSetStatus{ObservedGeneration: sts.Generation, Replicas: ready,
		ReadyReplicas: ready, CurrentRevision: "a", UpdateRevision: revision}
	c.must(k8sClient.Status().Update(context.Background(), sts))
}

// reconcile runs one pass and reads the Keycloak back.
func (c *cluster) reconcile() {
	_, err := reconcileKeycloak(c.reconciler, c.kc)
	c.must(err)
	c.must(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(c.kc), c.kc))
}

// change updates the Keycloak as a user would.
func (c *cluster) change(edit func(*v2beta1.Keycloak)) {
	c.must(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(c.kc), c.kc))
	edit(c.kc)
	c.must(k8sClient.Update(context.Background(), c.kc))
}

// children returns the objects the operator owns that exist, by kind and name.
func (c *cluster) children() map[string]client.Object {
	out := map[string]client.Object{}
	for id, child := range map[string]struct {
		name string
		obj  client.Object
	}{
		"statefulset":   {c.kc.Name, &appsv1.StatefulSet{}},
		"service":       {c.kc.Name + "-service", &corev1.Service{}},
		"discovery":     {c.kc.Name + "-discovery", &corev1.Service{}},
		"ingress":       {c.kc.Name + "-ingress", &networkingv1.Ingress{}},
		"networkpolicy": {c.kc.Name + "-network-policy", &networkingv1.NetworkPolicy{}},
		adminChild:      {c.kc.Name + "-initial-admin", &corev1.Secret{}},
	} {
		err := k8sClient.Get(context.Background(), c.key(child.name), child.obj)
		if client.IgnoreNotFound(err) != nil {
			c.must(err)
		}
		if err == nil {
			out[id] = child.obj
		}
	}
	return out
}

func versions(objects map[string]client.Object) map[string]string {
	out := map[string]string{}
	for id, o := range objects {
		out[id] = o.GetResourceVersion()
	}
	return out
}

// desired returns what of each child the operator decides: all but what the API
// server stamps on it.
func (c *cluster) desired(objects map[string]client.Object) map[string]any {
	out := map[string]any{}
	for id, o := range objects {
		if id == adminChild {
			continue
		}
		b, err := json.Marshal(o)
		c.must(err)
		var all map[string]any
		c.must(json.Unmarshal(b, &all))
		meta := all["metadata"].(map[string]any)
		annotations, _ := meta["annotations"].(map[string]any)
		for _, key := range []string{recreateUpdateAnnotation, updateReasonAnnotation} {
			delete(annotations, key)
		}
		spec := all["spec"].(map[string]any)
		// An address the API server picks.
		delete(spec, "clusterIP")
		delete(spec, "clusterIPs")
		out[id] = map[string]any{"labels": meta["labels"], "annotations": annotations, "owners": meta["ownerReferences"], "spec": spec}
	}
	return out
}

func testNamespace(t *testing.T) string {
	namespace, err := newNamespace()
	if err != nil {
		t.Fatal(err)
	}
	return namespace
}

// Property 1: reconciling twice with no change does not change any child
// resource.
func TestPropertyIdempotence(t *testing.T) {
	t.Parallel()
	namespace := testNamespace(t)
	hegel.Test(t, func(ht *hegel.T) {
		c := newCluster(ht, namespace)
		spec, objects := drawSpec(ht, c.prefix)
		c.kc.Spec = spec
		c.createObjects(objects)
		c.must(k8sClient.Create(context.Background(), c.kc))

		c.reconcile()
		if hegel.Draw(ht, hegel.Booleans()) {
			next, more := drawSpec(ht, c.prefix)
			c.createObjects(missing(objects, more))
			c.change(func(kc *v2beta1.Keycloak) { kc.Spec = next })
			c.reconcile()
		}
		if hegel.Draw(ht, hegel.Booleans()) {
			c.report(hegel.Draw(ht, hegel.Integers[int32](0, 3)), drawName(ht, "a", "b"))
			c.reconcile()
		}
		first, written := versions(c.children()), c.kc.ResourceVersion
		c.reconcile()
		if diff := cmp.Diff(first, versions(c.children())); diff != "" {
			ht.Fatalf("the second pass changed children (-first +second):\n%s", diff)
		}
		if c.kc.ResourceVersion != written {
			ht.Fatalf("the second pass wrote the Keycloak again: %#v", c.kc.Status)
		}
	}, hegel.WithTestCases(cases))
}

// mutate changes what an object holds: a value longer or as long as before, a
// key added or removed, or the whole object deleted. A value the probes are
// built from stays a path, and stays there.
func (c *cluster) mutate(target referencedObject) {
	ctx := context.Background()
	var object client.Object = &corev1.Secret{}
	if target.configMap {
		object = &corev1.ConfigMap{}
	}
	c.must(k8sClient.Get(ctx, c.key(target.name), object))
	data := map[string][]byte{}
	switch o := object.(type) {
	case *corev1.Secret:
		maps.Copy(data, o.Data)
	case *corev1.ConfigMap:
		maps.Copy(data, o.BinaryData)
		for k, v := range o.Data {
			data[k] = []byte(v)
		}
	}

	probes := slices.ContainsFunc(c.kc.Spec.AdditionalOptions, func(o v2beta1.ValueOrSecret) bool {
		return !target.configMap && o.Secret != nil && o.Secret.Name == target.name
	})
	kinds := []string{"append", "replace", addKey}
	// The admin Secret would be created again.
	if !probes && target.name != c.kc.Name+"-initial-admin" {
		kinds = append(kinds, "remove", "delete")
	}
	kind := hegel.Draw(c.ht, hegel.SampledFrom(kinds))
	var key string
	if kind == addKey || len(data) == 0 {
		kind, key = addKey, "another"
	} else {
		key = hegel.Draw(c.ht, hegel.SampledFrom(slices.Sorted(maps.Keys(data))))
	}
	c.ht.Note(fmt.Sprintf("%s key %s of %+v", kind, key, target))
	switch kind {
	case addKey, "append":
		data[key] = append(data[key], 'x')
	case "replace":
		changed := slices.Clone(data[key])
		changed[len(changed)-1] ^= 1
		data[key] = changed
	case "remove":
		delete(data, key)
	case "delete":
		c.must(k8sClient.Delete(ctx, object))
		return
	}
	switch o := object.(type) {
	case *corev1.Secret:
		o.Data = data
	case *corev1.ConfigMap:
		o.Data, o.BinaryData = nil, data
	}
	c.must(k8sClient.Update(ctx, object))
}

// Property 3: changing bytes of a referenced Secret or ConfigMap changes the
// hash in the pod template. Changing an unreferenced one does not.
func TestPropertySecretRotation(t *testing.T) {
	t.Parallel()
	namespace := testNamespace(t)
	hegel.Test(t, func(ht *hegel.T) {
		c := newCluster(ht, namespace)
		spec, objects := drawSpec(ht, c.prefix)
		c.kc.Spec = spec
		bystanders := []referencedObject{{name: c.prefix + "bystander"}, {configMap: true, name: c.prefix + "bystander"}}
		c.createObjects(append(slices.Clone(objects), bystanders...))
		c.must(k8sClient.Create(context.Background(), c.kc))
		c.reconcile()
		// The admin Secret is the operator's own, and the server reads it too. A
		// spec that names another gets none.
		if _, made := c.children()[adminChild]; made {
			objects = append(objects, referencedObject{name: c.kc.Name + "-initial-admin", referenced: true})
		}

		target := hegel.Draw(ht, hegel.SampledFrom(append(objects, bystanders...)))
		before := c.children()["statefulset"].(*appsv1.StatefulSet)
		c.mutate(target)
		c.reconcile()
		after := c.children()["statefulset"].(*appsv1.StatefulSet)

		changed := !maps.Equal(before.Spec.Template.Annotations, after.Spec.Template.Annotations)
		if changed != target.referenced {
			ht.Fatalf("referenced: %t, pod template hashes changed: %t\nbefore %v\nafter  %v",
				target.referenced, changed, before.Spec.Template.Annotations, after.Spec.Template.Annotations)
		}
		if !target.referenced && before.ResourceVersion != after.ResourceVersion {
			ht.Fatal("an unreferenced object changed the StatefulSet")
		}
	}, hegel.WithTestCases(cases))
}

// Property 4: while the pause annotation is "true", spec changes leave the
// children unchanged. After unpausing, the operator settles on the desired
// state: the one a first pass over the final spec creates. An image change
// takes at least two passes, one to stop and one to start.
func TestPropertyPause(t *testing.T) {
	t.Parallel()
	namespace := testNamespace(t)
	hegel.Test(t, func(ht *hegel.T) {
		c := newCluster(ht, namespace)
		spec, objects := drawSpec(ht, c.prefix)
		c.kc.Spec = spec
		c.createObjects(objects)
		known := slices.Clone(objects)
		c.must(k8sClient.Create(context.Background(), c.kc))
		c.reconcile()
		first := c.children()
		before := versions(first)
		reported := c.kc.Status
		running := first["statefulset"].(*appsv1.StatefulSet).Spec.Template.Spec.Containers[0]
		c.change(func(kc *v2beta1.Keycloak) { kc.Annotations = map[string]string{v2beta1.PauseAnnotation: trueValue} })

		for range hegel.Draw(ht, hegel.Integers(1, 3)) {
			next, more := drawSpec(ht, c.prefix)
			c.createObjects(missing(known, more))
			known = append(known, missing(known, more)...)
			c.change(func(kc *v2beta1.Keycloak) { kc.Spec = next })
			if len(known) > 0 && hegel.Draw(ht, hegel.Booleans()) {
				if target := hegel.Draw(ht, hegel.SampledFrom(known)); !target.configMap {
					secret := &corev1.Secret{}
					c.must(k8sClient.Get(context.Background(), c.key(target.name), secret))
					secret.Data["another"] = append(secret.Data["another"], 'x')
					c.must(k8sClient.Update(context.Background(), secret))
				}
			}
			c.reconcile()
			if diff := cmp.Diff(before, versions(c.children())); diff != "" {
				ht.Fatalf("changed while paused (-before +paused):\n%s", diff)
			}
			if diff := cmp.Diff(reported, c.kc.Status); diff != "" {
				ht.Fatalf("status changed while paused (-before +paused):\n%s", diff)
			}
		}

		// Only "true" pauses.
		value := hegel.Draw(ht, hegel.SampledFrom([]string{"", "false", "no"}))
		c.change(func(kc *v2beta1.Keycloak) {
			kc.Annotations = nil
			if value != "" || hegel.Draw(ht, hegel.Booleans()) {
				kc.Annotations = map[string]string{v2beta1.PauseAnnotation: value}
			}
		})
		c.reconcile()
		settled := c.children()
		if before[adminChild] != "" && versions(settled)[adminChild] != before[adminChild] {
			ht.Fatal("the admin Secret changed")
		}
		image := DefaultKeycloakImage
		if c.kc.Spec.Image != nil {
			image = *c.kc.Spec.Image
		}
		if image != running.Image {
			stopping := settled["statefulset"].(*appsv1.StatefulSet)
			server := stopping.Spec.Template.Spec.Containers[0]
			if *stopping.Spec.Replicas != 0 || server.Image != running.Image || !slices.Equal(server.Args, running.Args) {
				ht.Fatalf("the first pass asks for %d replicas of %s, over %s", *stopping.Spec.Replicas, server.Image, running.Image)
			}
			// Old pods are still there: the next pass holds.
			c.report(hegel.Draw(ht, hegel.Integers[int32](1, 3)), "a")
			c.reconcile()
			waiting := c.children()["statefulset"].(*appsv1.StatefulSet)
			if *waiting.Spec.Replicas != 0 || waiting.Spec.Template.Spec.Containers[0].Image != running.Image {
				ht.Fatal("did not wait for the old pods")
			}
			c.report(0, "a")
			c.reconcile()
			settled = c.children()
		}
		if got := settled["statefulset"].(*appsv1.StatefulSet).Spec.Template.Spec.Containers[0].Image; got != image {
			ht.Fatalf("image %s, asked for %s", got, image)
		}
		hashed := func(s v2beta1.KeycloakSpec) string {
			h, err := updateHash(&v2beta1.Keycloak{Spec: s})
			c.must(err)
			return h
		}
		wantStatus, wantReason := metav1.ConditionUnknown, ""
		if image != running.Image {
			wantStatus, wantReason = metav1.ConditionTrue, "Image changed "+running.Image+" -> "+image
		} else if hashed(c.kc.Spec) != hashed(spec) {
			wantStatus, wantReason = metav1.ConditionFalse, "Image unchanged."
		}
		for _, cond := range c.kc.Status.Conditions {
			if cond.Type != v2beta1.ConditionRecreateUpdateUsed {
				continue
			}
			reason := ""
			if cond.Message != nil {
				reason = *cond.Message
			}
			if cond.Status != wantStatus || reason != wantReason {
				ht.Fatalf("RecreateUpdateUsed %s %q, want %s %q", cond.Status, reason, wantStatus, wantReason)
			}
		}
		if isTrue(c.kc.Status.Conditions, v2beta1.ConditionHasErrors) {
			ht.Fatalf("status %v", c.kc.Status.Conditions)
		}

		for id, o := range settled {
			if id != adminChild {
				c.must(k8sClient.Delete(context.Background(), o))
			}
		}
		c.reconcile()
		if diff := cmp.Diff(c.desired(c.children()), c.desired(settled)); diff != "" {
			ht.Fatalf("not what the final spec creates (-fresh +unpaused):\n%s", diff)
		}
	}, hegel.WithTestCases(cases))
}

// keycloakMachine is suite C of the plan. Its fields are the model: what the
// user asked for, and what the operator last acted on.
type keycloakMachine struct {
	c *cluster

	created, paused bool
	instances       int32
	hostname        string
	password        string
	// seen is the model when the operator last reconciled unpaused.
	seen struct {
		instances int32
		hostname  string
		password  string
	}
	// hashes holds the pod template hash seen for each password.
	hashes map[string]string
	admin  string
	frozen map[string]string
}

func (m *keycloakMachine) RuleCreate(ht hegel.TestCase) {
	ht.Assume(!m.created)
	m.c.kc.Spec = v2beta1.KeycloakSpec{
		Instances: new(m.instances),
		Hostname:  &v2beta1.HostnameSpec{Hostname: new(m.hostname)},
		DB: &v2beta1.DatabaseSpec{Vendor: new("postgres"), PasswordSecret: &corev1.SecretKeySelector{
			Name: m.c.prefix + "db", Key: "password",
		}},
	}
	if m.paused {
		m.c.kc.Annotations = map[string]string{v2beta1.PauseAnnotation: trueValue}
	}
	m.c.must(k8sClient.Create(context.Background(), m.c.kc))
	m.created = true
}

func (m *keycloakMachine) RuleRotateDBSecret(ht hegel.TestCase) {
	m.password = hegel.Draw(ht, hegel.SampledFrom([]string{firstPassword, "second", "third"}))
	secret := &corev1.Secret{}
	m.c.must(k8sClient.Get(context.Background(), m.c.key(m.c.prefix+"db"), secret))
	secret.Data["password"] = []byte(m.password)
	m.c.must(k8sClient.Update(context.Background(), secret))
}

func (m *keycloakMachine) RuleScale(ht hegel.TestCase) {
	ht.Assume(m.created)
	m.instances = hegel.Draw(ht, hegel.Integers[int32](0, 4))
	m.c.change(func(kc *v2beta1.Keycloak) { kc.Spec.Instances = new(m.instances) })
}

func (m *keycloakMachine) RuleMutateHostname(ht hegel.TestCase) {
	ht.Assume(m.created)
	m.hostname = hegel.Draw(ht, hegel.SampledFrom([]string{"a.example.com", "b.example.com", "c.example.com"}))
	m.c.change(func(kc *v2beta1.Keycloak) { kc.Spec.Hostname.Hostname = new(m.hostname) })
}

func (m *keycloakMachine) RulePause(ht hegel.TestCase) {
	ht.Assume(m.created && !m.paused)
	m.c.change(func(kc *v2beta1.Keycloak) { kc.Annotations = map[string]string{v2beta1.PauseAnnotation: trueValue} })
	m.paused = true
}

func (m *keycloakMachine) RuleUnpause(ht hegel.TestCase) {
	ht.Assume(m.paused)
	m.c.change(func(kc *v2beta1.Keycloak) { kc.Annotations = nil })
	m.paused = false
}

// InvariantModel reconciles after each rule and compares the cluster with the
// model.
func (m *keycloakMachine) InvariantModel(ht hegel.TestCase) {
	if !m.created {
		return
	}
	m.c.reconcile()
	children := m.c.children()
	if m.paused {
		if diff := cmp.Diff(m.frozen, versions(children), cmpopts.EquateEmpty()); diff != "" {
			ht.Errorf("changed while paused (-before +now):\n%s", diff)
		}
		return
	}
	m.seen.instances, m.seen.hostname, m.seen.password = m.instances, m.hostname, m.password
	m.frozen = versions(children)

	sts := children["statefulset"].(*appsv1.StatefulSet)
	if got := *sts.Spec.Replicas; got != m.seen.instances {
		ht.Errorf("%d replicas, asked for %d", got, m.seen.instances)
	}
	env := sts.Spec.Template.Spec.Containers[0].Env
	if !slices.Contains(env, corev1.EnvVar{Name: "KC_HOSTNAME", Value: m.seen.hostname}) {
		ht.Errorf("the server does not have hostname %s", m.seen.hostname)
	}
	if got := children["ingress"].(*networkingv1.Ingress).Spec.Rules[0].Host; got != m.seen.hostname {
		ht.Errorf("Ingress host %s, asked for %s", got, m.seen.hostname)
	}

	hash := sts.Spec.Template.Annotations[secretHashAnnotation]
	if admin := children[adminChild].GetResourceVersion(); m.admin == "" {
		m.admin = admin
	} else if m.admin != admin {
		ht.Errorf("the admin Secret changed")
	}
	// The same password reads as the same hash, and another as another.
	for password, known := range m.hashes {
		if (password == m.seen.password) != (known == hash) {
			ht.Errorf("hash %s for password %q, and %s for %q", hash, m.seen.password, known, password)
		}
	}
	m.hashes[m.seen.password] = hash
}

func TestPropertyStatefulSequences(t *testing.T) {
	t.Parallel()
	namespace := testNamespace(t)
	hegel.Test(t, func(ht *hegel.T) {
		c := newCluster(ht, namespace)
		m := &keycloakMachine{c: c, instances: 1, hostname: "a.example.com", password: firstPassword, hashes: map[string]string{}}
		c.createObjects([]referencedObject{{name: c.prefix + "db"}})
		// Every step reconciles, in the invariant; without the option Hegel
		// checks it only now and then.
		hegel.RunStateful(ht, m, hegel.WithStatefulStepCount(10), hegel.WithAlwaysCheckInvariants("InvariantModel"))
	}, hegel.WithTestCases(cases))
}
