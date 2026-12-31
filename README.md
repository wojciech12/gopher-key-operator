# gopher-key-operator

A Kubernetes operator that runs Keycloak servers, written in Go. It is not released yet.

## Upgrading a test install

A StatefulSet made before the operator managed pods in parallel cannot be changed, and the status of its
Keycloak names the refused field. Delete it once; the operator makes a new one. The server is down until the
new pods are ready.

```sh
kubectl delete statefulset <keycloak name> --cascade=foreground
```

Keep `--cascade=foreground`: it removes the old pods before the StatefulSet, so old and new pods do not overlap.
