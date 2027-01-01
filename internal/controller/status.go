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
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
	"github.com/wojciech12/gopher-key-operator/internal/builders"
	"github.com/wojciech12/gopher-key-operator/internal/distconfig"
)

// report collects what a pass has to say. The conditions built from it follow
// the official operator's KeycloakStatusAggregator at 26.8.4.
type report struct {
	notReady []string
	rolling  []string
	// errors turn HasErrors on and keep Ready from turning on; messages are
	// shown under HasErrors without doing either.
	errors   []string
	messages []string
	// recreated says how the last update was done, or is nil before the first.
	recreated    *bool
	updateReason string
}

func (rep *report) warn(format string, args ...any) {
	rep.messages = append(rep.messages, "warning: "+fmt.Sprintf(format, args...))
}

// conditions returns the four conditions. One that the report says nothing
// about keeps what it had, and lastTransitionTime moves only when the status or
// the message does.
func (rep *report) conditions(kc *v2beta1.Keycloak, now metav1.Time) []v2beta1.KeycloakCondition {
	generation := kc.Generation
	observed := func(kind string, status metav1.ConditionStatus, messages []string) v2beta1.KeycloakCondition {
		return v2beta1.KeycloakCondition{Type: kind, Status: status,
			Message: new(strings.Join(messages, "\n")), ObservedGeneration: new(generation)}
	}
	unobserved := func(kind string) v2beta1.KeycloakCondition {
		return v2beta1.KeycloakCondition{Type: kind, Status: metav1.ConditionUnknown}
	}

	ready := unobserved(v2beta1.ConditionReady)
	switch {
	case len(rep.notReady) > 0:
		ready = observed(ready.Type, metav1.ConditionFalse, rep.notReady)
	case len(rep.errors) == 0:
		ready = observed(ready.Type, metav1.ConditionTrue, nil)
	}
	readySeen := ready.ObservedGeneration != nil

	hasErrors := unobserved(v2beta1.ConditionHasErrors)
	messages := slices.Concat(rep.errors, rep.messages)
	switch {
	case len(rep.errors) > 0:
		hasErrors = observed(hasErrors.Type, metav1.ConditionTrue, messages)
	case readySeen:
		hasErrors = observed(hasErrors.Type, metav1.ConditionFalse, messages)
	}

	rolling := unobserved(v2beta1.ConditionRollingUpdate)
	switch {
	case len(rep.rolling) > 0:
		rolling = observed(rolling.Type, metav1.ConditionTrue, rep.rolling)
	case readySeen:
		rolling = observed(rolling.Type, metav1.ConditionFalse, nil)
	}

	recreateUsed := unobserved(v2beta1.ConditionRecreateUpdateUsed)
	if rep.recreated != nil {
		status := metav1.ConditionFalse
		if *rep.recreated {
			status = metav1.ConditionTrue
		}
		recreateUsed = observed(recreateUsed.Type, status, []string{rep.updateReason})
	}

	conditions := []v2beta1.KeycloakCondition{ready, hasErrors, rolling, recreateUsed}
	for i := range conditions {
		c := &conditions[i]
		at := slices.IndexFunc(kc.Status.Conditions, func(o v2beta1.KeycloakCondition) bool { return o.Type == c.Type })
		switch {
		case at >= 0 && c.ObservedGeneration == nil:
			*c = *kc.Status.Conditions[at].DeepCopy()
		case at >= 0 && c.Status == kc.Status.Conditions[at].Status && message(*c) == message(kc.Status.Conditions[at]):
			c.LastTransitionTime = kc.Status.Conditions[at].LastTransitionTime.DeepCopy()
		case c.ObservedGeneration != nil:
			c.LastTransitionTime = now.DeepCopy()
		}
	}
	return conditions
}

func message(c v2beta1.KeycloakCondition) string {
	if c.Message == nil {
		return ""
	}
	return *c.Message
}

func isTrue(conditions []v2beta1.KeycloakCondition, kind string) bool {
	return slices.ContainsFunc(conditions, func(c v2beta1.KeycloakCondition) bool {
		return c.Type == kind && c.Status == metav1.ConditionTrue
	})
}

// errorStatus reports a pass that could not finish. What it did not get to
// observe stays as it was.
func errorStatus(kc *v2beta1.Keycloak, err error, now metav1.Time) v2beta1.KeycloakStatus {
	rep := report{errors: []string{"Error performing operations:\n" + err.Error()}}
	status := *kc.Status.DeepCopy()
	status.ObservedGeneration = new(kc.Generation)
	status.Conditions = rep.conditions(kc, now)
	return status
}

