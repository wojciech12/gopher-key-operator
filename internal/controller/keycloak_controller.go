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
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlcontroller "sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
	"github.com/wojciech12/gopher-key-operator/internal/builders"
	"github.com/wojciech12/gopher-key-operator/internal/distconfig"
)

const (
	fieldManager = "keycloak-operator"

	// The names are the official operator's. The values are this operator's
	// own, since the official hashes cover text made by Java's serializer.
	secretHashAnnotation    = "operator.keycloak.org/watched-secret-hash"
	configMapHashAnnotation = "operator.keycloak.org/watched-configmap-hash"
	updateHashAnnotation    = "operator.keycloak.org/update-hash"

	// Secrets and ConfigMaps are not watched, so a change in one is seen only
	// when they are read again.
	rereadAfter = 60 * time.Second
	retryAfter  = 10 * time.Second

	adminUsername = "temp-admin"
	hashKeyEntry  = "key"

	managedByLabel = "app.kubernetes.io/managed-by"
)

// KeycloakReconciler reconciles a Keycloak object
type KeycloakReconciler struct {
	// Client must read Secrets and ConfigMaps from the API server: the Role
	// allows neither list nor watch of them.
	client.Client
	Scheme *runtime.Scheme
	// ProxyEnv is copied to the server. See builders.StatefulSetInput.
	ProxyEnv map[string]string
	// Recorder records the Events; nil records none.
	Recorder events.EventRecorder
}

// +kubebuilder:rbac:groups=k8s.keycloak.org,namespace=gopher-key-operator-system,resources=keycloaks,verbs=get;list;watch
// +kubebuilder:rbac:groups=k8s.keycloak.org,namespace=gopher-key-operator-system,resources=keycloaks/status,verbs=update
// +kubebuilder:rbac:groups=k8s.keycloak.org,namespace=gopher-key-operator-system,resources=keycloaks/finalizers,verbs=update
// +kubebuilder:rbac:groups=apps,namespace=gopher-key-operator-system,resources=statefulsets,verbs=get;list;watch;create;patch
// +kubebuilder:rbac:groups="",namespace=gopher-key-operator-system,resources=services,verbs=get;list;watch;create;patch
// +kubebuilder:rbac:groups=networking.k8s.io,namespace=gopher-key-operator-system,resources=ingresses;networkpolicies,verbs=get;list;watch;create;patch;delete
// +kubebuilder:rbac:groups=policy,namespace=gopher-key-operator-system,resources=poddisruptionbudgets,verbs=get;list;watch;create;patch;delete
// +kubebuilder:rbac:groups="",namespace=gopher-key-operator-system,resources=secrets,verbs=get;create
// +kubebuilder:rbac:groups="",namespace=gopher-key-operator-system,resources=configmaps,verbs=get
// +kubebuilder:rbac:groups="",namespace=gopher-key-operator-system,resources=pods,verbs=list
// +kubebuilder:rbac:groups="",namespace=gopher-key-operator-system,resources=events,verbs=list

