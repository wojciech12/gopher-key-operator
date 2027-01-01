#!/usr/bin/env bash
# Builds the image for amd64 and arm64, pushes it without a tag, checks it, writes its SBOMs, signs it,
# and only then gives it its tag, so a version that fails any of these is not there to install. Run it
# from the repository root with the reference to publish:
#
#   hack/release/publish.sh ghcr.io/OWNER/REPOSITORY:VERSION
#
# Without COSIGN_KEY the signature is keyless, under the identity of the GitHub workflow that runs it,
# and is entered in the public transparency log. With COSIGN_KEY, a rehearsal, it is signed with that
# key and entered nowhere. REGISTRY_HTTP=1 is for a registry on this machine without TLS.
#
# It needs docker with a buildx builder of the docker-container driver, cosign, syft, jq and go.
set -euo pipefail

image=${1:?usage: publish.sh REPOSITORY:VERSION}
repository=${image%:*}
# The limit on what a machine downloads for its platform.
limit=30000000

cosign_registry=()
cosign_signing=(--yes)
push="push-by-digest=true,name-canonical=true,push=true"
if [ -n "${REGISTRY_HTTP:-}" ]; then
  cosign_registry=(--allow-http-registry=true)
  export SYFT_REGISTRY_INSECURE_USE_HTTP=true
  push="$push,registry.insecure=true"
fi
if [ -n "${COSIGN_KEY:-}" ]; then
  cosign_signing+=(--key "$COSIGN_KEY" --use-signing-config=false --tlog-upload=false)
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

docker buildx build --platform linux/amd64,linux/arm64 --provenance=false \
  --output "type=image,name=$repository,$push" --metadata-file "$work/metadata.json" .
digest=$(jq -er '."containerimage.digest"' "$work/metadata.json")
docker buildx imagetools inspect --raw "$repository@$digest" >"$work/index.json"

for arch in amd64 arm64; do
  platform=$(jq -er --arg arch "$arch" '.manifests[] | select(.platform.architecture == $arch) | .digest' "$work/index.json")
  reference=$repository@$platform

  # The compressed size, as the registry holds it.
  size=$(docker buildx imagetools inspect --raw "$reference" | jq -er '.config.size + ([.layers[].size] | add)')
  echo "$arch: $size bytes compressed" | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
  [ "$size" -lt "$limit" ] || { echo "the $arch image is not under $limit bytes" >&2; exit 1; }

  # Every module that Go records in the program has its licence text in the image.
  docker pull -q --platform "linux/$arch" "$reference" >/dev/null
  container=$(docker create --platform "linux/$arch" "$reference")
  mkdir "$work/$arch"
  docker cp "$container:/manager" "$work/$arch/manager"
  docker cp "$container:/licenses" "$work/$arch/licenses"
  docker rm "$container" >/dev/null
  go version -m "$work/$arch/manager" | awk '$1 == "dep" { print $2 "@" $3 }' >"$work/$arch/modules"
  [ -s "$work/$arch/modules" ] || { echo "the program names no modules" >&2; exit 1; }
  for text in go/LICENSE gopher-key-operator/LICENSE $(cat "$work/$arch/modules"); do
    [ -e "$work/$arch/licenses/$text" ] || { echo "the $arch image has no licence text for $text" >&2; exit 1; }
  done

  syft scan "registry:$reference" -q -o "spdx-json=$work/$arch.spdx.json"
  cosign attest "${cosign_signing[@]}" ${cosign_registry[@]+"${cosign_registry[@]}"} \
    --type spdxjson --predicate "$work/$arch.spdx.json" "$reference"
done

# --recursive signs the index and the image of each platform.
cosign sign "${cosign_signing[@]}" ${cosign_registry[@]+"${cosign_registry[@]}"} --recursive "$repository@$digest"
docker buildx imagetools create --tag "$image" "$repository@$digest"
echo "published $image at $digest"
if [ -n "${GITHUB_OUTPUT:-}" ]; then echo "digest=$digest" >>"$GITHUB_OUTPUT"; fi