// observedStatus reports a finished pass from the StatefulSet it applied.
func observedStatus(kc *v2beta1.Keycloak, seen observation, now metav1.Time) v2beta1.KeycloakStatus {
	var rep report
	warnPodTemplate(kc, &rep)

	sts := seen.statefulSet
	// A status written for an earlier spec says nothing about this one.
	if sts.Status.ObservedGeneration < sts.Generation {
		rep.notReady = append(rep.notReady, "Waiting for deployment status")
	} else if sts.Status.ReadyReplicas < instances(kc) {
		rep.notReady = append(rep.notReady, "Waiting for more replicas")
		rep.notReady = append(rep.notReady, podProblems(seen.pods)...)
		rep.notReady = append(rep.notReady, seen.refusals...)
	}
	if sts.Annotations[builders.MigratingAnnotation] == strconv.FormatBool(true) {
		rep.notReady = append(rep.notReady, "Performing Keycloak update, scaling down the deployment")
	} else if isRolling(sts) {
		rep.rolling = append(rep.rolling, "Rolling out deployment update")
	}
	if seen.unread != nil {
		rep.errors = append(rep.errors, seen.unread.Error())
	}
	if len(seen.missingConfigMaps) > 0 {
		rep.warn("The following ConfigMaps are missing: %s", strings.Join(seen.missingConfigMaps, ", "))
	}
	if len(seen.missingSecrets) > 0 {
		rep.warn("The following Secrets are missing: %s", strings.Join(seen.missingSecrets, ", "))
	}
	var firstClass []string
	for _, o := range kc.Spec.AdditionalOptions {
		if slices.Contains(distconfig.FirstClass, o.Name) && !slices.Contains(firstClass, o.Name) {
			firstClass = append(firstClass, o.Name)
		}
	}
	if len(firstClass) > 0 {
		rep.warn("You need to specify these fields as the first-class citizen of the CR: %s", strings.Join(firstClass, ","))
	}
	if used, ok := sts.Annotations[recreateUpdateAnnotation]; ok {
		rep.recreated = new(used == strconv.FormatBool(true))
		rep.updateReason = sts.Annotations[updateReasonAnnotation]
	}

	return v2beta1.KeycloakStatus{
		Selector:           new(selector(kc)),
		Instances:          new(sts.Status.ReadyReplicas),
		ObservedGeneration: new(kc.Generation),
		Conditions:         rep.conditions(kc, now),
	}
}

// instances returns how many servers the spec asks for.
func instances(kc *v2beta1.Keycloak) int32 {
	if kc.Spec.Instances != nil {
		return *kc.Spec.Instances
	}
	return 1
}

// selector returns the pods' labels in the official operator's order.
func selector(kc *v2beta1.Keycloak) string {
	labels := builders.InstanceLabels(kc)
	keys := []string{"app", "app.kubernetes.io/managed-by", "app.kubernetes.io/instance"}
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+labels[key])
	}
	return strings.Join(parts, ",")
}

// podProblems says why pods or containers are not starting. It leaves the
// servers' logs out: they could hold secrets.
func podProblems(pods []corev1.Pod) []string {
	var problems []string
	for _, pod := range pods {
		for _, c := range pod.Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
				problems = append(problems, fmt.Sprintf("%s: %s: %s", pod.Name, c.Reason, c.Message))
			}
		}
		for _, c := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
			if w := c.State.Waiting; w != nil && w.Reason != "ContainerCreating" && w.Reason != "PodInitializing" {
				problems = append(problems, fmt.Sprintf("%s: %s: %s", pod.Name, w.Reason, w.Message))
			}
		}
	}
	slices.Sort(problems)
	return problems
}

func isRolling(sts *appsv1.StatefulSet) bool {
	s := sts.Status
	return s.CurrentRevision != "" && s.UpdateRevision != "" && s.CurrentRevision != s.UpdateRevision
}

// warnPodTemplate names the parts of unsupported.podTemplate that the operator
// replaces.
func warnPodTemplate(kc *v2beta1.Keycloak, rep *report) {
	u := kc.Spec.Unsupported
	if u == nil || u.PodTemplate == nil {
		return
	}
	template := u.PodTemplate
	if template.Name != "" {
		rep.warn("The name of the podTemplate cannot be modified")
	}
	if template.Namespace != "" {
		rep.warn("The namespace of the podTemplate cannot be modified")
	}
	if len(template.Spec.Containers) > 0 {
		c := template.Spec.Containers[0]
		if c.Name != "" {
			rep.warn("The name of the keycloak container cannot be modified")
		}
		if c.Image != "" {
			rep.warn("The image of the keycloak container cannot be modified using podTemplate")
		}
		if len(c.Resources.Requests)+len(c.Resources.Limits)+len(c.Resources.Claims) > 0 {
			rep.warn("Resources requirements of the Keycloak container cannot be modified using podTemplate")
		}
	}
	if len(template.Spec.ImagePullSecrets) > 0 {
		rep.warn("The imagePullSecrets of the keycloak container cannot be modified using podTemplate")
	}
}
