# gopher-key-operator

A Kubernetes operator that runs Keycloak servers, written in Go. It is not released yet.

## Importing a realm

A `KeycloakRealmImport` imports one realm into a `Keycloak` in the same namespace, once, when that server first
has a ready replica. See [the sample](config/samples/v2beta1_keycloakrealmimport.yaml).

* Keep secrets out of the realm: write `${NAME}` in a string and name a Secret key under `placeholders.NAME`.
  Other `${...}` are left for Keycloak.
* A realm that already exists is not overwritten.
* Editing a `KeycloakRealmImport` does not import again. Delete its Job to run a failed import again, with the
  realm and Secrets as they are then.
* The realm, with the placeholders filled, must fit a Secret: 1,048,576 bytes. A larger one is reported under
  `HasErrors`. Apply a large manifest with `kubectl apply --server-side`.
* The Job runs the server's pod template. As with the official operator, other containers in
  `unsupported.podTemplate` run in it too, and the import is not `Done` until they exit.
* The operator keeps the filled realm in a Secret until the `KeycloakRealmImport` is deleted. Delete it once it
  is `Done`.
* An import that is running when an image update starts is not stopped, and keeps the old image. Wait for `Done`
  before changing the image.

## Declaring a client

A `KeycloakOIDCClient` keeps one OpenID Connect client, and a `KeycloakSAMLClient` one SAML client, in a realm of a
`Keycloak` in the same namespace. Its name is the client's ID, and its fields are those of the official operator.
See the [OIDC sample](config/samples/v2alpha1_keycloakoidcclient.yaml) and the
[SAML sample](config/samples/v2alpha1_keycloaksamlclient.yaml). A SAML service whose ID is no Kubernetes name, such
as a URL, cannot be declared; keep it in a realm import or make it in Keycloak.

The server needs:

* the feature `client-admin-api:v2` or `preview`. Keycloak's Client Admin API v2, which the operator calls, is a
  preview in Keycloak 26.8.4 and may change in a later release;
* a Secret `<keycloak name>-admin` with `client-id` and `client-secret` of a service account in realm `master`.
  The account needs the client scope `kc-admin-api`. For a narrow account, give it only the role
  `manage-clients` of the realm the clients are in (on the client `<realm>-realm` of realm `master`). Such an
  account cannot give service account roles, so a client with the login flow `SERVICE_ACCOUNT` is accepted from it
  only with `serviceAccountRoles: [default-roles-<realm>]`, the role a new service account starts with, where
  `<realm>` is the realm's name in lower case;
* if `spec.networkPolicy` limits who reaches the HTTP or HTTPS port, a peer that admits the operator's pods.

The operator accepts only the certificate in the server's `http.tlsSecret`. If the server asks for a client
certificate, name a TLS Secret in `spec.admin.tlsSecret` of the `Keycloak`. With `https-client-auth: required`, also set
`https-management-client-auth: none` in `additionalOptions`: the management port inherits the requirement, and the
probes of the kubelet have no certificate.

* `realm` is printable ASCII and not `master`.
* A `KeycloakOIDCClient` and a `KeycloakSAMLClient` of one name in one realm name the same client. The server does
  not change a client's protocol, so the second of them is refused. Deleting a resource never deletes a client of the other
  protocol.
* A `KeycloakSAMLClient` field with a single value that is not set takes the server's default when the client is
  made, and **keeps the server's value when it is written again**; removing the field from the resource does not
  reset it. A list that is not set is emptied. A new SAML client requires signed requests unless
  `clientSignatureRequired` is `false`.
* An OIDC client secret is read from a Secret with the label `operator.keycloak.org/kind: KeycloakOIDCClient`.
* The server is written when the resource or its client secret changes, or when the client is missing. **A change
  made by hand in Keycloak stays** until then. The annotation `operator.keycloak.org/client-secret-version`
  records which version of the client Secret was written.
* A client that already exists is refused, unless the resource has the annotation
  `operator.keycloak.org/take-over: "true"`. A resource that manages a client deletes it when the resource is
  deleted, including a client it took over.
* A deletion the server refuses keeps the resource, with the reason under `HasErrors`. If the `Keycloak` is gone
  or no longer has the feature, the resource is removed and the client stays in Keycloak.
* **Delete the client resources before their namespace.** Otherwise the server, or what the operator needs to
  reach it, can go first, and the clients stay in its database.

## Upgrading a test install

A StatefulSet made before the operator managed pods in parallel cannot be changed, and the status of its
Keycloak names the refused field. Delete it once; the operator makes a new one. The server is down until the
new pods are ready.

```sh
kubectl delete statefulset <keycloak name> --cascade=foreground
```

Keep `--cascade=foreground`: it removes the old pods before the StatefulSet, so old and new pods do not overlap.

An operator from before the Secret `<keycloak name>-secret-hash-key` put plain SHA-256 hashes of Secrets on the
StatefulSet and its pods, where anyone who may read those could test guesses of a weak password. The update replaces
them: each Keycloak stops all its pods once, and starts them again when they are gone. Old hashes stay in the
StatefulSet's ControllerRevisions and in import Jobs, so change passwords that can be guessed.
