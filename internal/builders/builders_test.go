package builders

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"hegel.dev/go/hegel"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/json"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

const (
	cases = 1000

	resourcesOption = "telemetry-resource-attributes"
	optionsSecret   = "options"
	tracingOption   = "tracing-resource-attributes"
)

func flip(ht *hegel.T) bool { return hegel.Draw(ht, hegel.Booleans()) }

// text draws any string, and often one of the values that mean something.
func text(ht *hegel.T, meaningful ...string) string {
	if len(meaningful) > 0 && flip(ht) {
		return hegel.Draw(ht, hegel.SampledFrom(meaningful))
	}
	return hegel.Draw(ht, hegel.Text())
}

func optional[T any](ht *hegel.T, draw func() T) *T {
	if !flip(ht) {
		return nil
	}
	return new(draw())
}

func drawBool(ht *hegel.T) func() bool { return func() bool { return flip(ht) } }

func drawInt32(ht *hegel.T) func() int32 {
	return func() int32 { return hegel.Draw(ht, hegel.Integers[int32](-2147483648, 2147483647)) }
}

func drawString(ht *hegel.T, meaningful ...string) func() string {
	return func() string { return text(ht, meaningful...) }
}

func drawMap(ht *hegel.T, meaningfulKeys ...string) map[string]string {
	keys := hegel.OneOf[string](hegel.Text(), hegel.SampledFrom(append(meaningfulKeys, "a", "b", "c", "d")))
	return hegel.Draw(ht, hegel.Maps[string, string](keys, hegel.Text()))
}

var probeOptions = []string{
	legacyManagementOption, managementHealthOption, managementSchemeOption, managementPathOption, HTTPPathOption,
}

func drawOptions(ht *hegel.T) []v2beta1.ValueOrSecret {
	count := hegel.Draw(ht, hegel.Integers(0, 5))
	options := make([]v2beta1.ValueOrSecret, 0, count)
	for range count {
		names := append([]string{
			"health-enabled", "metrics-enabled", resourcesOption, tracingOption,
		}, probeOptions...)
		option := v2beta1.ValueOrSecret{Name: text(ht, names...)}
		switch hegel.Draw(ht, hegel.Integers(0, 5)) {
		case 0:
			option.Secret = &corev1.SecretKeySelector{Key: text(ht, "k")}
			option.Secret.Name = text(ht, "s")
		case 1:
		default:
			option.Value = new(text(ht, "true", "false", "TRUE", "http", "/auth/", "auth", "a=1,b=2", "a=1,a=2"))
		}
		options = append(options, option)
	}
	return options
}

func drawPeers(ht *hegel.T) []networkingv1.NetworkPolicyPeer {
	count := hegel.Draw(ht, hegel.Integers(0, 2))
	peers := make([]networkingv1.NetworkPolicyPeer, 0, count)
	for range count {
		peers = append(peers, networkingv1.NetworkPolicyPeer{
			PodSelector: &metav1.LabelSelector{MatchLabels: drawMap(ht)},
		})
	}
	return peers
}

// drawTemplate draws a pod template with what the operator keeps, changes and
// adds to.
func drawTemplate(ht *hegel.T) *corev1.PodTemplateSpec {
	t := &corev1.PodTemplateSpec{}
	t.Labels = drawMap(ht, instanceLabel, componentLabel, "app", "app.kubernetes.io/managed-by")
	t.Annotations = drawMap(ht)
	for range hegel.Draw(ht, hegel.Integers(0, 3)) {
		c := corev1.Container{Name: text(ht, containerName), Image: text(ht)}
		for range hegel.Draw(ht, hegel.Integers(0, 3)) {
			c.Env = append(c.Env, corev1.EnvVar{Name: text(ht, "KC_DB", "POD_IP", telemetryServiceVar), Value: text(ht)})
		}
		if flip(ht) {
			c.VolumeMounts = []corev1.VolumeMount{{Name: text(ht), MountPath: text(ht)}}
		}
		t.Spec.Containers = append(t.Spec.Containers, c)
	}
	for range hegel.Draw(ht, hegel.Integers(0, 2)) {
		t.Spec.Volumes = append(t.Spec.Volumes, corev1.Volume{Name: text(ht)})
	}
	return t
}

