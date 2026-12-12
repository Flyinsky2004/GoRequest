#!/bin/bash
# Run after GR53 stage. MyGo 0.7.4 signs and copies resources, but cannot
# install a LaunchDaemon outside Resources. Defer the only DMG until sealing.
set -euo pipefail
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd -P)
. "$ROOT/scripts/gr55-macos.sh"
cd "$ROOT"
[[ $# == 2 ]] || gr55_fail "usage: gr55-package-macos.sh arm64|amd64 version"
arch=$1
version=$2
case "$arch" in arm64|amd64) ;; *) gr55_fail "invalid architecture" ;; esac
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$ ]] || gr55_fail "invalid version"

target="darwin-$arch"
gr55_begin "$ROOT/bin/release" "$target"
sh scripts/gr53-verify-manifest.sh staged --platform darwin --arch "$arch"
mygo build -platform "darwin/$arch" -o "$WORK" -sign - -skip-dmg -skip-notarize
bundle="$WORK/$target/GoRequest.app"
gr55_seal_app "$bundle" 1

mkdir "$WORK/image"
/usr/bin/ditto --noclone "$bundle" "$WORK/image/GoRequest.app"
ln -s /Applications "$WORK/image/Applications"
dmg="$WORK/$target/gorequest-$version-$arch.dmg"
/usr/bin/hdiutil create -volname GoRequest -srcfolder "$WORK/image" -fs HFS+ -format UDZO "$dmg"
if [[ -n ${GOREQUEST_MACOS_SIGN_IDENTITY:-} ]]; then
  gr55_sign --identifier "$GR55_DESKTOP.dmg" "$dmg"
fi
sh scripts/gr53-verify-manifest.sh release --platform darwin --arch "$arch" \
  --version "$version" --out-dir "$WORK/$target"
gr55_publish "$target"
