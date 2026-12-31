package distconfig

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf16"

	"github.com/google/go-cmp/cmp"
	"hegel.dev/go/hegel"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/json"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

const cases = 1000

// The defaults' option names and variables.
const (
	healthOption = "health-enabled"
	healthVar    = "KC_HEALTH_ENABLED"
	cacheOption  = "cache"
	cacheVar     = "KC_CACHE"
)

// officialOrder is the order in which KeycloakDistConfigurator of the official
// operator 26.8.4 registers the options of the supported fields.
var officialOrder = []string{
	"KC_HOSTNAME", "KC_HOSTNAME_ADMIN", "KC_HOSTNAME_ADMIN_URL", "KC_HOSTNAME_STRICT",
	"KC_HOSTNAME_STRICT_BACKCHANNEL", "KC_HOSTNAME_BACKCHANNEL_DYNAMIC",
	"KC_FEATURES", "KC_FEATURES_DISABLED",
	"KC_TRANSACTION_XA_ENABLED",
	"KC_HTTP_ENABLED", "KC_HTTP_PORT", "KC_HTTPS_PORT",
	"KC_HTTPS_CERTIFICATE_FILE", "KC_HTTPS_CERTIFICATE_KEY_FILE",
	"KC_DB", "KC_DB_USERNAME", "KC_DB_PASSWORD", "KC_DB_URL_DATABASE", "KC_DB_URL_HOST",
	"KC_DB_URL_PORT", "KC_DB_SCHEMA", "KC_DB_URL",
	"KC_DB_POOL_INITIAL_SIZE", "KC_DB_POOL_MIN_SIZE", "KC_DB_POOL_MAX_SIZE",
	"KC_CACHE_CONFIG_FILE",
	"KC_PROXY_HEADERS",
	"KC_BOOTSTRAP_ADMIN_USERNAME", "KC_BOOTSTRAP_ADMIN_PASSWORD",
	"KC_BOOTSTRAP_ADMIN_CLIENT_ID", "KC_BOOTSTRAP_ADMIN_CLIENT_SECRET",
}

// optionName is how additionalOptions spells the option behind a variable.
func optionName(envVar string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(envVar, "KC_")), "_", "-")
}

func secretRef(secret, key string) *corev1.EnvVarSource {
	return &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
		Name: secret,
		Key:  key,
	}}
}

func drawSelector(ht *hegel.T) *corev1.SecretKeySelector {
	ref := &corev1.SecretKeySelector{Key: hegel.Draw(ht, hegel.Text())}
	ref.Name = hegel.Draw(ht, hegel.Text())
	if hegel.Draw(ht, hegel.Booleans()) {
		ref.Optional = new(hegel.Draw(ht, hegel.Booleans()))
	}
	return ref
}

// drawText draws any string, with blank ones often enough to matter.
func drawText(ht *hegel.T) string {
	return hegel.Draw(ht, hegel.OneOf[string](hegel.Text(), hegel.SampledFrom([]string{"", " ", "\t\n", "\x00", "\x1f", "\u00a0", "\u2003"})))
}

// blank is what the official operator leaves out: nothing above U+0020.
func blank(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r > ' ' })
}

