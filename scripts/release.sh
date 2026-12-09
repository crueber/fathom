#!/usr/bin/env bash
# Builds static release binaries for linux/amd64 and linux/arm64 and writes SHA256SUMS.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
rm -rf dist
mkdir -p dist

for arch in amd64 arm64; do
  out="dist/fathom-linux-${arch}"
  echo "building ${out} (${VERSION})"
  CGO_ENABLED=0 GOOS=linux GOARCH="${arch}" \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
    -o "${out}" ./cmd/fathom
done

cp LICENSE dist/LICENSE
cp NOTICE dist/NOTICE

(
  cd dist
  sha256sum fathom-linux-amd64 fathom-linux-arm64 LICENSE NOTICE > SHA256SUMS
)

echo "release artifacts written to dist/"
