// Package distconfig turns the options of a Keycloak into the environment of
// the server container, as the official operator does at release 26.8.4: the
// names and their order come from its KeycloakDistConfigurator, the precedence,
// the KCKEY_ companions and the defaults from its
// KeycloakDeploymentDependentResource.
package distconfig

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	corev1 "k8s.io/api/core/v1"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

const (
	optionPrefix = "KC_"
	// A KCKEY_ variable keeps the option's name as written, which the KC_ name
	// loses: "a.b-c" and "a-b.c" are both KC_A_B_C.
	keyPrefix = "KCKEY_"

	certificatesFolder   = "/mnt/certificates"
	cacheConfigSubfolder = "cache"

	defaultHTTPPort  int32 = 8080
	defaultHTTPSPort int32 = 8443

	maxSecretNameLength = 63
)

// defaults apply unless additionalOptions names the same option, spelled the
// same way. An option named like a default gets no KCKEY_ variable, even when
// the value is the user's.
var defaults = []v2beta1.ValueOrSecret{
	{Name: "health-enabled", Value: new("true")},
	{Name: "cache", Value: new("ispn")},
}

// FirstClass lists the options that spec fields set. Naming one in
// additionalOptions draws a warning.
var FirstClass = []string{
	"hostname", "hostname-admin", "hostname-admin-url", "hostname-strict",
	"hostname-strict-backchannel", "hostname-backchannel-dynamic",
	"features", "features-disabled", "transaction-xa-enabled",
	"http-enabled", "http-port", "https-port",
	"https-certificate-file", "https-certificate-key-file",
	"db", "db-username", "db-password", "db-url-database", "db-url-host",
	"db-url-port", "db-schema", "db-url",
	"db-pool-initial-size", "db-pool-min-size", "db-pool-max-size",
	"cache-config-file", "proxy-headers",
	"bootstrap-admin-username", "bootstrap-admin-password",
	"bootstrap-admin-client-id", "bootstrap-admin-client-secret",
}

// Env returns the environment that kc's options ask for. Of two variables with
// one name the first wins, in this order: unsupported.podTemplate, first-class
// fields, additionalOptions with the defaults. The official operator's fourth
// level, spec.env, has no field here.
//
// The variables the official operator adds that no spec field sets, such as
// POD_IP, are not options and are not included.
func Env(kc *v2beta1.Keycloak) []corev1.EnvVar {
	all := slices.Concat(podTemplateEnv(kc), firstClass(kc), additional(kc))

	seen := make(map[string]bool, len(all))
	env := make([]corev1.EnvVar, 0, len(all))
	for _, v := range all {
		if !seen[v.Name] {
			seen[v.Name] = true
			env = append(env, v)
		}
	}
	return env
}

// podTemplateEnv returns the environment of the template's first container,
// the one that becomes the Keycloak container.
func podTemplateEnv(kc *v2beta1.Keycloak) []corev1.EnvVar {
	u := kc.Spec.Unsupported
	if u == nil || u.PodTemplate == nil || len(u.PodTemplate.Spec.Containers) == 0 {
		return nil
	}
	env := u.PodTemplate.Spec.Containers[0].Env
	out := make([]corev1.EnvVar, len(env))
	for i := range env {
		env[i].DeepCopyInto(&out[i])
	}
	return out
}

// options collects first-class variables. An unset field, and a value that
// trims to nothing, add none.
type options []corev1.EnvVar

func (o *options) text(name, value string) {
	// Java's String.trim drops every character up to U+0020.
	if strings.TrimFunc(value, func(r rune) bool { return r <= ' ' }) == "" {
		return
	}
	*o = append(*o, corev1.EnvVar{Name: envName(name), Value: value})
}

func (o *options) string(name string, value *string) {
	if value != nil {
		o.text(name, *value)
	}
}

func (o *options) bool(name string, value *bool) {
	if value != nil {
		o.text(name, strconv.FormatBool(*value))
	}
}

func (o *options) int(name string, value *int32) {
	if value != nil {
		o.text(name, strconv.FormatInt(int64(*value), 10))
	}
}

func (o *options) secret(name string, ref *corev1.SecretKeySelector) {
	if ref != nil {
		*o = append(*o, corev1.EnvVar{
			Name:      envName(name),
			ValueFrom: &corev1.EnvVarSource{SecretKeyRef: ref.DeepCopy()},
		})
	}
}

func (o *options) secretKey(name, secret, key string) {
	o.secret(name, &corev1.SecretKeySelector{
		Name: secret,
		Key:  key,
	})
}

