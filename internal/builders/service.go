package builders

import (
	"fmt"
	"maps"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

var serviceType = metav1.TypeMeta{APIVersion: "v1", Kind: "Service"}

// ServiceName is the name of the main Service.
func ServiceName(kc *v2beta1.Keycloak) string {
	if h := kc.Spec.HTTP; h != nil && h.ServiceName != nil {
		return *h.ServiceName
	}
	return kc.Name + "-service"
}

// DiscoveryServiceName is the name of the headless discovery Service.
func DiscoveryServiceName(kc *v2beta1.Keycloak) string {
	return kc.Name + "-discovery"
}

// Service returns the main Service. The spec's labels replace the operator's
// own of the same key.
func Service(kc *v2beta1.Keycloak) *corev1.Service {
	labels := InstanceLabels(kc)
	var annotations map[string]string
	httpPort, httpsPort := podPorts(kc)
	serviceHTTP, serviceHTTPS := servicePorts(kc)
	if h := kc.Spec.HTTP; h != nil {
		maps.Copy(labels, h.Labels)
		annotations = maps.Clone(h.Annotations)
	}

	port := func(name string, port, target int32) corev1.ServicePort {
		return corev1.ServicePort{Name: name, Protocol: corev1.ProtocolTCP, Port: port, TargetPort: intstr.FromInt32(target)}
	}
	var ports []corev1.ServicePort
	if !tlsConfigured(kc) || httpEnabled(kc) {
		ports = append(ports, port(httpPortName, serviceHTTP, httpPort))
	}
	if tlsConfigured(kc) {
		ports = append(ports, port(httpsPortName, serviceHTTPS, httpsPort))
	}
	ports = append(ports, corev1.ServicePort{Name: managementPortName, Protocol: corev1.ProtocolTCP, Port: managementPort})

	meta := objectMeta(kc, ServiceName(kc), labels)
	meta.Annotations = annotations
	return &corev1.Service{
		TypeMeta:   serviceType,
		ObjectMeta: meta,
		Spec:       corev1.ServiceSpec{Selector: InstanceLabels(kc), Ports: ports},
	}
}

// servicePorts returns the main Service's ports for HTTP and HTTPS.
func servicePorts(kc *v2beta1.Keycloak) (httpPort, httpsPort int32) {
	httpPort, httpsPort = podPorts(kc)
	if h := kc.Spec.HTTP; h != nil {
		if h.ServiceHTTPPort != nil {
			httpPort = *h.ServiceHTTPPort
		}
		if h.ServiceHTTPSPort != nil {
			httpsPort = *h.ServiceHTTPSPort
		}
	}
	return httpPort, httpsPort
}

// ServiceURL is the server's address inside the cluster, through the main
// Service, and whether it is HTTPS, which it is whenever the server has a
// certificate.
func ServiceURL(kc *v2beta1.Keycloak, relativePath string) (string, bool) {
	scheme := httpPortName
	port, httpsPort := servicePorts(kc)
	https := tlsConfigured(kc)
	if https {
		scheme, port = httpsPortName, httpsPort
	}
	return fmt.Sprintf("%s://%s.%s.svc:%d%s", scheme, ServiceName(kc), kc.Namespace, port, relativePath), https
}

// RelativePath returns the path the server's own paths are under, without a
// trailing slash, or "". secrets holds the option's value if a Secret has it.
func RelativePath(kc *v2beta1.Keycloak, secrets map[SecretKey]string) (string, error) {
	path, _, err := probeOption(kc, HTTPPathOption, secrets)
	path = strings.Trim(path, "/")
	if err != nil || path == "" {
		return "", err
	}
	return "/" + path, nil
}

// DiscoveryService returns the headless Service that the pods find each other
// through, before they are ready too.
func DiscoveryService(kc *v2beta1.Keycloak) *corev1.Service {
	return &corev1.Service{
		TypeMeta:   serviceType,
		ObjectMeta: objectMeta(kc, DiscoveryServiceName(kc), InstanceLabels(kc)),
		Spec: corev1.ServiceSpec{
			Selector:                 InstanceLabels(kc),
			ClusterIP:                corev1.ClusterIPNone,
			PublishNotReadyAddresses: true,
			Ports:                    []corev1.ServicePort{{Name: "tcp", Protocol: corev1.ProtocolTCP, Port: discoveryPort}},
		},
	}
}