func drawKeycloak(ht *hegel.T) *v2beta1.Keycloak {
	kc := &v2beta1.Keycloak{}
	kc.Name, kc.Namespace = text(ht, "kc"), text(ht, "ns")
	spec := &kc.Spec
	spec.Instances = optional(ht, drawInt32(ht))
	spec.Image = optional(ht, drawString(ht, "registry/keycloak:custom"))
	spec.StartOptimized = optional(ht, drawBool(ht))
	for range hegel.Draw(ht, hegel.Integers(0, 2)) {
		spec.ImagePullSecrets = append(spec.ImagePullSecrets, corev1.LocalObjectReference{Name: text(ht)})
	}
	spec.AdditionalOptions = drawOptions(ht)
	if flip(ht) {
		spec.HTTP = &v2beta1.HTTPSpec{
			TLSSecret:        optional(ht, drawString(ht, "tls", "", " ")),
			HTTPEnabled:      optional(ht, drawBool(ht)),
			HTTPPort:         optional(ht, drawInt32(ht)),
			HTTPSPort:        optional(ht, drawInt32(ht)),
			ServiceHTTPPort:  optional(ht, drawInt32(ht)),
			ServiceHTTPSPort: optional(ht, drawInt32(ht)),
			ServiceName:      optional(ht, drawString(ht, "login")),
			Labels:           drawMap(ht, instanceLabel, "app"),
			Annotations:      drawMap(ht),
		}
	}
	if flip(ht) {
		spec.Ingress = &v2beta1.IngressSpec{
			Enabled:     optional(ht, drawBool(ht)),
			ClassName:   optional(ht, drawString(ht)),
			TLSSecret:   optional(ht, drawString(ht)),
			Labels:      drawMap(ht, instanceLabel, "app"),
			Annotations: drawMap(ht, "route.openshift.io/termination"),
		}
	}
	if flip(ht) {
		spec.Hostname = &v2beta1.HostnameSpec{Hostname: optional(ht, drawString(ht, "sso.example.com", "https://sso.example.com:8443/auth"))}
	}
	if flip(ht) {
		spec.Features = &v2beta1.FeatureSpec{Enabled: hegel.Draw(ht, hegel.Lists[string](
			hegel.OneOf[string](hegel.Text(), hegel.SampledFrom([]string{"multi-site", "clusterless", "docker"}))))}
	}
	if flip(ht) {
		spec.NetworkPolicy = &v2beta1.NetworkPolicySpec{
			Enabled: optional(ht, drawBool(ht)), HTTP: drawPeers(ht), HTTPS: drawPeers(ht), Management: drawPeers(ht),
		}
	}
	if flip(ht) {
		spec.Truststores = map[string]v2beta1.Truststore{}
		for range hegel.Draw(ht, hegel.Integers(0, 4)) {
			source := &v2beta1.TruststoreSource{Name: text(ht, "ca", "other"), Optional: optional(ht, drawBool(ht))}
			truststore := v2beta1.Truststore{}
			switch hegel.Draw(ht, hegel.Integers(0, 3)) {
			case 0:
				truststore.Secret = source
			case 1:
				truststore.ConfigMap = source
			case 2:
				truststore.Secret, truststore.ConfigMap = source, source
			}
			spec.Truststores[text(ht, "a", "b", "c", "d")] = truststore
		}
	}
	if flip(ht) {
		file := &corev1.ConfigMapKeySelector{Key: text(ht, "cache.xml"), Optional: optional(ht, drawBool(ht))}
		file.Name = text(ht, "cache")
		spec.Cache = &v2beta1.CacheSpec{ConfigMapFile: file}
	}
	if flip(ht) {
		quantities := func() corev1.ResourceList {
			list := corev1.ResourceList{}
			for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
				if flip(ht) {
					list[name] = *resource.NewQuantity(hegel.Draw(ht, hegel.Integers[int64](0, 1<<50)), resource.BinarySI)
				}
			}
			return list
		}
		spec.Resources = &corev1.ResourceRequirements{Requests: quantities(), Limits: quantities()}
	}
	if flip(ht) {
		spec.Unsupported = &v2beta1.UnsupportedSpec{PodTemplate: drawTemplate(ht)}
	}
	return kc
}