// Reconcile brings the objects a Keycloak asks for up to date and reports on
// them in its status and metrics. A paused Keycloak is left alone, status
// included, and has no metrics: nothing would bring them up to date.
func (r *KeycloakReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	kc := &v2beta1.Keycloak{}
	if err := r.Get(ctx, req.NamespacedName, kc); err != nil {
		if apierrors.IsNotFound(err) {
			forgetMetrics(req.NamespacedName)
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !kc.DeletionTimestamp.IsZero() || strings.EqualFold(kc.Annotations[v2beta1.PauseAnnotation], "true") {
		forgetMetrics(req.NamespacedName)
		return ctrl.Result{}, nil
	}

	seen, err := r.apply(ctx, kc)
	if err == nil {
		seen.refusals, seen.unread = r.refusals(ctx, seen.statefulSet, seen.pods)
	}
	var status v2beta1.KeycloakStatus
	if err != nil {
		status = errorStatus(kc, err, metav1.Now())
	} else {
		status = observedStatus(kc, seen, metav1.Now())
		// Tried again like any failed request.
		err = seen.unread
	}
	recordMetrics(kc, status)
	if !equality.Semantic.DeepEqual(status, kc.Status) {
		before := kc.Status.Conditions
		kc.Status = status
		statusErr := r.Status().Update(ctx, kc)
		if statusErr != nil && err == nil {
			return ctrl.Result{}, statusErr
		}
		if statusErr == nil {
			r.recordChanges(kc, before, status.Conditions)
		}
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	if !isTrue(status.Conditions, v2beta1.ConditionReady) {
		return ctrl.Result{RequeueAfter: retryAfter}, nil
	}
	return ctrl.Result{RequeueAfter: rereadAfter}, nil
}

// recordChanges records what changed from one status of kc to the next.
func (r *KeycloakReconciler) recordChanges(kc *v2beta1.Keycloak, before, after []v2beta1.KeycloakCondition) {
	switch was, is := isTrue(before, v2beta1.ConditionReady), isTrue(after, v2beta1.ConditionReady); {
	case is && !was:
		record(r.Recorder, kc, eventReady)
	case was && !is:
		record(r.Recorder, kc, eventNotReady)
	}
	if newProblem(before, after) {
		record(r.Recorder, kc, eventFailed)
	}
}

// observation is what a pass saw, for the status.
type observation struct {
	statefulSet *appsv1.StatefulSet
	pods        []corev1.Pod
	refusals    []string
	// unread is why the refusals could not be read.
	unread            error
	missingSecrets    []string
	missingConfigMaps []string
}

func (r *KeycloakReconciler) apply(ctx context.Context, kc *v2beta1.Keycloak) (observation, error) {
	var seen observation
	// First, so that an error later in the pass does not leave servers without
	// it. A pass that cannot write it makes and changes nothing else.
	var err error
	if builders.NetworkPolicyEnabled(kc) {
		_, err = r.serverSideApply(ctx, kc, builders.NetworkPolicy(kc))
	} else {
		err = r.deleteOwned(ctx, kc, builders.NetworkPolicyName(kc), &networkingv1.NetworkPolicy{})
	}
	if err != nil {
		return seen, err
	}
	// Before the StatefulSet, so that its pods never wait for the Secret or
	// restart for it.
	if err := r.ensureAdminSecret(ctx, kc); err != nil {
		return seen, err
	}
	hashKey, err := r.ensureHashKey(ctx, kc)
	if err != nil {
		return seen, err
	}
	refs, err := r.readReferences(ctx, kc)
	if err != nil {
		return seen, err
	}
	seen.missingSecrets, seen.missingConfigMaps = refs.missingSecrets, refs.missingConfigMaps

	desired, err := builders.StatefulSet(kc, builders.StatefulSetInput{
		DefaultImage: DefaultKeycloakImage,
		ProxyEnv:     r.ProxyEnv,
		ProbeSecrets: refs.probeValues(kc),
	})
	if err != nil {
		return seen, err
	}
	if desired.Spec.Template.Annotations == nil {
		desired.Spec.Template.Annotations = map[string]string{}
	}
	maps.Copy(desired.Spec.Template.Annotations, refs.hashes(hashKey))
	hash, err := updateHash(kc)
	if err != nil {
		return seen, err
	}
	desired.Annotations[updateHashAnnotation] = hash
	desired.Annotations[imageAnnotation] = desired.Spec.Template.Spec.Containers[0].Image
	desired.Annotations[cacheAnnotation], err = r.cacheHash(ctx, kc.Namespace, hashKey, &desired.Spec.Template.Spec)
	if err != nil {
		return seen, err
	}

	live := &appsv1.StatefulSet{}
	err = r.Get(ctx, client.ObjectKeyFromObject(desired), live)
	if client.IgnoreNotFound(err) != nil {
		return seen, err
	}
	// While the settings are unknown the live hash stays, so that a deleted
	// object rolls like any change and does not stop every server.
	if desired.Annotations[cacheAnnotation] == "" {
		if hash, ok := live.Annotations[cacheAnnotation]; ok {
			desired.Annotations[cacheAnnotation] = hash
		} else {
			delete(desired.Annotations, cacheAnnotation)
		}
	}
	pods := &corev1.PodList{}
	if listErr := r.List(ctx, pods, client.InNamespace(kc.Namespace), client.MatchingLabels(builders.InstanceLabels(kc))); listErr != nil {
		return seen, listErr
	}
	seen.pods = pods.Items
	others := slices.ContainsFunc(pods.Items, func(pod corev1.Pod) bool { return differs(&pod, desired) })
	if err == nil {
		planUpdate(desired, live, others)
	} else if others {
		// Of a StatefulSet that is gone.
		hold(desired)
	}
	mark(desired)
	started, finished := trackUpdate(desired, live)

	// Before the StatefulSet, so that its servers are never without one.
	podLabels := []labels.Set{desired.Spec.Template.Labels}
	for _, pod := range pods.Items {
		podLabels = append(podLabels, pod.Labels)
	}
	if err := r.ensureDisruptionBudget(ctx, kc, podLabels); err != nil {
		return seen, err
	}

	applied, err := r.serverSideApply(ctx, kc, desired)
	if err != nil {
		return seen, err
	}
	if started {
		record(r.Recorder, kc, eventUpdateStarted)
	}
	if finished {
		record(r.Recorder, kc, eventUpdateFinished)
	}
	seen.statefulSet = &appsv1.StatefulSet{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(applied.Object, seen.statefulSet); err != nil {
		return seen, err
	}

	for _, service := range []*corev1.Service{builders.Service(kc), builders.DiscoveryService(kc)} {
		if _, err := r.serverSideApply(ctx, kc, service); err != nil {
			return seen, err
		}
	}
	if builders.IngressEnabled(kc) {
		_, err = r.serverSideApply(ctx, kc, builders.Ingress(kc))
	} else {
		err = r.deleteOwned(ctx, kc, builders.IngressName(kc), &networkingv1.Ingress{})
	}
	return seen, err
}

// ensureAdminSecret creates the admin Secret when it is missing and no other is
// named. It is never changed afterwards: Keycloak reads it only when it first
// creates the admin, so a new password would only be wrong.
func (r *KeycloakReconciler) ensureAdminSecret(ctx context.Context, kc *v2beta1.Keycloak) error {
	name := distconfig.AdminSecretName(kc.Name)
	if a := kc.Spec.BootstrapAdmin; a != nil && a.User != nil && a.User.Secret != nil && *a.User.Secret != name {
		return nil
	}
	password := make([]byte, 16)
	if _, err := rand.Read(password); err != nil {
		return err
	}
	_, err := r.createOnce(ctx, kc, &corev1.Secret{
		Name: name,
		Type: corev1.SecretTypeBasicAuth,
		Data: map[string][]byte{
			corev1.BasicAuthUsernameKey: []byte(adminUsername),
			corev1.BasicAuthPasswordKey: []byte(hex.EncodeToString(password)),
		},
	})
	return err
}

// ensureHashKey returns the random key of the hashes that cover Secrets. Pods
// carry those hashes, and without a key anyone who may read pods could test
// guesses of a weak password on them. The key is never changed: another one
// gives other hashes, which restart the pods.
func (r *KeycloakReconciler) ensureHashKey(ctx context.Context, kc *v2beta1.Keycloak) ([]byte, error) {
	secret, err := r.createOnce(ctx, kc, &corev1.Secret{
		Name: kc.Name + "-secret-hash-key",
		Data: map[string][]byte{hashKeyEntry: []byte(rand.Text())},
	})
	if err != nil {
		return nil, err
	}
	if len(secret.Data[hashKeyEntry]) == 0 {
		return nil, fmt.Errorf("the Secret %s holds no key, delete it to get a new one", secret.Name)
	}
	return secret.Data[hashKeyEntry], nil
}

// createOnce creates the Secret as kc's when there is none of its name, and
// returns the one the cluster has.
func (r *KeycloakReconciler) createOnce(ctx context.Context, kc *v2beta1.Keycloak, secret *corev1.Secret) (*corev1.Secret, error) {
	found := &corev1.Secret{}
	err := r.Get(ctx, client.ObjectKey{Namespace: kc.Namespace, Name: secret.Name}, found)
	if err == nil {
		return found, nil
	}
	if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("could not read Secret %s: %w", secret.Name, err)
	}
	secret.Namespace, secret.Labels = kc.Namespace, builders.InstanceLabels(kc)
	if err := controllerutil.SetControllerReference(kc, secret, r.Scheme); err != nil {
		return nil, err
	}
	if err := r.Create(ctx, secret, client.FieldOwner(fieldManager)); err != nil {
		return nil, fmt.Errorf("could not create Secret %s: %w", secret.Name, err)
	}
	return secret, nil
}

// references holds the Secrets and ConfigMaps the server depends on, as read in
// this pass. A missing one has no entry in the map and, unless every use of it
// is optional, is named in the missing list.
type references struct {
	secretNames       []string
	configMapNames    []string
	secrets           map[string]map[string][]byte
	configMaps        map[string]map[string][]byte
	missingSecrets    []string
	missingConfigMaps []string
}

// referenced returns the names of the Secrets and ConfigMaps the operator puts
// into the pod, each with whether every use of it is optional.
func referenced(kc *v2beta1.Keycloak) (secrets, configMaps map[string]bool) {
	secrets, configMaps = map[string]bool{}, map[string]bool{}
	add := func(to map[string]bool, name string, optional *bool) {
		if was, ok := to[name]; name != "" && (!ok || was) {
			to[name] = optional != nil && *optional
		}
	}
	for _, v := range distconfig.Env(kc) {
		if v.ValueFrom != nil && v.ValueFrom.SecretKeyRef != nil {
			add(secrets, v.ValueFrom.SecretKeyRef.Name, v.ValueFrom.SecretKeyRef.Optional)
		}
	}
	if h := kc.Spec.HTTP; h != nil && h.TLSSecret != nil {
		add(secrets, *h.TLSSecret, nil)
	}
	for _, t := range kc.Spec.Truststores {
		if t.Secret != nil {
			add(secrets, t.Secret.Name, t.Secret.Optional)
		} else if t.ConfigMap != nil {
			add(configMaps, t.ConfigMap.Name, t.ConfigMap.Optional)
		}
	}
	if c := kc.Spec.Cache; c != nil && c.ConfigMapFile != nil {
		add(configMaps, c.ConfigMapFile.Name, c.ConfigMapFile.Optional)
	}
	return secrets, configMaps
}

func (r *KeycloakReconciler) readReferences(ctx context.Context, kc *v2beta1.Keycloak) (references, error) {
	secrets, configMaps := referenced(kc)
	refs := references{
		secretNames:    slices.Sorted(maps.Keys(secrets)),
		configMapNames: slices.Sorted(maps.Keys(configMaps)),
		secrets:        map[string]map[string][]byte{},
		configMaps:     map[string]map[string][]byte{},
	}

	for _, name := range refs.secretNames {
		secret := &corev1.Secret{}
		err := r.Get(ctx, client.ObjectKey{Namespace: kc.Namespace, Name: name}, secret)
		switch {
		case err == nil:
			refs.secrets[name] = secret.Data
		case !apierrors.IsNotFound(err):
			return refs, fmt.Errorf("could not read Secret %s: %w", name, err)
		case !secrets[name]:
			refs.missingSecrets = append(refs.missingSecrets, name)
		}
	}
	for _, name := range refs.configMapNames {
		configMap := &corev1.ConfigMap{}
		err := r.Get(ctx, client.ObjectKey{Namespace: kc.Namespace, Name: name}, configMap)
		switch {
		case err == nil:
			data := map[string][]byte{}
			maps.Copy(data, configMap.BinaryData)
			for key, value := range configMap.Data {
				data[key] = []byte(value)
			}
			refs.configMaps[name] = data
		case !apierrors.IsNotFound(err):
			return refs, fmt.Errorf("could not read ConfigMap %s: %w", name, err)
		case !configMaps[name]:
			refs.missingConfigMaps = append(refs.missingConfigMaps, name)
		}
	}
	return refs, nil
}

// probeValues returns the Secret values of the additionalOptions, among which
// the StatefulSet builder finds those that decide where the probes go.
func (refs references) probeValues(kc *v2beta1.Keycloak) map[builders.SecretKey]string {
	values := map[builders.SecretKey]string{}
	for _, o := range kc.Spec.AdditionalOptions {
		if o.Secret == nil {
			continue
		}
		if value, ok := refs.secrets[o.Secret.Name][o.Secret.Key]; ok {
			values[builders.SecretKey{Name: o.Secret.Name, Key: o.Secret.Key}] = string(value)
		}
	}
	return values
}

// hashes returns the pod template annotations that change with the content of
// what the server reads, so that such a change rolls the pods.
func (refs references) hashes(key []byte) map[string]string {
	annotations := map[string]string{}
	if len(refs.secretNames) > 0 {
		annotations[secretHashAnnotation] = keyedHash(key, []byte(contentHash(refs.secretNames, refs.secrets)))
	}
	if len(refs.configMapNames) > 0 {
		annotations[configMapHashAnnotation] = contentHash(refs.configMapNames, refs.configMaps)
	}
	return annotations
}

// contentHash covers each name, whether it exists, and its keys and values.
// Every part carries its length, so that no two contents read as the same bytes.
func contentHash(names []string, contents map[string]map[string][]byte) string {
	var b []byte
	part := func(p []byte) {
		b = fmt.Appendf(b, "%d:%s", len(p), p)
	}
	for _, name := range names {
		part([]byte(name))
		data, found := contents[name]
		if !found {
			b = append(b, '-')
			continue
		}
		b = fmt.Appendf(b, "%d;", len(data))
		for _, key := range slices.Sorted(maps.Keys(data)) {
			part([]byte(key))
			part(data[key])
		}
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// keyedHash is for a hash that is published and covers Secrets. See
// ensureHashKey.
func keyedHash(key, content []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write(content)
	return hex.EncodeToString(mac.Sum(nil))
}

// updateHash covers the spec without the fields the official operator leaves
// out of its own, which can change without the server being updated.
func updateHash(kc *v2beta1.Keycloak) (string, error) {
	spec := kc.Spec.DeepCopy()
	spec.Instances, spec.Resources, spec.NetworkPolicy, spec.Ingress, spec.ImagePullSecrets = nil, nil, nil, nil, nil
	// The server does not read it.
	spec.Admin = nil
	b, err := json.Marshal(spec)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// serverSideApply makes kc the owner of obj and applies it, taking over fields
// another manager set. It returns the object as the API server has it.
func (r *KeycloakReconciler) serverSideApply(ctx context.Context, kc *v2beta1.Keycloak, obj client.Object) (*unstructured.Unstructured, error) {
	if err := controllerutil.SetControllerReference(kc, obj, r.Scheme); err != nil {
		return nil, err
	}
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return nil, err
	}
	u := &unstructured.Unstructured{Object: content}
	// Written out for a typed object, though nobody set them.
	unstructured.RemoveNestedField(u.Object, "status")
	unstructured.RemoveNestedField(u.Object, "metadata", "creationTimestamp")
	unstructured.RemoveNestedField(u.Object, "spec", "template", "metadata", "creationTimestamp")
	if err := r.refuseForeign(ctx, kc, u); err != nil {
		return nil, err
	}
	err = r.Apply(ctx, client.ApplyConfigurationFromUnstructured(u), client.FieldOwner(fieldManager), client.ForceOwnership)
	if err != nil {
		return nil, fmt.Errorf("could not apply %s %s: %w", u.GetKind(), obj.GetName(), err)
	}
	return u, nil
}

// refuseForeign returns an error if the object exists and someone else made it:
// applying would take it over, and deleting the Keycloak would delete it.
func (r *KeycloakReconciler) refuseForeign(ctx context.Context, kc *v2beta1.Keycloak, u *unstructured.Unstructured) error {
	// Unstructured, so read from the API server and not from a lagging cache.
	live := &unstructured.Unstructured{}
	live.SetGroupVersionKind(u.GroupVersionKind())
	if err := r.Get(ctx, client.ObjectKeyFromObject(u), live); err != nil {
		return client.IgnoreNotFound(err)
	}
	// Labels of spec.http can replace the operator's own on the Service.
	if live.GetLabels()[managedByLabel] == builders.InstanceLabels(kc)[managedByLabel] || metav1.IsControlledBy(live, kc) {
		return nil
	}
	return fmt.Errorf("%s %s exists and was not made by the operator", u.GetKind(), u.GetName())
}

// deleteOwned deletes the object of that name if kc controls it. One that
// someone else made under the same name stays.
func (r *KeycloakReconciler) deleteOwned(ctx context.Context, kc *v2beta1.Keycloak, name string, obj client.Object) error {
	err := r.Get(ctx, client.ObjectKey{Namespace: kc.Namespace, Name: name}, obj)
	if err != nil {
		return client.IgnoreNotFound(err)
	}
	if !metav1.IsControlledBy(obj, kc) {
		return nil
	}
	uid := obj.GetUID()
	return client.IgnoreNotFound(r.Delete(ctx, obj, client.Preconditions{UID: &uid}))
}

// retryLimiter backs off a failing pass, up to the time a finished pass waits.
func retryLimiter() workqueue.TypedRateLimiter[ctrl.Request] {
	return workqueue.NewTypedItemExponentialFailureRateLimiter[ctrl.Request](5*time.Millisecond, rereadAfter)
}

// SetupWithManager sets up the controller with the Manager.
func (r *KeycloakReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&v2beta1.Keycloak{}).
		Owns(&appsv1.StatefulSet{}).
		Owns(&corev1.Service{}).
		Owns(&networkingv1.Ingress{}).
		Owns(&networkingv1.NetworkPolicy{}).
		// Its own and anyone else's. A change of a budget's status is left out.
		Watches(&policyv1.PodDisruptionBudget{}, handler.EnqueueRequestsFromMapFunc(r.keycloaksBeside),
			builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Named("keycloak").
		WithOptions(ctrlcontroller.Options{RateLimiter: retryLimiter()}).
		Complete(r)
}
