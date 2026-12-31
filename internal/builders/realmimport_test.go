package builders

// The intents are step 5 of the implementation plan: placeholders are filled
// from Secrets before the import, and the Job runs the server's pod template.

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"hegel.dev/go/hegel"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

// drawFilled draws a string of a realm and what it reads as once filled. It is
// put together from parts, so that the expectation is known without filling.
func drawFilled(ht *hegel.T, values map[string]string) (string, string) {
	var in, want strings.Builder
	for range hegel.Draw(ht, hegel.Integers(0, 4)) {
		switch hegel.Draw(ht, hegel.Integers(0, 3)) {
		case 0:
			// Without "{", so that only the other parts make placeholders.
			s := strings.ReplaceAll(text(ht, "$", "$$", `\`, `"`, "<&>", "}"), "{", "")
			in.WriteString(s)
			want.WriteString(s)
		case 1:
			// One nobody declared, as Keycloak's own messages are written.
			s := "${no-" + hegel.Draw(ht, hegel.SampledFrom([]string{"", "client_account", "A"})) + "}"
			in.WriteString(s)
			want.WriteString(s)
		case 2:
			// Braces that make no declared placeholder, as no name is empty.
			s := hegel.Draw(ht, hegel.SampledFrom([]string{"x{", "${!", "{}"}))
			in.WriteString(s)
			want.WriteString(s)
		default:
			if len(values) == 0 {
				continue
			}
			names := make([]string, 0, len(values))
			for name := range values {
				names = append(names, name)
			}
			slices.Sort(names)
			name := hegel.Draw(ht, hegel.SampledFrom(names))
			in.WriteString("${" + name + "}")
			want.WriteString(values[name])
		}
	}
	return in.String(), want.String()
}

// drawRealmValue draws a JSON value and what it reads as once filled.
func drawRealmValue(ht *hegel.T, values map[string]string, depth int) (any, any) {
	kinds := 3
	if depth < 3 {
		kinds = 5
	}
	switch hegel.Draw(ht, hegel.Integers(0, kinds)) {
	case 0:
		return nil, nil
	case 1:
		b := flip(ht)
		return b, b
	case 2:
		n := json.Number(strconv.FormatInt(hegel.Draw(ht, hegel.Integers[int64](-1<<63, 1<<63-1)), 10))
		if flip(ht) {
			// Numbers that neither an int64 nor a float64 keeps as written.
			n = hegel.Draw(ht, hegel.SampledFrom([]json.Number{"1.50", "1e400", "18446744073709551616", "-0"}))
		}
		return n, n
	case 3:
		in, want := drawFilled(ht, values)
		return in, want
	case 4:
		in, want := []any{}, []any{}
		for range hegel.Draw(ht, hegel.Integers(0, 3)) {
			i, w := drawRealmValue(ht, values, depth+1)
			in, want = append(in, i), append(want, w)
		}
		return in, want
	default:
		in, want := map[string]any{}, map[string]any{}
		for range hegel.Draw(ht, hegel.Integers(0, 3)) {
			// Names stay as they are, placeholders in them too.
			key, _ := drawFilled(ht, values)
			in[key], want[key] = drawRealmValue(ht, values, depth+1)
		}
		return in, want
	}
}

func TestRealmFillsPlaceholders(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		names := hegel.OneOf[string](hegel.SampledFrom([]string{"A", "B", "USER_PASSWORD", "a.b"}),
			hegel.Text().Alphabet("ab_$. é").MinSize(1))
		values := hegel.Draw(ht, hegel.Maps[string, string](names,
			hegel.OneOf[string](hegel.Text(), hegel.SampledFrom([]string{`"}`, `\`, "${A}", "$B", ""}))).MaxSize(3))
		in, want := drawRealmValue(ht, values, 3-hegel.Draw(ht, hegel.Integers(0, 3)))
		name, wantName := drawFilled(ht, values)
		raw, err := json.Marshal(map[string]any{"realm": name, "x": in})
		if err != nil {
			ht.Fatal(err)
		}

		filled, err := Realm(raw, values)
		if wantName == "" {
			if err == nil {
				ht.Fatalf("a realm without a name was taken: %s with %q", raw, values)
			}
			return
		}
		if err != nil {
			ht.Fatalf("%s: %v", raw, err)
		}
		d := json.NewDecoder(bytes.NewReader(filled))
		d.UseNumber()
		var got any
		if err := d.Decode(&got); err != nil {
			ht.Fatalf("not JSON: %v", err)
		}
		if diff := cmp.Diff(map[string]any{"realm": wantName, "x": want}, got); diff != "" {
			ht.Fatalf("values %q, realm %s (-want +got):\n%s", values, raw, diff)
		}
	}, hegel.WithTestCases(cases))
}

func TestRealmRefusals(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		in, _ := drawRealmValue(ht, nil, 0)
		if object, ok := in.(map[string]any); ok {
			delete(object, "realm")
			if flip(ht) {
				object["realm"] = hegel.Draw(ht, hegel.SampledFrom([]any{"", nil, true, 1, []any{"r"}, map[string]any{}}))
			}
		}
		raw, err := json.Marshal(in)
		if err != nil {
			ht.Fatal(err)
		}
		want := "spec.realm needs the realm's name in its realm field"
		if _, ok := in.(map[string]any); !ok && in != nil {
			want = "spec.realm must be a JSON object"
		}
		if _, err := Realm(raw, nil); err == nil || err.Error() != want {
			ht.Fatalf("%s: %v, want %s", raw, err, want)
		}
	}, hegel.WithTestCases(cases))
}

func TestImportJob(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := drawKeycloak(ht)
		sts, err := StatefulSet(kc, drawInput(ht, kc))
		ht.Assume(err == nil)
		imp := &v2beta1.KeycloakRealmImport{Name: text(ht, "imp"), Namespace: kc.Namespace}
		before := sts.DeepCopy()

		job := ImportJob(imp, sts, "the-realm")

		if diff := cmp.Diff(before, sts); diff != "" {
			ht.Fatalf("the StatefulSet changed (-before +after):\n%s", diff)
		}
		if job.Name != imp.Name || job.Namespace != imp.Namespace {
			ht.Fatalf("Job %s/%s", job.Namespace, job.Name)
		}
		pod := job.Spec.Template
		// Not through LabelSelectorAsSelector, which refuses many a drawn name.
		if labels.SelectorFromValidatedSet(sts.Spec.Selector.MatchLabels).Matches(labels.Set(pod.Labels)) {
			ht.Fatalf("the Services select the Job's pod: %v", pod.Labels)
		}
		if pod.Spec.RestartPolicy != corev1.RestartPolicyNever {
			ht.Fatalf("restart policy %s", pod.Spec.RestartPolicy)
		}
		server, was := pod.Spec.Containers[0], before.Spec.Template.Spec.Containers[0]
		if server.Image != was.Image {
			ht.Fatalf("image %s, the server has %s", server.Image, was.Image)
		}
		if server.ReadinessProbe != nil || server.LivenessProbe != nil || server.StartupProbe != nil {
			ht.Fatal("the Job has probes, though no server starts")
		}
		if !slices.Equal(server.Command, []string{"/opt/keycloak/bin/kc.sh"}) || !slices.Equal(server.Args,
			[]string{"--verbose", "import", "--file=/mnt/realm-import/realm.json", "--override=false"}) {
			ht.Fatalf("runs %v %v", server.Command, server.Args)
		}
		// What the server's pod has stays.
		volumes := before.Spec.Template.Spec.Volumes
		if diff := cmp.Diff(before.Spec.Template.Spec.Containers[1:], pod.Spec.Containers[1:], cmpopts.EquateEmpty()); diff != "" ||
			!cmp.Equal(volumes, pod.Spec.Volumes[:len(volumes)], cmpopts.EquateEmpty()) || !cmp.Equal(was.Resources, server.Resources) ||
			!cmp.Equal(was.EnvFrom, server.EnvFrom, cmpopts.EquateEmpty()) ||
			!cmp.Equal(was.VolumeMounts, server.VolumeMounts[:len(was.VolumeMounts)], cmpopts.EquateEmpty()) {
			ht.Fatalf("parts of the server's pod are gone or changed:\n%s", diff)
		}
		// The server's settings, but for those the official operator's Job
		// replaces so as not to join the cache.
		cache := []string{"KC_CACHE", "KC_CACHE_STACK", "KC_HEALTH_ENABLED"}
		kept := slices.DeleteFunc(slices.Clone(was.Env), func(v corev1.EnvVar) bool { return slices.Contains(cache, v.Name) })
		if diff := cmp.Diff(append(kept, corev1.EnvVar{Name: "KC_CACHE", Value: "local"}), server.Env); diff != "" {
			ht.Fatalf("environment (-want +got):\n%s", diff)
		}
		mounted := slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool {
			return v.Secret != nil && v.Secret.SecretName == "the-realm" && slices.ContainsFunc(server.VolumeMounts,
				func(m corev1.VolumeMount) bool {
					return m.Name == v.Name && m.MountPath == "/mnt/realm-import" && m.ReadOnly
				})
		})
		if !mounted {
			ht.Fatal("the realm is not mounted")
		}
	}, hegel.WithTestCases(cases))
}
