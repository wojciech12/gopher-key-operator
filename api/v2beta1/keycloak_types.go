/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v2beta1

import (
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// PauseAnnotation, set to "true" on a Keycloak, stops the operator from
// changing its child resources. The name is the official operator's.
const PauseAnnotation = "operator.keycloak.org/pause"

// KeycloakSpec defines the desired state of Keycloak. Field names follow the
// official operator's v2beta1 API. Optional scalars are pointers so that
// "false", zero and "" stay different from "not set".
type KeycloakSpec struct {
	// The default does what the official operator does by writing 1 into a spec
	// without it. Unset, the scale subresource cannot be read.

	// Number of Keycloak instances.
	// +kubebuilder:default=1
	// +optional
	Instances *int32 `json:"instances,omitempty"`

	// Custom Keycloak image to be used.
	// +optional
	// +kubebuilder:validation:Pattern=`^\S+$`
	Image *string `json:"image,omitempty"`

	// Forces the --optimized flag of the start command on or off. If not set,
	// custom images are assumed to be augmented already.
	// +optional
	StartOptimized *bool `json:"startOptimized,omitempty"`

	// Secrets used to pull the image from a private registry.
	// +listType=atomic
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`

	// Server options, as listed at https://www.keycloak.org/server/all-config,
	// with direct values or references to Secrets.
	// +listType=atomic
	// +optional
	AdditionalOptions []ValueOrSecret `json:"additionalOptions,omitempty"`

	// HTTP and HTTPS settings.
	// +optional
	HTTP *HTTPSpec `json:"http,omitempty"`

	// Settings that are not production ready and not supported.
	// +optional
	Unsupported *UnsupportedSpec `json:"unsupported,omitempty"`

	// The Ingress that exposes the deployment. It is created unless disabled.
	// +optional
	Ingress *IngressSpec `json:"ingress,omitempty"`

	// Features to enable or disable.
	// +optional
	Features *FeatureSpec `json:"features,omitempty"`

	// Transaction behavior.
	// +optional
	Transaction *TransactionSpec `json:"transaction,omitempty"`

	// Database connection.
	// +optional
	DB *DatabaseSpec `json:"db,omitempty"`

	// Hostname and related settings.
	// +optional
	Hostname *HostnameSpec `json:"hostname,omitempty"`

	// Truststores, by a name of your choice.
	// +optional
	Truststores map[string]Truststore `json:"truststores,omitempty"`

	// Cache settings.
	// +optional
	Cache *CacheSpec `json:"cache,omitempty"`

	// Compute resources of the Keycloak container.
	// +optional
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`

	// Reverse proxy settings.
	// +optional
	Proxy *ProxySpec `json:"proxy,omitempty"`

	// The admin created when the cluster is first initialized.
	// +optional
	BootstrapAdmin *BootstrapAdminSpec `json:"bootstrapAdmin,omitempty"`

	// Ingress traffic control for the Keycloak pods.
	// +optional
	NetworkPolicy *NetworkPolicySpec `json:"networkPolicy,omitempty"`

	// How updates of the deployment are done.
	// +optional
	Update *UpdateSpec `json:"update,omitempty"`

	// How the operator connects to the server. The server does not read it.
	// +optional
	Admin *AdminSpec `json:"admin,omitempty"`
}

// AdminSpec configures the operator's own connections to the server.
type AdminSpec struct {
	// A TLS Secret with the client certificate and key the operator presents,
	// for a server that asks for one.
	// +optional
	TLSSecret *string `json:"tlsSecret,omitempty"`
}

// ValueOrSecret is one server option.
type ValueOrSecret struct {
	// +required
	Name string `json:"name"`

	// +optional
	Value *string `json:"value,omitempty"`

	// +optional
	Secret *corev1.SecretKeySelector `json:"secret,omitempty"`
}

// HTTPSpec configures HTTP and HTTPS.
type HTTPSpec struct {
	// A Secret with the TLS certificate and key for HTTPS.
	// +optional
	TLSSecret *string `json:"tlsSecret,omitempty"`

	// Enables the HTTP listener.
	// +optional
	HTTPEnabled *bool `json:"httpEnabled,omitempty"`

	// The HTTP port, 8080 if not set.
	// +optional
	HTTPPort *int32 `json:"httpPort,omitempty"`

	// The HTTPS port, 8443 if not set.
	// +optional
	HTTPSPort *int32 `json:"httpsPort,omitempty"`

	// The HTTP port of the Service, if it differs from the pod's.
	// +optional
	ServiceHTTPPort *int32 `json:"serviceHttpPort,omitempty"`

	// The HTTPS port of the Service, if it differs from the pod's.
	// +optional
	ServiceHTTPSPort *int32 `json:"serviceHttpsPort,omitempty"`

	// The Service name, "<name>-service" if not set.
	// +optional
	ServiceName *string `json:"serviceName,omitempty"`

	// Annotations added to the Service.
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`

	// Labels added to the Service.
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
}

// UnsupportedSpec holds unsupported settings.
type UnsupportedSpec struct {
	// A pod template merged with the one the operator builds.
	// +optional
	PodTemplate *corev1.PodTemplateSpec `json:"podTemplate,omitempty"`
}

// IngressSpec configures the Ingress.
type IngressSpec struct {
	// True if not set.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// +optional
	ClassName *string `json:"className,omitempty"`

	// Annotations added to the Ingress.
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`

	// A Secret with the TLS certificate for re-encrypt or edge termination.
	// +optional
	TLSSecret *string `json:"tlsSecret,omitempty"`

	// Labels added to the Ingress.
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
}

// FeatureSpec enables and disables server features.
type FeatureSpec struct {
	// +listType=atomic
	// +optional
	Enabled []string `json:"enabled,omitempty"`

	// +listType=atomic
	// +optional
	Disabled []string `json:"disabled,omitempty"`
}

// TransactionSpec configures transactions.
type TransactionSpec struct {
	// Set to false for a database without XA transactions.
	// +optional
	XAEnabled *bool `json:"xaEnabled,omitempty"`
}

// DatabaseSpec configures the database connection.
type DatabaseSpec struct {
	// +optional
	Vendor *string `json:"vendor,omitempty"`
	// +optional
	UsernameSecret *corev1.SecretKeySelector `json:"usernameSecret,omitempty"`
	// +optional
	PasswordSecret *corev1.SecretKeySelector `json:"passwordSecret,omitempty"`
	// Database name in the default JDBC URL. Ignored if url is set.
	// +optional
	Database *string `json:"database,omitempty"`
	// Host in the default JDBC URL. Ignored if url is set.
	// +optional
	Host *string `json:"host,omitempty"`
	// Port in the default JDBC URL. Ignored if url is set.
	// +optional
	Port *int32 `json:"port,omitempty"`
	// +optional
	Schema *string `json:"schema,omitempty"`
	// The full JDBC URL.
	// +optional
	URL *string `json:"url,omitempty"`
	// +optional
	PoolInitialSize *int32 `json:"poolInitialSize,omitempty"`
	// +optional
	PoolMinSize *int32 `json:"poolMinSize,omitempty"`
	// +optional
	PoolMaxSize *int32 `json:"poolMaxSize,omitempty"`
}

// HostnameSpec configures the server's hostname.
type HostnameSpec struct {
	// +optional
	Hostname *string `json:"hostname,omitempty"`
	// Hostname of the administration console.
	// +optional
	Admin *string `json:"admin,omitempty"`
	// Base URL of the administration console, for the deprecated hostname v1.
	// +optional
	AdminURL *string `json:"adminUrl,omitempty"`
	// +optional
	Strict *bool `json:"strict,omitempty"`
	// Applies to the deprecated hostname v1 only.
	// +optional
	StrictBackchannel *bool `json:"strictBackchannel,omitempty"`
	// +optional
	BackchannelDynamic *bool `json:"backchannelDynamic,omitempty"`
}

// Truststore names one source of trust material: a Secret or a ConfigMap.
type Truststore struct {
	// Not used.
	// +optional
	Name *string `json:"name,omitempty"`
	// +optional
	Secret *TruststoreSource `json:"secret,omitempty"`
	// +optional
	ConfigMap *TruststoreSource `json:"configMap,omitempty"`
}

// TruststoreSource refers to a Secret or ConfigMap.
type TruststoreSource struct {
	// +required
	Name string `json:"name"`
	// +optional
	Optional *bool `json:"optional,omitempty"`
}

// CacheSpec configures the cache.
type CacheSpec struct {
	// A ConfigMap key holding the cache configuration file.
	// +optional
	ConfigMapFile *corev1.ConfigMapKeySelector `json:"configMapFile,omitempty"`
}

// ProxySpec configures the reverse proxy settings.
type ProxySpec struct {
	// The proxy headers the server accepts.
	// +optional
	Headers *string `json:"headers,omitempty"`
}

// BootstrapAdminSpec names the Secrets of the bootstrap admin.
type BootstrapAdminSpec struct {
	// +optional
	User *BootstrapAdminUser `json:"user,omitempty"`
	// +optional
	Service *BootstrapAdminService `json:"service,omitempty"`
}

// BootstrapAdminUser is the bootstrap admin user.
type BootstrapAdminUser struct {
	// A Secret with the username and password keys.
	// +optional
	Secret *string `json:"secret,omitempty"`
}

// BootstrapAdminService is the bootstrap admin service account.
type BootstrapAdminService struct {
	// A Secret with the client-id and client-secret keys.
	// +optional
	Secret *string `json:"secret,omitempty"`
}

// NetworkPolicySpec configures the NetworkPolicy.
type NetworkPolicySpec struct {
	// True if not set.
	// +kubebuilder:default=true
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
	// Sources allowed to reach the HTTP port. Empty allows all.
	// +listType=atomic
	// +optional
	HTTP []networkingv1.NetworkPolicyPeer `json:"http,omitempty"`
	// Sources allowed to reach the HTTPS port. Empty allows all.
	// +listType=atomic
	// +optional
	HTTPS []networkingv1.NetworkPolicyPeer `json:"https,omitempty"`
	// Sources allowed to reach the management port. Empty allows all.
	// +listType=atomic
	// +optional
	Management []networkingv1.NetworkPolicyPeer `json:"management,omitempty"`
}

// UpdateStrategy is how a changed image is rolled out.
// +kubebuilder:validation:Enum=RecreateOnImageChange
type UpdateStrategy string

// RecreateOnImageChange stops all old pods before new ones start when the
// image changes. It is the only strategy this operator accepts. A change of the
// cache settings stops them too.
const RecreateOnImageChange UpdateStrategy = "RecreateOnImageChange"

// UpdateSpec configures updates.
type UpdateSpec struct {
	// +kubebuilder:default=RecreateOnImageChange
	// +optional
	Strategy *UpdateStrategy `json:"strategy,omitempty"`
}

// Condition types of a Keycloak.
const (
	ConditionReady              = "Ready"
	ConditionHasErrors          = "HasErrors"
	ConditionRollingUpdate      = "RollingUpdate"
	ConditionRecreateUpdateUsed = "RecreateUpdateUsed"
)

// KeycloakCondition has no reason field, as in the official operator, which is
// why it is not a metav1.Condition.
type KeycloakCondition struct {
	// +required
	Type string `json:"type"`
	// +kubebuilder:validation:Enum=True;False;Unknown
	// +required
	Status metav1.ConditionStatus `json:"status"`
	// +optional
	Message *string `json:"message,omitempty"`
	// +optional
	LastTransitionTime *metav1.Time `json:"lastTransitionTime,omitempty"`
	// +optional
	ObservedGeneration *int64 `json:"observedGeneration,omitempty"`
}

// KeycloakStatus defines the observed state of Keycloak.
type KeycloakStatus struct {
	// Label selector of the Keycloak pods, read by the scale subresource.
	// +optional
	Selector *string `json:"selector,omitempty"`
	// +optional
	Instances *int32 `json:"instances,omitempty"`
	// +optional
	ObservedGeneration *int64 `json:"observedGeneration,omitempty"`
	// +listType=atomic
	// +optional
	Conditions []KeycloakCondition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:subresource:scale:specpath=.spec.instances,statuspath=.status.instances,selectorpath=.status.selector
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="ReadyServers",type=integer,JSONPath=`.status.instances`
// +kubebuilder:printcolumn:name="HasErrors",type=string,JSONPath=`.status.conditions[?(@.type=="HasErrors")].status`
// Naming columns drops the default Age.
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Keycloak is the Schema for the keycloaks API
type Keycloak struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Keycloak
	// +required
	Spec KeycloakSpec `json:"spec"`

	// status defines the observed state of Keycloak
	// +optional
	Status KeycloakStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// KeycloakList contains a list of Keycloak
type KeycloakList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Keycloak `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Keycloak{}, &KeycloakList{})
		return nil
	})
}
