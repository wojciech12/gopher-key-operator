# gopher-key-operator

A Kubernetes operator that runs Keycloak servers, written in Go. It is version 1 of a rewrite of the official
operator for the settings of Keycloak 26.8.4 that [the plan](keycloak_go_operator_implementation_plan.md) lists,
and does not replace it on running servers.

## Install

Each version is a [tag](https://github.com/wojciech12/gopher-key-operator/tags) of this repository, with an image for
amd64 and arm64 machines that the manifest of the tag names.

```sh
kubectl apply --server-side -f https://raw.githubusercontent.com/wojciech12/gopher-key-operator/<version>/dist/install.yaml
```

It installs the CRDs and runs the operator in the namespace `gopher-key-operator-system`. The operator watches only
its own namespace, so create your `Keycloak` there. To update, apply the manifest of the new tag in the same way.

Known limits:

* `KeycloakOIDCClient` and `KeycloakSAMLClient` use Keycloak's Client Admin API v2, which is a preview in Keycloak
  26.8.4. See [declaring a client](#declaring-a-client).
* Name the feature with its version, `client-admin-api:v2`, or enable `preview`. The operator does not yet accept
  `client-admin-api` without a version.

The image carries the licence texts of the libraries compiled into it under `/licenses`. Its signature and SBOMs
can be checked with [cosign](https://github.com/sigstore/cosign):

```sh
identity=https://github.com/wojciech12/gopher-key-operator/.github/workflows/publish.yml@refs/tags/<version>
cosign verify --certificate-identity "$identity" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ghcr.io/wojciech12/gopher-key-operator:<version>
```

Each platform's image carries an SPDX SBOM as an attestation: run `cosign verify-attestation --type spdxjson` with
the same options on that image's digest.

## Draining nodes

The operator gives each `Keycloak` a `PodDisruptionBudget` named `<keycloak name>-disruption-budget`, which the
official operator does not do. While servers are ready, `kubectl drain` and other evictions take one at a time.

* A single server can still be drained, and is down until its new pod is ready.
* A server that is not ready can always be evicted. A ready one can be evicted only while all the others are ready,
  so while one server stays broken, a drain of a ready server's node waits.
* To set other limits, make your own `PodDisruptionBudget` for the pods. The operator then removes its own, since
  Kubernetes refuses every eviction of a pod that two budgets cover. A paused `Keycloak` is left alone, so unpause
  it for that.
* Scaling, and the stop of all servers before an image or cache change, are not evictions and are not limited.

## Metrics and alerts

The operator serves Prometheus metrics over HTTPS, and only to a caller that may `get` the path `/metrics`. Beside
those of controller-runtime there are, for each `Keycloak`:

| Metric | Value |
|---|---|
| `keycloak_operator_instance_ready` | 1 while its `Ready` condition is `True`, else 0 |
| `keycloak_operator_instance_error` | 1 while its `HasErrors` condition is `True`, else 0 |
| `keycloak_operator_replicas` | its servers: `state="desired"` by the spec, `state="ready"` ready |

They repeat the status, so while a pass fails, readiness and ready replicas stay as last seen. A paused `Keycloak` has
none and raises no alert. One of zero instances counts as ready once a pass succeeds, and still raises alerts when its
passes keep failing.

The overlay [`config/prometheus`](config/prometheus) installs the operator with a ServiceMonitor that checks the
certificate, the rights to scrape and three alerts. It is in versions after 0.1.0 and needs
[cert-manager](https://cert-manager.io) and the [Prometheus Operator](https://prometheus-operator.dev):

```sh
kubectl apply --server-side -k "https://github.com/wojciech12/gopher-key-operator//config/prometheus?ref=<version>"
```

* The service account `prometheus-k8s` in `monitoring`, as kube-prometheus has it, gets two rights: to find the
  operator in its namespace, and to read `/metrics`. Change
  [`scrape_binding.yaml`](config/prometheus/scrape_binding.yaml) for another.
* Your Prometheus must select the ServiceMonitor and PrometheusRule of `gopher-key-operator-system`. Some installs
  select only objects with a label of their own.
* Prometheus only raises alerts. Alertmanager sends them to someone, as you configure it.

| Alert | When |
|---|---|
| `KeycloakNotReady` | a `Keycloak` is not ready for 5 minutes |
| `KeycloakReconcileErrors` | the operator keeps failing on a `Keycloak` for 15 minutes |
| `KeycloakOperatorAbsent` | Prometheus has not scraped the operator for 5 minutes |

The two `Keycloak` alerts clear 3 minutes after the cause ends, so that a replaced operator pod does not resolve them.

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

## Logs

The operator writes one JSON object per line, at info level and above: `level`, `ts`, `logger`, `msg` and the
fields of that message, with an error's text in `error`. 0.1.0 wrote plain console text with debug lines.

For text a person can read, with debug lines, add `--zap-devel` to the manager's arguments; `make run` does. No line
carries a stack trace unless `--zap-stacktrace-level` asks for one, also with `--zap-devel`.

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

## Publish a version

1. Set `newTag` in [`config/manager/kustomization.yaml`](config/manager/kustomization.yaml), run
   `make build-installer`, and merge that to `main`. Merging publishes nothing.
2. Push a tag with the same version: `git fetch && git tag 0.1.0 origin/main && git push origin 0.1.0`. The `Publish`
   workflow runs the checks, then builds, signs and publishes the image. A tag that does not match the manifest
   publishes nothing.

## Move to a new Keycloak release

A separate change, made on purpose:

1. Run `hack/release/crd-check.sh <release>`. It compares our CRDs with the official ones of that release, with
   `crdify`, and fails on a difference that [`crd-differences.txt`](hack/release/crd-differences.txt) does not
   record. Settle each one, then run it with `--update`.
2. [Record the official output](internal/builders/testdata/official/README.md) of the new release.
3. Move the pin.

## Licence

[Apache 2.0](LICENSE).
