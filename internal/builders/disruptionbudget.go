package builders

import (
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

// DisruptionBudgetName is the name of the PodDisruptionBudget.
func DisruptionBudgetName(kc *v2beta1.Keycloak) string {
	return kc.Name + "-disruption-budget"
}

// DisruptionBudget returns the PodDisruptionBudget, which lets one server at a
// time be evicted. A count of unavailable servers, unlike a count that must
// stay available, still lets a single server be drained. A server that is not
// ready may always be evicted; a ready one only while all the others are ready.
// The official operator makes no such object.
func DisruptionBudget(kc *v2beta1.Keycloak) *policyv1.PodDisruptionBudget {
	return &policyv1.PodDisruptionBudget{
		APIVersion: "policy/v1", Kind: "PodDisruptionBudget",
		ObjectMeta: objectMeta(kc, DisruptionBudgetName(kc), InstanceLabels(kc)),
		Spec: policyv1.PodDisruptionBudgetSpec{
			MaxUnavailable:             new(intstr.FromInt32(1)),
			Selector:                   &metav1.LabelSelector{MatchLabels: InstanceLabels(kc)},
			UnhealthyPodEvictionPolicy: new(policyv1.AlwaysAllow),
		},
	}
}
