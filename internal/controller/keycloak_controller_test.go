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

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
	"github.com/wojciech12/gopher-key-operator/internal/builders"
)

var namespaces atomic.Int64

// newNamespace returns a namespace no other test writes to.
func newNamespace() (string, error) {
	name := "test-" + strconv.FormatInt(namespaces.Add(1), 10)
	return name, k8sClient.Create(context.Background(), &corev1.Namespace{Name: name})
}

func reconcileKeycloak(r *KeycloakReconciler, kc *v2beta1.Keycloak) (ctrl.Result, error) {
	return r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(kc)})
}

func newReconciler() *KeycloakReconciler {
	return &KeycloakReconciler{Client: k8sClient, Scheme: scheme.Scheme}
}

// sample is the Keycloak of config/samples.
func sample(namespace string) *v2beta1.Keycloak {
	manifest, err := os.ReadFile(filepath.Join("..", "..", "config", "samples", "v2beta1_keycloak.yaml"))
	Expect(err).NotTo(HaveOccurred())
	kc := &v2beta1.Keycloak{}
	Expect(yaml.UnmarshalStrict(manifest, kc)).To(Succeed())
	kc.Namespace = namespace
	return kc
}

// unreadableSecrets refuses every read of a Secret, as a Role without the right
// does.
type unreadableSecrets struct{ client.Client }

func (c unreadableSecrets) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*corev1.Secret); ok {
		return apierrors.NewForbidden(corev1.Resource("secrets"), key.Name, errors.New("refused by the test"))
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

// withoutEvents is a client that may not list Events.
type withoutEvents struct{ client.Client }

func (c withoutEvents) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*corev1.EventList); ok {
		return errors.New("refused")
	}
	return c.Client.List(ctx, list, opts...)
}

