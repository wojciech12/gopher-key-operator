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
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"unicode/utf8"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/wojciech12/gopher-key-operator/api/v2alpha1"
	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
	"github.com/wojciech12/gopher-key-operator/internal/adminapi"
	"github.com/wojciech12/gopher-key-operator/internal/builders"
)

const (
	takeOverAnnotation = "operator.keycloak.org/take-over"
	// The resourceVersion of the client secret's Secret at the last write. It
	// changes with the Secret and, unlike a hash, says nothing about its value.
	secretVersionAnnotation = "operator.keycloak.org/client-secret-version"

	clientAdminFeature = "client-admin-api:v2"
	// The server refuses a versioned name among the disabled features.
	clientAdminUnversioned = "client-admin-api"
	previewFeature         = "preview"

	// The keys of the Secret <keycloak>-admin, as the official operator has them.
	adminClientIDKey     = "client-id"
	adminClientSecretKey = "client-secret"
)

// clientKind is what differs between the kinds of client resources.
type clientKind interface {
	// newResource returns an empty resource of the kind.
	newResource() v2alpha1.ClientResource
	// finalizer marks a resource that owns its client on the server.
	finalizer() string
	// protocol is that of the clients of the kind.
	protocol() string
	// desired returns what the resource asks to be written.
	desired(ctx context.Context, c client.Reader, res v2alpha1.ClientResource) (desiredClient, error)
}

type desiredClient struct {
	body []byte
	// secret is the client secret within body, and secretVersion the
	// resourceVersion of its Secret; both are "" without one.
	secret, secretVersion string
	// update returns what to write over a client the server has, in place of
	// body; nil if body is written there too.
	update func(found []byte) ([]byte, error)
}

// clientReconciler keeps the client of a resource on its server.
type clientReconciler struct {
	// Client must read Secrets, StatefulSets and the client resource itself
	// from the API server. A stale resource could miss the finalizer just
	// added, and its own client would be refused as someone else's.
	client.Client
	kind clientKind
	dial dialer
	// recorder records the Events; nil records none.
	recorder events.EventRecorder
}

// dialer opens the connections to the server.
type dialer = func(ctx context.Context, network, address string) (net.Conn, error)

// reconcile writes a client on a new generation, a changed client secret or
// when the server has none, so that an edit on the server stays until then.
func (r clientReconciler) reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	res := r.kind.newResource()
	if err := r.Get(ctx, req.NamespacedName, res); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	deleting := !res.GetDeletionTimestamp().IsZero()
	if deleting && !controllerutil.ContainsFinalizer(res, r.kind.finalizer()) {
		return ctrl.Result{}, nil
	}

	kc := &v2beta1.Keycloak{}
	name := res.Reference().KeycloakCRName
	err := r.Get(ctx, client.ObjectKey{Namespace: req.Namespace, Name: name}, kc)
	switch {
	case apierrors.IsNotFound(err) && deleting:
		// The client stays in the database; there is no server to ask.
		return ctrl.Result{}, r.release(ctx, res)
	case apierrors.IsNotFound(err):
		return r.failed(ctx, res, fmt.Errorf("there is no Keycloak %s", name))
	case err != nil:
		return r.failed(ctx, res, fmt.Errorf("could not read Keycloak %s: %w", name, err))
	case strings.EqualFold(kc.Annotations[v2beta1.PauseAnnotation], "true"):
		return ctrl.Result{RequeueAfter: rereadAfter}, nil
	}

	if deleting {
		if featureEnabled(kc) {
			api, err := r.connect(ctx, kc)
			if err == nil {
				err = r.delete(ctx, api, res)
			}
			if err != nil {
				return r.failed(ctx, res, err)
			}
		}
		return ctrl.Result{}, r.release(ctx, res)
	}

	uuid, err := r.write(ctx, kc, res)
	if err != nil {
		return r.failed(ctx, res, err)
	}
	status := v2alpha1.ClientStatus{UUID: &uuid, ObservedGeneration: new(res.GetGeneration()),
		Conditions: clientConditions(res, "", metav1.Now())}
	return ctrl.Result{RequeueAfter: rereadAfter}, r.report(ctx, res, status)
}