func drawInput(ht *hegel.T, kc *v2beta1.Keycloak) StatefulSetInput {
	in := StatefulSetInput{DefaultImage: text(ht), ProxyEnv: drawMap(ht, proxyVars...), ProbeSecrets: map[SecretKey]string{}}
	for _, o := range kc.Spec.AdditionalOptions {
		if o.Secret != nil && hegel.Draw(ht, hegel.Integers(0, 3)) > 0 {
			in.ProbeSecrets[SecretKey{Name: o.Secret.Name, Key: o.Secret.Key}] = text(ht, "true", "false", "http", "/x")
		}
	}
	return in
}

// everything is what all the builders say about one input.
type everything struct {
	StatefulSet   *appsv1.StatefulSet
	Error         string
	Services      []*corev1.Service
	Ingress       *networkingv1.Ingress
	NetworkPolicy *networkingv1.NetworkPolicy
}

func buildAll(kc *v2beta1.Keycloak, in StatefulSetInput) everything {
	sts, err := StatefulSet(kc, in)
	all := everything{
		StatefulSet:   sts,
		Services:      []*corev1.Service{Service(kc), DiscoveryService(kc)},
		Ingress:       Ingress(kc),
		NetworkPolicy: NetworkPolicy(kc),
	}
	if err != nil {
		all.Error = err.Error()
	}
	return all
}

// scribble writes over every map of the built objects that could be shared
// with the input.
func scribble(all everything) {
	spoil := func(m map[string]string) {
		for k := range m {
			m[k] = "scribbled"
		}
	}
	if sts := all.StatefulSet; sts != nil {
		spoil(sts.Spec.Template.Labels)
		spoil(sts.Spec.Template.Annotations)
		for _, c := range sts.Spec.Template.Spec.Containers {
			for i := range c.Env {
				c.Env[i].Value = "scribbled"
			}
		}
	}
	for _, s := range all.Services {
		spoil(s.Labels)
		spoil(s.Annotations)
	}
	spoil(all.Ingress.Labels)
	spoil(all.Ingress.Annotations)
	for _, rule := range all.NetworkPolicy.Spec.Ingress {
		for _, peer := range rule.From {
			if peer.PodSelector != nil {
				spoil(peer.PodSelector.MatchLabels)
			}
		}
	}
}

// Plan step 2: the same input gives the same objects, and map order does not
// change the output, so no rollout happens without a real change.
func TestSameInputSameObjects(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := drawKeycloak(ht)
		in := drawInput(ht, kc)
		want := buildAll(kc.DeepCopy(), in)

		// Go iterates a map in a new order every time, and decoding builds the
		// maps anew.
		encoded, err := json.Marshal(kc)
		if err != nil {
			ht.Fatal(err)
		}
		decoded := &v2beta1.Keycloak{}
		if err := json.Unmarshal(encoded, decoded); err != nil {
			ht.Fatal(err)
		}
		for range 3 {
			if diff := cmp.Diff(want, buildAll(kc, in)); diff != "" {
				ht.Note(diff)
				ht.Fatal("the same input gave other objects")
			}
			if diff := cmp.Diff(want, buildAll(decoded, in), cmpopts.EquateEmpty()); diff != "" {
				ht.Note(diff)
				ht.Fatal("the decoded input gave other objects")
			}
		}
	}, hegel.WithTestCases(cases))
}

// Plan step 2: builders return desired objects. They share nothing with the
// Keycloak, which a controller reads from a cache.
func TestInputUnchanged(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := drawKeycloak(ht)
		in := drawInput(ht, kc)
		before := kc.DeepCopy()

		scribble(buildAll(kc, in))
		if diff := cmp.Diff(before, kc); diff != "" {
			ht.Note(diff)
			ht.Fatal("building, or writing to what was built, changed the Keycloak")
		}
	}, hegel.WithTestCases(cases))
}

