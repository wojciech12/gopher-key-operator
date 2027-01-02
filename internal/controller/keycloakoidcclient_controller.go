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

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/wojciech12/gopher-key-operator/api/v2alpha1"
)

const (
	oidcKindName = "KeycloakOIDCClient"
	// The official operator's name, so that its resources keep their mark.
	oidcFinalizer = "keycloakoidcclients.k8s.keycloak.org/finalizer"
	// The label a client Secret must carry, with the kind as its value.
	clientSecretKindLabel = "operator.keycloak.org/kind"
	oidcProtocol          = "openid-connect"
)

// KeycloakOIDCClientReconciler reconciles a KeycloakOIDCClient object
type KeycloakOIDCClientReconciler struct {
	// Client must read Secrets, StatefulSets and KeycloakOIDCClients from the
	// API server.
	client.Client
	Scheme *runtime.Scheme
	// Dial replaces the network's dialer. Tests set it; nil is the network.
	Dial dialer
	// Recorder records the Events; nil records none.
	Recorder events.EventRecorder
}

// +kubebuilder:rbac:groups=k8s.keycloak.org,namespace=gopher-key-operator-system,resources=keycloakoidcclients,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups=k8s.keycloak.org,namespace=gopher-key-operator-system,resources=keycloakoidcclients/status,verbs=patch

// Reconcile keeps the client of a KeycloakOIDCClient on its server and deletes
// it with the resource.
func (r *KeycloakOIDCClientReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.shared().reconcile(ctx, req)
}

// SetupWithManager sets up the controller with the Manager.
func (r *KeycloakOIDCClientReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return r.shared().setup(mgr, "keycloakoidcclient", r)
}

func (r *KeycloakOIDCClientReconciler) shared() clientReconciler {
	return clientReconciler{Client: r.Client, kind: oidcKind{}, dial: r.Dial, recorder: r.Recorder}
}

type oidcKind struct{}

func (oidcKind) newResource() v2alpha1.ClientResource { return &v2alpha1.KeycloakOIDCClient{} }

func (oidcKind) finalizer() string { return oidcFinalizer }

func (oidcKind) protocol() string { return oidcProtocol }

// desired is the resource's client with its ID, protocol and secret. A field
// that is not set is left out, for the server's default: it fails on a null.
func (oidcKind) desired(ctx context.Context, c client.Reader, res v2alpha1.ClientResource) (desiredClient, error) {
	oidc := res.(*v2alpha1.KeycloakOIDCClient).Spec.Client.DeepCopy()
	var desired desiredClient
	if ref := oidc.Auth; ref != nil && ref.SecretRef != nil {
		var err error
		desired.secret, desired.secretVersion, err = secretValue(ctx, c, res.GetNamespace(), oidcKindName, *ref.SecretRef)
		if err != nil {
			return desired, err
		}
		ref.SecretRef = nil
	}
	// The official operator, too, creates a disabled client unless asked.
	if oidc.Enabled == nil {
		oidc.Enabled = new(false)
	}
	body := struct {
		ClientID string `json:"clientId"`
		Protocol string `json:"protocol"`
		*v2alpha1.OIDCClient
		Auth *oidcAuth `json:"auth,omitempty"`
	}{ClientID: res.GetName(), Protocol: oidcProtocol, OIDCClient: oidc}
	if oidc.Auth != nil {
		body.Auth = &oidcAuth{OIDCClientAuth: *oidc.Auth, Secret: desired.secret}
	}
	var err error
	desired.body, err = json.Marshal(body)
	return desired, err
}

// oidcAuth is how the server takes the authentication of a client.
type oidcAuth struct {
	v2alpha1.OIDCClientAuth
	Secret string `json:"secret,omitempty"`
}
