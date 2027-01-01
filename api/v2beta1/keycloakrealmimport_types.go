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
	apiextensionsv1 "k8s.io/apiextensions-api/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// KeycloakRealmImportSpec asks for one realm to be imported once. Editing it
// after its Job was created imports nothing.
type KeycloakRealmImportSpec struct {
	// The name of the Keycloak, in the same namespace.
	// +kubebuilder:validation:MinLength=1
	// +required
	KeycloakCRName string `json:"keycloakCRName"`

	// The realm, as a Keycloak RealmRepresentation. Keep secrets out of it:
	// write ${NAME} and name the Secret under placeholders.
	// +required
	// +kubebuilder:pruning:PreserveUnknownFields
	Realm apiextensionsv1.JSON `json:"realm"`

	// Values for the ${NAME} placeholders in the realm's strings, by NAME.
	// +optional
	Placeholders map[string]Placeholder `json:"placeholders,omitempty"`
}

// Placeholder is where the value of a placeholder comes from.
type Placeholder struct {
	// +required
	Secret corev1.SecretKeySelector `json:"secret"`
}

// Condition types of a KeycloakRealmImport, beside ConditionHasErrors.
const (
	ConditionStarted = "Started"
	ConditionDone    = "Done"
)

// KeycloakRealmImportStatus defines the observed state of KeycloakRealmImport.
type KeycloakRealmImportStatus struct {
	// +listType=atomic
	// +optional
	Conditions []KeycloakCondition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// The Job takes the name, and its pods carry it as a label.
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 63",message="metadata.name must be at most 63 characters"
// +kubebuilder:printcolumn:name="Done",type=string,JSONPath=`.status.conditions[?(@.type=="Done")].status`
// +kubebuilder:printcolumn:name="HasErrors",type=string,JSONPath=`.status.conditions[?(@.type=="HasErrors")].status`

// KeycloakRealmImport is the Schema for the keycloakrealmimports API
type KeycloakRealmImport struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of KeycloakRealmImport
	// +required
	Spec KeycloakRealmImportSpec `json:"spec"`

	// status defines the observed state of KeycloakRealmImport
	// +optional
	Status KeycloakRealmImportStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// KeycloakRealmImportList contains a list of KeycloakRealmImport
type KeycloakRealmImportList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []KeycloakRealmImport `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &KeycloakRealmImport{}, &KeycloakRealmImportList{})
		return nil
	})
}