// Plan step 2: the first container of the user's pod template is the Keycloak
// container, under that name and with Keycloak's image; labels and annotations
// are kept. The other containers are kept, as by the official operator.
func TestPodTemplate(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := &v2beta1.Keycloak{}
		kc.Name = text(ht, "kc")
		template := drawTemplate(ht)
		kc.Spec.Unsupported = &v2beta1.UnsupportedSpec{PodTemplate: template.DeepCopy()}
		kc.Spec.Image = optional(ht, drawString(ht))
		in := StatefulSetInput{DefaultImage: text(ht)}

		sts, err := StatefulSet(kc, in)
		if err != nil {
			ht.Fatal(err)
		}
		pod := sts.Spec.Template

		image := in.DefaultImage
		if kc.Spec.Image != nil {
			image = *kc.Spec.Image
		}
		if got := pod.Spec.Containers[0]; got.Name != containerName || got.Image != image {
			ht.Fatalf("server container is %q with image %q, want keycloak with %q", got.Name, got.Image, image)
		}
		if len(template.Spec.Containers) == 0 {
			if len(pod.Spec.Containers) != 1 {
				ht.Fatalf("%d containers from a template without any", len(pod.Spec.Containers))
			}
		} else if diff := cmp.Diff(template.Spec.Containers[1:], pod.Spec.Containers[1:], cmpopts.EquateEmpty()); diff != "" {
			ht.Note(diff)
			ht.Fatal("the other containers changed")
		}
		if diff := cmp.Diff(template.Annotations, pod.Annotations, cmpopts.EquateEmpty()); diff != "" {
			ht.Note(diff)
			ht.Fatal("annotations changed")
		}
		labels := maps.Clone(template.Labels)
		if labels == nil {
			labels = map[string]string{}
		}
		maps.Copy(labels, ownLabels(kc))
		labels["app.kubernetes.io/component"] = "server"
		if diff := cmp.Diff(labels, pod.Labels); diff != "" {
			ht.Note(diff)
			ht.Fatal("labels are not the template's with the operator's over them")
		}
		for k, v := range sts.Spec.Selector.MatchLabels {
			if pod.Labels[k] != v {
				ht.Fatalf("the selector's %s=%q does not select the pods", k, v)
			}
		}
		if diff := cmp.Diff(template.Spec.Volumes, pod.Spec.Volumes, cmpopts.EquateEmpty()); diff != "" {
			ht.Note(diff)
			ht.Fatal("volumes changed, with nothing to mount")
		}
	}, hegel.WithTestCases(cases))
}

// drawProbeOptions adds options that move the probes. It returns the value that
// counts for each, the Secret values passed in, and the names whose value is in
// a Secret that was not.
func drawProbeOptions(ht *hegel.T, kc *v2beta1.Keycloak) (map[string]string, StatefulSetInput, []string) {
	values := map[string]string{}
	in := StatefulSetInput{ProbeSecrets: map[SecretKey]string{}}
	var missing []string
	for _, name := range probeOptions {
		if !flip(ht) {
			continue
		}
		values[name] = text(ht, "true", "false", "TRUE", "http", "https", "/auth", "/auth/", "")
		option := v2beta1.ValueOrSecret{Name: name}
		switch hegel.Draw(ht, hegel.Integers(0, 3)) {
		case 0:
			option.Value = new(values[name])
		case 1:
			option.Secret = &corev1.SecretKeySelector{Key: name + "-key"}
			option.Secret.Name = optionsSecret
			in.ProbeSecrets[SecretKey{Name: optionsSecret, Key: name + "-key"}] = values[name]
		case 2:
			option.Secret = &corev1.SecretKeySelector{Key: name + "-key"}
			option.Secret.Name = optionsSecret
			option.Secret.Optional = optional(ht, drawBool(ht))
			if o := option.Secret.Optional; o != nil && *o {
				// The server's variable is unset.
				delete(values, name)
			} else {
				missing = append(missing, name)
			}
		case 3:
			// The value goes before the Secret, which needs no passing in.
			option.Value = new(values[name])
			option.Secret = &corev1.SecretKeySelector{Key: name + "-key"}
			option.Secret.Name = optionsSecret
			in.ProbeSecrets[SecretKey{Name: optionsSecret, Key: name + "-key"}] = text(ht, "true", "false", "http", "/other")
		}
		kc.Spec.AdditionalOptions = append(kc.Spec.AdditionalOptions, option)
		if flip(ht) {
			// The first entry of a name counts.
			kc.Spec.AdditionalOptions = append(kc.Spec.AdditionalOptions,
				v2beta1.ValueOrSecret{Name: name, Value: new(text(ht, "true", "false", "http", "/second"))})
		}
	}
	return values, in, missing
}

