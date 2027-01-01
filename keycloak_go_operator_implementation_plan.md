# PLAN.md — Rebuilding `keycloak-operator` in Go (version 1)

## 1. Summary and goals

This plan builds a Go Kubernetes operator (Kubebuilder, controller-runtime) that deploys and runs Keycloak servers for a named list of `Keycloak` settings. It is version 1 of a rewrite of the official Quarkus/Java `keycloak-operator`.

Version 1 is not a drop-in replacement for the official operator:

* It does not accept unmodified upstream manifests. Upstream examples use fields that version 1 does not support (section 2).
* It does not match the official operator one to one. Its behavior is checked against recorded output of the official operator for about 12 resources, and by property tests on our own code (section 5).
* It does not take over servers the official operator already runs. Replacing it on running servers is a later decision (section 6).

Goals:

1. Deploy, configure, scale and update a Keycloak cluster for the 20 settings in section 2, with `Keycloak` (`k8s.keycloak.org/v2beta1`) as the only API version.
2. Keep day-2 changes safe: switching a feature off removes its resources, a paused server is left alone, and an image change stops the old servers before the new ones start.
3. Test pure logic with property tests written with Hegel (section 4).

The parity target is Keycloak 26.8.4 and the official operator at its 26.8.4 release. The target moves only when we move it on purpose (step 6).

## 2. Scope: version 1

### Supported `Keycloak` spec fields

Version 1 reads these 20 fields of `Keycloak` `v2beta1`:

1. `instances`
2. `image`
3. `db`
4. `http`
5. `hostname`
6. `ingress`
7. `features`
8. `transaction`
9. `cache`
10. `truststores`
11. `additionalOptions`
12. `unsupported.podTemplate`
13. `proxy`
14. `networkPolicy`
15. `update` (only `RecreateOnImageChange` is accepted, step 4)
16. `resources`
17. `imagePullSecrets`
18. `startOptimized`
19. `bootstrapAdmin`
20. `admin` (only `tlsSecret`, for step 7)

### Fields not supported in version 1

The other 11 of the official 31 fields are not supported: `automountServiceAccountToken`, `env`, `httpManagement`, `import`, `livenessProbe`, `readinessProbe`, `scheduling`, `serviceMonitor`, `startupProbe`, `telemetry` and `tracing`.

The CRD does not define them. A manifest that uses one is refused by `kubectl`. An API client without strict field checking is accepted, and the server drops the field before the operator sees it. Either way the operator ignores it.

Upstream example manifests are therefore not applied unmodified. For example, the official example uses `proxy`, which is supported, and the `v2alpha1` API version of `Keycloak`, which is not.

## 3. Roadmap

The work is split into eight steps, 0 to 7. Each step ends with an exit check. Property tests are written in the step that writes the code they test (section 4).

### Step 0 — Scaffold, pin and CI

* Initialize with `kubebuilder init --domain k8s.keycloak.org --namespaced`. The operator then runs with a Role in its own namespace, not a ClusterRole, and watches only that namespace.
* Create the API without `--group`. The API group is then `k8s.keycloak.org`, as upstream uses it. With `--group keycloak` it would become `keycloak.k8s.keycloak.org`.
* Pin the Keycloak image to release 26.8.4, not `main`. On `main` the default image is a nightly build.
* Go 1.27.5. The Hegel module needs Go 1.26.12 or newer. Pin `hegel.dev/go/hegel` to exactly v0.11.5, since it is in beta. Tests run with `CGO_ENABLED=0`, so no CGO setup is needed for them.
* Install the Hegel skill into `.agents/skills/hegel`.
* Change the Makefile's `install` target to `kubectl apply --server-side`, because the CRD is larger than the 262,144-byte limit of a plain `kubectl apply` (step 1).
* Keep Kubebuilder's leader election.
* Dockerfile on `gcr.io/distroless/static:nonroot`. The image size is measured compressed, since the uncompressed image is larger. Step 6 checks the limit.
* CI runs build, lint, unit tests and envtest.

Exit: `make build` and `make manifests` succeed, and CI is green on the empty controller.

### Step 1 — `Keycloak` type and option mapping

