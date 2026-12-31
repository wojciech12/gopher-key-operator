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
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

// Plan step 4: a new image waits until the StatefulSet asks for no pod and
// reports none. One that still asks for pods can start one at any moment,
// though it has none now.
func TestPlanUpdateWaitsForTheScaleToZero(t *testing.T) {
	statefulSet := func(image string, replicas int32) *appsv1.StatefulSet {
		return &appsv1.StatefulSet{
			Annotations: map[string]string{imageAnnotation: image},
			Spec: appsv1.StatefulSetSpec{Replicas: &replicas, Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "keycloak", Image: image}}}}},
		}
	}
	for _, tc := range []struct {
		name    string
		asked   int32
		desired int32
		image   string
	}{
		{"still asks for a pod", 1, 0, imageOne},
		{"scaled to zero", 0, 1, imageTwo},
	} {
		live, desired := statefulSet(imageOne, tc.asked), statefulSet(imageTwo, 1)
		planUpdate(desired, live, false)
		if got := desired.Spec.Template.Spec.Containers[0].Image; got != tc.image || *desired.Spec.Replicas != tc.desired {
			t.Errorf("%s: %d replicas of %s, want %d of %s", tc.name, *desired.Spec.Replicas, got, tc.desired, tc.image)
		}
	}
}
