#!/bin/sh
# Shared by the development and release builders. Only seal fresh private
# bundles produced in this invocation, never a caller-supplied .app.
GR55_DESKTOP=local.gorequest.desktop
GR55_DAEMON=local.gorequest.desktop.tun-mac

gr55_fail() {
  printf 'macOS packaging: %s\n' "$*" >&2
  exit 1
}

# Resolve output components before creating the private build tree. Allow the
# standard macOS /tmp and /var aliases without following arbitrary links.
gr55_output_dir() (
  case "$1" in *[[:cntrl:]]*) gr55_fail "invalid output path" ;; esac
  case "$1" in
    /tmp|/tmp/*|/var|/var/*) rest="/private$1" ;;
    /*) rest=$1 ;;
    *) rest="$(pwd -P)/$1" ;;
  esac
  dir=
  while [ -n "$rest" ]; do
    part=${rest%%/*}
    if [ "$part" = "$rest" ]; then rest=; else rest=${rest#*/}; fi
    case "$part" in
      ''|.) continue ;;
      ..|*.[aA][pP][pP]|[aA]pplications) gr55_fail "choose a separate build directory" ;;
    esac
    dir="$dir/$part"
    [ ! -L "$dir" ] || gr55_fail "refusing symlink in output path"
    if [ -d "$dir" ]; then
      [ ! "$dir" -ef /Applications ] || gr55_fail "refusing installed applications directory"
    else
      mkdir "$dir" || gr55_fail "cannot create output directory"
    fi
  done
  [ -n "$dir" ] || gr55_fail "missing output directory"
  printf '%s\n' "$dir"
)

gr55_begin() {
  [ "$(uname -s)" = Darwin ] || gr55_fail "macOS required"
  case "${GOREQUEST_MACOS_SIGN_IDENTITY:-}" in
    '') echo "Ad-hoc build: proxy only. TUN requires a trusted signed app and authorization." >&2 ;;
    *[!0-9A-Fa-f]*) gr55_fail "expected a signing certificate SHA-1 fingerprint" ;;
    *) [ "${#GOREQUEST_MACOS_SIGN_IDENTITY}" -eq 40 ] || gr55_fail "invalid signing fingerprint length" ;;
  esac
  OUT=$(gr55_output_dir "$1")
  [ ! -e "$OUT/$2" ] && [ ! -L "$OUT/$2" ] || gr55_fail "output exists, choose a fresh build directory"
  WORK=$(mktemp -d "$OUT/.gr55-XXXXXXXX")
  trap 'if [ -d "$WORK" ] && [ ! -L "$WORK" ]; then rm -rf "$WORK"; fi' EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
}

gr55_publish() {
  [ ! -e "$OUT/$1" ] && [ ! -L "$OUT/$1" ] || gr55_fail "output appeared during build"
  mv -n "$WORK/$1" "$OUT/"
  [ ! -e "$WORK/$1" ] || gr55_fail "output not published"
}

gr55_sign() {
  # No --deep when signing: the resource helper has its own identifier.
  if [ -n "${GOREQUEST_MACOS_SIGN_IDENTITY:-}" ]; then
    /usr/bin/codesign --force --sign "$GOREQUEST_MACOS_SIGN_IDENTITY" --timestamp "$@" >/dev/null 2>&1 || \
      gr55_fail "trusted signing failed, check the configured identity and timestamp service"
  else
    /usr/bin/codesign --force --sign - "$@" >/dev/null 2>&1 || gr55_fail "ad-hoc signing failed"
  fi
}

gr55_seal_app() (
  app=$1
  with_helper=$2
  case "$app" in
    "$WORK/GoRequest.app"|"$WORK/darwin-arm64/GoRequest.app"|"$WORK/darwin-amd64/GoRequest.app") ;;
    *) gr55_fail "unexpected bundle location" ;;
  esac
  [ -d "$app" ] || gr55_fail "missing build bundle"
  unsafe=$(find "$app" ! -type d ! -type f -print)
  [ -z "$unsafe" ] || gr55_fail "refusing links or special files inside bundle"

  if [ -n "${GOREQUEST_MACOS_SIGN_IDENTITY:-}" ]; then
    set -- --options runtime
  else
    set --
  fi
  if [ "$with_helper" = 1 ]; then
    helper="$app/Contents/Resources/gorequest-tun-mac"
    [ -s "$helper" ] || gr55_fail "missing capture helper"
    source_plist="$ROOT/scripts/$GR55_DAEMON.plist"
    [ -f "$source_plist" ] && [ ! -L "$source_plist" ] || gr55_fail "invalid daemon plist source"
    launch="$app/Contents/Library/LaunchDaemons"
    mkdir "$app/Contents/Library" "$launch"
    /usr/bin/install -m 0644 "$source_plist" "$launch/$GR55_DAEMON.plist"
    chmod 0755 "$helper"
    gr55_sign "$@" --identifier "$GR55_DAEMON" "$helper"
  fi
  gr55_sign "$@" --identifier "$GR55_DESKTOP" "$app"
  /usr/bin/codesign --verify --deep --strict "$app"
)
