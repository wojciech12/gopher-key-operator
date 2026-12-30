package builders

import (
	"maps"
	"strconv"
	"strings"

	networkingv1 "k8s.io/api/networking/v1"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

// IngressEnabled reports whether the Keycloak asks for an Ingress, which it
// does unless it says otherwise.
func IngressEnabled(kc *v2beta1.Keycloak) bool {
	i := kc.Spec.Ingress
	return i == nil || i.Enabled == nil || *i.Enabled
}

// IngressName is the name of the Ingress.
func IngressName(kc *v2beta1.Keycloak) string {
	return kc.Name + "-ingress"
}

// Ingress returns the Ingress, whether or not IngressEnabled. Its annotations
// ask for TLS passthrough when the server has TLS and edge termination when it
// does not; the spec's annotations replace them, for re-encryption for one.
func Ingress(kc *v2beta1.Keycloak) *networkingv1.Ingress {
	protocol, termination, portName := "HTTP", "edge", httpPortName
	if tlsConfigured(kc) {
		protocol, termination, portName = "HTTPS", "passthrough", httpsPortName
	}
	annotations := map[string]string{
		"nginx.ingress.kubernetes.io/backend-protocol": protocol,
		"route.openshift.io/termination":               termination,
	}
	labels := map[string]string{}
	spec := kc.Spec.Ingress
	if spec != nil {
		maps.Copy(annotations, spec.Annotations)
		maps.Copy(labels, spec.Labels)
	}
	maps.Copy(labels, instanceLabels(kc))

	rule := networkingv1.IngressRule{
		HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{{
			PathType: new(networkingv1.PathTypeImplementationSpecific),
			Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{
				Name: ServiceName(kc),
				Port: networkingv1.ServiceBackendPort{Name: portName},
			}},
		}}}}

	meta := objectMeta(kc, IngressName(kc), labels)
	meta.Annotations = annotations
	ingress := &networkingv1.Ingress{
		APIVersion: "networking.k8s.io/v1", Kind: "Ingress",
		ObjectMeta: meta,
	}
	if spec != nil && spec.ClassName != nil {
		ingress.Spec.IngressClassName = new(*spec.ClassName)
	}
	if h := kc.Spec.Hostname; h != nil && h.Hostname != nil {
		rule.Host = host(*h.Hostname)
		if spec != nil && spec.TLSSecret != nil {
			ingress.Spec.TLS = []networkingv1.IngressTLS{{Hosts: []string{rule.Host}, SecretName: *spec.TLSSecret}}
		}
	}
	ingress.Spec.Rules = []networkingv1.IngressRule{rule}
	return ingress
}

// host returns the host of a hostname given as a URL, and any other hostname
// as it is. It reads http, https, ftp and file URLs as leniently as Java's
// java.net.URL, which the official operator uses, where Go's url.Parse refuses
// some of them.
func host(hostname string) string {
	trimmed := strings.TrimFunc(hostname, func(r rune) bool { return r <= ' ' })
	scheme, rest, found := strings.Cut(trimmed, ":")
	if !found {
		return hostname
	}
	switch strings.ToLower(scheme) {
	case "http", "https", "ftp", "file":
	default:
		// "keycloak.example.com:8443" has no protocol Java knows.
		return hostname
	}
	authority, found := strings.CutPrefix(rest, "//")
	if !found {
		return ""
	}
	if end := strings.IndexAny(authority, "/?#"); end >= 0 {
		authority = authority[:end]
	}
	switch strings.Count(authority, "@") {
	case 0:
	case 1:
		authority = authority[strings.Index(authority, "@")+1:]
	default:
		return ""
	}

	var name, port string
	if strings.HasPrefix(authority, "[") {
		end := strings.Index(authority, "]")
		if end < 0 {
			return hostname
		}
		name, port = authority[:end+1], authority[end+1:]
		if port != "" && !strings.HasPrefix(port, ":") {
			return hostname
		}
		port = strings.TrimPrefix(port, ":")
	} else {
		name, port, _ = strings.Cut(authority, ":")
		if strings.ContainsAny(name, `[]\`) {
			return hostname
		}
	}
	if port != "" {
		// Java refuses the URL for a port that is no number, or below -1.
		if n, err := strconv.ParseInt(port, 10, 32); err != nil || n < -1 {
			return hostname
		}
	}
	return name
}