// drawSpec sets each first-class field or leaves it, and returns the variables
// that the set fields stand for, keyed by name.
func drawSpec(ht *hegel.T, kc *v2beta1.Keycloak) map[string]corev1.EnvVar {
	want := map[string]corev1.EnvVar{}
	spec := &kc.Spec
	set := func() bool { return hegel.Draw(ht, hegel.Booleans()) }
	literal := func(name, value string) {
		if !blank(value) {
			want[name] = corev1.EnvVar{Name: name, Value: value}
		}
	}
	reference := func(name, secret, key string) {
		want[name] = corev1.EnvVar{Name: name, ValueFrom: secretRef(secret, key)}
	}
	text := func(field **string, name string) {
		if set() {
			v := drawText(ht)
			*field = &v
			literal(name, v)
		}
	}
	boolean := func(field **bool, name string) {
		if set() {
			v := hegel.Draw(ht, hegel.Booleans())
			*field = &v
			literal(name, fmt.Sprint(v))
		}
	}
	number := func(field **int32, name string) {
		if set() {
			v := hegel.Draw(ht, hegel.Integers[int32](-2147483648, 2147483647))
			*field = &v
			literal(name, fmt.Sprint(v))
		}
	}
	list := func(field *[]string, name string) {
		if set() {
			*field = hegel.Draw(ht, hegel.Lists[string](hegel.Text()))
			literal(name, strings.Join(*field, ","))
		}
	}
	ref := func(field **corev1.SecretKeySelector, name string) {
		if set() {
			v := drawSelector(ht)
			*field = v
			want[name] = corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: v.DeepCopy()}}
		}
	}

	if set() {
		h := &v2beta1.HostnameSpec{}
		spec.Hostname = h
		text(&h.Hostname, "KC_HOSTNAME")
		text(&h.Admin, "KC_HOSTNAME_ADMIN")
		text(&h.AdminURL, "KC_HOSTNAME_ADMIN_URL")
		boolean(&h.Strict, "KC_HOSTNAME_STRICT")
		boolean(&h.StrictBackchannel, "KC_HOSTNAME_STRICT_BACKCHANNEL")
		boolean(&h.BackchannelDynamic, "KC_HOSTNAME_BACKCHANNEL_DYNAMIC")
	}
	if set() {
		f := &v2beta1.FeatureSpec{}
		spec.Features = f
		list(&f.Enabled, "KC_FEATURES")
		list(&f.Disabled, "KC_FEATURES_DISABLED")
	}
	if set() {
		spec.Transaction = &v2beta1.TransactionSpec{}
		boolean(&spec.Transaction.XAEnabled, "KC_TRANSACTION_XA_ENABLED")
	}
	if set() {
		h := &v2beta1.HTTPSpec{}
		spec.HTTP = h
		literal("KC_HTTP_PORT", "8080")
		literal("KC_HTTPS_PORT", "8443")
		boolean(&h.HTTPEnabled, "KC_HTTP_ENABLED")
		number(&h.HTTPPort, "KC_HTTP_PORT")
		number(&h.HTTPSPort, "KC_HTTPS_PORT")
		if set() {
			v := hegel.Draw(ht, hegel.Text())
			h.TLSSecret = &v
			if v != "" {
				literal("KC_HTTPS_CERTIFICATE_FILE", "/mnt/certificates/tls.crt")
				literal("KC_HTTPS_CERTIFICATE_KEY_FILE", "/mnt/certificates/tls.key")
			}
		}
	}
	if set() {
		db := &v2beta1.DatabaseSpec{}
		spec.DB = db
		text(&db.Vendor, "KC_DB")
		ref(&db.UsernameSecret, "KC_DB_USERNAME")
		ref(&db.PasswordSecret, "KC_DB_PASSWORD")
		text(&db.Database, "KC_DB_URL_DATABASE")
		text(&db.Host, "KC_DB_URL_HOST")
		number(&db.Port, "KC_DB_URL_PORT")
		text(&db.Schema, "KC_DB_SCHEMA")
		text(&db.URL, "KC_DB_URL")
		number(&db.PoolInitialSize, "KC_DB_POOL_INITIAL_SIZE")
		number(&db.PoolMinSize, "KC_DB_POOL_MIN_SIZE")
		number(&db.PoolMaxSize, "KC_DB_POOL_MAX_SIZE")
	}
	if set() {
		spec.Cache = &v2beta1.CacheSpec{}
		if set() {
			key := hegel.Draw(ht, hegel.Text())
			spec.Cache.ConfigMapFile = &corev1.ConfigMapKeySelector{Key: key}
			literal("KC_CACHE_CONFIG_FILE", "cache/"+key)
		}
	}
	if set() {
		spec.Proxy = &v2beta1.ProxySpec{}
		text(&spec.Proxy.Headers, "KC_PROXY_HEADERS")
	}

	// Names short enough that the admin Secret's name is not cut.
	kc.Name = strings.Repeat("a", hegel.Draw(ht, hegel.Integers(1, 49)))
	admin := kc.Name + "-initial-admin"
	if set() {
		a := &v2beta1.BootstrapAdminSpec{}
		spec.BootstrapAdmin = a
		if set() {
			a.User = &v2beta1.BootstrapAdminUser{}
			if set() {
				admin = hegel.Draw(ht, hegel.Text())
				a.User.Secret = new(admin)
			}
		}
		if set() {
			service := hegel.Draw(ht, hegel.Text())
			a.Service = &v2beta1.BootstrapAdminService{Secret: &service}
			reference("KC_BOOTSTRAP_ADMIN_CLIENT_ID", service, "client-id")
			reference("KC_BOOTSTRAP_ADMIN_CLIENT_SECRET", service, "client-secret")
		}
	}
	reference("KC_BOOTSTRAP_ADMIN_USERNAME", admin, "username")
	reference("KC_BOOTSTRAP_ADMIN_PASSWORD", admin, "password")
	return want
}