// Plan step 2 and the task: the probes go where additionalOptions say, and an
// option taken from a Secret counts when its value is passed in. When not, it is
// unset if the Secret is optional, and else refused with an error that names it.
func TestProbes(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := &v2beta1.Keycloak{}
		tls := flip(ht)
		kc.Spec.HTTP = &v2beta1.HTTPSpec{HTTPPort: optional(ht, drawInt32(ht)), HTTPSPort: optional(ht, drawInt32(ht))}
		httpPort, httpsPort := int32(8080), int32(8443)
		if p := kc.Spec.HTTP.HTTPPort; p != nil {
			httpPort = *p
		}
		if p := kc.Spec.HTTP.HTTPSPort; p != nil {
			httpsPort = *p
		}
		if tls {
			kc.Spec.HTTP.TLSSecret = new("tls")
		}

		values, in, missing := drawProbeOptions(ht, kc)

		onMainPort := strings.EqualFold(values["legacy-observability-interface"], "true")
		if health, ok := values["http-management-health-enabled"]; ok && !strings.EqualFold(health, "true") {
			onMainPort = true
		}
		// An option that the answer does not depend on is not read.
		needed := slices.DeleteFunc(slices.Clone(missing), func(name string) bool {
			switch name {
			case "http-management-scheme":
				return onMainPort
			case "http-relative-path":
				_, set := values["http-management-relative-path"]
				return set
			}
			return false
		})

		sts, err := StatefulSet(kc, in)
		if len(needed) > 0 {
			if err == nil || !slices.ContainsFunc(needed, func(name string) bool {
				return strings.Contains(err.Error(), "option "+name+" ") && strings.Contains(err.Error(), `Secret "options"`)
			}) {
				ht.Fatalf("want an error naming one of %v and its Secret, got %v", needed, err)
			}
			return
		}
		if err != nil {
			ht.Fatal(err)
		}

		scheme, port := corev1.URISchemeHTTP, int32(9000)
		if tls {
			scheme = corev1.URISchemeHTTPS
		}
		if onMainPort {
			port = httpPort
			if tls {
				port = httpsPort
			}
		} else if values["http-management-scheme"] == httpPortName {
			scheme = corev1.URISchemeHTTP
		}
		path, ok := values["http-management-relative-path"]
		if !ok {
			path, ok = values["http-relative-path"]
		}
		if !ok {
			path = "/"
		} else if !strings.HasSuffix(path, "/") {
			path += "/"
		}

		c := sts.Spec.Template.Spec.Containers[0]
		for check, probe := range map[string]*corev1.Probe{"ready": c.ReadinessProbe, "live": c.LivenessProbe, "started": c.StartupProbe} {
			got := probe.HTTPGet
			if got.Scheme != scheme || got.Port.IntVal != port || got.Path != path+"health/"+check {
				ht.Fatalf("%s probe is %s :%d %q, want %s :%d %q", check, got.Scheme, got.Port.IntVal, got.Path, scheme, port, path+"health/"+check)
			}
		}
		if s := c.StartupProbe; s.PeriodSeconds != 1 || s.FailureThreshold != 600 {
			ht.Fatalf("startup probe allows %d failures every %d s", s.FailureThreshold, s.PeriodSeconds)
		}
	}, hegel.WithTestCases(cases))
}

// drawListeners sets spec.http and returns what it asks for.
func drawListeners(ht *hegel.T, kc *v2beta1.Keycloak) (tls, plain bool, httpPort, httpsPort int32) {
	httpPort, httpsPort, plain = 8080, 8443, true
	if !flip(ht) {
		kc.Spec.HTTP = nil
		return false, plain, httpPort, httpsPort
	}
	h := &v2beta1.HTTPSpec{
		HTTPEnabled: optional(ht, drawBool(ht)),
		HTTPPort:    optional(ht, drawInt32(ht)),
		HTTPSPort:   optional(ht, drawInt32(ht)),
		ServiceName: optional(ht, drawString(ht, "login")),
	}
	kc.Spec.HTTP = h
	switch hegel.Draw(ht, hegel.SampledFrom([]string{"none", "", " ", "tls"})) {
	case "tls":
		h.TLSSecret, tls = new("tls"), true
	case "":
		h.TLSSecret = new("")
	case " ":
		h.TLSSecret = new(" ")
	}
	if h.HTTPPort != nil {
		httpPort = *h.HTTPPort
	}
	if h.HTTPSPort != nil {
		httpsPort = *h.HTTPSPort
	}
	plain = !tls || h.HTTPEnabled != nil && *h.HTTPEnabled
	return tls, plain, httpPort, httpsPort
}