// firstClass returns the variables of the spec's own fields, in the official
// operator's order.
func firstClass(kc *v2beta1.Keycloak) []corev1.EnvVar {
	var o options
	spec := &kc.Spec

	if h := spec.Hostname; h != nil {
		o.string("hostname", h.Hostname)
		o.string("hostname-admin", h.Admin)
		o.string("hostname-admin-url", h.AdminURL)
		o.bool("hostname-strict", h.Strict)
		o.bool("hostname-strict-backchannel", h.StrictBackchannel)
		o.bool("hostname-backchannel-dynamic", h.BackchannelDynamic)
	}
	if f := spec.Features; f != nil {
		o.text("features", strings.Join(f.Enabled, ","))
		o.text("features-disabled", strings.Join(f.Disabled, ","))
	}
	if t := spec.Transaction; t != nil {
		o.bool("transaction-xa-enabled", t.XAEnabled)
	}
	if h := spec.HTTP; h != nil {
		// Both ports are emitted whenever http is present: the official
		// operator fills them in when it reads the object.
		httpPort, httpsPort := defaultHTTPPort, defaultHTTPSPort
		if h.HTTPPort != nil {
			httpPort = *h.HTTPPort
		}
		if h.HTTPSPort != nil {
			httpsPort = *h.HTTPSPort
		}
		o.bool("http-enabled", h.HTTPEnabled)
		o.int("http-port", &httpPort)
		o.int("https-port", &httpsPort)
		if h.TLSSecret != nil && *h.TLSSecret != "" {
			o.text("https-certificate-file", certificatesFolder+"/tls.crt")
			o.text("https-certificate-key-file", certificatesFolder+"/tls.key")
		}
	}
	if db := spec.DB; db != nil {
		o.string("db", db.Vendor)
		o.secret("db-username", db.UsernameSecret)
		o.secret("db-password", db.PasswordSecret)
		o.string("db-url-database", db.Database)
		o.string("db-url-host", db.Host)
		o.int("db-url-port", db.Port)
		o.string("db-schema", db.Schema)
		o.string("db-url", db.URL)
		o.int("db-pool-initial-size", db.PoolInitialSize)
		o.int("db-pool-min-size", db.PoolMinSize)
		o.int("db-pool-max-size", db.PoolMaxSize)
	}
	if c := spec.Cache; c != nil && c.ConfigMapFile != nil {
		o.text("cache-config-file", cacheConfigSubfolder+"/"+c.ConfigMapFile.Key)
	}
	if p := spec.Proxy; p != nil {
		o.string("proxy-headers", p.Headers)
	}
	o.bootstrapAdmin(kc)
	return o
}

// bootstrapAdmin always names a user: without one in the spec it is the admin
// Secret the operator creates.
func (o *options) bootstrapAdmin(kc *v2beta1.Keycloak) {
	admin := kc.Spec.BootstrapAdmin
	secret := AdminSecretName(kc.Name)
	if admin != nil && admin.User != nil && admin.User.Secret != nil {
		secret = *admin.User.Secret
	}
	o.secretKey("bootstrap-admin-username", secret, "username")
	o.secretKey("bootstrap-admin-password", secret, "password")

	if admin != nil && admin.Service != nil && admin.Service.Secret != nil {
		o.secretKey("bootstrap-admin-client-id", *admin.Service.Secret, "client-id")
		o.secretKey("bootstrap-admin-client-secret", *admin.Service.Secret, "client-secret")
	}
}

// additional returns the defaults that additionalOptions leaves alone, then
// additionalOptions as listed.
func additional(kc *v2beta1.Keycloak) []corev1.EnvVar {
	listed := make(map[string]bool, len(kc.Spec.AdditionalOptions))
	for _, option := range kc.Spec.AdditionalOptions {
		listed[option.Name] = true
	}
	isDefault := make(map[string]bool, len(defaults))
	var all []v2beta1.ValueOrSecret
	for _, d := range defaults {
		isDefault[d.Name] = true
		if !listed[d.Name] {
			all = append(all, d)
		}
	}
	all = append(all, kc.Spec.AdditionalOptions...)

	var env []corev1.EnvVar
	for _, option := range all {
		v := corev1.EnvVar{Name: envName(option.Name)}
		switch {
		case option.Secret != nil:
			v.ValueFrom = &corev1.EnvVarSource{SecretKeyRef: option.Secret.DeepCopy()}
		case option.Value != nil:
			v.Value = *option.Value
		}
		env = append(env, v)
		if !isDefault[option.Name] {
			env = append(env, corev1.EnvVar{
				Name:  keyPrefix + strings.TrimPrefix(v.Name, optionPrefix),
				Value: option.Name,
			})
		}
	}
	return env
}

// envName turns an option name into its variable name, as SmallRye's
// replaceNonAlphanumericByUnderscores does for Java: ASCII letters and digits
// stay, every other UTF-16 code unit becomes "_", and a closing quote adds one.
func envName(option string) string {
	var b strings.Builder
	b.WriteString(optionPrefix)
	for _, r := range option {
		switch {
		case 'a' <= r && r <= 'z':
			b.WriteRune(r - 'a' + 'A')
		case 'A' <= r && r <= 'Z', '0' <= r && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteString(strings.Repeat("_", max(utf16.RuneLen(r), 1)))
		}
	}
	if strings.HasSuffix(option, `"`) {
		b.WriteByte('_')
	}
	return b.String()
}

// AdminSecretName is the official operator's name for the admin Secret:
// "<name>-initial-admin" passed through fabric8 7.8.0's sanitizeName.
func AdminSecretName(keycloak string) string {
	// keycloak is an object name, so only its dots are invalid in a label.
	name := strings.ReplaceAll(keycloak+"-initial-admin", ".", "-")
	// A name that was not cut ends in "admin"; a cut one may end in "-".
	if len(name) > maxSecretNameLength {
		name = name[:maxSecretNameLength]
		if strings.HasSuffix(name, "-") {
			name = name[:len(name)-2] + "a"
		}
	}
	return name
}
