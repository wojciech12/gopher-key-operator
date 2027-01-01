// Package release checks what a version publishes.
package release

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	rbacv1 "k8s.io/api/rbac/v1"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

const namespace = "gopher-key-operator-system"

// The rights decided for the operator (steps 0 and 3 of the plan): its own namespace only, Secrets
// without list or watch, pods with list only, no ConfigMaps for the leader election. The two cluster
// rules check who asks for the metrics. A new right is added here on purpose, or not at all.
const granted = `
ClusterRole authentication.k8s.io/tokenreviews: create
ClusterRole authorization.k8s.io/subjectaccessreviews: create
Role /configmaps: get
Role /events: create patch
Role /pods: list
Role /secrets: create get
Role /services: create get list patch watch
Role apps/statefulsets: create get list patch watch
Role batch/jobs: create get
Role coordination.k8s.io/leases: create delete get list patch update watch
Role k8s.keycloak.org/keycloakoidcclients: get list patch watch
Role k8s.keycloak.org/keycloakoidcclients/finalizers: update
Role k8s.keycloak.org/keycloakoidcclients/status: patch
Role k8s.keycloak.org/keycloakrealmimports: get list watch
Role k8s.keycloak.org/keycloakrealmimports/finalizers: update
Role k8s.keycloak.org/keycloakrealmimports/status: get patch update
Role k8s.keycloak.org/keycloaks: create delete get list patch update watch
Role k8s.keycloak.org/keycloaks/finalizers: update
Role k8s.keycloak.org/keycloaks/status: get patch update
Role k8s.keycloak.org/keycloaksamlclients: get list patch watch
Role k8s.keycloak.org/keycloaksamlclients/finalizers: update
Role k8s.keycloak.org/keycloaksamlclients/status: patch
Role networking.k8s.io/ingresses: create delete get list patch watch
Role networking.k8s.io/networkpolicies: create delete get list patch watch
Role policy/poddisruptionbudgets: create delete get list patch watch
`

// The install manifest of a version gives its operator the decided rights and no other.
func TestInstallManifestRights(t *testing.T) {
	manifest, err := os.ReadFile("../../dist/install.yaml")
	if err != nil {
		t.Fatal(err)
	}
	// A ClusterRole and a Role are told apart by "kind/name".
	roles := map[string][]rbacv1.PolicyRule{}
	type binding struct {
		role     string
		subjects []rbacv1.Subject
	}
	var bindings []binding
	reader := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(manifest)))
	for {
		document, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		// Roles and bindings of both scopes share these fields.
		var object struct {
			Kind     string
			Metadata struct{ Name string }
			Rules    []rbacv1.PolicyRule
			RoleRef  rbacv1.RoleRef
			Subjects []rbacv1.Subject
		}
		if err := yaml.Unmarshal(document, &object); err != nil {
			t.Fatal(err)
		}
		switch object.Kind {
		case "Role", "ClusterRole":
			roles[object.Kind+"/"+object.Metadata.Name] = object.Rules
		case "RoleBinding", "ClusterRoleBinding":
			bindings = append(bindings, binding{object.RoleRef.Kind + "/" + object.RoleRef.Name, object.Subjects})
		}
	}

	var got []string
	operator := rbacv1.Subject{
		Kind: "ServiceAccount", Name: "gopher-key-operator-controller-manager", Namespace: namespace,
	}
	for _, b := range bindings {
		if !slices.Equal(b.subjects, []rbacv1.Subject{operator}) {
			t.Fatalf("%s is bound to %v, not to the operator alone", b.role, b.subjects)
		}
		rules, ok := roles[b.role]
		if !ok {
			t.Fatalf("%s is bound but not in the manifest", b.role)
		}
		kind, _, _ := strings.Cut(b.role, "/")
		for _, rule := range rules {
			if len(rule.NonResourceURLs) > 0 || len(rule.ResourceNames) > 0 {
				t.Fatalf("%s has a rule this check does not read: %v", b.role, rule)
			}
			for _, group := range rule.APIGroups {
				for _, resource := range rule.Resources {
					verbs := slices.Sorted(slices.Values(rule.Verbs))
					got = append(got, fmt.Sprintf("%s %s/%s: %s", kind, group, resource, strings.Join(verbs, " ")))
				}
			}
		}
	}
	slices.Sort(got)
	decided := slices.Sorted(strings.SplitSeq(strings.TrimSpace(granted), "\n"))
	if diff := cmp.Diff(decided, slices.Compact(got)); diff != "" {
		t.Errorf("rights differ (-decided +granted):\n%s", diff)
	}
}
