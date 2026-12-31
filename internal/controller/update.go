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
	"fmt"
	"slices"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/wojciech12/gopher-key-operator/internal/builders"
)

// An image change stops every old pod before the first new one starts. How far
// it got is read from the StatefulSet alone, so a restarted operator carries on.
const (
	// The names are the official operator's.
	recreateUpdateAnnotation = "operator.keycloak.org/recreate-update"
	updateReasonAnnotation   = "operator.keycloak.org/update-reason"

	// imageAnnotation is the image the operator last gave the StatefulSet. The
	// container's own can differ: an admission webhook may rewrite it, and
	// comparing with that would stop the pods on every pass.
	imageAnnotation = "operator.keycloak.org/image"
)

// planUpdate changes desired into the next step from live towards it. While
// live would run another image and still has pods, that step is to scale to
// zero and keep the old image.
func planUpdate(desired, live *appsv1.StatefulSet) {
	server := &desired.Spec.Template.Spec.Containers[0]
	at := slices.IndexFunc(live.Spec.Template.Spec.Containers, func(c corev1.Container) bool {
		return c.Name == server.Name
	})
	if at < 0 {
		return
	}
	running := live.Spec.Template.Spec.Containers[at]
	image := live.Annotations[imageAnnotation]
	if image == "" {
		image = running.Image
	}

	for _, key := range []string{recreateUpdateAnnotation, updateReasonAnnotation} {
		if value, ok := live.Annotations[key]; ok {
			desired.Annotations[key] = value
		}
	}
	if image == server.Image {
		if hash, ok := live.Annotations[updateHashAnnotation]; ok && hash != desired.Annotations[updateHashAnnotation] {
			setUpdateType(desired, false, "Image unchanged.")
		}
		return
	}

	setUpdateType(desired, true, fmt.Sprintf("Image changed %s -> %s", image, server.Image))
	if stopped(live) {
		return
	}
	// --optimized only suits the image it was chosen for.
	server.Image, server.Args = running.Image, running.Args
	desired.Spec.Replicas = new(int32(0))
	desired.Annotations[builders.MigratingAnnotation] = strconv.FormatBool(true)
	desired.Annotations[imageAnnotation] = image
	// The new spec is not on the server yet.
	if hash, ok := live.Annotations[updateHashAnnotation]; ok {
		desired.Annotations[updateHashAnnotation] = hash
	}
}

func setUpdateType(sts *appsv1.StatefulSet, recreate bool, reason string) {
	sts.Annotations[recreateUpdateAnnotation] = strconv.FormatBool(recreate)
	sts.Annotations[updateReasonAnnotation] = reason
}

// stopped reports whether no pod of the StatefulSet is left. status.replicas
// counts terminating pods too, but says nothing until the StatefulSet
// controller has seen the scale to zero.
func stopped(sts *appsv1.StatefulSet) bool {
	return sts.Spec.Replicas != nil && *sts.Spec.Replicas == 0 &&
		sts.Status.ObservedGeneration >= sts.Generation && sts.Status.Replicas == 0
}
