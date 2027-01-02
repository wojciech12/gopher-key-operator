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
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlcontroller "sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
	"github.com/wojciech12/gopher-key-operator/internal/builders"
)

// The API server refuses a Secret whose values are larger together.
const secretLimit = 1 << 20

// KeycloakRealmImportReconciler imports the realm of a KeycloakRealmImport.
type KeycloakRealmImportReconciler struct {
	// Client must read Secrets, Jobs and StatefulSets from the API server.
	client.Client
	Scheme *runtime.Scheme
	// Recorder records the Events; nil records none.
	Recorder events.EventRecorder
}

// importState is what a pass saw, for the status.
type importState struct {
	started, done bool
	// jobFailed says that the problem is a failed run of the Job.
	jobFailed bool
	// problem turns HasErrors on; waiting says why nothing was started yet.
	problem, waiting string
}

// +kubebuilder:rbac:groups=k8s.keycloak.org,namespace=gopher-key-operator-system,resources=keycloakrealmimports,verbs=get;list;watch
// +kubebuilder:rbac:groups=k8s.keycloak.org,namespace=gopher-key-operator-system,resources=keycloakrealmimports/status,verbs=update
// +kubebuilder:rbac:groups=k8s.keycloak.org,namespace=gopher-key-operator-system,resources=keycloakrealmimports/finalizers,verbs=update
// +kubebuilder:rbac:groups=batch,namespace=gopher-key-operator-system,resources=jobs,verbs=get;create

// Reconcile creates the import Job once its server is ready and reports how the
// Job did. It changes neither the Job nor the realm's Secret afterwards.
func (r *KeycloakRealmImportReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	imp := &v2beta1.KeycloakRealmImport{}
	if err := r.Get(ctx, req.NamespacedName, imp); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	// A Job that is cleaned up after success must not import again.
	if !imp.DeletionTimestamp.IsZero() || isTrue(imp.Status.Conditions, v2beta1.ConditionDone) {
		return ctrl.Result{}, nil
	}

	state, err := r.importRealm(ctx, imp)
	if err != nil {
		state.problem = err.Error()
		// A failed read does not take back that the Job was started.
		state.started = isTrue(imp.Status.Conditions, v2beta1.ConditionStarted)
	}
	status := v2beta1.KeycloakRealmImportStatus{Conditions: state.conditions(imp, metav1.Now())}
	if !equality.Semantic.DeepEqual(status, imp.Status) {
		before := imp.Status.Conditions
		imp.Status = status
		statusErr := r.Status().Update(ctx, imp)
		if statusErr != nil && err == nil {
			return ctrl.Result{}, statusErr
		}
		if statusErr == nil {
			r.recordChanges(imp, state, before)
		}
	}
	if err != nil || state.done {
		return ctrl.Result{}, err
	}
	// Neither the Job nor the server is watched.
	return ctrl.Result{RequeueAfter: retryAfter}, nil
}

// recordChanges records what the new status of imp says for the first time. A
// done import is not passed over again, so that it finishes once.
func (r *KeycloakRealmImportReconciler) recordChanges(imp *v2beta1.KeycloakRealmImport, state importState,
	before []v2beta1.KeycloakCondition) {
	switch {
	case state.done:
		record(r.Recorder, imp, eventImported)
	case !newProblem(before, imp.Status.Conditions):
	case state.jobFailed:
		record(r.Recorder, imp, eventImportFailed)
	default:
		record(r.Recorder, imp, eventFailed)
	}
}

func (r *KeycloakRealmImportReconciler) importRealm(ctx context.Context, imp *v2beta1.KeycloakRealmImport) (importState, error) {
	job := &batchv1.Job{}
	err := r.Get(ctx, client.ObjectKeyFromObject(imp), job)
	switch {
	case err == nil:
		return jobState(imp, job)
	case !apierrors.IsNotFound(err):
		return importState{}, fmt.Errorf("could not read Job %s: %w", imp.Name, err)
	}

	// Before the wait for the server, so that a mistake shows at once.
	realm, stamp, err := r.fillRealm(ctx, imp)
	if err != nil {
		return importState{}, err
	}
	if len(realm) > secretLimit {
		return importState{}, fmt.Errorf("the realm is %d bytes, above the limit of %d bytes of a Secret",
			len(realm), secretLimit)
	}

	sts, waiting, err := r.server(ctx, imp)
	if err != nil || waiting != "" {
		return importState{waiting: waiting}, err
	}

	// The name changes with what went into the realm, so that a pass after a
	// failed one never mounts an older Secret. It is no hash of the realm, which
	// would let a reader of names guess at passwords.
	secret := &corev1.Secret{
		Name:      imp.Name + "-realm-" + stamp,
		Namespace: imp.Namespace,
		Data:      map[string][]byte{builders.RealmFile: realm},
	}
	if err := r.createOwned(ctx, imp, secret); err != nil {
		return importState{}, err
	}
	if err := r.createOwned(ctx, imp, builders.ImportJob(imp, sts, secret.Name)); err != nil {
		return importState{}, err
	}
	return importState{started: true}, nil
}

