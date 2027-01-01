#!/usr/bin/env bash
# Publishes the image to a registry on this machine with a throwaway key, then installs it from
# dist/install.yaml, unchanged, on a fresh kind cluster that pulls ghcr.io from that registry. It
# checks that the operator brings up a stand-in Keycloak under the installed rights, and reports its
# memory. Run it from the repository root, on Linux with Docker: what publish.sh needs, and kind and
# kubectl.
set -euo pipefail

cluster=gopher-key-operator-release
registry=gopher-key-operator-registry
namespace=gopher-key-operator-system
image=$(sed -n 's/^ *image: \(ghcr\.io\/.*gopher-key-operator:.*\)$/\1/p' dist/install.yaml)
[ -n "$image" ] || { echo "dist/install.yaml names no published image" >&2; exit 1; }
local_image=localhost:5000/${image#ghcr.io/}

work=$(mktemp -d)
export KUBECONFIG=$work/kubeconfig
cleanup() {
  status=$?
  if [ "$status" -ne 0 ] && [ -s "$KUBECONFIG" ]; then
    kubectl -n "$namespace" get keycloak,statefulset,pods -o wide || true
    kubectl -n "$namespace" logs deployment/gopher-key-operator-controller-manager --tail=100 || true
  fi
  kind delete cluster --name "$cluster" || true
  docker rm -f "$registry" || true
  docker buildx rm "$cluster" || true
  rm -rf "$work"
}
trap cleanup EXIT

docker run -d --name "$registry" -p 127.0.0.1:5000:5000 registry:3.1.5
printf '[registry."localhost:5000"]\n  http = true\n' >"$work/buildkitd.toml"
docker buildx create --name "$cluster" --driver docker-container --driver-opt network=host \
  --buildkitd-config "$work/buildkitd.toml" --use

(cd "$work" && COSIGN_PASSWORD='' cosign generate-key-pair)
COSIGN_KEY=$work/cosign.key COSIGN_PASSWORD='' REGISTRY_HTTP=1 hack/release/publish.sh "$local_image" |
  tee "$work/publish.log"
digest=$(sed -n 's/^published .* at //p' "$work/publish.log")
verification=(--key "$work/cosign.pub" --insecure-ignore-tlog=true --allow-http-registry=true)
cosign verify "${verification[@]}" "${local_image%:*}@$digest" >/dev/null
# The SBOMs are attested on the image of each platform.
for platform in $(docker buildx imagetools inspect --raw "$local_image" | jq -er '.manifests[].digest'); do
  cosign verify-attestation "${verification[@]}" --type spdxjson "${local_image%:*}@$platform" >/dev/null
done

kind create cluster --name "$cluster"
docker network connect kind "$registry"
for node in $(kind get nodes --name "$cluster"); do
  docker exec "$node" mkdir -p /etc/containerd/certs.d/ghcr.io
  printf '[host."http://%s:5000"]\n  capabilities = ["pull", "resolve"]\n' "$registry" |
    docker exec -i "$node" cp /dev/stdin /etc/containerd/certs.d/ghcr.io/hosts.toml
done

kubectl apply --server-side -f dist/install.yaml
kubectl wait --for=condition=Established crd/keycloaks.k8s.keycloak.org --timeout=60s
kubectl -n "$namespace" rollout status deployment/gopher-key-operator-controller-manager --timeout=180s
pulled=$(kubectl -n "$namespace" get pods -l control-plane=controller-manager \
  -o jsonpath='{.items[0].status.containerStatuses[0].imageID}')
[ "${pulled##*@}" = "$digest" ] || { echo "the cluster runs $pulled, not the published $digest" >&2; exit 1; }

kubectl -n "$namespace" create secret generic standin-db --from-literal=password=unused
kubectl -n "$namespace" apply -f hack/release/stand-in.yaml
kubectl -n "$namespace" wait --for=condition=Ready keycloak/standin --timeout=300s

# The kubelet samples memory every few seconds.
sleep 30
node=$(kind get nodes --name "$cluster" | head -1)
memory=$(kubectl get --raw "/api/v1/nodes/$node/proxy/stats/summary" | jq -er --arg namespace "$namespace" '
  .pods[] | select(.podRef.namespace == $namespace and (.podRef.name | startswith("gopher-key-operator-")))
  | .containers[0].memory.workingSetBytes')
echo "operator memory with one Keycloak: $memory bytes working set" | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