// delete deletes the client of the resource. One of the other kind's protocol
// stays: a resource keeps its claim if its first write got no answer, and a
// resource of the other kind may have made a client of that name since.
func (r clientReconciler) delete(ctx context.Context, api *adminapi.API, res v2alpha1.ClientResource) error {
	realm, id := res.Reference().Realm, res.GetName()
	uuid, found, err := api.Find(ctx, realm, id)
	if err != nil || uuid == "" || protocolOf(found) != r.kind.protocol() {
		return err
	}
	return api.Delete(ctx, realm, id)
}

// protocolOf returns the protocol of a client as the server has it, or "".
func protocolOf(found []byte) string {
	var answer struct {
		Protocol string `json:"protocol"`
	}
	_ = json.Unmarshal(found, &answer)
	return answer.Protocol
}

// write brings the client on the server up to date and returns its identifier.
func (r clientReconciler) write(ctx context.Context, kc *v2beta1.Keycloak, res v2alpha1.ClientResource) (string, error) {
	if !featureEnabled(kc) {
		return "", fmt.Errorf("the Keycloak %s does not enable the feature %s", kc.Name, clientAdminFeature)
	}
	desired, err := r.kind.desired(ctx, r, res)
	if err != nil {
		return "", err
	}
	api, err := r.connect(ctx, kc)
	if err != nil {
		return "", err
	}
	realm, id := res.Reference().Realm, res.GetName()
	uuid, found, err := api.Find(ctx, realm, id)
	if err != nil {
		return "", err
	}

	owned := controllerutil.ContainsFinalizer(res, r.kind.finalizer())
	if !owned {
		if uuid != "" && !strings.EqualFold(res.GetAnnotations()[takeOverAnnotation], "true") {
			return "", fmt.Errorf("the realm already has a client %s that this resource did not make; "+
				"set the annotation %s to \"true\" to take it over", id, takeOverAnnotation)
		}
		// A new client is claimed before the write that makes it, so that a crash
		// never leaves one the resource made but does not own. One that is there
		// is claimed only once written: a claim left by a failed write would let
		// the resource overwrite and delete someone else's.
		if uuid == "" {
			if err := r.patch(ctx, res, func() { controllerutil.AddFinalizer(res, r.kind.finalizer()) }); err != nil {
				return "", err
			}
		}
	}

	observed := res.ClientStatus().ObservedGeneration
	if uuid != "" && owned && observed != nil && *observed == res.GetGeneration() &&
		res.GetAnnotations()[secretVersionAnnotation] == desired.secretVersion {
		return uuid, nil
	}
	body := desired.body
	if uuid != "" && desired.update != nil {
		if body, err = desired.update(found); err != nil {
			return "", err
		}
	}
	saved, err := api.Put(ctx, realm, id, body, desired.secret)
	if err != nil {
		// The claim on a new client goes if the server refused to make it. After
		// any other failure the write may have made it.
		if uuid == "" && (!owned || observed == nil) && adminapi.Answered(err) {
			return "", errors.Join(err, r.release(ctx, res))
		}
		return "", err
	}
	uuid = saved
	record(r.recorder, res, eventClientWritten)
	if controllerutil.ContainsFinalizer(res, r.kind.finalizer()) &&
		res.GetAnnotations()[secretVersionAnnotation] == desired.secretVersion {
		return uuid, nil
	}
	return uuid, r.patch(ctx, res, func() {
		controllerutil.AddFinalizer(res, r.kind.finalizer())
		annotations := res.GetAnnotations()
		if annotations == nil {
			annotations = map[string]string{}
		}
		annotations[secretVersionAnnotation] = desired.secretVersion
		if desired.secretVersion == "" {
			delete(annotations, secretVersionAnnotation)
		}
		res.SetAnnotations(annotations)
	})
}

func featureEnabled(kc *v2beta1.Keycloak) bool {
	f := kc.Spec.Features
	if f == nil || slices.Contains(f.Disabled, clientAdminUnversioned) {
		return false
	}
	return slices.Contains(f.Enabled, clientAdminFeature) || slices.Contains(f.Enabled, previewFeature)
}

