#!/bin/sh
# Build a development GoRequest.app with the Dock icon and capture helper.
#   sh scripts/make-macos-icon.sh
#   sh scripts/make-macos-app.sh [--require-capture-helper] [output-dir]
# Default output directory: ./bin. See docs/gr55-macos-packaging.md for signing.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd -P)
. "$ROOT/scripts/gr55-macos.sh"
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

[ "$#" -le 1 ] || gr55_fail "expected one output directory"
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
elif [ "$REQUIRE_CAPTURE_HELPER" = "1" ] || [ -n "${GOREQUEST_MACOS_SIGN_IDENTITY:-}" ]; then
  echo "missing cmd/gorequest-tun-mac (required by --require-capture-helper / GR53_REQUIRE_CAPTURE_HELPER=1)" >&2
  exit 1
fi

gr55_begin "${1:-$ROOT/bin}" GoRequest.app
APP="$WORK/GoRequest.app"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"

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

(
  cd "$ROOT"
  CGO_ENABLED=0 GOOS=darwin GOARCH="$TARGET_ARCH" go build -o "$APP/Contents/MacOS/gorequest-desktop" ./cmd/gorequest-desktop
)
chmod 0755 "$APP/Contents/MacOS/gorequest-desktop"

if [ "$HAS_CAPTURE_HELPER" = "1" ]; then
  sh "$ROOT/scripts/gr53-stage-capture.sh" stage --platform darwin --arch "$TARGET_ARCH" --out-dir "$WORK/capture"
  cp "$WORK/capture/gorequest-tun-mac" "$APP/Contents/Resources/gorequest-tun-mac"
fi
gr55_seal_app "$APP" "$HAS_CAPTURE_HELPER"
if [ "$HAS_CAPTURE_HELPER" = "1" ]; then
  sh "$ROOT/scripts/gr53-verify-manifest.sh" macos-dev-app --app "$APP" --arch "$TARGET_ARCH"
else
  echo "note: cmd/gorequest-tun-mac not present; GoRequest.app built without macOS TUN helper (set GR53_REQUIRE_CAPTURE_HELPER=1 to require it)" >&2
fi

gr55_publish GoRequest.app
APP="$OUT/GoRequest.app"
echo "built $APP (darwin/$TARGET_ARCH)"
echo "icon:  $APP/Contents/Resources/gorequest.icns (CFBundleIconFile)"
if [ "$HAS_CAPTURE_HELPER" = "1" ]; then
  echo "tun:   $APP/Contents/Resources/gorequest-tun-mac (mode 0755)"
fi
echo "run:   open \"$APP\" --args -project \"$ROOT/examples/sample-project\""