* Define the `Keycloak` `v2beta1` types for the 19 fields in section 2.
* Every optional scalar is a pointer, so "false" and "not set" are different values. `ingress.enabled` and `networkPolicy.enabled` default to true, as in the official operator.
* Generate the CRD with `crd:generateEmbeddedObjectMeta=true`, so that labels and annotations inside `unsupported.podTemplate` are kept. Without it controller-gen drops `metadata` silently.
* Define the status types as in step 3.
* Port the option mapping (`internal/distconfig`) for these fields. The order is: `unsupported.podTemplate`, then the first-class fields, then `additionalOptions`, then `env`. `env` is the fourth level, below `additionalOptions`. Version 1 has no `env` field, so that level stays empty.
* Each option becomes its own `KC_` variable. An `additionalOptions` entry also gets a matching `KCKEY_` variable, unless it is named like one of the two defaults below. Spec fields get none. There is no `KC_ADDITIONAL_OPTIONS` variable.
* Set two defaults outside the option mapping: `health-enabled=true` and `cache=ispn`.
* Name the pause annotation `operator.keycloak.org/pause`, as the official operator does. Step 3 reads it.
* Property tests (section 4): the precedence rule (property 2) and a deterministic option order.

Exit: the CRD installs with `kubectl apply --server-side` on a local API server, and the property tests pass with 1,000 cases each.

### Step 2 — Pure builders

Builders take the `Keycloak` object and return desired objects. They make no API calls. What else the StatefulSet depends on is passed in: the default image, the operator's proxy variables, and the Secret values of the options that decide where the probes go. A missing value is refused with an error that names it.

* Services: the main Service (`<name>-service`) and the headless discovery Service (`<name>-discovery`), with the custom labels and annotations from the spec.
* StatefulSet: the three probes use `/health/started`, `/health/ready` and `/health/live` on the management port, 9000. As in the official operator, `additionalOptions` can move them to the HTTP or HTTPS port (`legacy-observability-interface`, `http-management-health-enabled`), change their scheme (`http-management-scheme`) and prefix their path (`http-management-relative-path`, `http-relative-path`). `/health/startup` answers 404 on 26.8.4, so it is not used. The startup probe allows 600 failures, one per second, before the container restarts. Also TLS secret mounts, truststore mounts and the cache file mount. The service account token is always mounted, so that the server finds the Kubernetes CA.
* Besides the options, the server gets `POD_IP`, two node name variables, the proxy variables and the telemetry service name and resource attributes. The container starts with a JGroups bind address from `POD_IP`, and with `--optimized` for a custom image or `startOptimized`.
* The StatefulSet manages its pods in parallel, unlike the official operator. With the default, ordered, a pod that never becomes ready is not replaced after a correction and not removed by a scale to zero.
* `unsupported.podTemplate`: as in the official operator, the first container of the user's pod template is edited and its name and image are forced to Keycloak's. Labels and annotations are kept. The template's other containers are kept, as the official operator keeps them, and the user cannot replace the Keycloak image. A strategic merge by container name guarantees neither the name nor the image.
* Ingress: TLS passthrough annotations when the server has TLS, edge annotations when it does not. Re-encryption is asked for with the user's own annotations.
* NetworkPolicy: limits the JGroups ports to the server's own pods, and opens the HTTP, HTTPS and management ports to the listed sources, or to all. The management port is opened only when health checks or metrics are served on it.
* The admin Secret is not a builder (step 3). The import Job comes in step 5.
* Property tests: the same input gives the same objects, and map order does not change the output, so no rollout happens without a real change.
* Check against recorded official output (section 5) for the resources of this step: the StatefulSet, both Services, Ingress and NetworkPolicy, with the ignored values listed in section 5.

Exit: the recorded-output comparison passes with the ignored values, and the property tests pass with 1,000 cases each.

### Step 3 — First live loop

