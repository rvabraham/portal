#!/usr/bin/env bash
# Stages third_party/libghostty-vt/build/darwin_<arch> into a static
# CGhosttyVT XCFramework under clients/macos/Packages/swift-ghostty/Vendor/
# so both SwiftPM and XcodeGen link libghostty-vt.a cleanly with zero unsafeFlags
# and expose ONLY the versioned ghostty/vt.h C API (never ghostty.h).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
MACOS_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
REPO_ROOT="$(cd "${MACOS_DIR}/../.." && pwd)"
ARCH="${1:-arm64}"
VT_BUILD="${REPO_ROOT}/third_party/libghostty-vt/build/darwin_${ARCH}"
OUT_DIR="${MACOS_DIR}/Packages/swift-ghostty/Vendor"
OUT_XCF="${OUT_DIR}/libghostty-vt.xcframework"

if [ ! -f "${VT_BUILD}/lib/libghostty-vt.a" ]; then
    echo "error: missing ${VT_BUILD}/lib/libghostty-vt.a (run scripts/bootstrap-macos.sh first)" >&2
    exit 1
fi

STAGE_HDR="$(mktemp -d)"
trap 'rm -rf "${STAGE_HDR}"' EXIT

mkdir -p "${STAGE_HDR}/ghostty"
cp -R "${VT_BUILD}/include/ghostty/vt.h" "${STAGE_HDR}/ghostty/vt.h"
cp -R "${VT_BUILD}/include/ghostty/vt" "${STAGE_HDR}/ghostty/vt"

# Expose only the stable libghostty-vt 1.1.0 C API under module CGhosttyVT.
# Define GHOSTTY_STATIC so symbols resolve directly against libghostty-vt.a.
cat > "${STAGE_HDR}/ghostty_vt_shim.h" << 'EOF'
#ifndef PORTAL_GHOSTTY_VT_SHIM_H
#define PORTAL_GHOSTTY_VT_SHIM_H
#ifndef GHOSTTY_STATIC
#define GHOSTTY_STATIC 1
#endif
#include <ghostty/vt.h>
#endif
EOF

cat > "${STAGE_HDR}/module.modulemap" << 'EOF'
module CGhosttyVT {
    header "ghostty_vt_shim.h"
    export *
}
EOF

mkdir -p "${OUT_DIR}"
rm -rf "${OUT_XCF}"

xcodebuild -create-xcframework \
    -library "${VT_BUILD}/lib/libghostty-vt.a" \
    -headers "${STAGE_HDR}" \
    -output "${OUT_XCF}"

echo "created ${OUT_XCF} from ${VT_BUILD}"
