#!/bin/sh
# Sourced only by gr53-verify-manifest.sh for completed macOS bundles.
# Use the same file, architecture and signing checks on disk and in the DMG.
[ "$(uname -s)" = Darwin ] || die "macOS required to verify completed macOS packages"

gr55_expect() {
  # Keep trailing newlines in string values significant.
  value=$(/usr/bin/plutil -extract "$2" raw -expect "$3" -n "$1" && printf .) || die "invalid plist field: $2"
  [ "$value" = "$4." ] || die "unexpected plist value: $2"
}

gr55_verify_daemon() (
  plist="$1/Contents/Library/LaunchDaemons/local.gorequest.desktop.tun-mac.plist"
  require_regular_file "$plist" "LaunchDaemon plist"
  /usr/bin/plutil -lint "$plist" >/dev/null
  cmp -s "$ROOT/scripts/local.gorequest.desktop.tun-mac.plist" "$plist" || die "daemon plist differs from build source"
  gr55_expect "$plist" Label string local.gorequest.desktop.tun-mac
  gr55_expect "$plist" BundleProgram string Contents/Resources/gorequest-tun-mac
  gr55_expect "$plist" ProgramArguments array 2
  gr55_expect "$plist" ProgramArguments.0 string gorequest-tun-mac
  gr55_expect "$plist" ProgramArguments.1 string --daemon
  sockets=$(/usr/bin/plutil -extract Sockets raw -expect dictionary "$plist")
  [ "$sockets" = Listener ] || die "expected only the Listener socket"
  gr55_expect "$plist" Sockets.Listener.SockType string stream
  gr55_expect "$plist" Sockets.Listener.SockPathName string /var/run/local.gorequest.desktop.tun-mac.sock
  gr55_expect "$plist" Sockets.Listener.SockPathMode integer 438
  for key in Program RunAtLoad KeepAlive; do
    if /usr/bin/plutil -type "$key" "$plist" >/dev/null 2>&1; then
      die "unexpected launchd key: $key"
    fi
  done
)

gr55_verify_signatures() (
  app=$1
  helper="$app/Contents/Resources/gorequest-tun-mac"
  /usr/bin/codesign --verify --deep --strict "$app" || die "invalid application seal"
  details=$(/usr/bin/codesign --display --verbose=4 "$app" 2>&1) || die "cannot inspect app signature"
  if printf '%s\n' "$details" | grep -Fxq 'Signature=adhoc'; then
    [ -z "${GOREQUEST_MACOS_SIGN_IDENTITY:-}" ] || die "expected a trusted signature"
    /usr/bin/codesign --verify --strict -R '=identifier "local.gorequest.desktop"' "$app"
    /usr/bin/codesign --verify --strict -R '=identifier "local.gorequest.desktop.tun-mac"' "$helper"
    nested=$(/usr/bin/codesign --display --verbose=4 "$helper" 2>&1) || die "cannot inspect helper signature"
    printf '%s\n' "$nested" | grep -Fxq 'Signature=adhoc' || die "mixed signing modes"
    for signature in "$details" "$nested"; do
      printf '%s\n' "$signature" | grep -Eq '^CodeDirectory .* flags=0x10002\(adhoc,runtime\) ' || die "expected hardened ad-hoc code"
    done
    echo "Ad-hoc signature: TUN requires approval in macOS Installer on macOS 13+." >&2
    exit 0
  fi

  team=$(printf '%s\n' "$details" | sed -n 's/^TeamIdentifier=//p')
  case "$team" in ''|*[!A-Z0-9]*) die "invalid signing team" ;; esac
  [ "${#team}" -eq 10 ] || die "invalid signing team length"
  req="=anchor apple generic and certificate leaf[subject.OU] = \"$team\""
  /usr/bin/codesign --verify --strict -R "$req and identifier \"local.gorequest.desktop\"" "$app"
  /usr/bin/codesign --verify --strict -R "$req and identifier \"local.gorequest.desktop.tun-mac\"" "$helper"
  if [ -n "$2" ]; then
    /usr/bin/codesign --verify --strict -R "$req and identifier \"local.gorequest.desktop.dmg\"" "$2"
  fi
)

gr55_verify_app() (
  app=$1
  arch=$2
  version=$3
  [ -d "$app" ] && [ ! -L "$app" ] || die "invalid macOS bundle directory"
  unsafe=$(find "$app" ! -type d ! -type f -print)
  [ -z "$unsafe" ] || die "unexpected links or special files in bundle"
  info="$app/Contents/Info.plist"
  require_regular_file "$info" "Info.plist"
  /usr/bin/plutil -lint "$info" >/dev/null
  gr55_expect "$info" CFBundleIdentifier string local.gorequest.desktop
  if [ -n "$version" ]; then
    executable=GoRequest
    require_regular_file "$app/Contents/Resources/LICENSE" "macOS LICENSE"
    require_regular_file "$app/Contents/Resources/AppIcon.icns" "macOS AppIcon.icns"
    gr55_expect "$info" CFBundleShortVersionString string "$version"
  else
    executable=gorequest-desktop
    require_regular_file "$app/Contents/Resources/gorequest.icns" "dev gorequest.icns"
  fi
  gr55_expect "$info" CFBundleExecutable string "$executable"
  verify_macho_64 "$app/Contents/MacOS/$executable" "$arch" "macOS main executable"
  verify_macho_64 "$app/Contents/Resources/gorequest-tun-mac" "$arch" "macOS TUN helper"
  gr55_verify_daemon "$app"
  gr55_verify_signatures "$app" "$4"
)

gr55_verify_dmg() (
  dmg=$1
  arch=$2
  version=$3
  original=$4
  /usr/bin/hdiutil verify "$dmg"
  # Never recursively remove a mount point, including on error or interrupt.
  mount_dir=$(mktemp -d /private/tmp/gr55-verify-XXXXXXXX)
  host_device=$(/usr/bin/stat -f %d "$mount_dir")
  image_mounted() {
    [ -d "$mount_dir" ] && [ ! -L "$mount_dir" ] &&
      device=$(/usr/bin/stat -f %d "$mount_dir") && [ "$device" != "$host_device" ]
  }
  cleanup_mount() {
    if image_mounted; then
      /usr/bin/hdiutil detach "$mount_dir" >/dev/null || die "could not detach verification image"
    fi
    if [ -d "$mount_dir" ]; then rmdir "$mount_dir"; fi
  }
  trap cleanup_mount EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  /usr/bin/hdiutil attach -readonly -nobrowse -noautoopen -mountpoint "$mount_dir" "$dmg" >/dev/null
  image_mounted || die "DMG did not mount at the private verification path"
  mounted="$mount_dir/GoRequest.app"
  gr55_verify_app "$mounted" "$arch" "$version" ""
  diff -qr "$original" "$mounted" >/dev/null || die "DMG does not contain the verified app"
  cleanup_mount
  trap - EXIT
)
