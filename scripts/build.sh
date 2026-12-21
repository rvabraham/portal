#!/usr/bin/env bash
# Build bin/portal and bin/portaldev against the staged static libghostty-vt.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "${REPO_ROOT}"

GOOS="${GOOS:-$(go env GOOS)}"
GOARCH="${GOARCH:-$(go env GOARCH)}"
TARGET="${GOOS}_${GOARCH}"
PC_DIR="${REPO_ROOT}/third_party/libghostty-vt/build/${TARGET}/lib/pkgconfig"

if [ ! -d "${PC_DIR}" ]; then
    echo "missing ${PC_DIR}; run scripts/bootstrap-${GOOS}.sh (or build.sh ${TARGET})" >&2
    exit 2
fi

export PKG_CONFIG_PATH="${PC_DIR}${PKG_CONFIG_PATH:+:${PKG_CONFIG_PATH}}"
export CGO_ENABLED=1

COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo dev)"
BUILT_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
LDFLAGS="-X github.com/rvabraham/portal/internal/brand.Commit=${COMMIT} -X github.com/rvabraham/portal/internal/brand.BuiltAt=${BUILT_AT}"

mkdir -p bin
go build -ldflags "${LDFLAGS}" -o bin/portal ./cmd/portal
go build -ldflags "${LDFLAGS}" -o bin/portaldev ./cmd/portaldev

# Network helpers are pure Go (CGO_ENABLED=0).
CGO_ENABLED=0 go build -ldflags "${LDFLAGS}" -o bin/portal-net-tailscale ./cmd/portal-net-tailscale
CGO_ENABLED=0 go build -ldflags "${LDFLAGS}" -o bin/portal-net-pair ./cmd/portal-net-pair
echo "built bin/portal, bin/portaldev, bin/portal-net-tailscale, and bin/portal-net-pair for ${TARGET}" >&2
