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
	"fmt"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// refusals says why pods that sts asks for do not exist. Kubernetes can refuse
// to create a pod, for a missing service account, a quota or a security rule.
// There is then no pod whose status could say so: the StatefulSet controller
// writes it down only in an Event on the StatefulSet.
//
// Events stay for a while after the pod was created after all, so only a pod
// that is missing is asked about, and only its newest attempt counts. The
// reason is an addition to the status: an error here leaves the rest of what
// the pass saw to be reported.
func (r *KeycloakReconciler) refusals(ctx context.Context, sts *appsv1.StatefulSet, pods []corev1.Pod) ([]string, error) {
	missing := map[string]bool{}
	if sts.Spec.Replicas != nil {
		for i := range *sts.Spec.Replicas {
			missing[fmt.Sprintf("%s-%d", sts.Name, i)] = true
		}
	}
	for _, pod := range pods {
		delete(missing, pod.Name)
	}
	if len(missing) == 0 {
		return nil, nil
	}
	events := &corev1.EventList{}
	// The UID leaves out an earlier StatefulSet of the same name.
	if err := r.List(ctx, events, client.InNamespace(sts.Namespace),
		client.MatchingFields{"involvedObject.uid": string(sts.UID)}); err != nil {
		return nil, fmt.Errorf("could not list the Events of StatefulSet %s: %w", sts.Name, err)
	}

	// An empty refusal is an attempt that succeeded.
	type attempt struct {
		at      metav1.Time
		refusal string
	}
	newest := map[string]attempt{}
	for _, event := range events.Items {
		// The reason tells the attempts apart: the message's wording differs
		// between Kubernetes versions.
		if event.Reason != "FailedCreate" && event.Reason != "SuccessfulCreate" {
			continue
		}
		_, message, _ := strings.Cut(event.Message, " Pod ")
		name, outcome, _ := strings.Cut(message, " in StatefulSet "+sts.Name+" ")
		if !missing[name] {
			continue
		}
		// Only a refusal has this part.
		_, refusal, _ := strings.Cut(outcome, "failed error: ")
		// Times are whole seconds, and in a tie the success counts.
		last, seen := newest[name]
		if !seen || last.at.Before(&event.LastTimestamp) || last.at.Equal(&event.LastTimestamp) && refusal == "" {
			newest[name] = attempt{event.LastTimestamp, refusal}
		}
	}

	var refusals []string
	for name, a := range newest {
		if a.refusal != "" {
			refusals = append(refusals, fmt.Sprintf("%s: FailedCreate: %s", name, a.refusal))
		}
	}
	slices.Sort(refusals)
	return refusals, nil
}
