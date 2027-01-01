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
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"hegel.dev/go/hegel"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
	"github.com/wojciech12/gopher-key-operator/internal/builders"
)

const cases = 1000

// The edits of a state machine that are named more than once.
const (
	imageEdit  = "image"
	secretEdit = "secret"
)

var drawnKeycloaks atomic.Int64

// referencedObject is a Secret or ConfigMap, as the drawn spec refers to it or
// not. The list is the test's own account of the references, apart from the
// reconciler's.
type referencedObject struct {
	configMap  bool
	name       string
	referenced bool
	// required says that the pod cannot start without it.
	required bool
}

func (o referencedObject) is(other referencedObject) bool {
	return o.configMap == other.configMap && o.name == other.name
}

func drawName(ht *hegel.T, names ...string) string {
	return hegel.Draw(ht, hegel.SampledFrom(names))
}

// drawnObjects collects what a spec refers to. A name referred to twice is
// required if either use is.
type drawnObjects []referencedObject

func (objects *drawnObjects) refer(configMap bool, name string, optional *bool) string {
	o := referencedObject{configMap: configMap, name: name, referenced: true, required: optional == nil || !*optional}
	if at := slices.IndexFunc(*objects, o.is); at >= 0 {
		(*objects)[at].required = (*objects)[at].required || o.required
	} else {
		*objects = append(*objects, o)
	}
	return name
}