// ownLabels are the labels of everything built for kc, typed out here so that
// the tests do not take them from the code they test.
func ownLabels(kc *v2beta1.Keycloak) map[string]string {
	return map[string]string{
		"app": "keycloak", "app.kubernetes.io/managed-by": "keycloak-operator", "app.kubernetes.io/instance": kc.Name,
	}
}

func ownPeers(kc *v2beta1.Keycloak) []networkingv1.NetworkPolicyPeer {
	return []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: ownLabels(kc)}}}
}

func rule(from []networkingv1.NetworkPolicyPeer, ports ...int32) networkingv1.NetworkPolicyIngressRule {
	r := networkingv1.NetworkPolicyIngressRule{From: from}
	for _, p := range ports {
		r.Ports = append(r.Ports, networkingv1.NetworkPolicyPort{
			Protocol: new(corev1.ProtocolTCP), Port: new(intstr.FromInt32(p)),
		})
	}
	return r
}

// Plan step 2: the NetworkPolicy limits the JGroups ports to the Keycloak's own
// pods, and opens the HTTP, HTTPS and management ports to the listed sources,
// or to all.
func TestNetworkPolicyRules(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := drawKeycloak(ht)
		// With no options the management port is open.
		kc.Spec.AdditionalOptions = nil
		tls, plain, httpPort, httpsPort := drawListeners(ht, kc)
		var peers v2beta1.NetworkPolicySpec
		if kc.Spec.NetworkPolicy != nil {
			peers = *kc.Spec.NetworkPolicy
		}
		multiSite := kc.Spec.Features != nil && (slices.Contains(kc.Spec.Features.Enabled, "multi-site") ||
			slices.Contains(kc.Spec.Features.Enabled, "clusterless"))

		var want []networkingv1.NetworkPolicyIngressRule
		if plain {
			want = append(want, rule(peers.HTTP, httpPort))
		}
		if tls {
			want = append(want, rule(peers.HTTPS, httpsPort))
		}
		if !multiSite {
			want = append(want, rule(ownPeers(kc), 7800, 57800))
		}
		want = append(want, rule(peers.Management, 9000))

		if diff := cmp.Diff(want, NetworkPolicy(kc).Spec.Ingress, cmpopts.EquateEmpty()); diff != "" {
			ht.Note(diff)
			ht.Fatal("wrong rules")
		}
	}, hegel.WithTestCases(cases))
}

// The official operator closes the management port when nothing is served on
// it: the legacy interface, or neither metrics nor health checks.
func TestNetworkPolicyManagementPort(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := &v2beta1.Keycloak{}
		values := map[string]string{}
		for _, name := range []string{
			"legacy-observability-interface", "metrics-enabled", "health-enabled", "http-management-health-enabled",
		} {
			if flip(ht) {
				values[name] = text(ht, "true", "TRUE", "false")
				kc.Spec.AdditionalOptions = append(kc.Spec.AdditionalOptions,
					v2beta1.ValueOrSecret{Name: name, Value: new(values[name])})
			}
		}
		is := func(name, unset string) bool {
			value, ok := values[name]
			if !ok {
				value = unset
			}
			return strings.EqualFold(value, "true")
		}
		want := !is("legacy-observability-interface", "false") &&
			(is("metrics-enabled", "false") || is("health-enabled", "true") && is("http-management-health-enabled", "true"))

		open := slices.ContainsFunc(NetworkPolicy(kc).Spec.Ingress, func(r networkingv1.NetworkPolicyIngressRule) bool {
			return r.Ports[0].Port.IntVal == 9000
		})
		if open != want {
			ht.Fatalf("management port open is %v, want %v, with %v", open, want, values)
		}
	}, hegel.WithTestCases(cases))
}

