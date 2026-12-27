#!/bin/bash
set -euo pipefail

cd "$(dirname "$0")/.."

: "${GO:=go}"
: "${BUNDLE_VERSION:?BUNDLE_VERSION is required, e.g. 2026.11.29.1}"
: "${MIN_CORE_VERSION:?MIN_CORE_VERSION is required, e.g. 1.1.18}"
: "${MAX_CORE_VERSION-$MIN_CORE_VERSION}"
MAX_CORE_VERSION="${MAX_CORE_VERSION-$MIN_CORE_VERSION}"
: "${CHANNEL:=stable}"
: "${OUTPUT_DIR:=$PWD/build/hotpatch-$BUNDLE_VERSION}"
: "${SIGNING_KEY:=$HOME/Library/Application Support/kimi-work-plus/release-signing/ed25519/ed25519.key}"
: "${NOTES_FILE:=}"
: "${MANIFEST_BASE_URL:=}"
: "${COMPAT_RULES_FILE:=}"

if [[ ! "$BUNDLE_VERSION" =~ ^(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){1,7}$ || ${#BUNDLE_VERSION} -gt 64 ]]; then
  echo "Invalid BUNDLE_VERSION" >&2
  exit 2
fi
if [[ ! "$CHANNEL" =~ ^[a-z0-9]+(-[a-z0-9]+)*$ || ${#CHANNEL} -gt 32 ]]; then
  echo "Invalid CHANNEL" >&2
  exit 2
fi
if [ -z "$COMPAT_RULES_FILE" ] && [ -f internal/kimi/compat-rules.json ]; then
  COMPAT_RULES_FILE=internal/kimi/compat-rules.json
fi
if [ ! -f "$SIGNING_KEY" ] || { [ -n "$NOTES_FILE" ] && [ ! -f "$NOTES_FILE" ]; } ||
   { [ -n "$COMPAT_RULES_FILE" ] && [ ! -f "$COMPAT_RULES_FILE" ]; }; then
  echo "Missing signing key, notes or compatibility rules file" >&2
  exit 1
fi

STAGE="$(mktemp -d "${TMPDIR:-/tmp}/kwp-hotpatch.XXXXXX")"
trap 'rm -rf "$STAGE"' EXIT
TARBALL="KimiWorkPlus-hotpatch-${BUNDLE_VERSION}.tar.gz"
MANIFEST_NAME="hotpatch-manifest.json"
if [ "$CHANNEL" != "stable" ]; then
  MANIFEST_NAME="hotpatch-manifest-${CHANNEL}.json"
fi

FILES=(providers/providers.json injection/translation-renderer.v1.js injection/sidebar-menu.v1.js)
SOURCES=(internal/core/providers.json assets/injection/translation-renderer.v1.js assets/injection/sidebar-menu.v1.js)
# Older cores reject unknown injection files. Leave their bundles unchanged.
if [[ "$MIN_CORE_VERSION" =~ ^([0-9]+)\.([0-9]+)\.([0-9]+) ]] &&
   (( BASH_REMATCH[1] > 1 || (BASH_REMATCH[1] == 1 && (BASH_REMATCH[2] > 2 || (BASH_REMATCH[2] == 2 && BASH_REMATCH[3] > 3))) )); then
  FILES+=(injection/prompt-prediction.v1.js)
  SOURCES+=(assets/injection/prompt-prediction.v1.js)
fi
if [ -f internal/core/model-hints.json ]; then
  FILES+=(providers/model-hints.json)
  SOURCES+=(internal/core/model-hints.json)
fi
shopt -s nullglob
for file in frontend/*.html frontend/*.css frontend/*.js; do
  FILES+=("$file")
  SOURCES+=("$file")
done
COMPONENTS="providers,frontend,injection"
if [ -n "$COMPAT_RULES_FILE" ]; then
  COMPONENTS+=",compat"
  FILES+=(compat/compat-rules.json)
  SOURCES+=("$COMPAT_RULES_FILE")
fi

ARGS=()
for ((i=0; i<${#FILES[@]}; i++)); do
  ARGS+=("${FILES[$i]}" "${SOURCES[$i]}")
done
python3 - "$STAGE/$TARBALL" "${ARGS[@]}" <<'PY'
import gzip
import io
from pathlib import Path
import sys
import tarfile

archive_path, *files = sys.argv[1:]
entries = sorted(zip(files[::2], files[1::2]))
with open(archive_path, "wb") as raw:
    with gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=0) as compressed:
        with tarfile.open(fileobj=compressed, mode="w", format=tarfile.USTAR_FORMAT) as archive:
            for name, source in entries:
                body = Path(source).read_bytes()
                entry = tarfile.TarInfo(name)
                entry.size = len(body)
                entry.mode = 0o644
                archive.addfile(entry, io.BytesIO(body))
PY

tar -tzf "$STAGE/$TARBALL" > "$STAGE/actual-files"
printf '%s\n' "${FILES[@]}" | LC_ALL=C sort > "$STAGE/expected-files"
diff -u "$STAGE/expected-files" "$STAGE/actual-files"
SIGN_ARGS=(
  -mode hotpatch -key "$SIGNING_KEY" -bundle-version "$BUNDLE_VERSION"
  -min-core "$MIN_CORE_VERSION" -max-core "$MAX_CORE_VERSION" -components "$COMPONENTS"
  -channel "$CHANNEL" -tarball "$STAGE/$TARBALL" -out "$STAGE/$MANIFEST_NAME"
)
if [ -n "$NOTES_FILE" ]; then
  SIGN_ARGS+=(-notes-file "$NOTES_FILE")
fi
if [ -n "$MANIFEST_BASE_URL" ]; then
  SIGN_ARGS+=(-base-url "$MANIFEST_BASE_URL")
fi
env -u GOOS -u GOARCH CGO_ENABLED=0 "$GO" run ./cmd/signrelease "${SIGN_ARGS[@]}"
(
  cd "$STAGE"
  shasum -a 256 "$TARBALL" "${TARBALL}.sig" "$MANIFEST_NAME" > SHA256SUMS.txt
  shasum -a 256 -c SHA256SUMS.txt
)
mkdir -p "$OUTPUT_DIR"
for file in "$TARBALL" "${TARBALL}.sig" SHA256SUMS.txt "$MANIFEST_NAME"; do
  mv -f "$STAGE/$file" "$OUTPUT_DIR/$file"
done
echo "Packaged hotpatch assets in $OUTPUT_DIR"