// connect signs in at the Keycloak through its own Service, once it has a ready
// replica.
func (r clientReconciler) connect(ctx context.Context, kc *v2beta1.Keycloak) (*adminapi.API, error) {
	key := client.ObjectKey{Namespace: kc.Namespace, Name: kc.Name}
	sts := &appsv1.StatefulSet{}
	if err := r.Get(ctx, key, sts); client.IgnoreNotFound(err) != nil {
		return nil, err
	}
	if !metav1.IsControlledBy(sts, kc) || sts.Status.ReadyReplicas == 0 {
		return nil, fmt.Errorf("waiting for a ready replica of Keycloak %s", kc.Name)
	}
	// The credentials go to this Service only if it leads to the server.
	service := &corev1.Service{}
	key.Name = builders.ServiceName(kc)
	if err := r.Get(ctx, key, service); err != nil {
		return nil, fmt.Errorf("could not read Service %s: %w", key.Name, err)
	}
	if !metav1.IsControlledBy(service, kc) {
		return nil, fmt.Errorf("the Service %s was not made for Keycloak %s", key.Name, kc.Name)
	}

	server := adminapi.Server{Dial: r.dial}
	relativePath, private, err := r.relativePath(ctx, kc)
	if err != nil {
		return nil, err
	}
	var https bool
	server.URL, https = builders.ServiceURL(kc, relativePath)
	server.Private = private
	if https {
		name := *kc.Spec.HTTP.TLSSecret
		data, err := r.secretData(ctx, kc.Namespace, name, corev1.TLSCertKey)
		if err != nil {
			return nil, err
		}
		server.Certificate = data[0]
		if a := kc.Spec.Admin; a != nil && a.TLSSecret != nil {
			data, err := r.secretData(ctx, kc.Namespace, *a.TLSSecret, corev1.TLSCertKey, corev1.TLSPrivateKeyKey)
			if err != nil {
				return nil, err
			}
			cert, err := tls.X509KeyPair(data[0], data[1])
			if err != nil {
				return nil, fmt.Errorf("the Secret %s holds no usable certificate and key: %w", *a.TLSSecret, err)
			}
			server.ClientCertificate = &cert
		}
	}

	account, err := r.secretData(ctx, kc.Namespace, kc.Name+"-admin", adminClientIDKey, adminClientSecretKey)
	if err != nil {
		return nil, err
	}
	return adminapi.SignIn(ctx, server, string(account[0]), string(account[1]))
}

// relativePath returns the path the server is served under, or "", and what of
// it comes from a Secret.
func (r clientReconciler) relativePath(ctx context.Context, kc *v2beta1.Keycloak) (string, []string, error) {
	secrets := map[builders.SecretKey]string{}
	var private []string
	for _, o := range kc.Spec.AdditionalOptions {
		if o.Name != builders.HTTPPathOption || o.Secret == nil || o.Value != nil {
			continue
		}
		data, err := r.secretData(ctx, kc.Namespace, o.Secret.Name, o.Secret.Key)
		if err != nil {
			return "", nil, err
		}
		secrets[builders.SecretKey{Name: o.Secret.Name, Key: o.Secret.Key}] = string(data[0])
		private = append(private, strings.Trim(string(data[0]), "/"))
	}
	path, err := builders.RelativePath(kc, secrets)
	return path, private, err
}

// secretData returns the values of the keys, all of which the Secret must have.
func (r clientReconciler) secretData(ctx context.Context, namespace, name string, keys ...string) ([][]byte, error) {
	secret := &corev1.Secret{}
	if err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, secret); err != nil {
		return nil, fmt.Errorf("could not read Secret %s: %w", name, err)
	}
	values := make([][]byte, len(keys))
	for i, key := range keys {
		value, ok := secret.Data[key]
		if !ok {
			return nil, fmt.Errorf("the Secret %s has no key %s", name, key)
		}
		values[i] = value
	}
	return values, nil
}

// release lets the API server delete the resource.
func (r clientReconciler) release(ctx context.Context, res v2alpha1.ClientResource) error {
	return client.IgnoreNotFound(r.patch(ctx, res, func() {
		controllerutil.RemoveFinalizer(res, r.kind.finalizer())
	}))
}

