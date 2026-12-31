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
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/wojciech12/gopher-key-operator/api/v2beta1"
)

// ClientReference says where a client resource's client lives.
type ClientReference struct {
	// The name of the Keycloak, in the same namespace.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="keycloakCRName is immutable"
	// +required
	KeycloakCRName string `json:"keycloakCRName"`

	// The realm of the client. It cannot be master, whose clients can hold full
	// rights over the server.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="realm is immutable"
	// A database can take letters with accents, or unseen characters, for the
	// plain letters of "master".
	// +kubebuilder:validation:XValidation:rule="self.matches('^[ -~]*$')",message="realm must be printable ASCII"
	// Some databases compare names without case or trailing spaces.
	// +kubebuilder:validation:XValidation:rule="!self.matches('(?i)^master *$')",message="realm master is not allowed"
	// A dot segment would change the path of the request.
	// +kubebuilder:validation:XValidation:rule="self != '.' && self != '..'",message="realm cannot be . or .."
	// +required
	Realm string `json:"realm"`
}

// ClientStatus is what the operator reports of a client resource.
type ClientStatus struct {
	// The server's identifier of the client.
	// +optional
	UUID *string `json:"uuid,omitempty"`

	// The generation that was last written to the server.
	// +optional
	ObservedGeneration *int64 `json:"observedGeneration,omitempty"`

	// +listType=atomic
	// +optional
	Conditions []v2beta1.KeycloakCondition `json:"conditions,omitempty"`
}

// ClientResource is a resource that declares one client.
// +kubebuilder:object:generate=false
type ClientResource interface {
	client.Object
	Reference() ClientReference
	ClientStatus() *ClientStatus
}
