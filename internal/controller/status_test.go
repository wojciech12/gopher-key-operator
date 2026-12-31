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
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

// Plan step 3: the conditions, warnings and lastTransitionTime are the official
// operator's, from its KeycloakStatusAggregator at 26.8.4.
func TestStatusFollowsTheOfficialAggregator(t *testing.T) {
	first := metav1.NewTime(time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC))
	later := metav1.NewTime(first.Add(time.Hour))
	kc := &v2beta1.Keycloak{
		Name: "example-kc", Generation: 2,
		Spec: v2beta1.KeycloakSpec{
			Instances: new(int32(1)),
			AdditionalOptions: []v2beta1.ValueOrSecret{
				{Name: "db-url-host", Value: new("postgres")},
				{Name: logLevelOption, Value: new("debug")},
			},
			Unsupported: &v2beta1.UnsupportedSpec{PodTemplate: &corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Image: "mine"}}},
			}},
		},
	}
	sts := &appsv1.StatefulSet{Generation: 1, Status: appsv1.StatefulSetStatus{
		ObservedGeneration: 1, ReadyReplicas: 1, CurrentRevision: "a", UpdateRevision: "b",
	}}
	seen := observation{statefulSet: sts, missingConfigMaps: []string{cacheName, "ca"}}

	condition := func(kind string, status metav1.ConditionStatus, message string, at metav1.Time) v2beta1.KeycloakCondition {
		return v2beta1.KeycloakCondition{Type: kind, Status: status, Message: &message,
			ObservedGeneration: new(int64(2)), LastTransitionTime: &at}
	}
	warnings := "warning: The image of the keycloak container cannot be modified using podTemplate\n" +
		"warning: The following ConfigMaps are missing: cache, ca\n" +
		"warning: You need to specify these fields as the first-class citizen of the CR: db-url-host"
	unknown := v2beta1.KeycloakCondition{Type: "RecreateUpdateUsed", Status: metav1.ConditionUnknown}

	kc.Status = observedStatus(kc, seen, first)
	want := []v2beta1.KeycloakCondition{
		condition("Ready", metav1.ConditionTrue, "", first),
		condition("HasErrors", metav1.ConditionFalse, warnings, first),
		condition("RollingUpdate", metav1.ConditionTrue, "Rolling out deployment update", first),
		unknown,
	}
	if diff := cmp.Diff(want, kc.Status.Conditions); diff != "" {
		t.Fatalf("first status (-want +got):\n%s", diff)
	}

	// A new generation of the StatefulSet that its controller has not seen: the
	// replicas it reports belong to the old one.
	sts.Generation = 2
	sts.Status.CurrentRevision = "b"
	got := observedStatus(kc, seen, later).Conditions
	want = []v2beta1.KeycloakCondition{
		condition("Ready", metav1.ConditionFalse, "Waiting for deployment status", later),
		// Unchanged, so its time stays.
		condition("HasErrors", metav1.ConditionFalse, warnings, first),
		condition("RollingUpdate", metav1.ConditionFalse, "", later),
		unknown,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("second status (-want +got):\n%s", diff)
	}

	// The StatefulSet's controller has seen it, and no replica is ready yet.
	sts.Status.ObservedGeneration = 2
	sts.Status.ReadyReplicas = 0
	got = observedStatus(kc, seen, later).Conditions
	if diff := cmp.Diff(condition("Ready", metav1.ConditionFalse, "Waiting for more replicas", later), got[0]); diff != "" {
		t.Fatalf("status without ready replicas (-want +got):\n%s", diff)
	}
}

// Plan step 3: the status says why a pod does not start, and never what a
// server logged.
func TestStatusNamesWhyPodsDoNotStart(t *testing.T) {
	waiting := func(reason, message string) []corev1.ContainerStatus {
		return []corev1.ContainerStatus{{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: message}}}}
	}
	seen := observation{
		statefulSet: &appsv1.StatefulSet{},
		pods: []corev1.Pod{
			{Name: "kc-2", Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled,
				Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "0/1 nodes are available"}}}},
			{Name: "kc-1", Status: corev1.PodStatus{ContainerStatuses: waiting("ContainerCreating", "")}},
			{Name: "kc-0", Status: corev1.PodStatus{
				InitContainerStatuses: waiting("ImagePullBackOff", "Back-off pulling image"),
				ContainerStatuses: []corev1.ContainerStatus{{LastTerminationState: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{Message: "a line of the log"}}}},
			}},
		},
	}
	got := message(observedStatus(&v2beta1.Keycloak{}, seen, metav1.Now()).Conditions[0])
	want := "Waiting for more replicas\n" +
		"kc-0: ImagePullBackOff: Back-off pulling image\n" +
		"kc-2: Unschedulable: 0/1 nodes are available"
	if got != want {
		t.Fatalf("Ready message %q, want %q", got, want)
	}
}

// Plan step 3: what each pass says of a server of two pods. A registry Secret
// in the pod template is dropped, which the official operator warns about.
func TestStatusConditions(t *testing.T) {
	pods := func(total, ready int32) observation {
		return observation{statefulSet: &appsv1.StatefulSet{
			Status: appsv1.StatefulSetStatus{Replicas: total, ReadyReplicas: ready}}}
	}
	keycloak := func() *v2beta1.Keycloak {
		return &v2beta1.Keycloak{Spec: v2beta1.KeycloakSpec{Instances: new(int32(2))}}
	}
	ready := func(s v2beta1.KeycloakStatus) metav1.ConditionStatus { return s.Conditions[0].Status }
	for _, tc := range []struct {
		name      string
		seen      observation
		ready     metav1.ConditionStatus
		instances int32
	}{
		{"all pods ready", pods(2, 2), metav1.ConditionTrue, 2},
		{"a pod missing", pods(1, 1), metav1.ConditionFalse, 1},
		{"a pod not ready", pods(2, 1), metav1.ConditionFalse, 1},
		{"no pod ready", pods(2, 0), metav1.ConditionFalse, 0},
	} {
		got := observedStatus(keycloak(), tc.seen, metav1.Now())
		if ready(got) != tc.ready || *got.Instances != tc.instances {
			t.Errorf("%s: Ready %s with %d instances, want %s with %d",
				tc.name, ready(got), *got.Instances, tc.ready, tc.instances)
		}
	}

	// A failed pass knows nothing new about the pods.
	kc := keycloak()
	failed := errorStatus(kc, errors.New("refused"), metav1.Now())
	if ready(failed) != metav1.ConditionUnknown {
		t.Errorf("an error alone reads as Ready %s", ready(failed))
	}
	kc.Status = observedStatus(kc, pods(2, 1), metav1.Now())
	if got := ready(errorStatus(kc, errors.New("refused"), metav1.Now())); got != metav1.ConditionFalse {
		t.Errorf("an error turns Ready False into %s", got)
	}

	kc = keycloak()
	kc.Spec.Unsupported = &v2beta1.UnsupportedSpec{PodTemplate: &corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{ImagePullSecrets: []corev1.LocalObjectReference{{Name: "registry"}}}}}
	got := message(observedStatus(kc, pods(2, 2), metav1.Now()).Conditions[1])
	want := "warning: The imagePullSecrets of the keycloak container cannot be modified using podTemplate"
	if got != want {
		t.Errorf("HasErrors message %q, want %q", got, want)
	}
}
