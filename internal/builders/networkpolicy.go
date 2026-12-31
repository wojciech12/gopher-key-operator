package builders

import (
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

// NetworkPolicyEnabled reports whether the Keycloak asks for a NetworkPolicy,
// which it does unless it says otherwise.
func NetworkPolicyEnabled(kc *v2beta1.Keycloak) bool {
	n := kc.Spec.NetworkPolicy
	return n == nil || n.Enabled == nil || *n.Enabled
}

// NetworkPolicyName is the name of the NetworkPolicy.
func NetworkPolicyName(kc *v2beta1.Keycloak) string {
	return kc.Name + "-network-policy"
}

// NetworkPolicy returns the NetworkPolicy, whether or not
// NetworkPolicyEnabled. The JGroups ports are open only to the Keycloak's own
// pods; the others to the sources the spec lists, or to all.
func NetworkPolicy(kc *v2beta1.Keycloak) *networkingv1.NetworkPolicy {
	var spec v2beta1.NetworkPolicySpec
	if kc.Spec.NetworkPolicy != nil {
		kc.Spec.NetworkPolicy.DeepCopyInto(&spec)
	}
	port := func(port int32) networkingv1.NetworkPolicyPort {
		return networkingv1.NetworkPolicyPort{Protocol: new(corev1.ProtocolTCP), Port: new(intstr.FromInt32(port))}
	}
	var rules []networkingv1.NetworkPolicyIngressRule
	open := func(number int32, from []networkingv1.NetworkPolicyPeer) {
		rules = append(rules, networkingv1.NetworkPolicyIngressRule{
			Ports: []networkingv1.NetworkPolicyPort{port(number)},
			From:  from,
		})
	}

	httpPort, httpsPort := podPorts(kc)
	if !tlsConfigured(kc) || httpEnabled(kc) {
		open(httpPort, spec.HTTP)
	}
	if tlsConfigured(kc) {
		open(httpsPort, spec.HTTPS)
	}
	if jgroupsEnabled(kc) {
		rules = append(rules, networkingv1.NetworkPolicyIngressRule{
			Ports: []networkingv1.NetworkPolicyPort{port(discoveryPort), port(jgroupsFDPort)},
			From: []networkingv1.NetworkPolicyPeer{
				{PodSelector: &metav1.LabelSelector{MatchLabels: InstanceLabels(kc)}},
			},
		})
	}
	if managementEndpointEnabled(kc) {
		open(managementPort, spec.Management)
	}

	return &networkingv1.NetworkPolicy{
		APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy",
		ObjectMeta: objectMeta(kc, NetworkPolicyName(kc), InstanceLabels(kc)),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: InstanceLabels(kc)},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress:     rules,
		},
	}
}

// jgroupsEnabled reports whether the pods form a cluster over JGroups.
func jgroupsEnabled(kc *v2beta1.Keycloak) bool {
	f := kc.Spec.Features
	return f == nil || !slices.ContainsFunc(f.Enabled, func(feature string) bool {
		return feature == "multi-site" || feature == "clusterless"
	})
}

// managementEndpointEnabled reports whether the server opens its management
// port. As in the official operator, the last entry of an option wins here and
// a value taken from a Secret reads as false.
func managementEndpointEnabled(kc *v2beta1.Keycloak) bool {
	options := map[string]string{"health-enabled": "true"}
	for _, o := range kc.Spec.AdditionalOptions {
		options[o.Name] = ""
		if o.Value != nil {
			options[o.Name] = *o.Value
		}
	}
	// Java's Boolean.parseBoolean: "true" in any case.
	is := func(name string) bool { return strings.EqualFold(options[name], "true") }
	if is(legacyManagementOption) {
		return false
	}
	_, set := options[managementHealthOption]
	return is("metrics-enabled") || is("health-enabled") && (!set || is(managementHealthOption))
}