// drawSpec draws a spec the API server accepts, with Secrets and ConfigMaps
// whose names start with prefix, and returns what it refers to.
func drawSpec(ht *hegel.T, prefix string) (v2beta1.KeycloakSpec, []referencedObject) {
	set := func() bool { return hegel.Draw(ht, hegel.Booleans()) }
	var spec v2beta1.KeycloakSpec
	var objects drawnObjects
	refer := func(configMap bool, name string, optional *bool) string {
		return objects.refer(configMap, prefix+name, optional)
	}
	optional := func() *bool {
		if !set() {
			return nil
		}
		return new(set())
	}
	selector := func(secret, key string) *corev1.SecretKeySelector {
		o := optional()
		return &corev1.SecretKeySelector{Name: refer(false, secret, o), Key: key, Optional: o}
	}

	if set() {
		spec.Instances = new(hegel.Draw(ht, hegel.Integers[int32](0, 3)))
	}
	if set() {
		h := &v2beta1.HTTPSpec{}
		if set() {
			h.TLSSecret = new(refer(false, "tls", nil))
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
			PasswordSecret: selector("db", corev1.BasicAuthPasswordKey),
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
			o := optional()
			spec.Truststores["one"] = v2beta1.Truststore{Secret: &v2beta1.TruststoreSource{Name: refer(false, "trust", o), Optional: o}}
		}
		if set() {
			o := optional()
			spec.Truststores["two"] = v2beta1.Truststore{ConfigMap: &v2beta1.TruststoreSource{Name: refer(true, "ca", o), Optional: o}}
		}
	}
	if set() {
		o := optional()
		spec.Cache = &v2beta1.CacheSpec{ConfigMapFile: &corev1.ConfigMapKeySelector{
			Name: refer(true, "cache", o), Key: "cache.xml", Optional: o,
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
			spec.BootstrapAdmin.User = &v2beta1.BootstrapAdminUser{Secret: new(refer(false, "admin-user", nil))}
		}
		if set() {
			spec.BootstrapAdmin.Service = &v2beta1.BootstrapAdminService{Secret: new(refer(false, "admin-service", nil))}
		}
	}
	if set() {
		spec.Unsupported = &v2beta1.UnsupportedSpec{PodTemplate: &corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Env: []corev1.EnvVar{{
				Name: "EXTRA", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: selector("template", corev1.BasicAuthPasswordKey)},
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
		if !slices.ContainsFunc(known, o.is) {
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

// end deletes the case's disruption budget. Every pass lists the budgets of the
// namespace the cases share, so those left behind would slow each later case.
func (c *cluster) end() {
	err := k8sClient.Delete(context.Background(), builders.DisruptionBudget(c.kc))
	c.must(client.IgnoreNotFound(err))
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
		"username": "keycloak", corev1.BasicAuthPasswordKey: firstPassword, "cache.xml": "<infinispan/>",
		metricsOption: trueValue, logLevelOption: "info", relativePathOption: relativePath,
		"tls.crt": "certificate", "tls.key": "key",
		"client-id": "operator", "client-secret": secretEdit,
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

// flaky fails one request of a pass, as an API server can at any moment.
type flaky struct {
	client.Client
	// left counts down to the request that fails.
	left   int
	failed bool
	// after lets a failing write reach the server first, as a timeout can.
	after bool
	// reports says that the pass could still write why it failed.
	reports bool
	// applied says that the pass got as far as writing the StatefulSet.
	applied bool
}

func (f *flaky) fail() error {
	if f.left--; f.left != 0 {
		return nil
	}
	f.failed = true
	return apierrors.NewServiceUnavailable("drawn failure")
}

// write makes the request unless it fails before it gets there.
func (f *flaky) write(request func() error) error {
	err := f.fail()
	if err != nil && !f.after {
		return err
	}
	if got := request(); err == nil {
		return got
	}
	return err
}

func (f *flaky) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := f.fail(); err != nil {
		return err
	}
	return f.Client.Get(ctx, key, obj, opts...)
}

func (f *flaky) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if err := f.fail(); err != nil {
		return err
	}
	return f.Client.List(ctx, list, opts...)
}

func (f *flaky) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	return f.write(func() error { return f.Client.Create(ctx, obj, opts...) })
}

func (f *flaky) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	if err := f.fail(); err != nil {
		return err
	}
	return f.Client.Delete(ctx, obj, opts...)
}

func (f *flaky) Apply(ctx context.Context, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
	return f.write(func() error {
		err := f.Client.Apply(ctx, obj, opts...)
		if u, ok := obj.(interface{ GetKind() string }); ok && u.GetKind() == "StatefulSet" {
			f.applied = f.applied || err == nil
		}
		return err
	})
}

func (f *flaky) Status() client.SubResourceWriter {
	return flakyStatus{f.Client.Status(), f}
}

type flakyStatus struct {
	client.SubResourceWriter
	f *flaky
}

func (s flakyStatus) Update(ctx context.Context, obj client.Object, opts ...client.SubResourceUpdateOption) error {
	s.f.reports = false
	return s.f.write(func() error { return s.SubResourceWriter.Update(ctx, obj, opts...) })
}

// failingPass runs a pass in which the request of a drawn number fails, if it
// makes that many. Such a pass must end in an error, to be tried again.
func (c *cluster) failingPass() *flaky {
	// The longest pass makes about 42 requests. The first reads the Keycloak,
	// and without it there is no status to write.
	n := hegel.Draw(c.ht, hegel.Integers(1, 45))
	f := &flaky{Client: k8sClient, left: n, after: hegel.Draw(c.ht, hegel.Booleans()), reports: n > 1}
	r := *c.reconciler
	r.Client = f
	c.ht.Note(fmt.Sprintf("request %d of a pass fails, after it arrived: %t", n, f.after))
	_, err := reconcileKeycloak(&r, c.kc)
	if f.failed && err == nil {
		c.ht.Errorf("a pass with a failed request ended without an error")
	}
	// Idempotence draws specs whose probes cannot be built.
	if !f.failed && err != nil && !strings.Contains(err.Error(), "decides where the probes go") {
		c.must(err)
	}
	c.must(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(c.kc), c.kc))
	paused := c.kc.Annotations[v2beta1.PauseAnnotation] != ""
	if f.failed && f.reports && !paused && !isTrue(c.kc.Status.Conditions, v2beta1.ConditionHasErrors) {
		c.ht.Errorf("the status does not show why the pass failed: %v", c.kc.Status.Conditions)
	}
	return f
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
		"budget":        {c.kc.Name + "-disruption-budget", &policyv1.PodDisruptionBudget{}},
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
// server stamps on it and the annotations of the update history.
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
		for _, key := range []string{recreateUpdateAnnotation, updateReasonAnnotation, updatingAnnotation} {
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

// drawAbsent draws which of the objects nobody has created.
func drawAbsent(ht *hegel.T, objects []referencedObject) []referencedObject {
	var absent []referencedObject
	for _, o := range objects {
		if hegel.Draw(ht, hegel.Integers(0, 3)) == 0 {
			absent = append(absent, o)
		}
	}
	return absent
}

// passWithout runs a pass while the absent objects are not there. It fails only
// when the probes are built from one of them; otherwise the status names those
// the pod cannot start without, and no optional one. objects is what the spec
// refers to.
func (c *cluster) passWithout(objects, absent []referencedObject) {
	_, err := reconcileKeycloak(c.reconciler, c.kc)
	c.must(k8sClient.Get(context.Background(), client.ObjectKeyFromObject(c.kc), c.kc))

	lost := slices.ContainsFunc(probeSecrets(c.kc.Spec), func(name string) bool {
		return slices.ContainsFunc(absent, referencedObject{name: name}.is)
	})
	if lost {
		// An optional reference may or may not stop the probes being built.
		optional := slices.ContainsFunc(c.kc.Spec.AdditionalOptions, func(o v2beta1.ValueOrSecret) bool {
			return o.Name == relativePathOption && o.Secret != nil && isSet(o.Secret.Optional)
		})
		if err == nil && !optional {
			c.ht.Errorf("built probes without the Secret their path is read from")
		}
		if err != nil {
			return
		}
	}
	c.must(err)
	if isTrue(c.kc.Status.Conditions, v2beta1.ConditionHasErrors) {
		c.ht.Errorf("a missing object is reported as an error: %v", c.kc.Status.Conditions)
	}

	var want []string
	for _, kind := range []struct {
		configMap bool
		name      string
	}{{true, "ConfigMaps"}, {false, "Secrets"}} {
		var names []string
		for _, o := range objects {
			if o.configMap == kind.configMap && o.required && slices.ContainsFunc(absent, o.is) {
				names = append(names, o.name)
			}
		}
		slices.Sort(names)
		if len(names) > 0 {
			want = append(want, "warning: The following "+kind.name+" are missing: "+strings.Join(names, ", "))
		}
	}
	var got []string
	for _, condition := range c.kc.Status.Conditions {
		if condition.Type != v2beta1.ConditionHasErrors {
			continue
		}
		for line := range strings.SplitSeq(message(condition), "\n") {
			if strings.Contains(line, " are missing: ") {
				got = append(got, line)
			}
		}
	}
	if diff := cmp.Diff(want, got); diff != "" {
		c.ht.Errorf("warnings about missing objects (-want +got):\n%s", diff)
	}
}

// probeSecrets returns the names of the Secrets the probes are built from.
func probeSecrets(spec v2beta1.KeycloakSpec) []string {
	var names []string
	for _, o := range spec.AdditionalOptions {
		if o.Name == relativePathOption && o.Secret != nil {
			names = append(names, o.Secret.Name)
		}
	}
	return names
}

// Property 1: reconciling twice with no change does not change any child
// resource. That holds with Secrets and ConfigMaps missing, and after a pass in
// which a request failed.
func TestPropertyIdempotence(t *testing.T) {
	t.Parallel()
	namespace := testNamespace(t)
	hegel.Test(t, func(ht *hegel.T) {
		c := newCluster(ht, namespace)
		defer c.end()
		spec, objects := drawSpec(ht, c.prefix)
		c.kc.Spec = spec
		absent := drawAbsent(ht, objects)
		c.createObjects(missing(absent, objects))
		c.must(k8sClient.Create(context.Background(), c.kc))

		if hegel.Draw(ht, hegel.Booleans()) {
			c.failingPass()
		}
		c.passWithout(objects, absent)
		if hegel.Draw(ht, hegel.Booleans()) {
			next, more := drawSpec(ht, c.prefix)
			c.createObjects(missing(objects, missing(absent, more)))
			c.change(func(kc *v2beta1.Keycloak) { kc.Spec = next })
			if hegel.Draw(ht, hegel.Booleans()) {
				c.failingPass()
			}
			// Those the first spec did not name were created just now.
			c.passWithout(more, absent)
			objects = more
		}
		if _, made := c.children()["statefulset"]; made && hegel.Draw(ht, hegel.Booleans()) {
			c.report(hegel.Draw(ht, hegel.Integers[int32](0, 3)), drawName(ht, "a", "b"))
			c.passWithout(objects, absent)
		}
		first, written := versions(c.children()), c.kc.ResourceVersion
		c.passWithout(objects, absent)
		if diff := cmp.Diff(first, versions(c.children())); diff != "" {
			ht.Fatalf("the second pass changed children (-first +second):\n%s", diff)
		}
		if c.kc.ResourceVersion != written {
			ht.Fatalf("the second pass wrote the Keycloak again: %#v", c.kc.Status)
		}
		// A failed request is no reason to change what is settled.
		c.failingPass()
		if diff := cmp.Diff(first, versions(c.children())); diff != "" {
			ht.Fatalf("a failing pass changed children (-settled +after):\n%s", diff)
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

// Property 3: changing bytes of a referenced Secret or ConfigMap, or creating a
// missing one, changes the hash in the pod template. Doing so to an
// unreferenced one does not.
func TestPropertySecretRotation(t *testing.T) {
	t.Parallel()
	namespace := testNamespace(t)
	hegel.Test(t, func(ht *hegel.T) {
		c := newCluster(ht, namespace)
		defer c.end()
		spec, objects := drawSpec(ht, c.prefix)
		c.kc.Spec = spec
		bystanders := []referencedObject{{name: c.prefix + "bystander"}, {configMap: true, name: c.prefix + "bystander"}}
		// The probes cannot be built without the Secret their path is read from.
		absent := slices.DeleteFunc(drawAbsent(ht, append(slices.Clone(objects), bystanders...)),
			func(o referencedObject) bool { return slices.Contains(probeSecrets(spec), o.name) })
		c.createObjects(missing(absent, append(slices.Clone(objects), bystanders...)))
		c.must(k8sClient.Create(context.Background(), c.kc))
		c.reconcile()
		// The admin Secret is the operator's own, and the server reads it too. A
		// spec that names another gets none.
		if _, made := c.children()[adminChild]; made {
			objects = append(objects, referencedObject{name: c.kc.Name + "-initial-admin", referenced: true})
		}

		target := hegel.Draw(ht, hegel.SampledFrom(append(objects, bystanders...)))
		before := c.children()["statefulset"].(*appsv1.StatefulSet)
		if slices.ContainsFunc(absent, target.is) {
			c.createObjects([]referencedObject{target})
		} else {
			c.mutate(target)
		}
		c.reconcile()
		after := c.children()["statefulset"].(*appsv1.StatefulSet)

		// The other annotations can change for their own reasons.
		hashes := func(sts *appsv1.StatefulSet) [2]string {
			annotations := sts.Spec.Template.Annotations
			return [2]string{annotations[secretHashAnnotation], annotations[configMapHashAnnotation]}
		}
		changed := hashes(before) != hashes(after)
		if changed != target.referenced {
			ht.Fatalf("referenced: %t, pod template hashes changed: %t\nbefore %v\nafter  %v",
				target.referenced, changed, before.Spec.Template.Annotations, after.Spec.Template.Annotations)
		}
		if !target.referenced && before.ResourceVersion != after.ResourceVersion {
			ht.Fatal("an unreferenced object changed the StatefulSet")
		}
	}, hegel.WithTestCases(cases))
}

// Property 4: while the pause annotation is "true", in any case of letters as
// in the official operator, spec changes leave the
// children unchanged. After unpausing, the operator settles on the desired
// state: the one a first pass over the final spec creates. A change of the image
// or the cache file takes at least two passes, one to stop and one to start.
func TestPropertyPause(t *testing.T) {
	t.Parallel()
	namespace := testNamespace(t)
	hegel.Test(t, func(ht *hegel.T) {
		c := newCluster(ht, namespace)
		defer c.end()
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
		pause := drawName(ht, trueValue, "True", "TRUE")
		c.change(func(kc *v2beta1.Keycloak) { kc.Annotations = map[string]string{v2beta1.PauseAnnotation: pause} })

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
		cacheChanged := (spec.Cache == nil) != (c.kc.Spec.Cache == nil)
		if image != running.Image || cacheChanged {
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
		} else if cacheChanged {
			wantStatus, wantReason = metav1.ConditionTrue, "Cache settings changed"
		} else if hashed(c.kc.Spec) != hashed(spec) {
			wantStatus, wantReason = metav1.ConditionFalse, "Image unchanged."
		}
		checkRecreateUsed(ht, c.kc, wantStatus, wantReason)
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

// checkRecreateUsed compares the RecreateUpdateUsed condition of the status.
func checkRecreateUsed(ht *hegel.T, kc *v2beta1.Keycloak, want metav1.ConditionStatus, wantReason string) {
	for _, cond := range kc.Status.Conditions {
		if cond.Type != v2beta1.ConditionRecreateUpdateUsed {
			continue
		}
		reason := ""
		if cond.Message != nil {
			reason = *cond.Message
		}
		if cond.Status != want || reason != wantReason {
			ht.Fatalf("RecreateUpdateUsed %s %q, want %s %q", cond.Status, reason, want, wantReason)
		}
	}
}

// keycloakMachine is suite C of the plan. Its fields are the model: what the
// user asked for, and what the operator last acted on.
type keycloakMachine struct {
	c *cluster

	created, paused bool
	instances       int32
	hostname        string
	image           string
	// password is "" while the database Secret is missing.
	password string
	// seen is the model when the operator last reconciled unpaused.
	seen struct {
		instances int32
		hostname  string
		password  string
		image     string
	}
	// hashes holds the pod template hash seen for each password.
	hashes map[string]string
	admin  string
	frozen map[string]string

	// The realm import: whether it was asked for, what the StatefulSet
	// controller last reported and of which generation, and the Job once made.
	imported   *v2beta1.KeycloakRealmImport
	ready      int32
	reportedAt int64
	job        string
}

func (m *keycloakMachine) RuleImportRealm(ht hegel.TestCase) {
	ht.Assume(m.imported == nil)
	m.imported = newImport(m.c.kc.Namespace, m.c.kc.Name, `{"realm":"r"}`)
	m.imported.Name = m.c.kc.Name + "-import"
	m.c.must(k8sClient.Create(context.Background(), m.imported))
}

func (m *keycloakMachine) RuleReport(ht hegel.TestCase) {
	ht.Assume(m.created)
	sts := &appsv1.StatefulSet{}
	// A paused Keycloak may not have one.
	ht.Assume(k8sClient.Get(context.Background(), m.c.key(m.c.kc.Name), sts) == nil)
	m.ready = hegel.Draw(ht, hegel.Integers[int32](0, 2))
	m.reportedAt = sts.Generation
	m.c.report(m.ready, "a")
	// Writing the status is a new version, which is no change of the operator's.
	m.frozen = versions(m.c.children())
}

// importRealm runs a pass of the import and compares its Job with the model: it
// is created when the server first has a ready replica and is asked to run, and
// never changes.
func (m *keycloakMachine) importRealm(ht hegel.TestCase) {
	if m.imported == nil {
		return
	}
	m.c.must(reconcileImport(m.imported))
	sts := &appsv1.StatefulSet{}
	found := k8sClient.Get(context.Background(), m.c.key(m.c.kc.Name), sts) == nil
	due := found && m.ready > 0 && m.reportedAt == sts.Generation && *sts.Spec.Replicas > 0 &&
		// While paused the StatefulSet does not follow a new hostname or image.
		m.hostname == m.seen.hostname && m.image == m.seen.image

	job := &batchv1.Job{}
	err := k8sClient.Get(context.Background(), m.c.key(m.imported.Name), job)
	m.c.must(client.IgnoreNotFound(err))
	switch {
	case m.job != "" && job.ResourceVersion != m.job:
		ht.Errorf("the import Job changed or is gone")
	case m.job == "" && (err == nil) != due:
		ht.Errorf("Job there: %v, due: %v", err == nil, due)
	case m.job == "" && due && !slices.Contains(job.Spec.Template.Spec.Containers[0].Env,
		corev1.EnvVar{Name: "KC_HOSTNAME", Value: m.seen.hostname}):
		ht.Errorf("the Job does not have the server's hostname %s", m.seen.hostname)
	}
	m.job = job.ResourceVersion
}

func (m *keycloakMachine) RuleCreate(ht hegel.TestCase) {
	ht.Assume(!m.created)
	m.c.kc.Spec = v2beta1.KeycloakSpec{
		Instances: new(m.instances),
		Image:     new(m.image),
		Hostname:  &v2beta1.HostnameSpec{Hostname: new(m.hostname)},
		DB: &v2beta1.DatabaseSpec{Vendor: new("postgres"), PasswordSecret: &corev1.SecretKeySelector{
			Name: m.c.prefix + "db", Key: corev1.BasicAuthPasswordKey,
		}},
	}
	if m.paused {
		m.c.kc.Annotations = map[string]string{v2beta1.PauseAnnotation: trueValue}
	}
	m.c.must(k8sClient.Create(context.Background(), m.c.kc))
	m.created = true
}

func (m *keycloakMachine) RuleRotateDBSecret(ht hegel.TestCase) {
	if m.password == "" {
		// The same keys as before, so that one password reads as one content.
		m.c.createObjects([]referencedObject{{name: m.c.prefix + "db"}})
	}
	m.password = hegel.Draw(ht, hegel.SampledFrom([]string{firstPassword, "second", "third"}))
	secret := &corev1.Secret{}
	m.c.must(k8sClient.Get(context.Background(), m.c.key(m.c.prefix+"db"), secret))
	secret.Data[corev1.BasicAuthPasswordKey] = []byte(m.password)
	m.c.must(k8sClient.Update(context.Background(), secret))
}

func (m *keycloakMachine) RuleDeleteDBSecret(ht hegel.TestCase) {
	ht.Assume(m.password != "")
	m.password = ""
	m.c.must(k8sClient.Delete(context.Background(),
		&corev1.Secret{Name: m.c.prefix + "db", Namespace: m.c.kc.Namespace}))
}

func (m *keycloakMachine) RuleChangeImage(ht hegel.TestCase) {
	ht.Assume(m.created)
	m.image = hegel.Draw(ht, hegel.SampledFrom([]string{imageOne, imageTwo}))
	m.c.change(func(kc *v2beta1.Keycloak) { kc.Spec.Image = new(m.image) })
}

// RuleStopped plays the StatefulSet controller once no pod is left.
func (m *keycloakMachine) RuleStopped(ht hegel.TestCase) {
	_, made := m.c.children()["statefulset"]
	// Its write would read as a change made while paused.
	ht.Assume(made && !m.paused)
	m.c.report(0, "a")
	m.ready = 0
}

func (m *keycloakMachine) RuleFailingPass(ht hegel.TestCase) {
	ht.Assume(m.created)
	m.c.ht = ht
	// An edit first: after the invariant's pass there is nothing left to do.
	switch hegel.Draw(ht, hegel.SampledFrom([]string{"scale", "hostname", imageEdit, secretEdit})) {
	case "scale":
		m.RuleScale(ht)
	case "hostname":
		m.RuleMutateHostname(ht)
	case imageEdit:
		m.RuleChangeImage(ht)
	case secretEdit:
		m.RuleRotateDBSecret(ht)
	}
	m.c.failingPass()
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

// stateBeforePass returns the image the StatefulSet has, and whether it asks
// for no pod and reports none.
func (m *keycloakMachine) stateBeforePass() (image string, stopped bool) {
	before, made := m.c.children()["statefulset"].(*appsv1.StatefulSet)
	if !made {
		return "", false
	}
	return before.Spec.Template.Spec.Containers[0].Image, *before.Spec.Replicas == 0 &&
		before.Status.ObservedGeneration == before.Generation && before.Status.Replicas == 0
}

// InvariantModel reconciles after each rule and compares the cluster with the
// model.
func (m *keycloakMachine) InvariantModel(ht hegel.TestCase) {
	if !m.created {
		m.importRealm(ht)
		return
	}
	image, stopped := m.stateBeforePass()
	m.c.reconcile()
	defer m.importRealm(ht)
	children := m.c.children()
	if m.paused {
		if diff := cmp.Diff(m.frozen, versions(children), cmpopts.EquateEmpty()); diff != "" {
			ht.Errorf("changed while paused (-before +now):\n%s", diff)
		}
		return
	}
	m.seen.instances, m.seen.hostname, m.seen.password = m.instances, m.hostname, m.password
	m.seen.image = m.image
	m.frozen = versions(children)

	sts := children["statefulset"].(*appsv1.StatefulSet)
	// A new image waits until the old pods are reported gone.
	want, replicas := m.image, m.seen.instances
	if image != "" && image != m.image && !stopped {
		want, replicas = image, 0
	}
	if got := sts.Spec.Template.Spec.Containers[0].Image; got != want {
		ht.Errorf("image %s, want %s", got, want)
	}
	if got := *sts.Spec.Replicas; got != replicas {
		ht.Errorf("%d replicas, want %d of %d asked for", got, replicas, m.seen.instances)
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
		defer c.end()
		m := &keycloakMachine{c: c, instances: 1, hostname: "a.example.com", image: imageOne,
			password: firstPassword, hashes: map[string]string{}}
		c.createObjects([]referencedObject{{name: c.prefix + "db"}})
		// Every step reconciles, in the invariant; without the option Hegel
		// checks it only now and then.
		hegel.RunStateful(ht, m, hegel.WithStatefulStepCount(10), hegel.WithAlwaysCheckInvariants("InvariantModel"))
	}, hegel.WithTestCases(cases))
}

// The settings servers must share to run beside each other.
const (
	cacheFile  = "cache-file"
	stackValue = "stack-value"
	imageOne   = "registry.example.com/keycloak:one"
	imageTwo   = "registry.example.com/keycloak:two"

	// The objects a server can read, by the name of each in the model. The
	// Secret and a ConfigMap are both named stack.
	fieldObject    = "field-file"
	templateObject = "template-file"
	secretObject   = "secret-stack"
	stackObject    = "stack"
	envFromObject  = "stack-env"
	sealedObject   = "template-secret"
	variableObject = "variable"

	stackVar    = "KC_CACHE_STACK"
	stackOption = "cache-stack"
	stackName   = "STACK"
	stackRef    = "$(STACK)"
	udp         = "udp"
	// The pod template's own volume.
	ownVolume = "own"
	// Keeps a deleted pod until the test lets it go.
	terminating = "test.example.com/terminating"
)

// The ways the cache-stack option can be set.
var stacks = []string{noStack, optionStack, secretStack, envStack, envRefStack, envFromStack,
	expandStackA, expandStackB, chainStack, broughtStack}

// What a user may set, by the part of the spec it goes into.
type wanted struct {
	image string
	// file is where the cache file comes from: nowhere, spec.cache, or a volume
	// of the pod template.
	file string
	// stack is how the cache-stack option is set.
	stack     string
	instances int32
}

const (
	noFile       = ""
	fieldFile    = "spec.cache"
	templateFile = "template volume"
	secretFile   = "template volume from a Secret"

	noStack      = ""
	optionStack  = "option"
	secretStack  = "option from a Secret"
	envStack     = "template env"
	envRefStack  = "template env from a ConfigMap"
	envFromStack = "template envFrom"
	expandStackA = "template env through another variable, a"
	expandStackB = "template env through another variable, b"
	chainStack   = "template env through two variables from a Secret"
	// Refers to a variable that envFrom brought.
	broughtStack = "template env through a variable from envFrom"
)

// mixMachine plays the user, the operator and, as envtest runs none, the
// StatefulSet controller.
type mixMachine struct {
	c    *cluster
	want wanted
	// content is what the Secrets and ConfigMaps hold, by object.
	content map[string]string
	// seen is what the operator last acted on, which the StatefulSet asks for.
	seen wanted
	// seenContent is the content it acted on.
	seenContent map[string]string
	// unseen is set by an edit of an object until the next pass. A pod created
	// in between gets the new content, which no operator can prevent.
	unseen bool
	pods   map[string]podSettings
	// ending holds the pods that are deleted and still there.
	ending map[string]bool
	made   int
}

// podSettings is what a pod started with.
type podSettings struct {
	image, file, stack string
	// template is the pod template it was made from, for rolling updates.
	template string
}

func (m *mixMachine) object(name string) string { return m.c.prefix + name }

func (m *mixMachine) spec() v2beta1.KeycloakSpec {
	spec := v2beta1.KeycloakSpec{Instances: new(m.want.instances), Image: new(m.want.image)}
	server := corev1.Container{}
	var pod corev1.PodSpec
	switch m.want.file {
	case fieldFile:
		spec.Cache = &v2beta1.CacheSpec{ConfigMapFile: &corev1.ConfigMapKeySelector{Name: m.object(fieldObject), Key: cacheFile}}
	case templateFile:
		spec.AdditionalOptions = append(spec.AdditionalOptions, v2beta1.ValueOrSecret{Name: "cache-config-file", Value: new("own/" + cacheFile)})
		pod.Volumes = []corev1.Volume{{Name: ownVolume, ConfigMap: &corev1.ConfigMapVolumeSource{Name: m.object(templateObject)}}}
		server.VolumeMounts = []corev1.VolumeMount{{Name: ownVolume, MountPath: "/opt/keycloak/conf/own/"}}
	case secretFile:
		spec.AdditionalOptions = append(spec.AdditionalOptions, v2beta1.ValueOrSecret{Name: "cache-config-file", Value: new("own/" + cacheFile)})
		pod.Volumes = []corev1.Volume{{Name: ownVolume, Secret: &corev1.SecretVolumeSource{SecretName: m.object(sealedObject)}}}
		server.VolumeMounts = []corev1.VolumeMount{{Name: ownVolume, MountPath: "/opt/keycloak/conf/own"}}
	}
	switch m.want.stack {
	case optionStack:
		spec.AdditionalOptions = append(spec.AdditionalOptions, v2beta1.ValueOrSecret{Name: stackOption, Value: new("tcp")})
	case secretStack:
		spec.AdditionalOptions = append(spec.AdditionalOptions, v2beta1.ValueOrSecret{Name: stackOption,
			Secret: &corev1.SecretKeySelector{Name: m.object(stackObject), Key: stackValue}})
	case envStack:
		server.Env = []corev1.EnvVar{{Name: stackVar, Value: udp}}
	case expandStackA, expandStackB:
		server.Env = []corev1.EnvVar{{Name: stackName, Value: m.want.stack}, {Name: stackVar, Value: stackRef}}
	case chainStack:
		server.Env = []corev1.EnvVar{
			{Name: stackName, ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{Name: m.object(stackObject), Key: stackValue}}},
			{Name: "MIDDLE", Value: stackRef},
			{Name: stackVar, Value: "$(MIDDLE)"},
		}
	case broughtStack:
		server.EnvFrom = []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{Name: m.object(envFromObject)}}}
		server.Env = []corev1.EnvVar{{Name: stackVar, Value: stackRef}}
	case envRefStack:
		server.Env = []corev1.EnvVar{{Name: stackVar, ValueFrom: &corev1.EnvVarSource{
			ConfigMapKeyRef: &corev1.ConfigMapKeySelector{Name: m.object(stackObject), Key: stackValue}}}}
	case envFromStack:
		server.EnvFrom = []corev1.EnvFromSource{{Prefix: "KC_CACHE_", ConfigMapRef: &corev1.ConfigMapEnvSource{
			Name: m.object(envFromObject)}}}
	}
	pod.Containers = []corev1.Container{server}
	spec.Unsupported = &v2beta1.UnsupportedSpec{PodTemplate: &corev1.PodTemplateSpec{Spec: pod}}
	return spec
}

// settings returns what a server started for w reads.
func settings(w wanted, content map[string]string) podSettings {
	s := podSettings{image: w.image}
	switch w.file {
	case fieldFile:
		s.file = content[fieldObject]
	case templateFile:
		s.file = content[templateObject]
	case secretFile:
		s.file = content[sealedObject]
	}
	switch w.stack {
	case optionStack:
		s.stack = "tcp"
	case envStack:
		s.stack = udp
	case expandStackA, expandStackB:
		s.stack = w.stack
	case secretStack, chainStack:
		s.stack = content[secretObject]
	case envRefStack:
		s.stack = content[stackObject]
	case envFromStack, broughtStack:
		s.stack = content[envFromObject]
	}
	return s
}

func (m *mixMachine) statefulSet() *appsv1.StatefulSet {
	sts := &appsv1.StatefulSet{}
	err := k8sClient.Get(context.Background(), m.c.key(m.c.kc.Name), sts)
	if apierrors.IsNotFound(err) {
		return nil
	}
	m.c.must(err)
	return sts
}

func (m *mixMachine) RuleChange(ht hegel.TestCase) {
	switch hegel.Draw(ht, hegel.SampledFrom([]string{imageEdit, "file", stackObject, "instances"})) {
	case imageEdit:
		m.want.image = hegel.Draw(ht, hegel.SampledFrom([]string{imageOne, imageTwo}))
	case "file":
		m.want.file = hegel.Draw(ht, hegel.SampledFrom([]string{noFile, fieldFile, templateFile, secretFile}))
	case stackObject:
		m.want.stack = hegel.Draw(ht, hegel.SampledFrom(stacks))
	case "instances":
		m.want.instances = hegel.Draw(ht, hegel.Integers[int32](0, 3))
	}
	m.c.change(func(kc *v2beta1.Keycloak) { kc.Spec = m.spec() })
}

// RuleEditContent changes an object the server reads, or is about to. An edit
// of another one changes nothing that could mix.
func (m *mixMachine) RuleEditContent(ht hegel.TestCase) {
	var used []string
	// What runs and what is asked for differ while a change is pending.
	for _, w := range []wanted{m.seen, m.want} {
		if name := map[string]string{fieldFile: fieldObject, templateFile: templateObject, secretFile: sealedObject}[w.file]; name != "" {
			used = append(used, name)
		}
		if name := map[string]string{secretStack: secretObject, chainStack: secretObject,
			envRefStack: stackObject, envFromStack: envFromObject, broughtStack: envFromObject}[w.stack]; name != "" {
			used = append(used, name)
		}
	}
	// The variable another one refers to is part of the spec.
	other, expands := map[string]string{expandStackA: expandStackB, expandStackB: expandStackA}[m.want.stack]
	if expands {
		used = append(used, variableObject)
	}
	ht.Assume(len(used) > 0)
	name := hegel.Draw(ht, hegel.SampledFrom(used))
	if name == variableObject {
		m.want.stack = other
		m.c.change(func(kc *v2beta1.Keycloak) { kc.Spec = m.spec() })
		return
	}
	m.content[name] = map[string]string{"a": "b", "b": "a"}[m.content[name]]
	m.write(name, false)
	m.unseen = true
}

// write stores the content of one of the objects, creating it if asked to.
func (m *mixMachine) write(name string, create bool) {
	value := m.content[name]
	meta := metav1.ObjectMeta{Namespace: m.c.kc.Namespace}
	var obj client.Object
	switch name {
	case sealedObject:
		meta.Name = m.object(name)
		obj = &corev1.Secret{ObjectMeta: meta, Data: map[string][]byte{cacheFile: []byte(value)}}
	case secretObject:
		meta.Name = m.object(stackObject)
		obj = &corev1.Secret{ObjectMeta: meta, Data: map[string][]byte{stackValue: []byte(value)}}
	case stackObject:
		meta.Name = m.object(stackObject)
		obj = &corev1.ConfigMap{ObjectMeta: meta, Data: map[string]string{stackValue: value}}
	case envFromObject:
		meta.Name = m.object(name)
		obj = &corev1.ConfigMap{ObjectMeta: meta, Data: map[string]string{stackName: value}}
	default:
		meta.Name = m.object(name)
		obj = &corev1.ConfigMap{ObjectMeta: meta, Data: map[string]string{cacheFile: value}}
	}
	if create {
		m.c.must(k8sClient.Create(context.Background(), obj))
		return
	}
	m.c.must(k8sClient.Update(context.Background(), obj))
}

func (m *mixMachine) RuleReconcile(_ hegel.TestCase) {
	paused := m.c.kc.Annotations[v2beta1.PauseAnnotation] != ""
	m.c.reconcile()
	if !paused {
		m.seen, m.seenContent, m.unseen = m.want, maps.Clone(m.content), false
	}
}

// RuleFailingReconcile is a change and a pass over it cut short. What the pass
// wrote before stays.
func (m *mixMachine) RuleFailingReconcile(ht hegel.TestCase) {
	m.RuleChange(ht)
	paused := m.c.kc.Annotations[v2beta1.PauseAnnotation] != ""
	m.c.ht = ht
	if f := m.c.failingPass(); f.applied && !paused {
		m.seen, m.seenContent, m.unseen = m.want, maps.Clone(m.content), false
	}
}

func (m *mixMachine) RulePauseOrUnpause(_ hegel.TestCase) {
	m.c.change(func(kc *v2beta1.Keycloak) {
		if kc.Annotations[v2beta1.PauseAnnotation] != "" {
			kc.Annotations = nil
			return
		}
		kc.Annotations = map[string]string{v2beta1.PauseAnnotation: trueValue}
	})
}

// RulePodStep is one act of the StatefulSet controller: it removes a pod too
// many, starts one that is missing, or replaces one of an older template.
func (m *mixMachine) RulePodStep(ht hegel.TestCase) {
	sts := m.statefulSet()
	ht.Assume(sts != nil)
	b, err := json.Marshal(sts.Spec.Template)
	m.c.must(err)
	template := string(b)

	names := slices.Sorted(maps.Keys(m.pods))
	// Those not on their way out already.
	running := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return m.ending[n] })
	stale := slices.IndexFunc(running, func(n string) bool { return m.pods[n].template != template })
	switch {
	case len(names) > int(*sts.Spec.Replicas):
		ht.Assume(len(running) > 0)
		m.deletePod(hegel.Draw(ht, hegel.SampledFrom(running)))
	case len(names) < int(*sts.Spec.Replicas):
		ht.Assume(!m.unseen)
		m.made++
		name := fmt.Sprintf("%s-%d", m.c.kc.Name, m.made)
		m.c.must(k8sClient.Create(context.Background(), &corev1.Pod{
			Name: name, Namespace: m.c.kc.Namespace, Labels: sts.Spec.Template.Labels, Annotations: sts.Spec.Template.Annotations,
			Finalizers: []string{terminating},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "server", Image: sts.Spec.Template.Spec.Containers[0].Image}}},
		}))
		s := settings(m.seen, m.seenContent)
		s.image, s.template = sts.Spec.Template.Spec.Containers[0].Image, template
		m.pods[name] = s
	case stale >= 0:
		m.deletePod(running[stale])
	}
}

// RulePodGone ends a pod: one on its way out finishes, and another goes at
// once, as with the loss of its node.
func (m *mixMachine) RulePodGone(ht hegel.TestCase) {
	ht.Assume(len(m.pods) > 0)
	m.endPod(hegel.Draw(ht, hegel.SampledFrom(slices.Sorted(maps.Keys(m.pods)))))
}

// deletePod asks a pod to stop. It is listed, and serves, until it is gone.
func (m *mixMachine) deletePod(name string) {
	m.c.must(k8sClient.Delete(context.Background(), &corev1.Pod{Name: name, Namespace: m.c.kc.Namespace},
		client.GracePeriodSeconds(0)))
	m.ending[name] = true
}

func (m *mixMachine) endPod(name string) {
	if !m.ending[name] {
		m.deletePod(name)
	}
	pod := &corev1.Pod{}
	m.c.must(k8sClient.Get(context.Background(), m.c.key(name), pod))
	pod.Finalizers = nil
	m.c.must(k8sClient.Update(context.Background(), pod))
	delete(m.pods, name)
	delete(m.ending, name)
}

// RuleReport writes the StatefulSet's status. Between two, it is out of date.
func (m *mixMachine) RuleReport(ht hegel.TestCase) {
	ht.Assume(m.statefulSet() != nil)
	m.c.report(int32(len(m.pods)), "a")
}

// RuleDeleteStatefulSet deletes it. The pods are left, or with a cascade are
// asked to stop and take their time.
func (m *mixMachine) RuleDeleteStatefulSet(ht hegel.TestCase) {
	sts := m.statefulSet()
	ht.Assume(sts != nil)
	m.c.must(k8sClient.Delete(context.Background(), sts))
	if hegel.Draw(ht, hegel.Booleans()) {
		for _, name := range slices.Sorted(maps.Keys(m.pods)) {
			if !m.ending[name] {
				m.deletePod(name)
			}
		}
	}
}

// RuleRecreateKeycloak deletes the Keycloak and makes it again. envtest runs no
// garbage collector, so what it owned stays.
func (m *mixMachine) RuleRecreateKeycloak(_ hegel.TestCase) {
	m.c.must(k8sClient.Delete(context.Background(), m.c.kc))
	m.c.kc = &v2beta1.Keycloak{Name: m.c.kc.Name, Namespace: m.c.kc.Namespace, Spec: m.spec()}
	m.c.must(k8sClient.Create(context.Background(), m.c.kc))
}

func (m *mixMachine) InvariantOneSetting(ht hegel.TestCase) {
	var first *podSettings
	for _, pod := range m.pods {
		pod.template = ""
		if first == nil {
			first = &pod
		} else if pod != *first {
			ht.Errorf("pods of %+v and %+v run together", *first, pod)
		}
	}
}

// settle runs operator and controller until the server is what was asked for.
func (m *mixMachine) settle(ht *hegel.T) {
	m.c.change(func(kc *v2beta1.Keycloak) { kc.Annotations = nil })
	want := settings(m.want, m.content)
	settled := func() bool {
		if len(m.pods) != int(m.want.instances) {
			return false
		}
		for _, pod := range m.pods {
			if pod.template = ""; pod != want {
				return false
			}
		}
		return true
	}
	// One act of the controller between two passes, so that the operator also
	// sees old pods on their way out.
	for range 30 {
		m.RuleReconcile(ht)
		sts := m.statefulSet()
		b, err := json.Marshal(sts.Spec.Template)
		m.c.must(err)
		done := len(m.ending) == 0 && len(m.pods) == int(*sts.Spec.Replicas)
		for _, pod := range m.pods {
			done = done && pod.template == string(b)
		}
		if len(m.ending) > 0 {
			// The pass above saw it on its way out.
			m.endPod(slices.Sorted(maps.Keys(m.ending))[0])
		} else if !done {
			m.RulePodStep(ht)
			m.InvariantOneSetting(ht)
		} else if settled() {
			return
		}
		m.RuleReport(ht)
	}
	ht.Fatalf("pods %+v, asked for %d of %+v", slices.Collect(maps.Values(m.pods)), m.want.instances, want)
}

// Plan step 4: no order of events runs pods of two images or two cache settings
// together.
func TestPropertyNoMixedPods(t *testing.T) {
	t.Parallel()
	namespace := testNamespace(t)
	hegel.Test(t, func(ht *hegel.T) {
		c := newCluster(ht, namespace)
		defer c.end()
		m := &mixMachine{c: c, want: wanted{image: imageOne, instances: 2}, pods: map[string]podSettings{}, ending: map[string]bool{},
			content: map[string]string{fieldObject: "a", templateObject: "a", sealedObject: "a", secretObject: "a", envFromObject: "a"}}
		for name := range m.content {
			m.write(name, true)
		}
		// The ConfigMap that shares its name with the Secret.
		m.content[stackObject] = "a"
		m.write(stackObject, true)
		m.want.file = hegel.Draw(ht, hegel.SampledFrom([]string{noFile, fieldFile, templateFile, secretFile}))
		m.want.stack = hegel.Draw(ht, hegel.SampledFrom(stacks))
		c.kc.Spec = m.spec()
		c.must(k8sClient.Create(context.Background(), c.kc))
		// Every case starts from a running server.
		m.RuleReconcile(ht)
		for range m.want.instances {
			m.RulePodStep(ht)
		}
		m.RuleReport(ht)

		hegel.RunStateful(ht, m, hegel.WithStatefulStepCount(15), hegel.WithAlwaysCheckInvariants("InvariantOneSetting"))
		m.settle(ht)
	}, hegel.WithTestCases(cases))
}
