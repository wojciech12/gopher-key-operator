// Command crdrelax loosens the schema of spec.unsupported.podTemplate in a
// generated CRD. The template is a fragment that the operator completes, but
// controller-gen copies the rules of a whole pod into it, so the API server
// would refuse a container without a name or a spec without containers. The
// official CRD requires and defaults nothing there.
package main

import (
	"bytes"
	"fmt"
	"os"

	"sigs.k8s.io/yaml"
)

// The list type keys go together with "required": the API server refuses a map
// list whose key is neither required nor defaulted.
var podRules = []string{"required", "default", "x-kubernetes-list-type", "x-kubernetes-list-map-keys"}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: crdrelax <crd.yaml>")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(path string) error {
	in, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var crd map[string]any
	if err := yaml.Unmarshal(in, &crd); err != nil {
		return err
	}

	found := 0
	versions, _ := field(crd, "spec")["versions"].([]any)
	for _, v := range versions {
		version, _ := v.(map[string]any)
		podTemplate := field(version, "schema", "openAPIV3Schema",
			"properties", "spec", "properties", "unsupported", "properties", "podTemplate")
		if podTemplate != nil {
			relax(podTemplate)
			found++
		}
	}
	if found == 0 {
		return fmt.Errorf("%s: no spec.unsupported.podTemplate schema", path)
	}

	out, err := yaml.Marshal(crd)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append([]byte("---\n"), bytes.TrimPrefix(out, []byte("---\n"))...), 0o644)
}

func field(m map[string]any, path ...string) map[string]any {
	for _, key := range path {
		m, _ = m[key].(map[string]any)
	}
	return m
}

// relax removes the rules from a schema node and every schema below it. Under
// "properties" the keys are field names, such as a volume's "default", and
// must stay.
func relax(schema map[string]any) {
	for _, rule := range podRules {
		delete(schema, rule)
	}
	for _, child := range field(schema, "properties") {
		if c, ok := child.(map[string]any); ok {
			relax(c)
		}
	}
	for _, key := range []string{"items", "additionalProperties"} {
		if c := field(schema, key); c != nil {
			relax(c)
		}
	}
}
