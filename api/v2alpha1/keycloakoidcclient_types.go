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

package v2alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// KeycloakOIDCClientSpec defines the desired state of KeycloakOIDCClient.
type KeycloakOIDCClientSpec struct {
	ClientReference `json:",inline"`

	// The client. Its ID is the resource's name. A field that is not set takes
	// the server's default.
	// +required
	Client OIDCClient `json:"client"`
}

// OIDCClient is an OpenID Connect client, as the server's Client Admin API has it.
type OIDCClient struct {
	// +optional
	DisplayName *string `json:"displayName,omitempty"`

	// +optional
	Description *string `json:"description,omitempty"`

	// A client is disabled unless this is true.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// The URL of the application's home page.
	// +optional
	AppURL *string `json:"appUrl,omitempty"`

	// URIs the browser can be sent to after a login.
	// +optional
	RedirectURIs []string `json:"redirectUris,omitempty"`

	// Roles of the client.
	// +optional
	Roles []string `json:"roles,omitempty"`

	// +optional
	LoginFlows []LoginFlow `json:"loginFlows,omitempty"`

	// How the client authenticates.
	// +optional
	Auth *OIDCClientAuth `json:"auth,omitempty"`

	// Origins that may make requests to the client.
	// +optional
	WebOrigins []string `json:"webOrigins,omitempty"`

	// Roles of the client's service account.
	// +optional
	ServiceAccountRoles []string `json:"serviceAccountRoles,omitempty"`
}

// LoginFlow is a way a client can sign users or itself in.
// +kubebuilder:validation:Enum=CIBA;DEVICE;DIRECT_GRANT;IMPLICIT;SERVICE_ACCOUNT;STANDARD;TOKEN_EXCHANGE
type LoginFlow string

// OIDCClientAuth says how a client authenticates.
type OIDCClientAuth struct {
	// The server's name of the method, such as client-secret.
	// +optional
	Method *string `json:"method,omitempty"`

	// The client secret, from a Secret labeled
	// operator.keycloak.org/kind: KeycloakOIDCClient.
	// +optional
	SecretRef *corev1.SecretKeySelector `json:"secretRef,omitempty"`

	// The certificate for authentication with a signed JWT.
	// +optional
	Certificate *string `json:"certificate,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:validation:XValidation:rule="!(self.metadata.name in ['account', 'account-console', 'admin-cli', 'broker', 'realm-management', 'security-admin-console', 'admin-permissions', '_system'])",message="metadata.name is the ID of a client built into Keycloak"
// +kubebuilder:printcolumn:name="HasErrors",type=string,JSONPath=`.status.conditions[?(@.type=="HasErrors")].status`

// KeycloakOIDCClient is the Schema for the keycloakoidcclients API
type KeycloakOIDCClient struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of KeycloakOIDCClient
	// +required
	Spec KeycloakOIDCClientSpec `json:"spec"`

	// status defines the observed state of KeycloakOIDCClient
	// +optional
	Status ClientStatus `json:"status,omitzero"`
}

// Reference returns where the client lives.
func (c *KeycloakOIDCClient) Reference() ClientReference { return c.Spec.ClientReference }

// ClientStatus returns the status, to read and to change.
func (c *KeycloakOIDCClient) ClientStatus() *ClientStatus { return &c.Status }

// +kubebuilder:object:root=true

// KeycloakOIDCClientList contains a list of KeycloakOIDCClient
type KeycloakOIDCClientList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []KeycloakOIDCClient `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &KeycloakOIDCClient{}, &KeycloakOIDCClientList{})
		return nil
	})
}