* Reconcile with Server-Side Apply through `Client.Apply()`, field manager `keycloak-operator`, and `ForceOwnership`. Without force, the first conflict stops the apply. `client.Apply` is deprecated in controller-runtime v0.25.3.
* Admin Secret `<name>-initial-admin`: created once, when missing, with a password from `crypto/rand`. It is never patched. Keycloak reads it only when it first creates the admin.
* Owner references: every child resource is owned by its `Keycloak`, so deleting the `Keycloak` removes them.
* Switched-off resources: when `ingress.enabled` or `networkPolicy.enabled` is false, the operator deletes the resource it owns. Add one test per switch: off deletes it, not set creates it.
* Disruption budget, an addition: the official operator makes none. Each `Keycloak` owns one `policy/v1` PodDisruptionBudget, `<name>-disruption-budget`, with `maxUnavailable: 1` and `unhealthyPodEvictionPolicy: AlwaysAllow`, so that a node drain evicts one server at a time, a single server can still be drained and a server that is not ready can always be evicted. A ready server waits until all the others are ready. Kubernetes refuses every eviction of a pod that two budgets cover, so while another budget covers a server the operator makes none and removes its own. It has no setting. Scaling and the stop of step 4 evict nothing, so the budget does not limit them.
* Order in a pass: the NetworkPolicy is applied, or the switched-off one deleted, before any Secret or ConfigMap is read and before the StatefulSet. An error later in the pass, such as a Secret that cannot be read or a Service name that is taken, leaves the NetworkPolicy in place. A pass that cannot write the NetworkPolicy stops there.
* Status: conditions `Ready`, `HasErrors`, `RollingUpdate` and `RecreateUpdateUsed`. Also `observedGeneration`, `instances`, `selector`, and the scale subresource. Conditions have no `reason` field, as in the official operator, so the condition type is not `metav1.Condition`. Status is written only when it differs.
* Events and columns: Kubernetes Events (`events.k8s.io`) on the resource mark real transitions, and a pass with the same result records none. Their notes are fixed text, and the status holds the reason. Printer columns show readiness and errors in `kubectl get`.
* Only one namespace: `WATCH_NAMESPACE` that names several, or none, is refused.
* `instances` defaults to 1 in the CRD, so that the scale subresource can always be read. The official operator writes the 1 into the spec itself.
* Pause: while the annotation `operator.keycloak.org/pause` is `"true"`, in any case of letters as in the official operator, the operator changes no child resource.
* A failed pass is tried again with a growing delay of at most 60 seconds.
* The operator changes no object of a child's name that it did not make: one without its `app.kubernetes.io/managed-by` label and not owned by the `Keycloak` stops the pass with an error.
* While pods are not ready, `Ready` names why Kubernetes does not start them, and why it refuses to create one. Server logs are never copied.
* `image` must be one word: an empty or padded value is refused by the CRD.
* Rights: the leader-election Role has no ConfigMap rights. `pods` has `list` only, and pods are read from the API server, not from a cache. So are Events, which have `list` only: a pod that Kubernetes refused to create is recorded only in an Event of the StatefulSet. `events.k8s.io` `events` has `create` and `patch`.
* A StatefulSet made with ordered pod management cannot be changed to parallel. It is deleted once, with `kubectl delete statefulset --cascade=foreground`, which removes its pods first.
* Secrets and ConfigMaps: the operator does not cache them. It reads them by name, and reads again after 60 seconds. This covers the TLS and database Secrets and the ConfigMaps that truststores and the cache file use. A hash of the content goes into the pod template and triggers a rollout when it changes. A rotated Secret is noticed up to 60 seconds later. Kubebuilder's default client would list and cache all Secrets, so the operator's RBAC rule for Secrets has no `list` or `watch`: `get`, and `create` for the Secrets it makes.
* The published hashes of Secrets are HMAC-SHA-256. The random key is in the Secret `<name>-secret-hash-key`, which the operator creates once and never changes. On a plain hash, anyone who may read pods but no Secrets could test guesses of a weak password (upstream's CVE-2026-136451).
* Live test in `kind`: Postgres and TLS Secrets are set up. Run one `kind` cluster per operator, one after the other. The official operator and ours never share a cluster, because their CRDs are cluster-wide.
* CI applies a `Keycloak` with a small stand-in container in `kind`, under the operator's own Role, and checks what the running operator does with it: see `test/e2e/keycloak_test.go`.
* Property tests (section 4): property 1 (idempotence), property 3 (secret rotation), property 4 (pause), and the stateful sequence (suite C) with `Create`, `RotateDBSecret`, `Scale`, `Pause`, `MutateHostname` and `Unpause`.

Exit: a `Keycloak` with Postgres and TLS in `kind` brings up ready pods, exposes Ingress, handles scale-up, scale-down and spec changes, deletes a switched-off Ingress or NetworkPolicy, and passes the property tests.

### Step 4 — Safe image updates

* Until this step, a changed image is not rolled out. The StatefulSet keeps the old image, and `HasErrors` reports that the change was not applied.
* `update` accepts only `RecreateOnImageChange`. The operator scales the StatefulSet to zero, waits until no old pod runs, then sets the new image and scales up. The `RecreateUpdateUsed` condition shows that this path ran. Other values are refused by the CRD.
* A change of the cache settings stops all old pods first, like an image change: servers that differ in them may not find each other. The settings are the server container's `KC_CACHE` variables, whether they come from `cache`, `additionalOptions` or the pod template, and the volume that holds the cache file, with the content of the Secrets and ConfigMaps behind both. Settings in the container's arguments or in `JAVA_OPTS` variables are not covered. The annotation `operator.keycloak.org/cache-hash` records them, with the key of step 3, since a cache password can be among them. If the key's Secret is deleted, the operator makes another, which counts as a change. A StatefulSet without the annotation is not stopped. While a required object or key behind them is missing, the settings are unknown and the annotation stays, so a deleted object does not stop every server.
* No pod is started while a pod with another image or other cache settings is left, also when the StatefulSet is gone or the `Keycloak` was deleted and made again. Pods say both in the `image` and `cache-hash` annotations of their template. Pods that match keep running.
* A pod that restarts after a Secret or ConfigMap changed, but before the operator read it, gets the new content. The operator cannot prevent this.
* `Auto` is not supported. It would need an extra update Job, which the plan does not define.
* Property 4 covers this path: after a pause, an image change needs at least two passes, one to stop and one to start. A stateful property plays user, operator and StatefulSet controller: no order of events runs pods of two images or cache settings together.

Exit: in `kind`, an image change stops all old pods before the first new pod starts.

### Step 5 — Realm import

* `KeycloakRealmImport` `v2beta1`. The realm is a `apiextensionsv1.JSON` value, so the whole realm is stored unchanged.
* Limit: the realm is stored in a Secret, and a Secret is refused above 1 MiB (1,048,576 bytes). A realm that is larger than that is accepted by the CRD, but its Secret is refused. The operator reports this in status.
* `placeholders`: the operator replaces each `${NAME}` in the realm's strings with the value from its Secret, before the import. Other `${...}` stay. The filled realm is kept in a Secret, which the Job mounts.
* Wait until the target StatefulSet has more than zero ready replicas, then create the import Job. None is created while an update holds the StatefulSet at zero, or before the StatefulSet follows the current spec.
* The import Job is created once, from the live StatefulSet's pod template. Editing a `KeycloakRealmImport` does not import again. A Job's pod template cannot change, so a second apply with a new image is refused.
* The realm Secret holds realm secrets until its `KeycloakRealmImport` is deleted. The docs tell users to delete the import once it is `Done`.
* Conditions `Started`, `Done` and `HasErrors`. An existing realm is not overwritten. `Done` stays, so a Job cleaned up afterwards is not created again. Waiting for the server is not an error.
* The official fields `resources` and `labels` are not defined. The Job takes the server's resources.
* Suite C gains the `ImportRealm` step. The operator has `get` and `create` on Jobs, and changes none.

Exit: the import reaches `Done` in `kind`. A realm above 1 MiB sets `HasErrors` with the size reason. Changing the image of an import does not fail.

### Step 6 — Release

* Image: distroless, under 30 MB compressed, measured. Memory is measured and reported. No memory target is set until it is measured.
* Manifests: Kustomize, with CRDs installed by `kubectl apply --server-side`.
* Signing (cosign), SBOM (syft) and `govulncheck` in CI.
* RBAC: the generated Role is checked against the rights decided in step 0.
* Release check: at each Keycloak release, compare our CRDs with the official ones using `kubernetes-sigs/crdify`. `oasdiff` reported no breaking change when an `ingress` field was renamed, so it is not used. Regenerate the recorded official output for the new release before the pin moves.
* Moving to a newer Keycloak release is a separate change, made on purpose.

Exit: all checks pass on the release candidate, and the release check passes.

### Step 7 — Client resources

* `KeycloakOIDCClient` first, then `KeycloakSAMLClient`, `v2alpha1`, with the official fields. Both use one loop.
* The loop calls the Keycloak Client Admin API v2, a preview in 26.8.4, so the server needs the feature `client-admin-api:v2` or `preview`. It signs in with the client credentials in the Secret `<keycloak name>-admin`. `spec.admin.tlsSecret` of the `Keycloak` gives a client certificate.
* The server is written on a new generation, a changed client secret or a missing client, checked every 60 seconds. A change made by hand in Keycloak stays until then.
* A client that already exists is refused unless the resource asks to take it over. A finalizer marks ownership, and deleting the resource deletes its client.
* Clients can still be declared inside realm imports, or set in Keycloak.

Exit: in `kind`, a client is created, changed and deleted, and an existing client is refused.

## 4. Property-based tests

* Property tests are written with the Hegel skill (`.agents/skills/hegel`, installed in step 0), in the same step as the code they test.
* Each property test set is reviewed from a fresh context with `hegel-review` before its pull request opens.
* Module: `hegel.dev/go/hegel`, pinned to v0.11.5. Tests use `hegel.Draw`, `hegel.Booleans` and `ht.Note`. `ht.Note` prints the Kubernetes object diff on a shrunk failure.
* CI runs 1,000 cases per property.

Properties by step:

| Step | Property | Rule |
|---|---|---|
| 1 | 2: precedence | For any `additionalOptions` key that overlaps a first-class field, the rendered environment follows the order in step 1. |
| 1 | Option order | The same spec always renders the same option list. |
| 2 | Builders | The same input gives the same objects, and map order does not change the output. |
| 3 | 1: idempotence | Reconciling twice with no change does not change any child resource. Checked in envtest through `resourceVersion`. |
| 3 | 3: secret rotation | Changing bytes of a referenced TLS or database Secret or ConfigMap changes the hash in the pod template. Changing an unreferenced Secret in the same namespace does not. |
| 3 | 4: pause | While `operator.keycloak.org/pause` is `"true"`, any sequence of spec changes leaves child resources unchanged. After unpausing, the operator settles on the desired state, with the admin Secret and update annotations ignored. |
| 3 | Suite C | Stateful sequence in envtest: `Create`, `RotateDBSecret`, `Scale`, `Pause`, `MutateHostname`, `Unpause`. |
| 4 | Suite C: no mixed pods | With the test also playing the StatefulSet controller, no order of user, operator and pod events runs pods of two images or two cache settings together. |
| 5 | Suite C | Adds `ImportRealm`. |
| 7 | Client sequences | For any order of creating, editing, rotating, hand editing, deleting and failing, the server holds what the rules of step 7 say. |
| 7 | Representation | The server gets every field the resource sets, the secret in place of its reference, and no `null`. |
| 7 | Errors | No error repeats a secret the server echoes. |

## 5. Check against the official operator

The check is a recorded comparison, not a proof.

* The official operator is not published to Maven Central (the lookup returns 404). Its output is recorded from its source at the 26.8.4 release, by calling its builders with a mocked context (`internal/builders/testdata/official`).
* The recorded output covers about 12 resources. It is produced for a fixed set of `Keycloak` objects that use the supported fields of section 2. The resources include the StatefulSet, both Services, Ingress and NetworkPolicy.
* These values are ignored in the comparison, because they cannot match between two runs:
  * the admin password, which is random;
  * the `update-hash` annotation, and the `watched-*-hash` annotations. Both hash text made by Java's serializer.
* `podManagementPolicy` is ignored too: it is parallel here on purpose (step 2), and a test of its own checks it. The live comparison of section 6.2 must also ignore the `cache-hash` annotation, the `updating` annotation, which this operator keeps while an update runs, and the `image` and `cache-hash` annotations of the pod template, which the official operator does not write.
* Wording: the check says that the output agrees with the official output on every value that is not ignored.

## 6. Later

Version 1 leaves out the parts below. The table shows what version 1 uses instead, and what it lacks.

| Part | Version 1 uses instead | What it lacks |
|---|---|---|
| Tracing, more metrics, dashboards | The metrics and JSON logs Kubebuilder provides, and readiness, error and replica metrics with alerts | Trace views, per-step timings, Keycloak's own metrics |
| Live comparison with Java | Recorded official output for about 12 resources, plus property tests on our code | Random combinations compared with Java |
| Daily upstream check | A check at each Keycloak release (step 6) | Early notice |
| Helm and OLM | The Kustomize manifests Kubebuilder already provides | Helm installs and an OperatorHub listing |

### 6.1 Tracing, custom metrics and dashboards

* OpenTelemetry tracing: a root span per reconcile and child spans per resource apply and per secret hash. W3C `traceparent` is propagated on Kubernetes client calls. A `keycloak.org/traceparent` annotation links the reconcile to an external deployment trace. Configure with the standard `OTEL_*` variables. No-op when unset.
* Built already: `keycloak_operator_instance_ready`, `keycloak_operator_instance_error`, `keycloak_operator_replicas`, and the overlay `config/prometheus` with a `ServiceMonitor` and alerts.
* More custom Prometheus metrics: `keycloak_operator_step_duration_seconds`, `keycloak_operator_ssa_patches_total`, `keycloak_operator_secret_rotations_total`, `keycloak_operator_realm_imports_total`, `keycloak_operator_upstream_spec_drift_info`.
* When a metric's version changes, its old series must be deleted. An upgrade otherwise leaves the old `ready` series at 1.
* Structured logs carry `trace_id`, `span_id`, `keycloak_cr` and `namespace`.
* Packaging: Grafana dashboards, and a local OpenTelemetry stack for `kind`.
* Image size: a manager with both OpenTelemetry exporters is 46 MB, or 15 MB compressed. The step 6 image limit must be measured again when this part lands.
* Exit: one CR update gives a complete trace from reconcile through secret hash, Service and StatefulSet apply, to API round trips. The Grafana panels fill in.

### 6.2 Live comparison with the Java operator

* A differential harness: a Java CLI wrapper or a dry-run daemon around the official operator's resource builders. For each `Keycloak` object drawn by Hegel, the output of both operators is canonicalized (sorted environment variables, normalized map order, no timestamps) and compared with `cmp.Diff`. A failing case shrinks to the smallest object.
* Suite A runs this comparison for 1,000 or more cases. Property 5 runs stateful sequences side by side in two kind namespaces, one per operator, and compares status conditions and child topology at quiescence.
* The comparison list includes NetworkPolicy. The ignored values of section 5 apply.
* Exit: 1,000 cases per property agree on every value that is not ignored.

### 6.3 Daily upstream check

* Scheduled workflow at 05:00 UTC, plus manual runs.
* Watched paths in `keycloak/keycloak`: the CRD sources, the controller sources, and `Constants.java` and `Config.java`. The test sources are reference only.
* A depth-1 clone cannot diff: `git diff` exits 128 with `Invalid revision range`. Clone with `--filter=blob:none` instead.
* CRDs are compared with `kubernetes-sigs/crdify`, not `oasdiff`, which missed a renamed field.
* Post a comment only when there is a new commit. The saved commit moves only when a person moves it, so a daily comment would repeat until then.
* GitHub turns off scheduled workflows in public repositories after 60 days without activity.
* Start it after the first working version (step 3).

### 6.4 Helm and OLM packages

* Helm chart with the `--set crds.enabled` convention.
* OLM bundle with `operator-sdk generate bundle` and `operator-sdk bundle validate`.
* Version 1 ships the Kustomize manifests that Kubebuilder already provides.

### 6.5 Replacing the official operator on running servers

Not in version 1. A version that must replace the official operator on running servers needs:

* all 31 `Keycloak` fields;
* both API versions. A cluster whose CRD once stored `v2alpha1` refuses a CRD without it;
* the ServiceMonitor for Keycloak;
* the update Job for the `Auto` strategy;
* a takeover step for resources the official operator owns. Its field manager still owns the fields it set, so a removed field can stay.

### 6.6 Scale benchmark

* 100 or more `Keycloak` objects across namespaces, with a memory figure. The memory target is set only after step 6 measures it.

## 7. Milestones and gates

| Step | Milestone | Gate |
|---|---|---|
| 0 | Scaffold, pin, CI | `make build`, `make manifests`, CI green |
| 1 | Types and option mapping | CRD installs with server-side apply; property tests pass |
| 2 | Builders | Recorded-output comparison passes; property tests pass |
| 3 | First live loop | `kind` deploy with Postgres and TLS; property tests 1, 3, 4 and suite C pass |
| 4 | Safe image updates | In `kind`, old pods stop before new ones start |
| 5 | Realm import | Import reaches `Done`; realms above 1 MiB report `HasErrors` |
| 6 | Release | Signed image under 30 MB compressed, SBOM, `govulncheck`, release check |
| 7 | Client resources | In `kind`, a client is created, changed and deleted; property tests pass |
