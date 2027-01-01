#!/usr/bin/env bash
# The daily security watch. Opens one GitHub issue for the Keycloak releases newer than the pin and
# the known vulnerabilities in this checkout and in the newest published image, leaving out what an
# earlier issue already names. It changes nothing else. Run it from the repository root; it needs
# gh, docker and trivy, and GH_TOKEN and GITHUB_REPOSITORY as GitHub Actions sets them.
#
# PIN=26.8.3 hack/security-watch/run.sh compares the releases with another one than the pin.
set -euo pipefail

GOVULNCHECK_VERSION=v1.11.0
label=security-watch
repository=${GITHUB_REPOSITORY:?}
pin=${PIN:-$(sed -n 's/^const DefaultKeycloakImage = ".*:\(.*\)"$/\1/p' internal/controller/keycloak_image.go)}

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

gh api "repos/keycloak/keycloak/releases?per_page=100" >"$work/releases.json"

# go run would build govulncheck with an older Go than go.mod's, which cannot read our code.
GOTOOLCHAIN=$(go env GOVERSION) CGO_ENABLED=0 go run "golang.org/x/vuln/cmd/govulncheck@$GOVULNCHECK_VERSION" -format json ./... \
  >"$work/govulncheck.json"

docker build -q -t security-watch:main .
trivy image -q --scanners vuln --format json -o "$work/main.json" security-watch:main
scans=(-scan "main=$work/main.json")

# The registry says what is published: a git tag whose publishing failed has no image. The Publish
# workflow tags an image with its version only after every check. The images are public.
token=$(curl -fsS "https://ghcr.io/token?scope=repository:$repository:pull" | jq -er .token)
version=$(curl -fsS -H "Authorization: Bearer $token" "https://ghcr.io/v2/$repository/tags/list?n=1000" |
  jq -r '.tags[]' | grep -E '^[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -n 1)
for arch in amd64 arm64; do
  trivy image -q --scanners vuln --format json -o "$work/$arch.json" \
    --image-src remote --platform "linux/$arch" "ghcr.io/$repository:$version"
  scans+=(-scan "image $version=$work/$arch.json")
done

# Only those who can write to the repository can label an issue, so nobody else can hide a finding.
gh api --paginate "repos/$repository/issues?labels=$label&state=all&per_page=100" --jq '.[].body' \
  >"$work/issues"

go run ./hack/security-watch -pin "$pin" -releases "$work/releases.json" \
  -govulncheck "$work/govulncheck.json" "${scans[@]}" -issues "$work/issues" >"$work/report"

if [ ! -s "$work/report" ]; then
  echo "nothing new to report"
  exit 0
fi
gh label create "$label" --force --color B60205 --description "Found by the daily security watch"
tail -n +2 "$work/report" >"$work/body"
gh issue create --label "$label" --title "$(head -n 1 "$work/report")" --body-file "$work/body"
