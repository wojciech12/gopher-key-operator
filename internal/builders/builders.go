// Package builders returns the objects a Keycloak asks for, as the official
// operator builds them at release 26.8.4, except the PodDisruptionBudget, which
// it does not make. The builders make no API calls and
// never change the Keycloak they are given. Owner references and the hashes of
// referenced Secrets and ConfigMaps are not set here.
//
// testdata/official holds the official operator's own output for a set of
// Keycloaks, and how it was recorded.
package builders

import (
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

const (
	instanceLabel  = "app.kubernetes.io/instance"
	componentLabel = "app.kubernetes.io/component"

	defaultHTTPPort  int32 = 8080
	defaultHTTPSPort int32 = 8443
	// spec.httpManagement is not supported, so the management port is fixed.
	managementPort int32 = 9000

	discoveryPort int32 = 7800
	jgroupsFDPort int32 = 57800

	httpPortName       = "http"
	httpsPortName      = "https"
	managementPortName = "management"
)

// InstanceLabels selects the pods and names the resources of one Keycloak.
func InstanceLabels(kc *v2beta1.Keycloak) map[string]string {
	return map[string]string{
		"app":                          "keycloak",
		"app.kubernetes.io/managed-by": "keycloak-operator",
		instanceLabel:                  kc.Name,
	}
}

func objectMeta(kc *v2beta1.Keycloak, name string, labels map[string]string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: kc.Namespace, Labels: labels}
}

// tlsConfigured reports whether the server listens on HTTPS. A name of only
// characters up to U+0020, which Java's String.trim drops, does not count.
func tlsConfigured(kc *v2beta1.Keycloak) bool {
	h := kc.Spec.HTTP
	return h != nil && h.TLSSecret != nil &&
		strings.ContainsFunc(*h.TLSSecret, func(r rune) bool { return r > ' ' })
}

func httpEnabled(kc *v2beta1.Keycloak) bool {
	h := kc.Spec.HTTP
	return h != nil && h.HTTPEnabled != nil && *h.HTTPEnabled
}

// podPorts returns the ports the server listens on for HTTP and HTTPS.
func podPorts(kc *v2beta1.Keycloak) (httpPort, httpsPort int32) {
	httpPort, httpsPort = defaultHTTPPort, defaultHTTPSPort
	if h := kc.Spec.HTTP; h != nil {
		if h.HTTPPort != nil {
			httpPort = *h.HTTPPort
		}
		if h.HTTPSPort != nil {
			httpsPort = *h.HTTPSPort
		}
	}
	return httpPort, httpsPort
}