// Plan step 2: the Ingress leads to the main Service, with TLS passthrough when
// the server has TLS and edge termination when not.
func TestIngress(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := drawKeycloak(ht)
		tls, _, _, _ := drawListeners(ht, kc)
		ingress := Ingress(kc)

		name, port := kc.Name+"-service", "http"
		if h := kc.Spec.HTTP; h != nil && h.ServiceName != nil {
			name = *h.ServiceName
		}
		annotations := map[string]string{"nginx.ingress.kubernetes.io/backend-protocol": "HTTP", "route.openshift.io/termination": "edge"}
		if tls {
			port = "https"
			annotations = map[string]string{"nginx.ingress.kubernetes.io/backend-protocol": "HTTPS", "route.openshift.io/termination": "passthrough"}
		}
		labels := map[string]string{}
		var class *string
		if spec := kc.Spec.Ingress; spec != nil {
			maps.Copy(annotations, spec.Annotations)
			maps.Copy(labels, spec.Labels)
			class = spec.ClassName
		}
		maps.Copy(labels, ownLabels(kc))

		backend := ingress.Spec.Rules[0].HTTP.Paths[0].Backend.Service
		if backend.Name != name || backend.Port.Name != port {
			ht.Fatalf("backend is %s:%s, want %s:%s", backend.Name, backend.Port.Name, name, port)
		}
		if !slices.ContainsFunc(Service(kc).Spec.Ports, func(p corev1.ServicePort) bool { return p.Name == port }) {
			ht.Fatalf("the Service has no port %s", port)
		}
		if diff := cmp.Diff(annotations, ingress.Annotations); diff != "" {
			ht.Note(diff)
			ht.Fatal("wrong annotations")
		}
		if diff := cmp.Diff(labels, ingress.Labels); diff != "" {
			ht.Note(diff)
			ht.Fatal("wrong labels")
		}
		if diff := cmp.Diff(class, ingress.Spec.IngressClassName); diff != "" {
			ht.Note(diff)
			ht.Fatal("wrong class")
		}
	}, hegel.WithTestCases(cases))
}

// As in the official operator, the Ingress carries the host of a hostname given
// as a URL, any other hostname as it is, and the TLS Secret for that host.
func TestIngressHost(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := &v2beta1.Keycloak{}
		kc.Spec.Ingress = &v2beta1.IngressSpec{TLSSecret: optional(ht, drawString(ht))}

		label := hegel.Text().Alphabet("abcdefghijklmnopqrstuvwxyz0123456789-").MinSize(1).MaxSize(20)
		host := strings.Join(hegel.Draw(ht, hegel.Lists[string](label).MinSize(1).MaxSize(4)), ".")
		if flip(ht) {
			host = "[::1]"
		}
		written := host
		port := func() string { return fmt.Sprintf(":%d", hegel.Draw(ht, hegel.Integers(0, 65535))) }
		switch hegel.Draw(ht, hegel.Integers(0, 3)) {
		case 0:
			written = hegel.Draw(ht, hegel.SampledFrom([]string{"http://", "https://", "HTTPS://", "ftp://"}))
			if flip(ht) {
				written += "user@"
			}
			written += host
			if flip(ht) {
				written += port()
			}
			written += hegel.Draw(ht, hegel.SampledFrom([]string{"", "/", "/auth", "/a b?c=d#e"}))
			if flip(ht) {
				written = " " + written + "\t"
			}
		case 1:
			// Without a scheme it is no URL and stays as written.
			host += port()
			written = host
		case 2:
			// Nor is it one with a port that is no number.
			host = "https://" + host + ":port"
			written = host
		}
		kc.Spec.Hostname = &v2beta1.HostnameSpec{Hostname: &written}
		if flip(ht) {
			kc.Spec.Hostname.Hostname, host = nil, ""
		}

		ingress := Ingress(kc)
		if got := ingress.Spec.Rules[0].Host; got != host {
			ht.Fatalf("hostname %q gave host %q, want %q", written, got, host)
		}
		var want []networkingv1.IngressTLS
		if secret := kc.Spec.Ingress.TLSSecret; secret != nil && kc.Spec.Hostname.Hostname != nil {
			want = []networkingv1.IngressTLS{{Hosts: []string{host}, SecretName: *secret}}
		}
		if diff := cmp.Diff(want, ingress.Spec.TLS); diff != "" {
			ht.Note(diff)
			ht.Fatal("wrong TLS block")
		}
	}, hegel.WithTestCases(cases))
}