// drawOption draws one additionalOptions entry for name, with a literal value,
// a Secret reference or neither, and the variable it stands for.
func drawOption(ht *hegel.T, name, envVar string) (v2beta1.ValueOrSecret, corev1.EnvVar) {
	option := v2beta1.ValueOrSecret{Name: name}
	want := corev1.EnvVar{Name: envVar}
	switch hegel.Draw(ht, hegel.Integers(0, 3)) {
	case 0:
		want.Value = drawText(ht)
		option.Value = new(want.Value)
	case 1:
		option.Secret = drawSelector(ht)
		want.ValueFrom = &corev1.EnvVarSource{SecretKeyRef: option.Secret.DeepCopy()}
	case 3:
		option.Value = new(drawText(ht))
		option.Secret = drawSelector(ht)
		want.ValueFrom = &corev1.EnvVarSource{SecretKeyRef: option.Secret.DeepCopy()}
	}
	return option, want
}

func setTemplateEnv(kc *v2beta1.Keycloak, env []corev1.EnvVar) {
	kc.Spec.Unsupported = &v2beta1.UnsupportedSpec{PodTemplate: &corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Env: env}, {Env: []corev1.EnvVar{{Name: "SIDECAR"}}}}},
	}}
}

func byName(ht *hegel.T, env []corev1.EnvVar) map[string]corev1.EnvVar {
	m := map[string]corev1.EnvVar{}
	for _, v := range env {
		if _, twice := m[v.Name]; twice {
			ht.Fatalf("%s is set twice: %v", v.Name, env)
		}
		m[v.Name] = v
	}
	return m
}

func names(env []corev1.EnvVar) []string {
	out := make([]string, len(env))
	for i, v := range env {
		out[i] = v.Name
	}
	return out
}

func newKeycloak() *v2beta1.Keycloak {
	kc := &v2beta1.Keycloak{}
	kc.Name = "kc"
	return kc
}

