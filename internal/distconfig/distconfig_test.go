package distconfig

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"hegel.dev/go/hegel"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/json"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

const cases = 1000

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

// drawText draws any string, with blank ones often enough to matter.
func drawText(ht *hegel.T) string {
	return hegel.Draw(ht, hegel.OneOf[string](hegel.Text(), hegel.SampledFrom([]string{"", " ", "\t\n", "\x00", "\u00a0"})))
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
			*field = hegel.Draw(ht, hegel.Lists[string](hegel.Text()).MaxSize(4))
			literal(name, strings.Join(*field, ","))
		}
	}
	ref := func(field **corev1.SecretKeySelector, name string) {
		if set() {
			secret, key := hegel.Draw(ht, hegel.Text()), hegel.Draw(ht, hegel.Text())
			*field = secretRef(secret, key).SecretKeyRef
			reference(name, secret, key)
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

	// The Keycloak is named "kc", so its own admin Secret is "kc-initial-admin".
	admin := "kc-initial-admin"
	if set() {
		a := &v2beta1.BootstrapAdminSpec{}
		spec.BootstrapAdmin = a
		if set() {
			admin = hegel.Draw(ht, hegel.Text())
			a.User = &v2beta1.BootstrapAdminUser{Secret: new(admin)}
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
	switch hegel.Draw(ht, hegel.Integers(0, 2)) {
	case 0:
		want.Value = drawText(ht)
		option.Value = new(want.Value)
	case 1:
		secret, key := hegel.Draw(ht, hegel.Text()), hegel.Draw(ht, hegel.Text())
		option.Secret = secretRef(secret, key).SecretKeyRef
		want.ValueFrom = secretRef(secret, key)
	}
	return option, want
}

func setTemplateEnv(kc *v2beta1.Keycloak, env []corev1.EnvVar) {
	kc.Spec.Unsupported = &v2beta1.UnsupportedSpec{PodTemplate: &corev1.PodTemplateSpec{
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Env: env}}},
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
				for range hegel.Draw(ht, hegel.Integers(1, 2)) {
					option, v := drawOption(ht, name, envVar)
					kc.Spec.AdditionalOptions = append(kc.Spec.AdditionalOptions, option)
					if _, ok := listed[envVar]; !ok {
						listed[envVar] = v
					}
				}
				keys["KCKEY_"+strings.TrimPrefix(envVar, "KC_")] = name
			}
			if hegel.Draw(ht, hegel.Booleans()) {
				v := corev1.EnvVar{Name: envVar, Value: hegel.Draw(ht, hegel.Text())}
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
		setTemplateEnv(kc, template)
		for key, name := range keys {
			want[key] = corev1.EnvVar{Name: key, Value: name}
		}

		got := byName(ht, Env(kc))
		delete(got, "KC_HEALTH_ENABLED")
		delete(got, "KC_CACHE")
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
		numbers := hegel.Draw(ht, hegel.Lists[int](hegel.Integers(0, 1000)).MaxSize(4))
		template := make([]corev1.EnvVar, 0, len(numbers))
		for _, n := range numbers {
			name := fmt.Sprintf("TEMPLATE_%d", n)
			template = append(template, corev1.EnvVar{Name: name})
			if !slices.Contains(want, name) {
				want = append(want, name)
			}
		}
		setTemplateEnv(kc, template)
		for _, name := range officialOrder {
			if _, ok := firstClass[name]; ok {
				want = append(want, name)
			}
		}
		want = append(want, "KC_HEALTH_ENABLED", "KC_CACHE")
		for _, n := range hegel.Draw(ht, hegel.Lists[int](hegel.Integers(0, 1000)).MaxSize(6)) {
			kc.Spec.AdditionalOptions = append(kc.Spec.AdditionalOptions, v2beta1.ValueOrSecret{Name: fmt.Sprintf("x-%d", n)})
			name := fmt.Sprintf("KC_X_%d", n)
			if !slices.Contains(want, name) {
				want = append(want, name, fmt.Sprintf("KCKEY_X_%d", n))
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
	valid := func(name string) bool {
		return !strings.ContainsFunc(name, func(r rune) bool {
			return r != '_' && (r < '0' || r > '9') && (r < 'A' || r > 'Z')
		})
	}
	hegel.Test(t, func(ht *hegel.T) {
		name := hegel.Draw(ht, hegel.Text())
		// An option named like a default has no key; TestDefaults covers it.
		ht.Assume(name != "health-enabled" && name != "cache")
		kc := newKeycloak()
		kc.Spec.AdditionalOptions = []v2beta1.ValueOrSecret{{Name: name, Value: new("v")}}

		env := Env(kc)
		added := env[len(env)-2:]
		suffix, isKC := strings.CutPrefix(added[0].Name, "KC_")
		if !isKC || !valid(suffix) || added[0].Value != "v" {
			ht.Fatalf("option %q became %v", name, added[0])
		}
		if added[1].Name != "KCKEY_"+suffix || added[1].Value != name {
			ht.Fatalf("option %q has the key %v", name, added[1])
		}
	}, hegel.WithTestCases(cases))
}

// Plan step 1: health-enabled=true and cache=ispn are set unless
// additionalOptions names them.
func TestDefaults(t *testing.T) {
	hegel.Test(t, func(ht *hegel.T) {
		kc := newKeycloak()
		want := map[string]string{"KC_HEALTH_ENABLED": "true", "KC_CACHE": "ispn"}
		for _, d := range []struct{ name, envVar string }{
			{"health-enabled", "KC_HEALTH_ENABLED"},
			{"cache", "KC_CACHE"},
		} {
			if hegel.Draw(ht, hegel.Booleans()) {
				value := drawText(ht)
				kc.Spec.AdditionalOptions = append(kc.Spec.AdditionalOptions, v2beta1.ValueOrSecret{Name: d.name, Value: &value})
				want[d.envVar] = value
			}
		}

		got := map[string]string{}
		for _, v := range Env(kc) {
			if v.ValueFrom == nil {
				got[v.Name] = v.Value
			}
		}
		// The map also holds no KCKEY_ companion: defaults have none.
		if diff := cmp.Diff(want, got); diff != "" {
			ht.Note(diff)
			ht.Fatal("defaults are wrong")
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
		if got := adminSecretName(keycloak); got != want {
			t.Errorf("adminSecretName(%q) = %s, want %s", keycloak, got, want)
		}
	}
}
