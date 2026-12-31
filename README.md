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

## Upgrading a test install

A StatefulSet made before the operator managed pods in parallel cannot be changed, and the status of its
Keycloak names the refused field. Delete it once; the operator makes a new one. The server is down until the
new pods are ready.

```sh
kubectl delete statefulset <keycloak name> --cascade=foreground
```

Keep `--cascade=foreground`: it removes the old pods before the StatefulSet, so old and new pods do not overlap.