// Plan property 2: unsupported.podTemplate beats a first-class field, which
// beats additionalOptions, for any option set at more than one of them.
func TestPrecedence(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := newKeycloak()
		firstClass := drawSpec(ht, kc)

		var template []corev1.EnvVar
		want := map[string]corev1.EnvVar{}
		listed := map[string]corev1.EnvVar{}
		keys := map[string]string{}
		for _, envVar := range officialOrder {
			if hegel.Draw(ht, hegel.Booleans()) {
				// "db-url", "db.url" and "db_url" all name KC_DB_URL.
				name := strings.ReplaceAll(optionName(envVar), "-", hegel.Draw(ht, hegel.SampledFrom([]string{"-", ".", "_"})))
				// A second entry of the same name loses to the first.
				for i := range hegel.Draw(ht, hegel.Integers(1, 2)) {
					if i > 0 {
						name = strings.ReplaceAll(optionName(envVar), "-", hegel.Draw(ht, hegel.SampledFrom([]string{"-", ".", "_"})))
					} else {
						keys["KCKEY_"+strings.TrimPrefix(envVar, "KC_")] = name
					}
					option, v := drawOption(ht, name, envVar)
					kc.Spec.AdditionalOptions = append(kc.Spec.AdditionalOptions, option)
					if _, ok := listed[envVar]; !ok {
						listed[envVar] = v
					}
				}
			}
			if hegel.Draw(ht, hegel.Booleans()) {
				_, v := drawOption(ht, "", envVar)
				template = append(template, v)
				want[envVar] = v
			}
			for _, level := range []map[string]corev1.EnvVar{firstClass, listed} {
				if _, taken := want[envVar]; !taken {
					if v, ok := level[envVar]; ok {
						want[envVar] = v
					}
				}
			}
		}
		for key, name := range keys {
			want[key] = corev1.EnvVar{Name: key, Value: name}
		}
		want[healthVar] = corev1.EnvVar{Name: healthVar, Value: "true"}
		want[cacheVar] = corev1.EnvVar{Name: cacheVar, Value: "ispn"}
		for _, n := range append(slices.Sorted(maps.Keys(keys)), healthVar, cacheVar) {
			if hegel.Draw(ht, hegel.Booleans()) {
				v := corev1.EnvVar{Name: n, Value: hegel.Draw(ht, hegel.Text())}
				template = append(template, v)
				want[n] = v
			}
		}
		setTemplateEnv(kc, template)

		got := byName(ht, Env(kc))
		if diff := cmp.Diff(want, got); diff != "" {
			ht.Note(diff)
			ht.Fatal("precedence is not podTemplate, first-class fields, additionalOptions")
		}
	}, hegel.WithTestCases(cases))
}

// The order is the official one: the template's variables, the first-class
// options, the defaults, then additionalOptions as listed.
func TestOptionOrder(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := newKeycloak()
		firstClass := drawSpec(ht, kc)

		var want []string
		add := func(name string) {
			if !slices.Contains(want, name) {
				want = append(want, name)
			}
		}
		shared := append([]string{"TEMPLATE_0", "TEMPLATE_1", cacheVar, healthVar, "KC_X_0", "KCKEY_X_0"}, officialOrder...)
		fromTemplate := hegel.Draw(ht, hegel.Lists[string](hegel.SampledFrom(shared)))
		template := make([]corev1.EnvVar, 0, len(fromTemplate))
		for _, name := range fromTemplate {
			template = append(template, corev1.EnvVar{Name: name})
			add(name)
		}
		setTemplateEnv(kc, template)
		for _, name := range officialOrder {
			if _, ok := firstClass[name]; ok {
				add(name)
			}
		}
		options := make([]string, 0, 5+len(officialOrder))
		options = append(options, cacheOption, healthOption, "health.enabled", "x-0", "x-1")
		for _, envVar := range officialOrder {
			options = append(options, optionName(envVar))
		}
		listed := hegel.Draw(ht, hegel.Lists[string](hegel.SampledFrom(options)))
		if !slices.Contains(listed, healthOption) {
			add(healthVar)
		}
		if !slices.Contains(listed, "cache") {
			add(cacheVar)
		}
		for _, option := range listed {
			kc.Spec.AdditionalOptions = append(kc.Spec.AdditionalOptions, v2beta1.ValueOrSecret{Name: option})
			suffix := strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(option))
			add("KC_" + suffix)
			if option != cacheOption && option != healthOption {
				add("KCKEY_" + suffix)
			}
		}

		if diff := cmp.Diff(want, names(Env(kc))); diff != "" {
			ht.Note(diff)
			ht.Fatal("options are out of order")
		}
	}, hegel.WithTestCases(cases))
}

