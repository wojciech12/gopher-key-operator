#!/usr/bin/env bash
# Compares our CRDs with the official operator's at a Keycloak release, with kubernetes-sigs/crdify,
# and fails unless the differences are exactly those in crd-differences.txt. Run it from the
# repository root before moving the pinned release:
#
#   hack/release/crd-check.sh [release]
#
# The release defaults to the pinned one. --update rewrites crd-differences.txt instead of failing.
set -euo pipefail

CRDIFY_VERSION=v0.6.0
expected=hack/release/crd-differences.txt

update=
if [ "${1:-}" = --update ]; then update=1; shift; fi
release=${1:-$(sed -n 's/^const DefaultKeycloakImage = ".*:\(.*\)"$/\1/p' internal/controller/keycloak_image.go)}
[ -n "$release" ] || { echo "no Keycloak release found" >&2; exit 1; }

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
GOBIN="$work" go install "sigs.k8s.io/crdify@$CRDIFY_VERSION"

for crd in keycloaks keycloakrealmimports keycloakoidcclients keycloaksamlclients; do
  curl -fsSL -o "$work/$crd.yml" \
    "https://raw.githubusercontent.com/keycloak/keycloak-k8s-resources/$release/kubernetes/$crd.k8s.keycloak.org-v1.yml"
  ours="file://$PWD/config/crd/bases/k8s.keycloak.org_$crd.yaml"
  # crdify exits non-zero when it finds differences, and jq fails if it wrote no report.
  "$work/crdify" "file://$work/$crd.yml" "$ours" -o json >"$work/forward.json" || true
  "$work/crdify" "$ours" "file://$work/$crd.yml" -o json >"$work/backward.json" || true
  jq -es 'length == 2' "$work/forward.json" "$work/backward.json" >/dev/null
  jq -rn --arg crd "$crd" --slurpfile report <(cat "$work/forward.json" "$work/backward.json") \
    -f hack/release/crd-differences.jq >>"$work/found"
done
LC_ALL=C sort "$work/found" >"$work/sorted"

if [ -n "$update" ]; then
  cp "$work/sorted" "$expected"
elif ! diff -u "$expected" "$work/sorted"; then
  echo "The CRDs differ from the official ones at $release in other ways than $expected records." >&2
  exit 1
fi
echo "CRDs checked against Keycloak $release: $(wc -l <"$work/sorted" | tr -d ' ') recorded differences"
