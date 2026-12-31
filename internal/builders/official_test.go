package builders

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

// recordedInput is what testdata/official/record used: the release image, the
// three proxy variables of record.sh and the Secret of Record.java.
var recordedInput = StatefulSetInput{
	DefaultImage: "quay.io/keycloak/keycloak:26.8.4",
	ProxyEnv: map[string]string{
		"HTTP_PROXY":  "http://proxy.example.com:3128",
		"HTTPS_PROXY": "http://proxy.example.com:3129",
		"NO_PROXY":    ".cluster.local,.svc",
	},
	ProbeSecrets: map[SecretKey]string{
		{Name: "probe-options", Key: "relative-path"}: "/from-secret",
		{Name: "probe-options", Key: "scheme"}:        httpPortName,
	},
}

// objects are the resources of one Keycloak, keyed by kind and name.
type objects map[string]metav1.Object

func (o objects) add(kind string, object metav1.Object) {
	o[kind+" "+object.GetName()] = object
}

func build(t *testing.T, kc *v2beta1.Keycloak) objects {
	t.Helper()
	sts, err := StatefulSet(kc, recordedInput)
	if err != nil {
		t.Fatal(err)
	}
	out := objects{}
	out.add("StatefulSet", sts)
	out.add("Service", Service(kc))
	out.add("Service", DiscoveryService(kc))
	if IngressEnabled(kc) {
		out.add("Ingress", Ingress(kc))
	}
	if NetworkPolicyEnabled(kc) {
		out.add("NetworkPolicy", NetworkPolicy(kc))
	}
	return out
}

func readInput(t *testing.T, name string) *v2beta1.Keycloak {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "official", "inputs", name))
	if err != nil {
		t.Fatal(err)
	}
	kc := &v2beta1.Keycloak{}
	if err := yaml.UnmarshalStrict(data, kc); err != nil {
		t.Fatal(err)
	}
	return kc
}

// readRecorded reads the official operator's objects. Decoding is strict, so
// that no recorded field is left out of the comparison unnoticed.
func readRecorded(t *testing.T, name string) objects {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "official", "outputs", name))
	if err != nil {
		t.Fatal(err)
	}
	out := objects{}
	reader := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(data)))
	for {
		document, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		var meta metav1.TypeMeta
		if err := yaml.Unmarshal(document, &meta); err != nil {
			t.Fatal(err)
		}
		var object metav1.Object
		switch meta.Kind {
		case "StatefulSet":
			object = &appsv1.StatefulSet{}
		case "Service":
			object = &corev1.Service{}
		case "Ingress":
			object = &networkingv1.Ingress{}
		case "NetworkPolicy":
			object = &networkingv1.NetworkPolicy{}
		default:
			t.Fatalf("unexpected kind %q", meta.Kind)
		}
		if err := yaml.UnmarshalStrict(document, object); err != nil {
			t.Fatal(err)
		}
		out.add(meta.Kind, object)
	}
}

// ignore drops the values that cannot match between two runs: hashes of text
// made by Java's serializer. It also puts the telemetry attributes in one
// order, which in the official operator is that of a Java HashMap.
func ignore(o objects) {
	for _, object := range o {
		annotations := object.GetAnnotations()
		for name := range annotations {
			if name == "operator.keycloak.org/update-hash" ||
				strings.HasPrefix(name, "operator.keycloak.org/watched-") && strings.HasSuffix(name, "-hash") {
				delete(annotations, name)
			}
		}
		if sts, ok := object.(*appsv1.StatefulSet); ok {
			sts.Spec.PodManagementPolicy = "" // Parallel here, on purpose
			env := sts.Spec.Template.Spec.Containers[0].Env
			for i := range env {
				if env[i].Name == "KC_TELEMETRY_RESOURCE_ATTRIBUTES" || env[i].Name == "KC_TRACING_RESOURCE_ATTRIBUTES" {
					entries := strings.Split(env[i].Value, ",")
					slices.Sort(entries)
					env[i].Value = strings.Join(entries, ",")
				}
			}
		}
	}
}

// differences describes every way ours departs from the official objects. A
// variable that is missing or extra is named, ahead of the full diff.
func differences(official, ours objects) string {
	ignore(official)
	ignore(ours)
	var out strings.Builder
	for key, object := range official {
		theirs, isSet := object.(*appsv1.StatefulSet)
		sts, built := ours[key].(*appsv1.StatefulSet)
		if !isSet || !built {
			continue
		}
		names := func(s *appsv1.StatefulSet) []string {
			env := s.Spec.Template.Spec.Containers[0].Env
			names := make([]string, 0, len(env))
			for _, v := range env {
				names = append(names, v.Name)
			}
			return names
		}
		for _, name := range names(theirs) {
			if !slices.Contains(names(sts), name) {
				fmt.Fprintf(&out, "%s: variable %s is missing\n", key, name)
			}
		}
		for _, name := range names(sts) {
			if !slices.Contains(names(theirs), name) {
				fmt.Fprintf(&out, "%s: variable %s is extra\n", key, name)
			}
		}
	}
	out.WriteString(cmp.Diff(official, ours, cmpopts.EquateEmpty()))
	return out.String()
}

func inputs(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join("testdata", "official", "inputs"))
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// Plan step 2's exit check: the builders agree with the official operator
// 26.8.4 on every value that is not ignored.
func TestOfficialOutput(t *testing.T) {
	names := inputs(t)
	if len(names) < 12 {
		t.Fatalf("the plan asks for about 12 recorded resources, found %d", len(names))
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			if diff := differences(readRecorded(t, name), build(t, readInput(t, name))); diff != "" {
				t.Errorf("differs from the official operator (-official +ours):\n%s", diff)
			}
		})
	}
}

// The official operator sets these outside the option mapping. The task asks
// that the comparison show each one that is missing.
func TestOfficialOutputShowsMissingVariables(t *testing.T) {
	const name = "02-production.yaml"
	for _, variable := range []string{
		"KC_BOOTSTRAP_ADMIN_USERNAME", "KC_BOOTSTRAP_ADMIN_PASSWORD",
		"POD_IP", "KC_SPI_CACHE_EMBEDDED_DEFAULT_MACHINE_NAME", "KC_CACHE_EMBEDDED_NODE_NAME",
		"KC_TELEMETRY_SERVICE_NAME", "KC_TELEMETRY_RESOURCE_ATTRIBUTES",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY",
	} {
		t.Run(variable, func(t *testing.T) {
			ours := build(t, readInput(t, name))
			server := &ours["StatefulSet example-kc"].(*appsv1.StatefulSet).Spec.Template.Spec.Containers[0]
			server.Env = slices.DeleteFunc(server.Env, func(v corev1.EnvVar) bool { return v.Name == variable })

			diff := differences(readRecorded(t, name), ours)
			if want := "variable " + variable + " is missing"; !strings.Contains(diff, want) {
				t.Errorf("the comparison does not say %q:\n%s", want, diff)
			}
		})
	}
}
