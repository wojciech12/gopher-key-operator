package builders

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

const (
	// RealmFile is the key of the realm in the Secret the Job mounts.
	RealmFile = "realm.json"

	realmVolume = "keycloak-realm-import"
	realmFolder = "/mnt/realm-import"
)

// Realm returns the realm with each ${NAME} in its strings replaced by the value
// of that name. Other ${...} stay: Keycloak's own messages are written so. A
// value is not searched for further placeholders.
func Realm(realm []byte, values map[string]string) ([]byte, error) {
	var tree map[string]any
	d := json.NewDecoder(bytes.NewReader(realm))
	// Keeps integers that a float64 cannot hold.
	d.UseNumber()
	if err := d.Decode(&tree); err != nil {
		return nil, errors.New("spec.realm must be a JSON object")
	}
	pairs := make([]string, 0, 2*len(values))
	for _, name := range slices.Sorted(maps.Keys(values)) {
		pairs = append(pairs, "${"+name+"}", values[name])
	}
	replacer := strings.NewReplacer(pairs...)
	var fill func(any) any
	fill = func(v any) any {
		switch v := v.(type) {
		case string:
			return replacer.Replace(v)
		case []any:
			for i := range v {
				v[i] = fill(v[i])
			}
		case map[string]any:
			for key := range v {
				v[key] = fill(v[key])
			}
		}
		return v
	}
	fill(tree)
	// Asked after filling: the name itself may be a placeholder.
	if name, ok := tree["realm"].(string); !ok || name == "" {
		return nil, errors.New("spec.realm needs the realm's name in its realm field")
	}
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	// Escaping would count against the Secret's size limit.
	e.SetEscapeHTML(false)
	if err := e.Encode(tree); err != nil {
		return nil, err
	}
	// Encode ends with a newline, which would count against the limit too.
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// ImportJob returns the Job that imports the realm in the Secret, run with the
// pod template of the server's StatefulSet, as the official operator does.
func ImportJob(imp *v2beta1.KeycloakRealmImport, sts *appsv1.StatefulSet, secretName string) *batchv1.Job {
	labels := map[string]string{
		"app":                          "keycloak-realm-import",
		"app.kubernetes.io/managed-by": "keycloak-operator",
		instanceLabel:                  imp.Name,
	}
	template := sts.Spec.Template.DeepCopy()
	if template.Labels == nil {
		template.Labels = map[string]string{}
	}
	// Under app=keycloak the Services would send requests to the Job.
	template.Labels["app"] = labels["app"]

	pod := &template.Spec
	pod.RestartPolicy = corev1.RestartPolicyNever
	pod.Volumes = append(pod.Volumes, corev1.Volume{Name: realmVolume,
		Secret: &corev1.SecretVolumeSource{SecretName: secretName}})
	// The builder of the StatefulSet puts the server first.
	server := &pod.Containers[0]
	server.Command = []string{"/opt/keycloak/bin/kc.sh"}
	server.Args = []string{"--verbose", "import", "--file=" + realmFolder + "/" + RealmFile, "--override=false"}
	server.ReadinessProbe, server.LivenessProbe, server.StartupProbe = nil, nil, nil
	server.VolumeMounts = append(server.VolumeMounts,
		corev1.VolumeMount{Name: realmVolume, MountPath: realmFolder, ReadOnly: true})
	// The Job must not join the servers' cache.
	server.Env = slices.DeleteFunc(server.Env, func(v corev1.EnvVar) bool {
		return v.Name == "KC_CACHE" || v.Name == "KC_CACHE_STACK" || v.Name == "KC_HEALTH_ENABLED"
	})
	server.Env = append(server.Env, corev1.EnvVar{Name: "KC_CACHE", Value: "local"})

	return &batchv1.Job{
		Name:      imp.Name,
		Namespace: imp.Namespace,
		Labels:    labels,
		Spec:      batchv1.JobSpec{Template: *template},
	}
}
