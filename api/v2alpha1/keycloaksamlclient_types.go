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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// KeycloakSAMLClientSpec defines the desired state of KeycloakSAMLClient.
type KeycloakSAMLClientSpec struct {
	ClientReference `json:",inline"`

	// The client. Its ID is the resource's name. A single value that is not set
	// is the server's: its default on a new client, and kept on a change. A list
	// that is not set is empty.
	// +required
	Client SAMLClient `json:"client"`
}

// SAMLClient is a SAML client, as the server's Client Admin API has it.
type SAMLClient struct {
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

	// The format of the name ID that says who logged in.
	// +kubebuilder:validation:Enum=email;persistent;transient;username
	// +optional
	NameIDFormat *string `json:"nameIdFormat,omitempty"`

	// Use nameIdFormat even if the client asks for another.
	// +optional
	ForceNameIDFormat *bool `json:"forceNameIdFormat,omitempty"`

	// Put an AuthnStatement in the response.
	// +optional
	IncludeAuthnStatement *bool `json:"includeAuthnStatement,omitempty"`

	// Have the server sign documents.
	// +optional
	SignDocuments *bool `json:"signDocuments,omitempty"`

	// Have the server sign assertions.
	// +optional
	SignAssertions *bool `json:"signAssertions,omitempty"`

	// Require the client to sign its requests.
	// +optional
	ClientSignatureRequired *bool `json:"clientSignatureRequired,omitempty"`

	// Send responses with the POST binding.
	// +optional
	ForcePostBinding *bool `json:"forcePostBinding,omitempty"`

	// Log out through a redirect of the browser.
	// +optional
	FrontChannelLogout *bool `json:"frontChannelLogout,omitempty"`

	// The algorithm the server signs with.
	// +kubebuilder:validation:Enum=DSA_SHA1;RSA_SHA1;RSA_SHA256;RSA_SHA256_MGF1;RSA_SHA512;RSA_SHA512_MGF1
	// +optional
	SignatureAlgorithm *string `json:"signatureAlgorithm,omitempty"`

	// The canonicalization method of XML signatures.
	// +optional
	SignatureCanonicalizationMethod *string `json:"signatureCanonicalizationMethod,omitempty"`

	// The X.509 certificate of the client's signatures, as PEM without the header
	// and footer lines.
	// +optional
	SigningCertificate *string `json:"signingCertificate,omitempty"`

	// Allow the Enhanced Client or Proxy flow.
	// +optional
	AllowEcpFlow *bool `json:"allowEcpFlow,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:validation:XValidation:rule="!(self.metadata.name in ['account', 'account-console', 'admin-cli', 'broker', 'realm-management', 'security-admin-console', 'admin-permissions', '_system'])",message="metadata.name is the ID of a client built into Keycloak"
// +kubebuilder:printcolumn:name="HasErrors",type=string,JSONPath=`.status.conditions[?(@.type=="HasErrors")].status`

// KeycloakSAMLClient is the Schema for the keycloaksamlclients API
type KeycloakSAMLClient struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of KeycloakSAMLClient
	// +required
	Spec KeycloakSAMLClientSpec `json:"spec"`

	// status defines the observed state of KeycloakSAMLClient
	// +optional
	Status ClientStatus `json:"status,omitzero"`
}

// Reference returns where the client lives.
func (c *KeycloakSAMLClient) Reference() ClientReference { return c.Spec.ClientReference }

// ClientStatus returns the status, to read and to change.
func (c *KeycloakSAMLClient) ClientStatus() *ClientStatus { return &c.Status }

// +kubebuilder:object:root=true

// KeycloakSAMLClientList contains a list of KeycloakSAMLClient
type KeycloakSAMLClientList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []KeycloakSAMLClient `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &KeycloakSAMLClient{}, &KeycloakSAMLClientList{})
		return nil
	})
}