// Plan step 1: the same spec always renders the same option list, also after
// the object has been through the API server's encoding.
func TestSameSpecSameList(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := newKeycloak()
		drawSpec(ht, kc)
		if hegel.Draw(ht, hegel.Booleans()) {
			_, v := drawOption(ht, "", "FROM_TEMPLATE")
			setTemplateEnv(kc, []corev1.EnvVar{v})
		}
		for range hegel.Draw(ht, hegel.Integers(0, 5)) {
			name := hegel.Draw(ht, hegel.Text())
			option, _ := drawOption(ht, name, "")
			kc.Spec.AdditionalOptions = append(kc.Spec.AdditionalOptions, option)
		}
		first := Env(kc)

		encoded, err := json.Marshal(kc)
		if err != nil {
			ht.Fatal(err)
		}
		decoded := &v2beta1.Keycloak{}
		if err := json.Unmarshal(encoded, decoded); err != nil {
			ht.Fatal(err)
		}
		for _, again := range [][]corev1.EnvVar{Env(kc), Env(decoded)} {
			if diff := cmp.Diff(first, again); diff != "" {
				ht.Note(diff)
				ht.Fatal("the same spec rendered another list")
			}
		}
	}, hegel.WithTestCases(cases))
}

// Plan step 1: each option becomes its own KC_ variable and a KCKEY_ variable
// holding the name as written. There is no KC_ADDITIONAL_OPTIONS.
func TestEachOptionHasItsKey(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		name := hegel.Draw(ht, hegel.Text())
		if hegel.Draw(ht, hegel.Booleans()) {
			name += `"`
		}
		// An option named like a default has no key; TestDefaults covers it.
		ht.Assume(name != healthOption && name != "cache")
		kc := newKeycloak()
		kc.Spec.AdditionalOptions = []v2beta1.ValueOrSecret{{Name: name, Value: new("v")}}

		// SmallRye's rule, over the UTF-16 units of a Java string.
		var suffix strings.Builder
		for _, u := range utf16.Encode([]rune(name)) {
			if u < 128 && (unicode.IsLetter(rune(u)) || unicode.IsDigit(rune(u))) {
				suffix.WriteRune(unicode.ToUpper(rune(u)))
			} else {
				suffix.WriteByte('_')
			}
		}
		if strings.HasSuffix(name, `"`) {
			suffix.WriteByte('_')
		}

		env := Env(kc)
		want := []corev1.EnvVar{
			{Name: "KC_" + suffix.String(), Value: "v"},
			{Name: "KCKEY_" + suffix.String(), Value: name},
		}
		if diff := cmp.Diff(want, env[len(env)-2:]); diff != "" {
			ht.Note(diff)
			ht.Fatalf("option %q did not become its variable and key", name)
		}
	}, hegel.WithTestCases(cases))
}

// Plan step 1: health-enabled=true and cache=ispn are set unless
// additionalOptions names them.
func TestDefaults(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := newKeycloak()
		want := map[string]corev1.EnvVar{
			healthVar: {Name: healthVar, Value: "true"},
			cacheVar:  {Name: cacheVar, Value: "ispn"},
		}
		for _, d := range []struct{ name, envVar string }{
			{healthOption, healthVar},
			{cacheOption, cacheVar},
		} {
			if hegel.Draw(ht, hegel.Booleans()) {
				option, v := drawOption(ht, d.name, d.envVar)
				kc.Spec.AdditionalOptions = append(kc.Spec.AdditionalOptions, option)
				want[d.envVar] = v
			}
		}

		// Another spelling does not replace the default; it only gets a key.
		if hegel.Draw(ht, hegel.Booleans()) {
			option, _ := drawOption(ht, "health.enabled", healthVar)
			kc.Spec.AdditionalOptions = append(kc.Spec.AdditionalOptions, option)
			want["KCKEY_HEALTH_ENABLED"] = corev1.EnvVar{Name: "KCKEY_HEALTH_ENABLED", Value: "health.enabled"}
		}

		got := byName(ht, Env(kc))
		delete(got, "KC_BOOTSTRAP_ADMIN_USERNAME")
		delete(got, "KC_BOOTSTRAP_ADMIN_PASSWORD")
		// The map also holds no KCKEY_ companion: defaults have none.
		if diff := cmp.Diff(want, got); diff != "" {
			ht.Note(diff)
			ht.Fatal("defaults are wrong")
		}
	}, hegel.WithTestCases(cases))
}

