#!/usr/bin/env bash
# Installs cosign and syft on a Linux amd64 machine of CI into the directory given, checked against
# the checksums of their releases.
set -euo pipefail

bin=${1:?usage: install-tools.sh DIR}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$bin"

curl -fsSL -o "$work/cosign" https://github.com/sigstore/cosign/releases/download/v3.1.7/cosign-linux-amd64
curl -fsSL -o "$work/syft.tar.gz" https://github.com/anchore/syft/releases/download/v1.58.0/syft_1.58.0_linux_amd64.tar.gz
(
  cd "$work"
  sha256sum --check <<'SUMS'
51c91de4d1a42872db0067b48518175e8cb08f6c1d53c21bdc8cb1c552f53afe  cosign
8bf6b1b9f1cd0b9eaca595f8f4b45f5d2815850a5b0f78d31fac0023772d24e8  syft.tar.gz
SUMS
)
install -m 755 "$work/cosign" "$bin/cosign"
tar -xzf "$work/syft.tar.gz" -C "$bin" syft
