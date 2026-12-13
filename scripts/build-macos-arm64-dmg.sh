#!/bin/bash
# Build a verified macOS arm64 GoRequest.app and .dmg without requiring the mygo CLI.
# Usage: bash scripts/build-macos-arm64-dmg.sh [version]
# Output: bin/release/local-arm64-<timestamp>/darwin-arm64/gorequest-<version>-arm64.dmg
# Does not touch /Applications, install the app, or register the system Helper.
set -euo pipefail

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd -P)
. "$ROOT/scripts/gr55-macos.sh"
cd "$ROOT"

arch=arm64
if [[ $# -gt 1 ]]; then
  gr55_fail "usage: build-macos-arm64-dmg.sh [version]"
fi
if [[ $# -eq 1 ]]; then
  version=$1
else
  version=$(/usr/bin/plutil -extract version raw -expect string "$ROOT/mygo.json")
fi
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$ ]] || gr55_fail "invalid version: $version"

icns="$ROOT/assets/brand/gorequest.icns"
[[ -f "$icns" ]] || gr55_fail "missing $icns; run: sh scripts/make-macos-icon.sh"
[[ -f "$ROOT/LICENSE" ]] || gr55_fail "missing $ROOT/LICENSE"

stamp=$(date +%Y%m%d-%H%M%S)
out_base="$ROOT/bin/release/local-arm64-$stamp"
if [[ -e "$out_base" || -L "$out_base" ]]; then
  out_base="$ROOT/bin/release/local-arm64-$stamp-$$"
fi

target="darwin-$arch"
gr55_begin "$out_base" "$target"

bundle="$WORK/$target/GoRequest.app"
mkdir -p "$bundle/Contents/MacOS" "$bundle/Contents/Resources"

cat > "$bundle/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key>               <string>GoRequest</string>
  <key>CFBundleDisplayName</key>        <string>GoRequest</string>
  <key>CFBundleIdentifier</key>         <string>local.gorequest.desktop</string>
  <key>CFBundleExecutable</key>         <string>GoRequest</string>
  <key>CFBundlePackageType</key>        <string>APPL</string>
  <key>CFBundleIconFile</key>           <string>AppIcon.icns</string>
  <key>CFBundleShortVersionString</key> <string>$version</string>
  <key>CFBundleVersion</key>            <string>1</string>
  <key>LSMinimumSystemVersion</key>     <string>12.0</string>
  <key>NSHighResolutionCapable</key>   <true/>
</dict>
</plist>
PLIST
/usr/bin/plutil -lint "$bundle/Contents/Info.plist" >/dev/null

cp "$icns" "$bundle/Contents/Resources/AppIcon.icns"
cp "$ROOT/LICENSE" "$bundle/Contents/Resources/LICENSE"

CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" go build -o "$bundle/Contents/MacOS/GoRequest" ./cmd/gorequest-desktop
chmod 0755 "$bundle/Contents/MacOS/GoRequest"

sh "$ROOT/scripts/gr53-stage-capture.sh" stage --platform darwin --arch "$arch" --out-dir "$WORK/capture"
cp "$WORK/capture/gorequest-tun-mac" "$bundle/Contents/Resources/gorequest-tun-mac"
chmod 0755 "$bundle/Contents/Resources/gorequest-tun-mac"

gr55_seal_app "$bundle" 1

mkdir "$WORK/image"
/usr/bin/ditto --noclone "$bundle" "$WORK/image/GoRequest.app"
ln -s /Applications "$WORK/image/Applications"
dmg="$WORK/$target/gorequest-$version-$arch.dmg"
/usr/bin/hdiutil create -volname GoRequest -srcfolder "$WORK/image" -fs HFS+ -format UDZO "$dmg"
if [[ -n ${GOREQUEST_MACOS_SIGN_IDENTITY:-} ]]; then
  gr55_sign --identifier "$GR55_DESKTOP.dmg" "$dmg"
fi

sh "$ROOT/scripts/gr53-verify-manifest.sh" release --platform darwin --arch "$arch" \
  --version "$version" --out-dir "$WORK/$target"
gr55_publish "$target"

final_dmg="$OUT/$target/gorequest-$version-$arch.dmg"
printf 'built macOS %s DMG: %s\n' "$arch" "$final_dmg"
printf 'open to install: open %q\n' "$final_dmg"