// The builders of step 2 add to and edit the list, so it must share nothing
// with the object it was rendered from.
func TestResultIsTheCallersOwn(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := newKeycloak()
		drawSpec(ht, kc)
		_, fromTemplate := drawOption(ht, "", "FROM_TEMPLATE")
		setTemplateEnv(kc, []corev1.EnvVar{fromTemplate})
		option, _ := drawOption(ht, "x", "KC_X")
		kc.Spec.AdditionalOptions = []v2beta1.ValueOrSecret{option}
		before := kc.DeepCopy()

		for _, v := range Env(kc) {
			if v.ValueFrom != nil {
				ref := v.ValueFrom.SecretKeyRef
				ref.Name, ref.Key = ref.Name+"-edited", ref.Key+"-edited"
				if ref.Optional != nil {
					*ref.Optional = !*ref.Optional
				}
			}
		}
		if diff := cmp.Diff(before, kc); diff != "" {
			ht.Note(diff)
			ht.Fatal("editing the list changed the Keycloak")
		}
	}, hegel.WithTestCases(cases))
}

// Names as SmallRye's replaceNonAlphanumericByUnderscores, which the official
// operator calls, turns them into variable names.
func TestEnvNames(t *testing.T) {
	for option, want := range map[string]string{
		"db-url-host":     "KC_DB_URL_HOST",
		"spi-a.b_C9":      "KC_SPI_A_B_C9",
		"é":               "KC__",
		"\U0001F600":      "KC___",
		`log-level-"a.b"`: "KC_LOG_LEVEL__A_B__",
	} {
		if got := envName(option); got != want {
			t.Errorf("envName(%q) = %s, want %s", option, got, want)
		}
	}
}

// Names as fabric8 7.8.0's sanitizeName, which the official operator calls on
// "<name>-initial-admin".
func TestAdminSecretName(t *testing.T) {
	for keycloak, want := range map[string]string{
		"example-kc":            "example-kc-initial-admin",
		"a.b":                   "a-b-initial-admin",
		strings.Repeat("a", 60): strings.Repeat("a", 60) + "-in",
		// The cut falls just after the dash, so two characters become "a".
		strings.Repeat("b", 62): strings.Repeat("b", 61) + "a",
	} {
		if got := AdminSecretName(keycloak); got != want {
			t.Errorf("AdminSecretName(%q) = %s, want %s", keycloak, got, want)
		}
	}
}

// The admin Secret's name must stay a usable object name however long the
// Keycloak's name is.
func TestAdminSecretNameFits(t *testing.T) {
	part := hegel.Text().Alphabet("ab9").MinSize(1).MaxSize(63)
	hegel.Test(t, func(ht *hegel.T) {
		name := hegel.Draw(ht, part)
		for range hegel.Draw(ht, hegel.Integers(0, 4)) {
			name += hegel.Draw(ht, hegel.SampledFrom([]string{"-", "."})) + hegel.Draw(ht, part)
		}
		got := AdminSecretName(name)
		if len(got) > 63 || strings.Contains(got, ".") || strings.HasSuffix(got, "-") {
			ht.Fatalf("AdminSecretName(%q) = %q", name, got)
		}
	}, hegel.WithTestCases(cases))
}
