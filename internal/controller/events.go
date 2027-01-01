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
	"regexp"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
	"github.com/wojciech12/gopher-key-operator/internal/builders"
)

// An Event says that something changed, the status says how things are now. One
// is recorded only after the write that holds the change, so that a pass with
// the same result, or one that read a stale object, records nothing.
//
// +kubebuilder:rbac:groups=events.k8s.io,namespace=gopher-key-operator-system,resources=events,verbs=create;patch

// event is what an Event says. Every note is a fixed text: an error can quote a
// value read from a Secret, so the status alone holds it.
type event struct {
	kind, reason, action, note string
}

// reconciling is the action of the Events of a pass.
const reconciling = "Reconcile"

var (
	eventReady           = event{corev1.EventTypeNormal, "Ready", reconciling, "Became ready"}
	eventNotReady        = event{corev1.EventTypeWarning, "NotReady", reconciling, "Lost readiness, see the Ready condition"}
	eventFailed          = event{corev1.EventTypeWarning, "ReconcileFailed", reconciling, "A pass failed for a new reason, see the HasErrors condition"}
	eventUpdateStarted   = event{corev1.EventTypeNormal, "UpdateStarted", "Update", "Started an update of the servers"}
	eventUpdateFinished  = event{corev1.EventTypeNormal, "UpdateFinished", "Update", "Finished the update of the servers"}
	eventImported        = event{corev1.EventTypeNormal, "RealmImported", "Import", "The realm import finished"}
	eventImportFailed    = event{corev1.EventTypeWarning, "RealmImportFailed", "Import", "A run of the import Job failed, see its log"}
	eventClientWritten   = event{corev1.EventTypeNormal, "ClientWritten", "Write", "Wrote the client to the server"}
	eventClientRefused   = event{corev1.EventTypeWarning, "ClientNotWritten", "Write", "Could not write the client, see the HasErrors condition"}
	eventClientUndeleted = event{corev1.EventTypeWarning, "ClientNotDeleted", "Delete", "Could not delete the client, see the HasErrors condition"}
)

// record records e on obj. Without a recorder, as in most tests, it does nothing.
func record(recorder events.EventRecorder, obj runtime.Object, e event) {
	if recorder != nil {
		recorder.Eventf(obj, nil, e.kind, e.reason, e.action, "%s", e.note)
	}
}

// varying is what of an error's text can differ between passes that fail for
// one reason: a time, and the port a connection was made from.
var varying = regexp.MustCompile(`\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d[0-9.:+Z-]*( [+-]\d{4} \w+)?( m=[+-][0-9.]+)?|:\d+->`)

// newProblem says whether HasErrors turned on, or gives another reason than before.
func newProblem(before, after []v2beta1.KeycloakCondition) bool {
	was, is := find(before, v2beta1.ConditionHasErrors), find(after, v2beta1.ConditionHasErrors)
	return is.Status == metav1.ConditionTrue && (was.Status != metav1.ConditionTrue || varying.ReplaceAllString(message(was), "") != varying.ReplaceAllString(message(is), ""))
}

func find(conditions []v2beta1.KeycloakCondition, kind string) v2beta1.KeycloakCondition {
	for _, c := range conditions {
		if c.Type == kind {
			return c
		}
	}
	return v2beta1.KeycloakCondition{}
}

// updatingAnnotation stays on the StatefulSet from the start of an update until
// every server runs it. The status cannot tell: between the stop of the old
// servers and the StatefulSet controller seeing the new ones, it shows no update.
const updatingAnnotation = "operator.keycloak.org/updating"

// trackUpdate keeps updatingAnnotation on desired and says whether the step from
// live to it starts or ends an update. live is empty without a StatefulSet.
func trackUpdate(desired, live *appsv1.StatefulSet) (started, finished bool) {
	_, was := live.Annotations[updatingAnnotation]
	cache, known := live.Annotations[cacheAnnotation]
	image, marked := live.Annotations[imageAnnotation]
	busy := desired.Annotations[builders.MigratingAnnotation] == strconv.FormatBool(true) || isRolling(live) ||
		marked && image != desired.Annotations[imageAnnotation] ||
		known && cache != desired.Annotations[cacheAnnotation]
	finished = was && !busy && live.Status.ObservedGeneration >= live.Generation &&
		desired.Spec.Replicas != nil && live.Status.ReadyReplicas >= *desired.Spec.Replicas
	if busy || was && !finished {
		desired.Annotations[updatingAnnotation] = "true"
	}
	return busy && !was, finished
}
