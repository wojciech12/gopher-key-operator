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

package controller

import (
	"context"
	"encoding/json"
	"errors"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/wojciech12/gopher-key-operator/api/v2alpha1"
)

const (
	// The official operator's name, so that its resources keep their mark.
	samlFinalizer = "keycloaksamlclients.k8s.keycloak.org/finalizer"
	samlProtocol  = "saml"
)

// KeycloakSAMLClientReconciler reconciles a KeycloakSAMLClient object
type KeycloakSAMLClientReconciler struct {
	// Client must read Secrets, StatefulSets and KeycloakSAMLClients from the
	// API server.
	client.Client
	Scheme *runtime.Scheme
	// Dial replaces the network's dialer. Tests set it; nil is the network.
	Dial dialer
	// Recorder records the Events; nil records none.
	Recorder events.EventRecorder
}

// +kubebuilder:rbac:groups=k8s.keycloak.org,namespace=gopher-key-operator-system,resources=keycloaksamlclients,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups=k8s.keycloak.org,namespace=gopher-key-operator-system,resources=keycloaksamlclients/status,verbs=patch

// Reconcile keeps the client of a KeycloakSAMLClient on its server and deletes
// it with the resource.
func (r *KeycloakSAMLClientReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.shared().reconcile(ctx, req)
}

// SetupWithManager sets up the controller with the Manager.
func (r *KeycloakSAMLClientReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return r.shared().setup(mgr, "keycloaksamlclient", r)
}

func (r *KeycloakSAMLClientReconciler) shared() clientReconciler {
	return clientReconciler{Client: r.Client, kind: samlKind{}, dial: r.Dial, recorder: r.Recorder}
}

type samlKind struct{}

func (samlKind) newResource() v2alpha1.ClientResource { return &v2alpha1.KeycloakSAMLClient{} }

func (samlKind) finalizer() string { return samlFinalizer }

func (samlKind) protocol() string { return samlProtocol }

// desired is the resource's client with its ID and protocol. A field that is
// not set is left out of a new client, for the server's default: it fails on a
// null.
func (samlKind) desired(_ context.Context, _ client.Reader, res v2alpha1.ClientResource) (desiredClient, error) {
	saml := res.(*v2alpha1.KeycloakSAMLClient).Spec.Client.DeepCopy()
	// The official operator, too, creates a disabled client unless asked.
	if saml.Enabled == nil {
		saml.Enabled = new(false)
	}
	body, err := json.Marshal(struct {
		ClientID string `json:"clientId"`
		Protocol string `json:"protocol"`
		*v2alpha1.SAMLClient
	}{ClientID: res.GetName(), Protocol: samlProtocol, SAMLClient: saml})
	return desiredClient{body: body, update: func(found []byte) ([]byte, error) {
		return keepUnset(body, found)
	}}, err
}

// keepUnset adds to body the single values of the found client that body does
// not set. The server takes a write as the whole client: without them it would
// stop signing, stop checking the client's signatures and drop the certificate.
// Lists are not kept, as one the resource does not set is empty.
func keepUnset(body, found []byte) ([]byte, error) {
	var desired, kept map[string]any
	if err := json.Unmarshal(body, &desired); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(found, &kept); err != nil {
		return nil, errors.New("the server's answer is not the expected JSON")
	}
	// A client of another protocol can hold a secret, and the server refuses to
	// change its protocol anyway.
	if kept["protocol"] != samlProtocol {
		return body, nil
	}
	for field, value := range kept {
		_, set := desired[field]
		_, list := value.([]any)
		if !set && !list && field != "uuid" && field != "createdTimestamp" && field != "updatedTimestamp" {
			desired[field] = value
		}
	}
	return json.Marshal(desired)
}
