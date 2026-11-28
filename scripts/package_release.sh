#!/bin/bash
set -euo pipefail

cd "$(dirname "$0")/.."

: "${GO:=go}"
: "${VERSION:?VERSION is required, e.g. 1.1.5}"
: "${BUILD_ID:?BUILD_ID is required, e.g. 1.1.5-abcdef0}"
: "${OUTPUT_DIR:=$PWD/build/release-$VERSION}"
: "${NOTES_FILE:?NOTES_FILE is required (path to UTF-8 release notes)}"
: "${CHANNEL:=stable}"
: "${SIGNING_KEY:=$HOME/Library/Application Support/kimi-work-plus/release-signing/ed25519/ed25519.key}"
: "${CODESIGN_IDENTITY:=Kimi Work+ Code Signing}"
: "${UPDATE_PUBLIC_KEY:=}"
: "${UPDATE_GITHUB_REPO:=}"
: "${UPDATE_MIRROR_BASE:=}"
: "${MANIFEST_BASE_URL:=}"
: "${BUILD_UNIVERSAL_DMG:=0}"

if [ ! -f "$SIGNING_KEY" ]; then
  echo "Release signing key not found: $SIGNING_KEY" >&2
  exit 1
fi
if [ ! -f "$NOTES_FILE" ]; then
  echo "Release notes file not found: $NOTES_FILE" >&2
  exit 1
fi

WIN_OUT="$OUTPUT_DIR/windows"
ASSETS_OUT="$OUTPUT_DIR/release-assets"
mkdir -p "$WIN_OUT" "$ASSETS_OUT"

build_mac() {
  local arch="$1" mac_out="$OUTPUT_DIR/macos/$1"
  echo "==> Building macOS $arch app, zip, and dmg ($VERSION / $BUILD_ID)"
  GO="$GO" VERSION="$VERSION" BUILD_ID="$BUILD_ID" \
    CODESIGN_IDENTITY="$CODESIGN_IDENTITY" ARCH="$arch" \
    UPDATE_PUBLIC_KEY="$UPDATE_PUBLIC_KEY" UPDATE_GITHUB_REPO="$UPDATE_GITHUB_REPO" \
    UPDATE_MIRROR_BASE="$UPDATE_MIRROR_BASE" OUTPUT_DIR="$mac_out" \
    bash build/macos-dmg.sh
  cp "$mac_out/KimiWorkPlus-${VERSION}-macos-${arch}.dmg" "$ASSETS_OUT/"
  if [ "$arch" != "universal" ]; then
    cp "$mac_out/KimiWorkPlus-${VERSION}-macos-${arch}.zip" "$ASSETS_OUT/"
  fi
}

build_mac arm64
build_mac amd64
if [ "$BUILD_UNIVERSAL_DMG" = "1" ]; then
  build_mac universal
fi

echo "==> Building Windows amd64 binaries, zip, and setup.exe ($VERSION / $BUILD_ID)"
GO="$GO" VERSION="$VERSION" BUILD_ID="$BUILD_ID" \
  UPDATE_PUBLIC_KEY="$UPDATE_PUBLIC_KEY" UPDATE_GITHUB_REPO="$UPDATE_GITHUB_REPO" \
  UPDATE_MIRROR_BASE="$UPDATE_MIRROR_BASE" OUTPUT_DIR="$WIN_OUT" \
  bash build/windows.sh

MAC_ARM64_ZIP="KimiWorkPlus-${VERSION}-macos-arm64.zip"
MAC_ARM64_DMG="KimiWorkPlus-${VERSION}-macos-arm64.dmg"
MAC_AMD64_ZIP="KimiWorkPlus-${VERSION}-macos-amd64.zip"
MAC_AMD64_DMG="KimiWorkPlus-${VERSION}-macos-amd64.dmg"
WIN_ZIP="KimiWorkPlus-${VERSION}-windows-amd64.zip"
WIN_SETUP="KimiWorkPlus-${VERSION}-windows-amd64-setup.exe"
cp "$WIN_OUT/$WIN_ZIP" "$ASSETS_OUT/$WIN_ZIP"
cp "$WIN_OUT/$WIN_SETUP" "$ASSETS_OUT/$WIN_SETUP"

MANIFEST_NAME="update-manifest.json"
if [ "$CHANNEL" != "stable" ]; then
  MANIFEST_NAME="update-manifest-${CHANNEL}.json"
fi

echo "==> Signing update manifest ($MANIFEST_NAME)"
SIGN_ARGS=(
  -key "$SIGNING_KEY"
  -version "$VERSION"
  -channel "$CHANNEL"
  -notes-file "$NOTES_FILE"
  -artifact "darwin:arm64:$ASSETS_OUT/$MAC_ARM64_ZIP"
  -artifact "darwin:amd64:$ASSETS_OUT/$MAC_AMD64_ZIP"
  -artifact "windows:amd64:$ASSETS_OUT/$WIN_ZIP"
  -out "$ASSETS_OUT/$MANIFEST_NAME"
)
if [ -n "$MANIFEST_BASE_URL" ]; then
  SIGN_ARGS+=(-base-url "$MANIFEST_BASE_URL")
fi
env -u GOOS -u GOARCH CGO_ENABLED=0 "$GO" run ./cmd/signrelease "${SIGN_ARGS[@]}"

CHECKSUM_ASSETS=(
  "$MAC_ARM64_DMG" "$MAC_ARM64_ZIP" "${MAC_ARM64_ZIP}.sig"
  "$MAC_AMD64_DMG" "$MAC_AMD64_ZIP" "${MAC_AMD64_ZIP}.sig"
  "$WIN_SETUP" "$WIN_ZIP" "${WIN_ZIP}.sig" "$MANIFEST_NAME"
)
if [ "$BUILD_UNIVERSAL_DMG" = "1" ]; then
  CHECKSUM_ASSETS+=("KimiWorkPlus-${VERSION}-macos-universal.dmg")
fi
(
  cd "$ASSETS_OUT"
  shasum -a 256 "${CHECKSUM_ASSETS[@]}" > SHA256SUMS.txt
  shasum -a 256 -c SHA256SUMS.txt
)

echo "==> Packaged release assets in $ASSETS_OUT"
ls -la "$ASSETS_OUT"
cat "$ASSETS_OUT/SHA256SUMS.txt"
