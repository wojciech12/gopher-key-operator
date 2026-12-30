# Recorded output of the official operator

`outputs/` holds what the official `keycloak-operator` 26.8.4 builds for each
`Keycloak` in `inputs/`: the StatefulSet, both Services, the Ingress and the
NetworkPolicy. A switched-off Ingress or NetworkPolicy is absent.
`TestOfficialOutput` compares our builders with it.

The files are written by `record/record.sh <work directory>`, which compiles the
operator from its source and calls its own builders (`record/Record.java`).
Do not edit `outputs/` by hand; change an input and record again.

What differs from a running official operator:

* The cluster is a mock. The `watched-*-hash` annotations, which the comparison
  ignores, are therefore not recorded.
* `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` are set by `record.sh`.
* The Secret `probe-options` is the one `Record.java` defines.
* The image is the release image, `quay.io/keycloak/keycloak:26.8.4`.

The comparison ignores the `update-hash` annotation, and compares the telemetry
resource attributes without their order.
