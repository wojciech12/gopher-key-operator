package builders

import (
	"errors"
	"maps"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

const (
	containerName = "keycloak"

	certificatesFolder = "/mnt/certificates"
	truststoresFolder  = ConfigFolder + "/truststores"
	cacheConfigFolder  = ConfigFolder + "/cache"

	// ConfigFolder is the server's, which relative paths in options start at.
	ConfigFolder = "/opt/keycloak/conf"

	// MigratingAnnotation is set by the official operator on every new
	// StatefulSet; an update that stops all pods turns it to "true".
	MigratingAnnotation = "operator.keycloak.org/migrating"
)

var (
	defaultMemoryRequest = resource.MustParse("1700Mi")
	defaultMemoryLimit   = resource.MustParse("2Gi")
)

// StatefulSetInput is what the StatefulSet depends on besides the Keycloak.
type StatefulSetInput struct {
	// DefaultImage is the server image when the Keycloak names none.
	DefaultImage string
	// ProxyEnv holds those of HTTP_PROXY, HTTPS_PROXY and NO_PROXY that are
	// set in the operator's environment.
	ProxyEnv map[string]string
	// ProbeSecrets holds the Secret values of the additionalOptions that
	// decide where the probes go.
	ProbeSecrets map[SecretKey]string
}

// StatefulSet returns the StatefulSet that runs the server.
//
// As in the official operator, unsupported.podTemplate is the base: its first
// container becomes the Keycloak container, with that name and the Keycloak
// image, and its other containers are kept.
func StatefulSet(kc *v2beta1.Keycloak, in StatefulSetInput) (*appsv1.StatefulSet, error) {
	var template corev1.PodTemplateSpec
	if u := kc.Spec.Unsupported; u != nil && u.PodTemplate != nil {
		u.PodTemplate.DeepCopyInto(&template)
	}
	labels := InstanceLabels(kc)
	labels[componentLabel] = "server"
	if template.Labels == nil {
		template.Labels = map[string]string{}
	}
	maps.Copy(template.Labels, labels)

	pod := &template.Spec
	podDefaults(kc, pod, labels)
	if len(pod.Containers) == 0 {
		pod.Containers = []corev1.Container{{}}
	}
	server := &pod.Containers[0]
	if err := serverContainer(kc, in, server); err != nil {
		return nil, err
	}

	if tlsConfigured(kc) {
		mount(pod, corev1.Volume{Name: "keycloak-tls-certificates",
			Secret: &corev1.SecretVolumeSource{SecretName: *kc.Spec.HTTP.TLSSecret, Optional: new(false)}}, certificatesFolder)
	}
	mountTruststores(kc, pod)
	if err := mountCacheConfig(kc, pod); err != nil {
		return nil, err
	}

	replicas := int32(1)
	if kc.Spec.Instances != nil {
		replicas = *kc.Spec.Instances
	}
	meta := objectMeta(kc, kc.Name, InstanceLabels(kc))
	meta.Annotations = map[string]string{MigratingAnnotation: "false"}
	return &appsv1.StatefulSet{
		APIVersion: "apps/v1", Kind: "StatefulSet",
		ObjectMeta: meta,
		Spec: appsv1.StatefulSetSpec{
			Replicas:    &replicas,
			Selector:    &metav1.LabelSelector{MatchLabels: InstanceLabels(kc)},
			ServiceName: DiscoveryServiceName(kc),
			// By default a pod that never becomes ready is neither replaced after
			// a correction nor removed by a scale to zero.
			PodManagementPolicy: appsv1.ParallelPodManagement,
			Template:            template,
		},
	}, nil
}

// podDefaults fills what the template leaves unset. The image pull secrets and
// the service account token are the operator's, whatever the template says.
func podDefaults(kc *v2beta1.Keycloak, pod *corev1.PodSpec, labels map[string]string) {
	pod.ImagePullSecrets = slices.Clone(kc.Spec.ImagePullSecrets)
	// The server reads the Kubernetes CA from the mounted token.
	pod.AutomountServiceAccountToken = new(true)
	if pod.RestartPolicy == "" {
		pod.RestartPolicy = corev1.RestartPolicyAlways
	}
	if pod.TerminationGracePeriodSeconds == nil {
		pod.TerminationGracePeriodSeconds = new(int64(30))
	}
	if pod.DNSPolicy == "" {
		pod.DNSPolicy = corev1.DNSClusterFirst
	}
	if len(pod.TopologySpreadConstraints) == 0 {
		for _, key := range []string{corev1.LabelTopologyZone, corev1.LabelHostname} {
			pod.TopologySpreadConstraints = append(pod.TopologySpreadConstraints, corev1.TopologySpreadConstraint{
				MaxSkew:           1,
				TopologyKey:       key,
				WhenUnsatisfiable: corev1.ScheduleAnyway,
				LabelSelector:     &metav1.LabelSelector{MatchLabels: maps.Clone(labels)},
			})
		}
	}
}

// serverContainer turns the template's first container into the Keycloak one.
// Its pull policy, arguments and probes are kept; its resources are not.
func serverContainer(kc *v2beta1.Keycloak, in StatefulSetInput, c *corev1.Container) error {
	c.Name = containerName
	c.Image = in.DefaultImage
	if kc.Spec.Image != nil {
		c.Image = *kc.Spec.Image
	}
	if c.ImagePullPolicy == "" {
		c.ImagePullPolicy = corev1.PullAlways
	}

	if len(c.Args) == 0 {
		c.Args = []string{"--verbose", "start"}
	}
	// A custom image is assumed to be built already.
	optimized := kc.Spec.Image != nil
	if kc.Spec.StartOptimized != nil {
		optimized = *kc.Spec.StartOptimized
	}
	if optimized {
		c.Args = append(c.Args, "--optimized")
	}
	// JGroups needs the address to form a cluster over IPv6.
	c.Args = slices.Insert(c.Args, 0, "-Djgroups.bind.address=$("+podIPVar+")")

	env, err := environment(kc, in.ProxyEnv)
	if err != nil {
		return err
	}
	c.Env = env

	at, err := endpoint(kc, in.ProbeSecrets)
	if err != nil {
		return err
	}
	if c.ReadinessProbe == nil {
		c.ReadinessProbe = at.probe("ready", 10, 3)
	}
	if c.LivenessProbe == nil {
		c.LivenessProbe = at.probe("live", 10, 3)
	}
	if c.StartupProbe == nil {
		// health/startup answers 404 on 26.8.4.
		c.StartupProbe = at.probe("started", 1, 600)
	}

	// The official operator adds the default port numbers here, whatever
	// spec.http says.
	for _, port := range []corev1.ContainerPort{
		{Name: httpsPortName, ContainerPort: defaultHTTPSPort},
		{Name: httpPortName, ContainerPort: defaultHTTPPort},
		{Name: managementPortName, ContainerPort: managementPort},
	} {
		port.Protocol = corev1.ProtocolTCP
		c.Ports = append(c.Ports, port)
	}

	var resources corev1.ResourceRequirements
	if kc.Spec.Resources != nil {
		kc.Spec.Resources.DeepCopyInto(&resources)
	}
	resources.Requests = withMemory(resources.Requests, defaultMemoryRequest)
	resources.Limits = withMemory(resources.Limits, defaultMemoryLimit)
	c.Resources = resources
	return nil
}

func withMemory(list corev1.ResourceList, memory resource.Quantity) corev1.ResourceList {
	if list == nil {
		list = corev1.ResourceList{}
	}
	if _, ok := list[corev1.ResourceMemory]; !ok {
		list[corev1.ResourceMemory] = memory.DeepCopy()
	}
	return list
}

// mount puts a volume and its mount before those already there, which is the
// order the official operator leaves them in.
func mount(pod *corev1.PodSpec, volume corev1.Volume, path string) {
	pod.Volumes = slices.Insert(pod.Volumes, 0, volume)
	server := &pod.Containers[0]
	server.VolumeMounts = slices.Insert(server.VolumeMounts, 0, corev1.VolumeMount{Name: volume.Name, MountPath: path})
}

// mountTruststores goes through the truststores by name, the order in which
// the API server hands a map to the official operator.
func mountTruststores(kc *v2beta1.Keycloak, pod *corev1.PodSpec) {
	for _, key := range slices.Sorted(maps.Keys(kc.Spec.Truststores)) {
		truststore := kc.Spec.Truststores[key]
		var source corev1.VolumeSource
		var kind, name string
		switch {
		case truststore.Secret != nil:
			kind, name = "secret", truststore.Secret.Name
			source.Secret = &corev1.SecretVolumeSource{SecretName: name, Optional: clone(truststore.Secret.Optional)}
		case truststore.ConfigMap != nil:
			kind, name = "configmap", truststore.ConfigMap.Name
			source.ConfigMap = &corev1.ConfigMapVolumeSource{
				Name:     name,
				Optional: clone(truststore.ConfigMap.Optional),
			}
		default:
			continue
		}
		mount(pod, corev1.Volume{Name: "truststore-" + kind + "-" + name, VolumeSource: source},
			truststoresFolder+"/"+kind+"-"+name)
	}
}

func mountCacheConfig(kc *v2beta1.Keycloak, pod *corev1.PodSpec) error {
	if kc.Spec.Cache == nil || kc.Spec.Cache.ConfigMapFile == nil {
		return nil
	}
	file := kc.Spec.Cache.ConfigMapFile
	// The official operator refuses a missing name or key. The CRD requires the
	// key, and an omitted name reads as "", which no volume can use.
	if file.Name == "" {
		return errors.New("cache.configMapFile needs a name")
	}
	mount(pod, corev1.Volume{Name: "cache-config-file-configmap",
		ConfigMap: &corev1.ConfigMapVolumeSource{
			Name:     file.Name,
			Optional: clone(file.Optional),
		}}, cacheConfigFolder)
	return nil
}

func clone(b *bool) *bool {
	if b == nil {
		return nil
	}
	return new(*b)
}