// fillRealm returns the realm with its placeholders filled, and a stamp that
// changes with the spec and with the Secrets the values came from.
func (r *KeycloakRealmImportReconciler) fillRealm(ctx context.Context, imp *v2beta1.KeycloakRealmImport) ([]byte, string, error) {
	values := map[string]string{}
	read := []string{fmt.Sprintf("%s/%d", imp.UID, imp.Generation)}
	for _, name := range slices.Sorted(maps.Keys(imp.Spec.Placeholders)) {
		from := imp.Spec.Placeholders[name].Secret
		secret := &corev1.Secret{}
		if err := r.Get(ctx, client.ObjectKey{Namespace: imp.Namespace, Name: from.Name}, secret); err != nil {
			return nil, "", fmt.Errorf("could not read Secret %s for placeholder %s: %w", from.Name, name, err)
		}
		value, ok := secret.Data[from.Key]
		if !ok {
			return nil, "", fmt.Errorf("the Secret %s has no key %s for placeholder %s", from.Name, from.Key, name)
		}
		// JSON would replace other bytes, and import another value.
		if !utf8.Valid(value) {
			return nil, "", fmt.Errorf("key %s of Secret %s is not UTF-8 text", from.Key, from.Name)
		}
		values[name] = string(value)
		read = append(read, secret.ResourceVersion)
	}
	realm, err := builders.Realm(imp.Spec.Realm.Raw, values)
	sum := sha256.Sum256([]byte(strings.Join(read, "/")))
	return realm, fmt.Sprintf("%x", sum[:5]), err
}

// server returns the StatefulSet to take the Job's pod from, or why the import
// has to wait for it.
func (r *KeycloakRealmImportReconciler) server(ctx context.Context, imp *v2beta1.KeycloakRealmImport) (*appsv1.StatefulSet, string, error) {
	key := client.ObjectKey{Namespace: imp.Namespace, Name: imp.Spec.KeycloakCRName}
	kc := &v2beta1.Keycloak{}
	sts := &appsv1.StatefulSet{}
	for _, obj := range []client.Object{kc, sts} {
		if err := r.Get(ctx, key, obj); apierrors.IsNotFound(err) {
			return nil, "Waiting for Keycloak " + key.Name + " and its StatefulSet", nil
		} else if err != nil {
			return nil, "", err
		}
	}
	if !metav1.IsControlledBy(sts, kc) {
		return nil, "", fmt.Errorf("the StatefulSet %s was not made for Keycloak %s", sts.Name, kc.Name)
	}
	hash, err := updateHash(kc)
	if err != nil {
		return nil, "", err
	}
	// A StatefulSet of an earlier spec may run the old image, and an update that
	// stops all pods holds the replicas at zero. Ready is not asked: it can stay
	// true after a failed change.
	if sts.Annotations[updateHashAnnotation] != hash ||
		sts.Annotations[builders.MigratingAnnotation] == strconv.FormatBool(true) ||
		sts.Spec.Replicas == nil || *sts.Spec.Replicas == 0 ||
		sts.Status.ObservedGeneration < sts.Generation || sts.Status.ReadyReplicas == 0 {
		return nil, "Waiting for a ready replica of Keycloak " + kc.Name, nil
	}
	return sts, "", nil
}

// createOwned creates obj as imp's. One that imp already owns is left as it is.
func (r *KeycloakRealmImportReconciler) createOwned(ctx context.Context, imp *v2beta1.KeycloakRealmImport, obj client.Object) error {
	if err := controllerutil.SetControllerReference(imp, obj, r.Scheme); err != nil {
		return err
	}
	err := r.Create(ctx, obj, client.FieldOwner(fieldManager))
	if apierrors.IsAlreadyExists(err) {
		if err = r.Get(ctx, client.ObjectKeyFromObject(obj), obj); err == nil && !metav1.IsControlledBy(obj, imp) {
			err = errors.New("it exists and was not made by the operator")
		}
	}
	if err != nil {
		return fmt.Errorf("could not create %T %s: %w", obj, obj.GetName(), err)
	}
	return nil
}

func jobState(imp *v2beta1.KeycloakRealmImport, job *batchv1.Job) (importState, error) {
	switch {
	case !metav1.IsControlledBy(job, imp):
		return importState{}, fmt.Errorf("the Job %s exists and was not made for this import", job.Name)
	case job.Status.Succeeded > 0:
		return importState{done: true}, nil
	case job.Status.Failed > 0:
		// Its log is not copied: it could hold parts of the realm.
		return importState{started: true, jobFailed: true, problem: "A run of the import Job failed, see the log of Job " + job.Name}, nil
	}
	return importState{started: true}, nil
}

// conditions returns Done, Started and HasErrors. lastTransitionTime moves only
// when the status or the message does.
func (s importState) conditions(imp *v2beta1.KeycloakRealmImport, now metav1.Time) []v2beta1.KeycloakCondition {
	condition := func(kind string, on bool, text string) v2beta1.KeycloakCondition {
		c := v2beta1.KeycloakCondition{Type: kind, Status: metav1.ConditionFalse, Message: new(text),
			ObservedGeneration: new(imp.Generation), LastTransitionTime: now.DeepCopy()}
		if on {
			c.Status = metav1.ConditionTrue
		}
		for _, old := range imp.Status.Conditions {
			if old.Type == kind && old.Status == c.Status && message(old) == text {
				c.LastTransitionTime = old.LastTransitionTime.DeepCopy()
			}
		}
		return c
	}
	return []v2beta1.KeycloakCondition{
		condition(v2beta1.ConditionDone, s.done, ""),
		condition(v2beta1.ConditionStarted, s.started, s.waiting),
		condition(v2beta1.ConditionHasErrors, s.problem != "", s.problem),
	}
}

// SetupWithManager sets up the controller with the Manager.
func (r *KeycloakRealmImportReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&v2beta1.KeycloakRealmImport{}).
		Named("keycloakrealmimport").
		WithOptions(ctrlcontroller.Options{RateLimiter: retryLimiter()}).
		Complete(r)
}
