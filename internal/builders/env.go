package builders

import (
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
	"github.com/wojciech12/gopher-key-operator/internal/distconfig"
)

const (
	podIPVar              = "POD_IP"
	telemetryServiceVar   = "KC_TELEMETRY_SERVICE_NAME"
	telemetryResourcesVar = "KC_TELEMETRY_RESOURCE_ATTRIBUTES"
	tracingResourcesVar   = "KC_TRACING_RESOURCE_ATTRIBUTES"
	namespaceAttribute    = "k8s.namespace.name"
)

// proxyVars are copied from the operator's own environment to the server's.
var proxyVars = []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY"}

// environment returns the environment of the server container: the options of
// the Keycloak, then the variables the operator adds. A variable already there
// is not added again, so the user's wins.
func environment(kc *v2beta1.Keycloak, proxy map[string]string) ([]corev1.EnvVar, error) {
	env := distconfig.Env(kc)
	named := func(name string) int {
		return slices.IndexFunc(env, func(v corev1.EnvVar) bool { return v.Name == name })
	}
	add := func(v corev1.EnvVar) {
		if named(v.Name) < 0 {
			env = append(env, v)
		}
	}
	field := func(name, path string) {
		add(corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: path},
		}})
	}

	for _, name := range proxyVars {
		if value, ok := proxy[name]; ok {
			add(corev1.EnvVar{Name: name, Value: value})
		}
	}
	field(podIPVar, "status.podIP")
	// The node's name and not its address, which would show up in the logs.
	field("KC_SPI_CACHE_EMBEDDED_DEFAULT_MACHINE_NAME", "spec.nodeName")
	field("KC_CACHE_EMBEDDED_NODE_NAME", "metadata.name")
	add(corev1.EnvVar{Name: telemetryServiceVar, Value: kc.Name})

	// The namespace joins the resource attributes already set, if any.
	i := named(telemetryResourcesVar)
	if i < 0 {
		i = named(tracingResourcesVar)
	}
	if i < 0 {
		add(corev1.EnvVar{Name: telemetryResourcesVar, Value: namespaceAttribute + "=" + kc.Namespace})
		return env, nil
	}
	if env[i].ValueFrom != nil {
		// The official operator sets a value beside the source, which the API
		// server refuses.
		return nil, fmt.Errorf("%s must be a literal value: the operator adds %s to it", env[i].Name, namespaceAttribute)
	}
	value, err := withNamespace(env[i].Value, kc.Namespace)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", env[i].Name, err)
	}
	env[i].Value = value
	return env, nil
}

// withNamespace adds the namespace to "key=value,..." attributes that do not
// name it. As in the official operator, an entry without "=" is dropped and a
// key listed twice is an error. The order is kept.
func withNamespace(attributes, namespace string) (string, error) {
	var out []string
	seen := map[string]bool{}
	for entry := range strings.SplitSeq(attributes, ",") {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if seen[key] {
			return "", fmt.Errorf("attribute %q is listed twice", key)
		}
		seen[key] = true
		out = append(out, entry)
	}
	if !seen[namespaceAttribute] {
		out = append(out, namespaceAttribute+"="+namespace)
	}
	return strings.Join(out, ","), nil
}
