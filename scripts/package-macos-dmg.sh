#!/usr/bin/env bash
# Package unsigned Portal-<version>-arm64.dmg and verify its mounted contents.
set -euo pipefail

APP_PATH="${1:?usage: package-macos-dmg.sh <path/to/Portal.app> [version] [out-dir]}"
VERSION="${2:-0.1.0-preview.1}"
OUT_DIR="${3:-$(pwd)/dist}"
DMG_NAME="Portal-${VERSION}-arm64.dmg"
DMG_PATH="${OUT_DIR}/${DMG_NAME}"

test -d "${APP_PATH}"
mkdir -p "${OUT_DIR}"
rm -f "${DMG_PATH}"

STAGE_DIR="$(mktemp -d)"
MOUNT_DIR="$(mktemp -d)"
ATTACHED=0
cleanup() {
    if [ "${ATTACHED}" -eq 1 ]; then
        hdiutil detach "${MOUNT_DIR}" -quiet -force || true
    fi
    rm -rf "${STAGE_DIR}" "${MOUNT_DIR}"
}
trap cleanup EXIT

cp -R "${APP_PATH}" "${STAGE_DIR}/Portal.app"
ln -s /Applications "${STAGE_DIR}/Applications"

echo "Creating ${DMG_PATH}..."
hdiutil create \
    -volname "Portal" \
    -srcfolder "${STAGE_DIR}" \
    -ov \
    -format UDZO \
    "${DMG_PATH}"

echo "Verifying ${DMG_PATH} checksum..."
hdiutil verify "${DMG_PATH}"

echo "Mounting ${DMG_PATH} at ${MOUNT_DIR}..."
hdiutil attach "${DMG_PATH}" -mountpoint "${MOUNT_DIR}" -nobrowse -readonly -quiet
ATTACHED=1

MOUNTED_APP="${MOUNT_DIR}/Portal.app"
test -d "${MOUNTED_APP}"
test -L "${MOUNT_DIR}/Applications"

HELPERS="${MOUNTED_APP}/Contents/Helpers/Versions/Current/PortalServer.app/Contents/MacOS"
for bin in portal portaldev portal-net-tailscale portal-net-pair; do
    test -x "${HELPERS}/${bin}" || { echo "missing helper binary in DMG: ${bin}" >&2; exit 1; }
done

test -d "${MOUNTED_APP}/Contents/PlugIns/PortalDockTile.docktileplugin"
test -f "${MOUNTED_APP}/Contents/Resources/Portal.sdef"
xmllint --noout "${MOUNTED_APP}/Contents/Resources/Portal.sdef"

THEMES_JSON="$(find "${MOUNTED_APP}/Contents/Resources" -name "themes.json" | head -n 1)"
test -n "${THEMES_JSON}"
python3 -c "import json,sys; d=json.load(open(sys.argv[1])); assert len(d)==41, f'expected 41 themes, got {len(d)}'" "${THEMES_JSON}"

! otool -L "${MOUNTED_APP}/Contents/MacOS/Portal" | grep -qi "libgo"

echo "=== DMG helper smoke ==="
"${HELPERS}/portal" version

echo "=== DMG size & SHA-256 ==="
ls -lh "${DMG_PATH}"
shasum -a 256 "${DMG_PATH}"

hdiutil detach "${MOUNT_DIR}" -quiet
ATTACHED=0
echo "Verified and detached ${DMG_PATH}"
