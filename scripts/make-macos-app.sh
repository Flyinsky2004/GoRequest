#!/bin/sh
# Build a minimal, unsigned, development-only GoRequest.app on macOS.
#
# This wires the generated icon as a real bundle resource (CFBundleIconFile +
# Contents/Resources/gorequest.icns) next to the built executable, and when
# cmd/gorequest-tun-mac is present it also compiles, ad-hoc signs (including
# darwin/amd64 where go build leaves binaries unsigned), and bundles the GR53
# macOS TUN helper at Contents/Resources/gorequest-tun-mac (mode 0755). It is
# NOT a signed/notarized release or an installer/DMG: it is the smallest
# reproducible .app that lets Finder / the Dock pick up the app icon for local
# runs.
#
# Requirements: Go, macOS stock tools, and a .icns from make-macos-icon.sh.
#   sh scripts/make-macos-icon.sh
#   sh scripts/make-macos-app.sh [--require-capture-helper] [output-dir]
#     default output-dir: ./bin
#
# The built app is an untracked build artifact (bin/ is gitignored). Nothing
# here touches signing identities, keychains, or the user's real app windows.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
REQUIRE_CAPTURE_HELPER=${GR53_REQUIRE_CAPTURE_HELPER:-0}

while [ $# -gt 0 ]; do
  case "$1" in
    --require-capture-helper)
      REQUIRE_CAPTURE_HELPER=1
      shift
      ;;
    --)
      shift
      break
      ;;
    -*)
      echo "unknown option: $1" >&2
      echo "usage: sh scripts/make-macos-app.sh [--require-capture-helper] [output-dir]" >&2
      exit 2
      ;;
    *)
      break
      ;;
  esac
done

OUT=${1:-"$ROOT/bin"}
APP="$OUT/GoRequest.app"
ICNS="$ROOT/assets/brand/gorequest.icns"

TARGET_ARCH=${GOARCH:-}
if [ -z "$TARGET_ARCH" ]; then
  case "$(uname -m)" in
    arm64|aarch64) TARGET_ARCH=arm64 ;;
    x86_64|amd64)  TARGET_ARCH=amd64 ;;
    *)
      echo "unsupported macOS architecture: $(uname -m)" >&2
      exit 1
      ;;
  esac
fi
case "$TARGET_ARCH" in
  arm64|amd64) ;;
  *)
    echo "unsupported macOS GOARCH: $TARGET_ARCH (expected arm64 or amd64)" >&2
    exit 1
    ;;
esac

if [ ! -f "$ICNS" ]; then
  echo "missing $ICNS; run: sh scripts/make-macos-icon.sh" >&2
  exit 1
fi

HAS_CAPTURE_HELPER=0
if [ -d "$ROOT/cmd/gorequest-tun-mac" ]; then
  HAS_CAPTURE_HELPER=1
elif [ "$REQUIRE_CAPTURE_HELPER" = "1" ]; then
  echo "missing cmd/gorequest-tun-mac (required by --require-capture-helper / GR53_REQUIRE_CAPTURE_HELPER=1)" >&2
  exit 1
fi

TMP_DIR=""
cleanup() {
  if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR"
  fi
}
trap cleanup EXIT
trap 'cleanup; exit 130' INT
trap 'cleanup; exit 143' TERM

TMP_DIR=$(mktemp -d "${TMPDIR:-/tmp}/gorequest-app-XXXXXX")

for p in "$APP" "$APP/Contents" "$APP/Contents/MacOS" "$APP/Contents/Resources" \
  "$APP/Contents/MacOS/gorequest-desktop" "$APP/Contents/Resources/gorequest-tun-mac"; do
  if [ -L "$p" ]; then
    echo "refusing symlink path inside app bundle: $p" >&2
    exit 1
  fi
done

mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
rm -f "$APP/Contents/MacOS/gorequest-desktop" "$APP/Contents/Resources/gorequest-tun-mac"

# Resolve a display name / version from the repo, with fixed fallbacks. No
# network, no generated design: only the packaging metadata.
cat > "$APP/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key>               <string>GoRequest</string>
  <key>CFBundleDisplayName</key>        <string>GoRequest</string>
  <key>CFBundleIdentifier</key>         <string>local.gorequest.desktop</string>
  <key>CFBundleExecutable</key>         <string>gorequest-desktop</string>
  <key>CFBundlePackageType</key>        <string>APPL</string>
  <key>CFBundleIconFile</key>           <string>gorequest.icns</string>
  <key>CFBundleShortVersionString</key> <string>0.1.0</string>
  <key>CFBundleVersion</key>            <string>1</string>
  <key>LSMinimumSystemVersion</key>     <string>12.0</string>
  <key>NSHighResolutionCapable</key>   <true/>
</dict>
</plist>
PLIST

cp "$ICNS" "$APP/Contents/Resources/gorequest.icns"

# Validate the plist with the stock tool; fail loudly on malformed packaging.
plutil -lint "$APP/Contents/Info.plist" >/dev/null

# The build is last: this branch may carry unrelated in-progress compile
# errors from other tasks (e.g. parallel work on diagnostics / Mock), and an
# incomplete bundle should not be left looking finished. Fix the reported
# errors in their owning tasks, then re-run; this script never patches them.
if ! (cd "$ROOT" && CGO_ENABLED=0 GOOS=darwin GOARCH="$TARGET_ARCH" go build -o "$TMP_DIR/gorequest-desktop" ./cmd/gorequest-desktop); then
  echo "go build failed; no runnable executable was produced (bundle metadata/icon are still in place)" >&2
  echo "resolve compile errors in their owning tasks, then re-run this script" >&2
  exit 1
fi

if [ "$HAS_CAPTURE_HELPER" = "1" ]; then
  if ! sh "$ROOT/scripts/gr53-stage-capture.sh" stage --platform darwin --arch "$TARGET_ARCH" --out-dir "$TMP_DIR/capture"; then
    echo "failed to build macOS TUN capture helper (cmd/gorequest-tun-mac)" >&2
    exit 1
  fi
fi

cp "$TMP_DIR/gorequest-desktop" "$APP/Contents/MacOS/gorequest-desktop"
chmod 0755 "$APP/Contents/MacOS/gorequest-desktop"

if [ "$HAS_CAPTURE_HELPER" = "1" ]; then
  cp "$TMP_DIR/capture/gorequest-tun-mac" "$APP/Contents/Resources/gorequest-tun-mac"
  chmod 0755 "$APP/Contents/Resources/gorequest-tun-mac"
  sh "$ROOT/scripts/gr53-verify-manifest.sh" macos-dev-app --app "$APP" --arch "$TARGET_ARCH"
else
  echo "note: cmd/gorequest-tun-mac not present; GoRequest.app built without macOS TUN helper (set GR53_REQUIRE_CAPTURE_HELPER=1 to require it)" >&2
fi

echo "built $APP (darwin/$TARGET_ARCH)"
echo "icon:  $APP/Contents/Resources/gorequest.icns (CFBundleIconFile)"
if [ "$HAS_CAPTURE_HELPER" = "1" ]; then
  echo "tun:   $APP/Contents/Resources/gorequest-tun-mac (mode 0755)"
fi
echo "run:   open \"$APP\" --args -project \"$ROOT/examples/sample-project\""
