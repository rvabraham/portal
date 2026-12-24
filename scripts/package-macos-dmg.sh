#!/usr/bin/env bash
# Ad-hoc sign Portal.app inside-out, package Portal-<version>-arm64.dmg,
# and strictly verify signatures and contents on the mounted DMG.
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
STAGE_APP="${STAGE_DIR}/Portal.app"
ln -s /Applications "${STAGE_DIR}/Applications"

echo "=== Ad-hoc signing Portal.app inside-out ==="
HELPERS_DIR="${STAGE_APP}/Contents/Helpers/Versions/1.0/PortalServer.app/Contents/MacOS"
if [ ! -d "${HELPERS_DIR}" ]; then
    HELPERS_DIR="${STAGE_APP}/Contents/Helpers/Versions/Current/PortalServer.app/Contents/MacOS"
fi
if [ -d "${HELPERS_DIR}" ]; then
    for bin in "${HELPERS_DIR}"/*; do
        if [ -f "${bin}" ] && [ -x "${bin}" ]; then
            codesign --force --sign - "${bin}"
        fi
    done
fi

SERVER_APP="${STAGE_APP}/Contents/Helpers/Versions/1.0/PortalServer.app"
if [ -d "${SERVER_APP}" ]; then
    if [ ! -f "${SERVER_APP}/Contents/Info.plist" ]; then
        cat > "${SERVER_APP}/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleExecutable</key>
	<string>portal</string>
	<key>CFBundleIdentifier</key>
	<string>dev.portal.server</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleName</key>
	<string>PortalServer</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>${VERSION}</string>
	<key>CFBundleVersion</key>
	<string>1</string>
	<key>LSBackgroundOnly</key>
	<true/>
	<key>LSMinimumSystemVersion</key>
	<string>15.0</string>
	<key>NSHumanReadableCopyright</key>
	<string>Copyright © 2026 Portal Contributors</string>
</dict>
</plist>
EOF
    fi
    codesign --force --sign - "${SERVER_APP}"
fi

DOCK_PLUGIN="${STAGE_APP}/Contents/PlugIns/PortalDockTile.docktileplugin"
if [ -d "${DOCK_PLUGIN}" ]; then
    codesign --force --deep --sign - "${DOCK_PLUGIN}"
fi

HAL_DRIVER="${STAGE_APP}/Contents/Resources/Portal Microphone.driver"
if [ -d "${HAL_DRIVER}" ]; then
    codesign --force --deep --sign - "${HAL_DRIVER}"
    codesign --verify --deep --strict --verbose=2 "${HAL_DRIVER}"
fi

codesign --force --deep --sign - "${STAGE_APP}"
echo "=== Verifying ad-hoc signature before DMG creation ==="
codesign --verify --deep --strict --verbose=2 "${STAGE_APP}"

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

echo "=== Verifying ad-hoc signatures inside mounted DMG ==="
codesign --verify --deep --strict --verbose=2 "${MOUNTED_APP}"

HELPERS="${MOUNTED_APP}/Contents/Helpers/Versions/Current/PortalServer.app/Contents/MacOS"
for bin in portal portaldev portal-net-tailscale portal-net-pair; do
    test -x "${HELPERS}/${bin}" || { echo "missing helper binary in DMG: ${bin}" >&2; exit 1; }
    codesign --verify --strict --verbose=2 "${HELPERS}/${bin}"
done

test -d "${MOUNTED_APP}/Contents/PlugIns/PortalDockTile.docktileplugin"
codesign --verify --deep --strict --verbose=2 "${MOUNTED_APP}/Contents/PlugIns/PortalDockTile.docktileplugin"

if [ -d "${MOUNTED_APP}/Contents/Resources/Portal Microphone.driver" ]; then
    codesign --verify --deep --strict --verbose=2 "${MOUNTED_APP}/Contents/Resources/Portal Microphone.driver"
fi

test -f "${MOUNTED_APP}/Contents/Resources/Portal.sdef"
xmllint --noout "${MOUNTED_APP}/Contents/Resources/Portal.sdef"

THEMES_JSON="$(find "${MOUNTED_APP}/Contents/Resources" -name "themes.json" | head -n 1)"
test -n "${THEMES_JSON}"
python3 -c "import json,sys; d=json.load(open(sys.argv[1])); assert len(d)==41, f'expected 41 themes, got {len(d)}'" "${THEMES_JSON}"

! otool -L "${MOUNTED_APP}/Contents/MacOS/Portal" | grep -qi "libgo"
! otool -L "${MOUNTED_APP}/Contents/MacOS/Portal" | grep -qi "WebKit"

echo "=== DMG helper smoke ==="
"${HELPERS}/portal" version

echo "=== DMG size & SHA-256 ==="
ls -lh "${DMG_PATH}"
shasum -a 256 "${DMG_PATH}"

hdiutil detach "${MOUNT_DIR}" -quiet
ATTACHED=0
echo "Verified and detached ${DMG_PATH}"
