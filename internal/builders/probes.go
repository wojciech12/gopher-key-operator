package builders

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

// The additionalOptions that decide where the probes go.
const (
	legacyManagementOption = "legacy-observability-interface"
	managementHealthOption = "http-management-health-enabled"
	managementSchemeOption = "http-management-scheme"
	managementPathOption   = "http-management-relative-path"
)

// HTTPPathOption is the option that moves the server's paths under another one.
const HTTPPathOption = "http-relative-path"

// SecretKey names one key of a Secret in the Keycloak's namespace.
type SecretKey struct {
	Name string
	Key  string
}

// probeEndpoint is where the health checks of the server answer.
type probeEndpoint struct {
	scheme corev1.URIScheme
	port   int32
	// path ends in "/".
	path string
}

// probeOption returns the value of an option the probes depend on, and whether
// the Keycloak sets it. The first entry of the name counts, and its value goes
// before its Secret. An optional Secret that was not passed in leaves the option
// unset, as it leaves the server's variable; the official operator stops there.
func probeOption(kc *v2beta1.Keycloak, name string, secrets map[SecretKey]string) (string, bool, error) {
	for _, o := range kc.Spec.AdditionalOptions {
		if o.Name != name {
			continue
		}
		if o.Value != nil {
			return *o.Value, true, nil
		}
		if o.Secret == nil {
			return "", false, fmt.Errorf("option %s has neither a value nor a secret", name)
		}
		value, ok := secrets[SecretKey{Name: o.Secret.Name, Key: o.Secret.Key}]
		if !ok {
			if o.Secret.Optional != nil && *o.Secret.Optional {
				return "", false, nil
			}
			return "", false, fmt.Errorf("option %s decides where the probes go, and key %q of Secret %q was not passed in",
				name, o.Secret.Key, o.Secret.Name)
		}
		return value, true, nil
	}
	return "", false, nil
}

// endpoint follows the official operator: the management port, unless the
// server is told to answer health checks on its main port.
func endpoint(kc *v2beta1.Keycloak, secrets map[SecretKey]string) (probeEndpoint, error) {
	e := probeEndpoint{scheme: corev1.URISchemeHTTP, port: managementPort, path: "/"}
	httpPort, httpsPort := podPorts(kc)
	mainPort := httpPort
	if tlsConfigured(kc) {
		e.scheme, mainPort = corev1.URISchemeHTTPS, httpsPort
	}

	legacy, _, err := probeOption(kc, legacyManagementOption, secrets)
	if err != nil {
		return e, err
	}
	health, healthSet, err := probeOption(kc, managementHealthOption, secrets)
	if err != nil {
		return e, err
	}
	if !strings.EqualFold(legacy, "true") && (!healthSet || strings.EqualFold(health, "true")) {
		scheme, _, err := probeOption(kc, managementSchemeOption, secrets)
		if err != nil {
			return e, err
		}
		if scheme == "http" {
			e.scheme = corev1.URISchemeHTTP
		}
	} else {
		e.port = mainPort
	}

	for _, name := range []string{managementPathOption, HTTPPathOption} {
		path, set, err := probeOption(kc, name, secrets)
		if err != nil {
			return e, err
		}
		if set {
			e.path = strings.TrimSuffix(path, "/") + "/"
			break
		}
	}
	return e, nil
}

func (e probeEndpoint) probe(check string, period, failures int32) *corev1.Probe {
	return &corev1.Probe{
		PeriodSeconds:    period,
		FailureThreshold: failures,
		HTTPGet: &corev1.HTTPGetAction{
			Scheme: e.scheme,
			Port:   intstr.FromInt32(e.port),
			Path:   e.path + "health/" + check,
		},
	}
}