// The official operator adds the namespace to the resource attributes already
// set, unless they name one.
func TestTelemetryAttributes(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := &v2beta1.Keycloak{}
		kc.Namespace = text(ht, "identity")
		part := hegel.Text().Alphabet("abk8s.namespace").MaxSize(5)
		valuePart := hegel.Text().Alphabet("ab=").MaxSize(5)
		var entries []string
		keys := map[string]bool{}
		for range hegel.Draw(ht, hegel.Integers(0, 5)) {
			key := hegel.Draw(ht, hegel.OneOf[string](part, hegel.Just("k8s.namespace.name")))
			if !keys[key] {
				keys[key] = true
				entries = append(entries, key+"="+hegel.Draw(ht, valuePart))
			}
		}
		option := hegel.Draw(ht, hegel.SampledFrom([]string{resourcesOption, tracingOption}))
		kc.Spec.AdditionalOptions = []v2beta1.ValueOrSecret{{Name: option, Value: new(strings.Join(entries, ","))}}

		// With both set, only the telemetry attributes get the namespace.
		both := option == resourcesOption && flip(ht)
		if both {
			kc.Spec.AdditionalOptions = append(kc.Spec.AdditionalOptions,
				v2beta1.ValueOrSecret{Name: tracingOption, Value: new("x=y")})
		}

		sts, err := StatefulSet(kc, StatefulSetInput{})
		if err != nil {
			ht.Fatal(err)
		}
		if both && !slices.Contains(sts.Spec.Template.Spec.Containers[0].Env,
			corev1.EnvVar{Name: "KC_TRACING_RESOURCE_ATTRIBUTES", Value: "x=y"}) {
			ht.Fatal("the tracing attributes changed")
		}
		variable := "KC_" + strings.ToUpper(strings.ReplaceAll(option, "-", "_"))
		want := slices.Clone(entries)
		if !keys["k8s.namespace.name"] {
			want = append(want, "k8s.namespace.name="+kc.Namespace)
		}
		for _, v := range sts.Spec.Template.Spec.Containers[0].Env {
			if v.Name == variable {
				if v.Value != strings.Join(want, ",") {
					ht.Fatalf("%s is %q, want %q", variable, v.Value, strings.Join(want, ","))
				}
				return
			}
		}
		ht.Fatalf("%s is gone", variable)
	}, hegel.WithTestCases(cases))
}

// What the builders cannot build they refuse, naming the field: a cache file
// without a ConfigMap name, and telemetry attributes it would have to add to but
// cannot, where the official operator fails or writes a variable the API server
// refuses.
func TestRefusals(t *testing.T) {
	for want, change := range map[string]func(*v2beta1.Keycloak){
		"cache.configMapFile needs a name": func(kc *v2beta1.Keycloak) {
			kc.Spec.Cache = &v2beta1.CacheSpec{ConfigMapFile: &corev1.ConfigMapKeySelector{Key: "cache.xml"}}
		},
		"KC_TELEMETRY_RESOURCE_ATTRIBUTES must be a literal value": func(kc *v2beta1.Keycloak) {
			kc.Spec.AdditionalOptions = []v2beta1.ValueOrSecret{
				{Name: resourcesOption, Secret: &corev1.SecretKeySelector{Key: "attributes"}},
			}
		},
		`attribute "a" is listed twice`: func(kc *v2beta1.Keycloak) {
			kc.Spec.AdditionalOptions = []v2beta1.ValueOrSecret{{Name: resourcesOption, Value: new("a=1,a=2")}}
		},
		"option http-relative-path has neither a value nor a secret": func(kc *v2beta1.Keycloak) {
			kc.Spec.AdditionalOptions = []v2beta1.ValueOrSecret{{Name: "http-relative-path"}}
		},
	} {
		kc := &v2beta1.Keycloak{}
		change(kc)
		if _, err := StatefulSet(kc, StatefulSetInput{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want an error with %q, got %v", want, err)
		}
	}
}

// Plan step 2: ordered pod management never replaces a pod that cannot become
// ready. The comparison with the official objects ignores this.
func TestPodsAreManagedInParallel(t *testing.T) {
	sts, err := StatefulSet(&v2beta1.Keycloak{Name: "kc"}, StatefulSetInput{DefaultImage: "keycloak"})
	if err != nil {
		t.Fatal(err)
	}
	if got := sts.Spec.PodManagementPolicy; got != appsv1.ParallelPodManagement {
		t.Fatalf("podManagementPolicy %q", got)
	}
}