// patch changes the resource's metadata. It fails if the resource changed since
// it was read, as a merge patch replaces the whole list of finalizers.
func (r clientReconciler) patch(ctx context.Context, res v2alpha1.ClientResource, change func()) error {
	before := res.DeepCopyObject().(client.Object)
	change()
	return r.Patch(ctx, res, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}

// failed reports err, keeping what an earlier pass saw.
func (r clientReconciler) failed(ctx context.Context, res v2alpha1.ClientResource, err error) (ctrl.Result, error) {
	logf.FromContext(ctx).Error(err, "Failed to reconcile the client")
	status := *res.ClientStatus()
	status.Conditions = clientConditions(res, "Error performing operations:\n"+err.Error(), metav1.Now())
	// A returned error would make the retry back off instead.
	return ctrl.Result{RequeueAfter: retryAfter}, r.report(ctx, res, status)
}

func (r clientReconciler) report(ctx context.Context, res v2alpha1.ClientResource, status v2alpha1.ClientStatus) error {
	if equality.Semantic.DeepEqual(status, *res.ClientStatus()) {
		return nil
	}
	before := res.DeepCopyObject().(v2alpha1.ClientResource)
	*res.ClientStatus() = status
	if err := r.Status().Patch(ctx, res, client.MergeFrom(before)); err != nil {
		return client.IgnoreNotFound(err)
	}
	if newProblem(before.ClientStatus().Conditions, status.Conditions) {
		e := eventClientRefused
		if !res.GetDeletionTimestamp().IsZero() {
			e = eventClientUndeleted
		}
		record(r.recorder, res, e)
	}
	return nil
}

// clientConditions returns HasErrors, on if there is a problem.
// lastTransitionTime moves only when the status or the message does.
func clientConditions(res v2alpha1.ClientResource, problem string, now metav1.Time) []v2beta1.KeycloakCondition {
	c := v2beta1.KeycloakCondition{Type: v2beta1.ConditionHasErrors, Status: metav1.ConditionFalse,
		Message: &problem, ObservedGeneration: new(res.GetGeneration()), LastTransitionTime: &now}
	if problem != "" {
		c.Status = metav1.ConditionTrue
	}
	for _, old := range res.ClientStatus().Conditions {
		if old.Type == c.Type && old.Status == c.Status && message(old) == problem {
			c.LastTransitionTime = old.LastTransitionTime.DeepCopy()
		}
	}
	return []v2beta1.KeycloakCondition{c}
}

// setup registers the reconciler. Status writes start no pass, so that an error
// whose text differs each time is still retried only after retryAfter.
func (r clientReconciler) setup(mgr ctrl.Manager, name string, reconciler interface {
	Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)
}) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(r.kind.newResource(), builder.WithPredicates(predicate.Or[client.Object](
			predicate.GenerationChangedPredicate{}, predicate.AnnotationChangedPredicate{}))).
		Named(name).
		Complete(reconciler)
}

// secretValue returns the value of a Secret that a client resource names, with
// its resourceVersion. The Secret must carry the kind's label, so that a
// resource cannot send another Secret of the namespace to the server.
func secretValue(ctx context.Context, c client.Reader, namespace, kind string, ref corev1.SecretKeySelector) (
	value, version string, err error) {
	optional := isSet(ref.Optional)
	secret := &corev1.Secret{}
	err = c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: ref.Name}, secret)
	switch {
	case client.IgnoreNotFound(err) != nil:
		return "", "", fmt.Errorf("could not read Secret %s: %w", ref.Name, err)
	case err != nil || secret.Labels[clientSecretKindLabel] != kind:
		if optional {
			return "", "", nil
		}
		return "", "", fmt.Errorf("there is no Secret %s with the label %s: %s", ref.Name, clientSecretKindLabel, kind)
	}
	data, ok := secret.Data[ref.Key]
	if !ok {
		if optional {
			return "", "", nil
		}
		return "", "", fmt.Errorf("the Secret %s has no key %s", ref.Name, ref.Key)
	}
	// JSON would replace other bytes, and write another secret.
	if !utf8.Valid(data) {
		return "", "", errors.New("the client secret is not UTF-8 text")
	}
	return string(data), secret.ResourceVersion, nil
}