// Each of these intents is from step 3 of the implementation plan.
var _ = Describe("Keycloak Controller", func() {
	ctx := context.Background()
	var (
		namespace string
		kc        *v2beta1.Keycloak
		r         *KeycloakReconciler
	)

	key := func(name string) client.ObjectKey { return client.ObjectKey{Namespace: namespace, Name: name} }
	get := func(name string, obj client.Object) error { return k8sClient.Get(ctx, key(name), obj) }
	pass := func() {
		_, err := reconcileKeycloak(r, kc)
		ExpectWithOffset(1, err).NotTo(HaveOccurred())
		ExpectWithOffset(1, k8sClient.Get(ctx, client.ObjectKeyFromObject(kc), kc)).To(Succeed())
	}
	update := func(change func()) {
		change()
		Expect(k8sClient.Update(ctx, kc)).To(Succeed())
	}
	condition := func(kind string) v2beta1.KeycloakCondition {
		for _, c := range kc.Status.Conditions {
			if c.Type == kind {
				return c
			}
		}
		Fail("no condition " + kind)
		return v2beta1.KeycloakCondition{}
	}
	secret := func(name string, data map[string]string) {
		Expect(k8sClient.Create(ctx, &corev1.Secret{Name: name, Namespace: namespace, StringData: data})).To(Succeed())
	}

	// play reports what the StatefulSet controller would: envtest runs none.
	play := func(sts *appsv1.StatefulSet, observed int64, pods, ready int32) {
		Expect(get("keycloak-sample", sts)).To(Succeed())
		sts.Status = appsv1.StatefulSetStatus{ObservedGeneration: observed, Replicas: pods, ReadyReplicas: ready}
		Expect(k8sClient.Status().Update(ctx, sts)).To(Succeed())
	}

	BeforeEach(func() {
		var err error
		namespace, err = newNamespace()
		Expect(err).NotTo(HaveOccurred())
		kc = sample(namespace)
		r = newReconciler()
		Expect(k8sClient.Create(ctx, kc)).To(Succeed())
	})

	It("owns every object it creates", func() {
		pass()
		for name, obj := range map[string]client.Object{
			"keycloak-sample":                   &appsv1.StatefulSet{},
			"keycloak-sample-service":           &corev1.Service{},
			"keycloak-sample-discovery":         &corev1.Service{},
			"keycloak-sample-ingress":           &networkingv1.Ingress{},
			"keycloak-sample-network-policy":    &networkingv1.NetworkPolicy{},
			"keycloak-sample-disruption-budget": &policyv1.PodDisruptionBudget{},
			"keycloak-sample-initial-admin":     &corev1.Secret{},
			"keycloak-sample-secret-hash-key":   &corev1.Secret{},
		} {
			Expect(get(name, obj)).To(Succeed(), name)
			Expect(metav1.IsControlledBy(obj, kc)).To(BeTrue(), name)
		}
	})

	It("creates the Ingress when the switch is not set, and deletes it when off", func() {
		Expect(kc.Spec.Ingress).To(BeNil())
		pass()
		Expect(get("keycloak-sample-ingress", &networkingv1.Ingress{})).To(Succeed())

		update(func() { kc.Spec.Ingress = &v2beta1.IngressSpec{Enabled: new(false)} })
		pass()
		Expect(apierrors.IsNotFound(get("keycloak-sample-ingress", &networkingv1.Ingress{}))).To(BeTrue())
	})

	It("creates the NetworkPolicy when the switch is not set, and deletes it when off", func() {
		Expect(kc.Spec.NetworkPolicy).To(BeNil())
		pass()
		Expect(get("keycloak-sample-network-policy", &networkingv1.NetworkPolicy{})).To(Succeed())

		update(func() { kc.Spec.NetworkPolicy = &v2beta1.NetworkPolicySpec{Enabled: new(false)} })
		pass()
		Expect(apierrors.IsNotFound(get("keycloak-sample-network-policy", &networkingv1.NetworkPolicy{}))).To(BeTrue())
	})

	It("lets one server at a time be evicted, and a broken one always", func() {
		pass()
		budget := &policyv1.PodDisruptionBudget{}
		Expect(get("keycloak-sample-disruption-budget", budget)).To(Succeed())
		sts := &appsv1.StatefulSet{}
		Expect(get("keycloak-sample", sts)).To(Succeed())
		Expect(budget.Spec).To(Equal(policyv1.PodDisruptionBudgetSpec{
			MaxUnavailable:             new(intstr.FromInt32(1)),
			Selector:                   sts.Spec.Selector,
			UnhealthyPodEvictionPolicy: new(policyv1.AlwaysAllow),
		}))
	})

	It("puts its disruption budget back after an edit to minAvailable", func() {
		pass()
		budget := &policyv1.PodDisruptionBudget{}
		Expect(get("keycloak-sample-disruption-budget", budget)).To(Succeed())
		update := budget.DeepCopy()
		update.Spec.MaxUnavailable, update.Spec.MinAvailable = nil, new(intstr.FromInt32(1))
		Expect(k8sClient.Update(ctx, update)).To(Succeed())

		pass()
		Expect(get("keycloak-sample-disruption-budget", budget)).To(Succeed())
		Expect(budget.Spec.MinAvailable).To(BeNil())
		Expect(budget.Spec.MaxUnavailable).To(Equal(new(intstr.FromInt32(1))))
	})

	// Kubernetes refuses every eviction of a pod that two budgets cover.
	It("makes no disruption budget while someone else's covers a server", func() {
		theirs := func(name string, selector map[string]string) *policyv1.PodDisruptionBudget {
			budget := &policyv1.PodDisruptionBudget{Name: name, Namespace: namespace,
				Spec: policyv1.PodDisruptionBudgetSpec{MinAvailable: new(intstr.FromInt32(1)),
					Selector: &metav1.LabelSelector{MatchLabels: selector}}}
			Expect(k8sClient.Create(ctx, budget)).To(Succeed())
			return budget
		}
		ours := func() error { return get("keycloak-sample-disruption-budget", &policyv1.PodDisruptionBudget{}) }
		theirs("other-pods", map[string]string{"tier": "frontend"})
		pass()
		Expect(ours()).To(Succeed())

		// It covers the pods of the template, and replaces ours.
		all := theirs("all-keycloaks", map[string]string{managedByLabel: builders.InstanceLabels(kc)[managedByLabel]})
		pass()
		Expect(apierrors.IsNotFound(ours())).To(BeTrue())
		Expect(get("all-keycloaks", all)).To(Succeed())
		Expect(k8sClient.Delete(ctx, all)).To(Succeed())
		pass()
		Expect(ours()).To(Succeed())

		// A pod carries labels that its template does not.
		const podName, first = "statefulset.kubernetes.io/pod-name", "keycloak-sample-0"
		theirs("first-server", map[string]string{podName: first})
		pass()
		Expect(ours()).To(Succeed())
		labels := builders.InstanceLabels(kc)
		labels[podName] = first
		Expect(k8sClient.Create(ctx, &corev1.Pod{Name: first, Namespace: namespace, Labels: labels,
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "c"}}}})).To(Succeed())
		pass()
		Expect(apierrors.IsNotFound(ours())).To(BeTrue())
	})

	It("leaves a switched-off Ingress that someone else made", func() {
		theirs := &networkingv1.Ingress{
			Name: "keycloak-sample-ingress", Namespace: namespace,
			Spec: networkingv1.IngressSpec{DefaultBackend: &networkingv1.IngressBackend{
				Service: &networkingv1.IngressServiceBackend{Name: "theirs", Port: networkingv1.ServiceBackendPort{Number: 80}},
			}},
		}
		Expect(k8sClient.Create(ctx, theirs)).To(Succeed())
		update(func() { kc.Spec.Ingress = &v2beta1.IngressSpec{Enabled: new(false)} })
		pass()
		Expect(get("keycloak-sample-ingress", &networkingv1.Ingress{})).To(Succeed())
	})

	// A Service that someone else made is neither taken over nor, with the
	// Keycloak, deleted.
	It("leaves a Service that someone else made", func() {
		theirs := &corev1.Service{Name: "theirs", Namespace: namespace,
			Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}}}
		Expect(k8sClient.Create(ctx, theirs)).To(Succeed())
		made := theirs.ResourceVersion
		update(func() { kc.Spec.HTTP.ServiceName = new("theirs") })

		_, err := reconcileKeycloak(r, kc)
		Expect(err).To(MatchError("Service theirs exists and was not made by the operator"))
		Expect(get("theirs", theirs)).To(Succeed())
		Expect(theirs.ResourceVersion).To(Equal(made))
	})

	// The NetworkPolicy closes the servers' ports, so nothing that goes wrong
	// later in a pass may keep it from being written.
	It("makes the NetworkPolicy although a Service name is taken", func() {
		Expect(k8sClient.Create(ctx, &corev1.Service{Name: "taken", Namespace: namespace,
			Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}}})).To(Succeed())
		update(func() { kc.Spec.HTTP.ServiceName = new("taken") })

		_, err := reconcileKeycloak(r, kc)
		Expect(err).To(MatchError(ContainSubstring("Service taken exists")))
		Expect(get("keycloak-sample-network-policy", &networkingv1.NetworkPolicy{})).To(Succeed())
	})

	It("makes the NetworkPolicy although no Secret can be read", func() {
		r.Client = unreadableSecrets{k8sClient}

		_, err := reconcileKeycloak(r, kc)
		Expect(err).To(MatchError(ContainSubstring("could not read Secret")))
		Expect(get("keycloak-sample-network-policy", &networkingv1.NetworkPolicy{})).To(Succeed())
	})

	It("still updates its own Service when spec.http replaces the managed-by label", func() {
		update(func() { kc.Spec.HTTP.Labels = map[string]string{"app.kubernetes.io/managed-by": "mine"} })
		pass()
		update(func() { kc.Spec.HTTP.Labels["app.kubernetes.io/managed-by"] = "ours" })
		pass()
		service := &corev1.Service{}
		Expect(get("keycloak-sample-service", service)).To(Succeed())
		Expect(service.Labels).To(HaveKeyWithValue("app.kubernetes.io/managed-by", "ours"))
	})

	// The plan says a missing Secret is noticed within 60 seconds, after failed
	// passes too.
	It("never backs off a failing pass for longer than a finished one waits", func() {
		limiter := retryLimiter()
		var delay time.Duration
		for range 40 {
			delay = limiter.When(ctrl.Request{})
			Expect(delay).To(BeNumerically("<=", 60*time.Second))
		}
		Expect(delay).To(Equal(60 * time.Second))
	})

	// Plan step 3: Secrets and ConfigMaps are not watched, so a Keycloak is read
	// again after 60 seconds, and sooner while it is not ready.
	It("asks for the next pass in time", func() {
		notReady, err := reconcileKeycloak(r, kc)
		Expect(err).NotTo(HaveOccurred())
		Expect(notReady.RequeueAfter).To(BeNumerically(">", 0))
		Expect(notReady.RequeueAfter).To(BeNumerically("<", 60*time.Second))

		play(&appsv1.StatefulSet{}, 1, 1, 1)
		ready, err := reconcileKeycloak(r, kc)
		Expect(err).NotTo(HaveOccurred())
		Expect(ready.RequeueAfter).To(Equal(60 * time.Second))
	})

	// Plan step 3: a Keycloak on its way out is left to the garbage collector.
	// Making its objects again would keep its servers running.
	It("makes nothing for a Keycloak that is being deleted", func() {
		update(func() { kc.Finalizers = []string{terminating} })
		Expect(k8sClient.Delete(ctx, kc)).To(Succeed())

		next, err := reconcileKeycloak(r, kc)
		Expect(err).NotTo(HaveOccurred())
		Expect(next.RequeueAfter).To(BeZero())
		Expect(apierrors.IsNotFound(get("keycloak-sample", &appsv1.StatefulSet{}))).To(BeTrue())
		Expect(apierrors.IsNotFound(get("keycloak-sample-initial-admin", &corev1.Secret{}))).To(BeTrue())
	})

	// Plan step 3: a Keycloak without an image runs the release the builders are
	// recorded against.
	It("runs the recorded default image when none is named", func() {
		recorded, err := os.ReadFile(filepath.Join("..", "builders", "testdata", "official", "outputs", "01-minimal.yaml"))
		Expect(err).NotTo(HaveOccurred())
		pass()
		sts := &appsv1.StatefulSet{}
		Expect(get("keycloak-sample", sts)).To(Succeed())
		Expect(string(recorded)).To(ContainSubstring(`image: "` + sts.Spec.Template.Spec.Containers[0].Image + `"`))
	})

	// Plan step 3: the admin password is random.
	It("gives every Keycloak its own admin password", func() {
		pass()
		first := &corev1.Secret{}
		Expect(get("keycloak-sample-initial-admin", first)).To(Succeed())
		other := sample(namespace)
		other.Name = "other"
		Expect(k8sClient.Create(ctx, other)).To(Succeed())
		_, err := reconcileKeycloak(r, other)
		Expect(err).NotTo(HaveOccurred())
		second := &corev1.Secret{}
		Expect(get("other-initial-admin", second)).To(Succeed())
		Expect(second.Data["password"]).NotTo(Equal(first.Data["password"]))
	})

	It("creates the admin Secret once and never changes it", func() {
		pass()
		admin := &corev1.Secret{}
		Expect(get("keycloak-sample-initial-admin", admin)).To(Succeed())
		Expect(admin.Type).To(Equal(corev1.SecretTypeBasicAuth))
		Expect(string(admin.Data["username"])).To(Equal("temp-admin"))
		Expect(string(admin.Data["password"])).To(MatchRegexp("^[0-9a-f]{32}$"))

		admin.Data["password"] = []byte("chosen-by-hand")
		Expect(k8sClient.Update(ctx, admin)).To(Succeed())
		edited := admin.ResourceVersion
		pass()
		Expect(get("keycloak-sample-initial-admin", admin)).To(Succeed())
		Expect(admin.ResourceVersion).To(Equal(edited))
	})

	It("creates no admin Secret when another one is named", func() {
		update(func() {
			kc.Spec.BootstrapAdmin = &v2beta1.BootstrapAdminSpec{User: &v2beta1.BootstrapAdminUser{Secret: new("my-admin")}}
		})
		pass()
		Expect(apierrors.IsNotFound(get("keycloak-sample-initial-admin", &corev1.Secret{}))).To(BeTrue())
		Expect(get("keycloak-sample", &appsv1.StatefulSet{})).To(Succeed())
	})

	// Upstream's CVE-2026-136451: who may read pods but no Secrets can run a copy
	// of the Keycloak with a guess of each password, and compare the hashes.
	It("publishes no hash that tells whether a guess of the passwords is right", func() {
		const keyName = "keycloak-sample-secret-hash-key"
		// run runs the same Keycloak with the same weak passwords, and with that
		// key if there is one.
		run := func(key map[string][]byte) (secretHash, cacheHash string, used map[string][]byte) {
			GinkgoHelper()
			var err error
			namespace, err = newNamespace()
			Expect(err).NotTo(HaveOccurred())
			secret("weak-admin", map[string]string{corev1.BasicAuthUsernameKey: "admin", corev1.BasicAuthPasswordKey: "admin"})
			secret("weak-cache", map[string]string{corev1.BasicAuthPasswordKey: "changeme"})
			if key != nil {
				Expect(k8sClient.Create(ctx, &corev1.Secret{Name: keyName, Namespace: namespace, Data: key})).To(Succeed())
			}
			kc = sample(namespace)
			kc.Spec.BootstrapAdmin = &v2beta1.BootstrapAdminSpec{User: &v2beta1.BootstrapAdminUser{Secret: new("weak-admin")}}
			kc.Spec.AdditionalOptions = []v2beta1.ValueOrSecret{{Name: "cache-remote-password",
				Secret: &corev1.SecretKeySelector{Name: "weak-cache", Key: corev1.BasicAuthPasswordKey}}}
			Expect(k8sClient.Create(ctx, kc)).To(Succeed())
			pass()
			sts := &appsv1.StatefulSet{}
			Expect(get("keycloak-sample", sts)).To(Succeed())
			made := &corev1.Secret{}
			Expect(client.IgnoreNotFound(get(keyName, made))).To(Succeed())
			annotations := sts.Spec.Template.Annotations
			return annotations["operator.keycloak.org/watched-secret-hash"], annotations["operator.keycloak.org/cache-hash"], made.Data
		}

		secretHash, cacheHash, key := run(nil)
		guessedSecretHash, guessedCacheHash, _ := run(nil)
		Expect(guessedSecretHash).NotTo(Equal(secretHash))
		Expect(guessedCacheHash).NotTo(Equal(cacheHash))

		// Only the key, which nobody can guess, was between the two.
		guessedSecretHash, guessedCacheHash, _ = run(key)
		Expect(guessedSecretHash).To(Equal(secretHash))
		Expect(guessedCacheHash).To(Equal(cacheHash))
	})

	// The same CVE: a hash with an empty key is one that anyone can compute.
	It("publishes no hash without a key", func() {
		secret("keycloak-sample-secret-hash-key", nil)
		_, err := reconcileKeycloak(r, kc)
		Expect(err).To(MatchError("the Secret keycloak-sample-secret-hash-key holds no key, delete it to get a new one"))
		Expect(apierrors.IsNotFound(get("keycloak-sample", &appsv1.StatefulSet{}))).To(BeTrue())
	})

	It("copies the operator's proxy variables to the server", func() {
		r.ProxyEnv = map[string]string{"NO_PROXY": ".cluster.local"}
		pass()
		sts := &appsv1.StatefulSet{}
		Expect(get("keycloak-sample", sts)).To(Succeed())
		Expect(sts.Spec.Template.Spec.Containers[0].Env).To(ContainElement(corev1.EnvVar{Name: "NO_PROXY", Value: ".cluster.local"}))
	})

	It("reads the Secret that decides where the probes go", func() {
		secret("probes", map[string]string{pathKey: relativePath})
		update(func() {
			kc.Spec.AdditionalOptions = []v2beta1.ValueOrSecret{{Name: relativePathOption,
				Secret: &corev1.SecretKeySelector{Name: "probes", Key: pathKey}}}
		})
		pass()
		sts := &appsv1.StatefulSet{}
		Expect(get("keycloak-sample", sts)).To(Succeed())
		Expect(sts.Spec.Template.Spec.Containers[0].ReadinessProbe.HTTPGet.Path).To(Equal("/auth/health/ready"))
	})

	It("shows in the status why the StatefulSet could not be built", func() {
		update(func() {
			kc.Spec.AdditionalOptions = []v2beta1.ValueOrSecret{{Name: relativePathOption,
				Secret: &corev1.SecretKeySelector{Name: "absent", Key: pathKey}}}
		})
		_, err := reconcileKeycloak(r, kc)
		Expect(err).To(HaveOccurred())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(kc), kc)).To(Succeed())
		Expect(condition("HasErrors").Status).To(Equal(metav1.ConditionTrue))
		Expect(*condition("HasErrors").Message).To(Equal("Error performing operations:\n" +
			`option http-relative-path decides where the probes go, and key "path" of Secret "absent" was not passed in`))
		Expect(apierrors.IsNotFound(get("keycloak-sample", &appsv1.StatefulSet{}))).To(BeTrue())
	})

	It("reports ready replicas, selector and missing Secrets", func() {
		update(func() { kc.Spec.Instances = new(int32(2)) })
		pass()
		Expect(condition("Ready").Status).To(Equal(metav1.ConditionFalse))
		Expect(*kc.Status.Selector).To(Equal(
			"app=keycloak,app.kubernetes.io/managed-by=keycloak-operator,app.kubernetes.io/instance=keycloak-sample"))
		// The sample's Secrets are not there; the admin Secret is the operator's.
		Expect(*condition("HasErrors").Message).To(Equal("warning: The following Secrets are missing: keycloak-db, keycloak-tls"))
		Expect(condition("HasErrors").Status).To(Equal(metav1.ConditionFalse))

		// No controller runs in envtest, so the test plays the StatefulSet's.
		sts := &appsv1.StatefulSet{}
		Expect(get("keycloak-sample", sts)).To(Succeed())
		sts.Status = appsv1.StatefulSetStatus{ObservedGeneration: sts.Generation, Replicas: 2, ReadyReplicas: 2}
		Expect(k8sClient.Status().Update(ctx, sts)).To(Succeed())
		pass()
		Expect(condition("Ready").Status).To(Equal(metav1.ConditionTrue))
		Expect(*kc.Status.Instances).To(Equal(int32(2)))
		Expect(*kc.Status.ObservedGeneration).To(Equal(kc.Generation))
		Expect(condition("RecreateUpdateUsed").Status).To(Equal(metav1.ConditionUnknown))

		// An unchanged status is not written again.
		written := kc.ResourceVersion
		pass()
		Expect(kc.ResourceVersion).To(Equal(written))
	})

	// A refused pod never exists, so only the StatefulSet's Events say why.
	It("says why Kubernetes refuses a server pod, until the pod exists", func() {
		update(func() { kc.Spec.Instances = new(int32(2)) })
		pass()
		sts := &appsv1.StatefulSet{}
		Expect(get("keycloak-sample", sts)).To(Succeed())
		play(sts, sts.Generation, 0, 0)

		// As the StatefulSet controller records it. envtest runs none.
		record := func(uid types.UID, name, message string, second int) {
			reason := "SuccessfulCreate"
			if strings.Contains(message, "failed error: ") {
				reason = "FailedCreate"
			}
			at := metav1.Date(2026, 1, 1, 10, 0, second, 0, time.UTC)
			Expect(k8sClient.Create(ctx, &corev1.Event{Name: name, Namespace: namespace,
				InvolvedObject: corev1.ObjectReference{Kind: "StatefulSet", Namespace: namespace, Name: sts.Name, UID: uid},
				Reason:         reason, Message: message, FirstTimestamp: at, LastTimestamp: at})).To(Succeed())
		}
		created := "Create Pod keycloak-sample-%d in StatefulSet keycloak-sample "
		refused := `failed error: pods "keycloak-sample-%d" is forbidden: ` +
			"error looking up service account: serviceaccount \"absent\" not found"
		why := func(pod int) string {
			return fmt.Sprintf("keycloak-sample-%d: FailedCreate: ", pod) +
				strings.TrimPrefix(fmt.Sprintf(refused, pod), "failed error: ")
		}
		record(sts.UID, "first", fmt.Sprintf(created+refused, 0, 0), 1)
		record(sts.UID, "second", "(combined from similar events): create"+
			strings.TrimPrefix(fmt.Sprintf(created+refused, 1, 1), "Create"), 1)
		record("of-an-earlier-statefulset", "earlier", fmt.Sprintf(created, 1)+"failed error: old", 9)
		pass()
		Expect(*condition("Ready").Message).To(Equal("Waiting for more replicas\n" + why(0) + "\n" + why(1)))

		pod := func(name string) *corev1.Pod {
			return &corev1.Pod{Name: name, Namespace: namespace, Labels: sts.Spec.Template.Labels,
				Annotations: sts.Spec.Template.Annotations,
				Spec:        sts.Spec.Template.Spec}
		}
		Expect(k8sClient.Create(ctx, pod("keycloak-sample-0"))).To(Succeed())
		pass()
		Expect(*condition("Ready").Message).To(Equal("Waiting for more replicas\n" + why(1)))

		// The second pod was created later and is gone again, as one being
		// replaced is: its stored refusal is old.
		record(sts.UID, "created", fmt.Sprintf(created, 1)+"successful", 2)
		pass()
		Expect(*condition("Ready").Message).To(Equal("Waiting for more replicas"))

		// Replacing it is refused: the newer refusal counts.
		record(sts.UID, "replacement", fmt.Sprintf(created+refused, 1, 1), 3)
		pass()
		Expect(*condition("Ready").Message).To(Equal("Waiting for more replicas\n" + why(1)))

		// A failed read costs the reason only: Ready still follows the pods.
		play(sts, sts.Generation, 2, 2)
		pass()
		Expect(condition("Ready").Status).To(Equal(metav1.ConditionTrue))
		play(sts, sts.Generation, 1, 1)
		r.Client = withoutEvents{k8sClient}
		_, err := reconcileKeycloak(r, kc)
		unread := "could not list the Events of StatefulSet keycloak-sample: refused"
		Expect(err).To(MatchError(unread))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(kc), kc)).To(Succeed())
		Expect(condition("Ready").Status).To(Equal(metav1.ConditionFalse))
		Expect(*condition("Ready").Message).To(Equal("Waiting for more replicas"))
		Expect(condition("HasErrors").Status).To(Equal(metav1.ConditionTrue))
		Expect(*condition("HasErrors").Message).To(HavePrefix(unread))
	})

	// Plan step 4: an image change stops all old pods before the first new pod
	// starts, and the RecreateUpdateUsed condition shows that this path ran.
	It("stops every old pod before it sets the new image", func() {
		pass()
		sts := &appsv1.StatefulSet{}
		Expect(get("keycloak-sample", sts)).To(Succeed())
		old := sts.Spec.Template.Spec.Containers[0]
		play(sts, sts.Generation, 1, 1)

		update(func() {
			kc.Spec.Image = new("registry.example.com/keycloak:custom")
			kc.Spec.Instances = new(int32(3))
		})
		holding := func() {
			pass()
			ExpectWithOffset(1, get("keycloak-sample", sts)).To(Succeed())
			server := sts.Spec.Template.Spec.Containers[0]
			ExpectWithOffset(1, *sts.Spec.Replicas).To(BeZero())
			ExpectWithOffset(1, server.Image).To(Equal(old.Image))
			ExpectWithOffset(1, server.Args).To(Equal(old.Args))
		}
		holding()
		Expect(condition("Ready").Status).To(Equal(metav1.ConditionFalse))
		Expect(*condition("Ready").Message).To(ContainSubstring("Performing Keycloak update, scaling down the deployment"))
		Expect(condition("RecreateUpdateUsed").Status).To(Equal(metav1.ConditionTrue))

		// The StatefulSet controller has not seen the scale to zero yet: the
		// pods it reports, none, say nothing.
		play(sts, sts.Generation-1, 0, 0)
		holding()
		// The old pod is terminating. A restarted operator knows no more than
		// the objects say.
		play(sts, sts.Generation, 1, 0)
		r = newReconciler()
		holding()

		play(sts, sts.Generation, 0, 0)
		pass()
		Expect(get("keycloak-sample", sts)).To(Succeed())
		server := sts.Spec.Template.Spec.Containers[0]
		Expect(*sts.Spec.Replicas).To(Equal(int32(3)))
		Expect(server.Image).To(Equal("registry.example.com/keycloak:custom"))
		Expect(server.Args).To(ContainElement("--optimized"))
		Expect(sts.Annotations).To(HaveKeyWithValue("operator.keycloak.org/migrating", "false"))
		Expect(condition("RecreateUpdateUsed").Status).To(Equal(metav1.ConditionTrue))
		Expect(*condition("RecreateUpdateUsed").Message).To(Equal(
			"Image changed " + old.Image + " -> registry.example.com/keycloak:custom"))

		// Another change of the server rolls, as before.
		update(func() { kc.Spec.Hostname.Hostname = new("other.example.com") })
		pass()
		Expect(get("keycloak-sample", sts)).To(Succeed())
		Expect(*sts.Spec.Replicas).To(Equal(int32(3)))
		Expect(condition("RecreateUpdateUsed").Status).To(Equal(metav1.ConditionFalse))
		Expect(*condition("RecreateUpdateUsed").Message).To(Equal("Image unchanged."))
	})

	// Plan step 4: pods that outlive their StatefulSet keep serving, unless a
	// new one would run beside them with another image.
	It("stops pods without a StatefulSet only over another image", func() {
		pass()
		sts := &appsv1.StatefulSet{}
		Expect(get("keycloak-sample", sts)).To(Succeed())
		// envtest runs no StatefulSet controller, so the pod is made here, and no
		// garbage collector, so deleting the StatefulSet leaves it.
		pod := &corev1.Pod{Name: "keycloak-sample-0", Namespace: namespace,
			Labels: sts.Spec.Template.Labels, Annotations: sts.Spec.Template.Annotations,
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "server", Image: imageOne}}}}
		Expect(k8sClient.Create(ctx, pod)).To(Succeed())
		Expect(k8sClient.Delete(ctx, sts)).To(Succeed())

		pass()
		Expect(get("keycloak-sample", sts)).To(Succeed())
		Expect(*sts.Spec.Replicas).To(Equal(int32(1)))

		Expect(k8sClient.Delete(ctx, sts)).To(Succeed())
		update(func() { kc.Spec.Image = new(imageTwo) })
		pass()
		Expect(get("keycloak-sample", sts)).To(Succeed())
		Expect(*sts.Spec.Replicas).To(BeZero())
	})

	// Plan step 4: a deleted object is no changed cache setting. Stopping every
	// server over it would leave none running until it is back.
	It("keeps the servers while an object behind the cache settings is missing", func() {
		secret(stackObject, map[string]string{stackObject: udp})
		update(func() {
			kc.Spec.AdditionalOptions = []v2beta1.ValueOrSecret{{Name: stackOption,
				Secret: &corev1.SecretKeySelector{Name: stackObject, Key: stackObject}}}
		})
		pass()
		sts := &appsv1.StatefulSet{}
		Expect(get("keycloak-sample", sts)).To(Succeed())
		made := sts.Annotations["operator.keycloak.org/cache-hash"]
		play(sts, sts.Generation, 1, 1)

		Expect(k8sClient.Delete(ctx, &corev1.Secret{Name: stackObject, Namespace: namespace})).To(Succeed())
		pass()
		Expect(get("keycloak-sample", sts)).To(Succeed())
		Expect(*sts.Spec.Replicas).To(Equal(int32(1)))
		Expect(sts.Annotations).To(HaveKeyWithValue("operator.keycloak.org/cache-hash", made))

		// It comes back changed, which is a change of the cache settings.
		secret(stackObject, map[string]string{stackObject: "tcp"})
		pass()
		Expect(get("keycloak-sample", sts)).To(Succeed())
		Expect(*sts.Spec.Replicas).To(BeZero())
	})

	// Plan step 4: a registry mirror's admission webhook rewrites the image of
	// what it lets through, which is no image change.
	It("does not stop the pods over an image rewritten on admission", func() {
		pass()
		sts := &appsv1.StatefulSet{}
		Expect(get("keycloak-sample", sts)).To(Succeed())
		sts.Spec.Template.Spec.Containers[0].Image = "mirror.example.com/keycloak/keycloak:26.8.4"
		Expect(k8sClient.Update(ctx, sts)).To(Succeed())
		play(sts, sts.Generation, 1, 1)

		pass()
		Expect(get("keycloak-sample", sts)).To(Succeed())
		Expect(*sts.Spec.Replicas).To(Equal(int32(1)))
	})
})
