#!/usr/bin/env bash
# Build and ad-hoc sign the clean-room Portal Microphone.driver CoreAudio HAL bundle.
set -euo pipefail

DRIVER_DIR="$(cd "$(dirname "$0")" && pwd)"
OUT_DIR="${1:-${DRIVER_DIR}/build}"
BUNDLE="${OUT_DIR}/Portal Microphone.driver"

rm -rf "${BUNDLE}"
mkdir -p "${BUNDLE}/Contents/MacOS"

cp "${DRIVER_DIR}/Info.plist" "${BUNDLE}/Contents/Info.plist"

clang \
    -arch arm64 \
    -mmacosx-version-min=15.0 \
    -bundle \
    -Wall -Wextra -Werror \
    -framework CoreAudio \
    -framework CoreFoundation \
    -o "${BUNDLE}/Contents/MacOS/PortalMicrophone" \
    "${DRIVER_DIR}/PortalMicrophoneDriver.c"

codesign --force --deep --sign - "${BUNDLE}"
codesign --verify --deep --strict --verbose=2 "${BUNDLE}"

echo "Built and ad-hoc signed CoreAudio HAL driver bundle at: ${BUNDLE}"
