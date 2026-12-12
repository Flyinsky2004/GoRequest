#!/bin/sh
# Verify GR53 capture packaging manifests across macOS and Windows (arm64/amd64).
#
# Checks expected files, non-empty sizes, executable permissions (macOS),
# Mach-O 64-bit / PE32+ target architectures, Wintun Authenticode signature
# presence, macOS bundle signing (when run on Darwin), and Windows portable
# archive contents. Fails closed if any expected artifact is missing or invalid.
#
# Usage:
#   sh scripts/gr53-verify-manifest.sh staged --platform <darwin|windows> --arch <arm64|amd64> [--dir <dir>]
#   sh scripts/gr53-verify-manifest.sh release --platform <darwin|windows> --arch <arm64|amd64> [--version <ver>] [--out-dir <dir>] [--portable-zip <zip>]
#   sh scripts/gr53-verify-manifest.sh macos-dev-app --app <path/to/GoRequest.app> [--arch <arm64|amd64>]
#   sh scripts/gr53-verify-manifest.sh matrix [--version <ver>] [--release-root <dir>] [--assets-dir <dir>]
set -eu

WINTUN_LICENSE_NAME="WINTUN-LICENSE.txt"

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
TMP_DIR=""

die() {
  printf 'gr53-verify-manifest: error: %s\n' "$*" >&2
  exit 1
}

cleanup() {
  if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR"
  fi
}

trap cleanup EXIT
trap 'cleanup; exit 130' INT
trap 'cleanup; exit 143' TERM

usage() {
  cat >&2 <<'EOF'
Usage:
  gr53-verify-manifest.sh staged --platform <darwin|windows> --arch <arm64|amd64> [--dir <dir>]
  gr53-verify-manifest.sh release --platform <darwin|windows> --arch <arm64|amd64> [--version <ver>] [--out-dir <dir>] [--portable-zip <zip>]
  gr53-verify-manifest.sh macos-dev-app --app <path/to/GoRequest.app> [--arch <arm64|amd64>]
  gr53-verify-manifest.sh matrix [--version <ver>] [--release-root <dir>] [--assets-dir <dir>]
EOF
  exit 2
}

validate_target() {
  case "$1/$2" in
    darwin/arm64|darwin/amd64|windows/arm64|windows/amd64) ;;
    *) die "unsupported target '$1/$2' (expected darwin/arm64, darwin/amd64, windows/arm64, or windows/amd64)" ;;
  esac
}

to_mixed_path() {
  if command -v cygpath >/dev/null 2>&1; then
    cygpath -m "$1"
  else
    printf '%s\n' "$1"
  fi
}

to_win_path() {
  if command -v cygpath >/dev/null 2>&1; then
    cygpath -w "$1"
  else
    printf '%s\n' "$1"
  fi
}

make_temp_dir() {
  base="${RUNNER_TEMP:-${TMPDIR:-/tmp}}"
  if command -v cygpath >/dev/null 2>&1; then
    base=$(cygpath -u "$base")
  fi
  base=${base%/}
  [ -n "$base" ] || base="/tmp"
  mkdir -p "$base"
  mktemp -d "$base/gr53-verify-XXXXXX"
}

read_default_version() {
  cfg="$ROOT/mygo.json"
  [ -f "$cfg" ] || die "cannot determine version: missing $cfg"
  ver=""
  if command -v node >/dev/null 2>&1; then
    ver=$(node -e 'const fs=require("node:fs"); console.log(JSON.parse(fs.readFileSync(process.argv[1],"utf8")).version || "");' "$(to_mixed_path "$cfg")")
  elif command -v python3 >/dev/null 2>&1; then
    ver=$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1], encoding="utf-8")).get("version", ""))' "$(to_mixed_path "$cfg")")
  else
    ver=$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$cfg" | awk 'NR==1 {v=$0} END {print v}')
  fi
  [ -n "$ver" ] || die "cannot determine application version from $cfg (pass --version)"
  printf '%s\n' "$ver"
}

require_regular_file() {
  file=$1
  label=$2
  [ ! -L "$file" ] || die "$label must be a regular file, not a symlink: $file"
  [ -f "$file" ] || die "missing $label: $file"
  [ -s "$file" ] || die "empty $label: $file"
}

verify_macho_64() {
  file=$1
  arch=$2
  label=$3
  require_regular_file "$file" "$label"
  [ -x "$file" ] || die "$label is not executable: $file"

  case "$arch" in
    arm64) want="cffaedfe0c000001" ;;
    amd64) want="cffaedfe07000001" ;;
    *) die "unsupported macOS arch: $arch" ;;
  esac

  got=$(od -v -An -tx1 -j 0 -N 8 "$file" 2>/dev/null | tr -cd '0-9a-fA-F' | tr '[:upper:]' '[:lower:]') || got=""
  [ "$got" = "$want" ] || die "$label ($file): unexpected Mach-O header '$got' (expected '$want' for darwin/$arch)"
}

verify_pe_file() {
  file=$1
  arch=$2
  require_signed=$3
  label=$4
  require_regular_file "$file" "$label"

  mz=$(od -v -An -tx1 -j 0 -N 2 "$file" 2>/dev/null | tr -cd '0-9a-fA-F' | tr '[:upper:]' '[:lower:]') || mz=""
  [ "$mz" = "4d5a" ] || die "$label ($file): not a PE image (missing MZ signature)"

  lfanew_bytes=$(od -v -An -tx1 -j 60 -N 4 "$file" 2>/dev/null | tr '\t\r\n' '   ' | tr -cd '0-9a-fA-F ' | tr '[:upper:]' '[:lower:]') || lfanew_bytes=""
  old_ifs=$IFS
  IFS=' '
  set -f
  # shellcheck disable=SC2086
  set -- $lfanew_bytes
  set +f
  IFS=$old_ifs
  [ $# -eq 4 ] || die "$label ($file): truncated DOS header"
  [ "$4" = "00" ] || die "$label ($file): invalid PE header offset"
  pe_off=$(( 0x$1 + (0x$2 << 8) + (0x$3 << 16) ))
  [ "$pe_off" -ge 64 ] && [ "$pe_off" -le 1048576 ] || die "$label ($file): out-of-range PE header offset ($pe_off)"

  pe_bytes=$(od -v -An -tx1 -j "$pe_off" -N 26 "$file" 2>/dev/null | tr '\t\r\n' '   ' | tr -cd '0-9a-fA-F ' | tr '[:upper:]' '[:lower:]') || pe_bytes=""
  old_ifs=$IFS
  IFS=' '
  set -f
  # shellcheck disable=SC2086
  set -- $pe_bytes
  set +f
  IFS=$old_ifs
  [ $# -eq 26 ] || die "$label ($file): truncated PE header"

  [ "$1$2$3$4" = "50450000" ] || die "$label ($file): missing PE\\0\\0 signature"
  machine="$5$6"
  opt_size=$(( 0x${21} + (0x${22} << 8) ))
  opt_magic="${25}${26}"

  case "$arch" in
    amd64)
      [ "$machine" = "6486" ] || die "$label ($file): PE machine '$machine' does not match windows/amd64 (expected 6486)"
      [ "$opt_magic" = "0b02" ] || die "$label ($file): expected PE32+ optional header (0b02), got '$opt_magic'"
      ;;
    arm64)
      [ "$machine" = "64aa" ] || die "$label ($file): PE machine '$machine' does not match windows/arm64 (expected 64aa)"
      [ "$opt_magic" = "0b02" ] || die "$label ($file): expected PE32+ optional header (0b02), got '$opt_magic'"
      ;;
    any)
      # NSIS installers produced by MyGo are 32-bit PE32 (0x014c) stubs even for 64-bit payloads.
      case "$machine" in
        4c01|6486|64aa) ;;
        *) die "$label ($file): unexpected PE machine '$machine'" ;;
      esac
      case "$opt_magic" in
        0b01|0b02) ;;
        *) die "$label ($file): unexpected PE optional header magic '$opt_magic'" ;;
      esac
      ;;
    *)
      die "unsupported Windows arch: $arch"
      ;;
  esac

  if [ "$require_signed" = "1" ]; then
    [ "$opt_magic" = "0b02" ] || die "$label ($file): signed DLL check requires PE32+"
    [ "$opt_size" -ge 152 ] || die "$label ($file): PE optional header too small for Security Directory ($opt_size)"

    count_bytes=$(od -v -An -tx1 -j $(( pe_off + 132 )) -N 4 "$file" 2>/dev/null | tr '\t\r\n' '   ' | tr -cd '0-9a-fA-F ' | tr '[:upper:]' '[:lower:]') || count_bytes=""
    old_ifs=$IFS
    IFS=' '
    set -f
    # shellcheck disable=SC2086
    set -- $count_bytes
    set +f
    IFS=$old_ifs
    [ $# -eq 4 ] || die "$label ($file): truncated NumberOfRvaAndSizes"
    [ "$4" = "00" ] && [ "$3" = "00" ] || die "$label ($file): invalid NumberOfRvaAndSizes"
    num_dirs=$(( 0x$1 + (0x$2 << 8) ))
    [ "$num_dirs" -gt 4 ] || die "$label ($file): missing PE Security Directory entry (count=$num_dirs)"

    sec_bytes=$(od -v -An -tx1 -j $(( pe_off + 168 )) -N 8 "$file" 2>/dev/null | tr '\t\r\n' '   ' | tr -cd '0-9a-fA-F ' | tr '[:upper:]' '[:lower:]') || sec_bytes=""
    old_ifs=$IFS
    IFS=' '
    set -f
    # shellcheck disable=SC2086
    set -- $sec_bytes
    set +f
    IFS=$old_ifs
    [ $# -eq 8 ] || die "$label ($file): truncated PE Security Directory"
    sec_off_hex="$1$2$3$4"
    sec_size_hex="$5$6$7$8"
    [ "$sec_off_hex" != "00000000" ] && [ "$sec_size_hex" != "00000000" ] || \
      die "$label ($file): missing Authenticode certificate table"

    file_size=$(wc -c < "$file" | tr -d ' \t\r\n')
    [ -n "$file_size" ] && [ "$file_size" -gt 0 ] || die "$label ($file): could not determine file size"
    sec_off=$(( 0x$1 + (0x$2 << 8) + (0x$3 << 16) + (0x$4 << 24) ))
    sec_size=$(( 0x$5 + (0x$6 << 8) + (0x$7 << 16) + (0x$8 << 24) ))
    [ "$sec_off" -gt 0 ] && [ "$sec_size" -gt 0 ] && \
      [ "$sec_off" -le "$file_size" ] && [ "$sec_size" -le $(( file_size - sec_off )) ] || \
      die "$label ($file): PE Security Directory exceeds file bounds"

    # On Windows hosts, also verify the Authenticode signature via PowerShell.
    case "$(uname -s)" in
      MINGW*|MSYS*|CYGWIN*)
        if command -v pwsh >/dev/null 2>&1 || command -v powershell >/dev/null 2>&1; then
          ps_bin="pwsh"
          command -v pwsh >/dev/null 2>&1 || ps_bin="powershell"
          GR53_DLL=$(to_win_path "$file") "$ps_bin" -NoProfile -NonInteractive -Command '
            $ErrorActionPreference = "Stop"
            $sig = Get-AuthenticodeSignature -LiteralPath $env:GR53_DLL
            if ($sig.Status -ne "Valid") {
              throw "Authenticode verification failed for $($env:GR53_DLL): $($sig.Status) ($($sig.StatusMessage))"
            }
          ' || die "$label ($file): Windows Authenticode verification failed"
        fi
        ;;
    esac
  fi
}

list_zip_entries() {
  zip_path=$1
  if command -v unzip >/dev/null 2>&1; then
    unzip -Z1 "$zip_path" | tr -d '\r'
  elif command -v python3 >/dev/null 2>&1; then
    python3 -c 'import sys, zipfile; print("\n".join(zipfile.ZipFile(sys.argv[1]).namelist()))' "$(to_mixed_path "$zip_path")" | tr -d '\r'
  elif command -v pwsh >/dev/null 2>&1 || command -v powershell >/dev/null 2>&1; then
    ps_bin="pwsh"
    command -v pwsh >/dev/null 2>&1 || ps_bin="powershell"
    GR53_ZIP=$(to_win_path "$zip_path") "$ps_bin" -NoProfile -NonInteractive -Command '
      $ErrorActionPreference = "Stop"
      Add-Type -AssemblyName System.IO.Compression.FileSystem
      $z = [System.IO.Compression.ZipFile]::OpenRead($env:GR53_ZIP)
      try {
        foreach ($e in $z.Entries) {
          Write-Output ($e.FullName -replace "\\", "/")
        }
      } finally { $z.Dispose() }
    ' | tr -d '\r'
  else
    die "no ZIP inspection tool available (need unzip, python3, or pwsh)"
  fi
}

extract_zip_entry() {
  zip_path=$1
  entry=$2
  dest=$3
  rm -f "$dest"

  if command -v unzip >/dev/null 2>&1; then
    unzip -p "$zip_path" "$entry" > "$dest" || {
      rm -f "$dest"
      die "failed to extract $entry from $zip_path"
    }
  elif command -v python3 >/dev/null 2>&1; then
    python3 - "$(to_mixed_path "$zip_path")" "$entry" "$(to_mixed_path "$dest")" <<'PY'
import sys, zipfile
zip_path, entry, dest = sys.argv[1], sys.argv[2], sys.argv[3]
with zipfile.ZipFile(zip_path, "r") as zf:
    with zf.open(entry, "r") as src, open(dest, "wb") as dst:
        dst.write(src.read())
PY
  elif command -v pwsh >/dev/null 2>&1 || command -v powershell >/dev/null 2>&1; then
    ps_bin="pwsh"
    command -v pwsh >/dev/null 2>&1 || ps_bin="powershell"
    GR53_ZIP=$(to_win_path "$zip_path") \
    GR53_ENTRY="$entry" \
    GR53_DEST=$(to_win_path "$dest") \
    "$ps_bin" -NoProfile -NonInteractive -Command '
      $ErrorActionPreference = "Stop"
      Add-Type -AssemblyName System.IO.Compression.FileSystem
      $z = [System.IO.Compression.ZipFile]::OpenRead($env:GR53_ZIP)
      try {
        $e = $z.GetEntry($env:GR53_ENTRY)
        if ($null -eq $e) { throw "missing entry: $($env:GR53_ENTRY)" }
        $in = $e.Open()
        try {
          $out = [System.IO.File]::Create($env:GR53_DEST)
          try { $in.CopyTo($out) } finally { $out.Dispose() }
        } finally { $in.Dispose() }
      } finally { $z.Dispose() }
    '
  else
    die "no ZIP extraction tool available (need unzip, python3, or pwsh)"
  fi
}

verify_staged() {
  platform=$1
  arch=$2
  dir=$3
  validate_target "$platform" "$arch"
  [ ! -L "$dir" ] || die "staged directory must not be a symlink: $dir"
  [ -d "$dir" ] || die "missing staged directory for $platform/$arch: $dir"

  if [ "$platform" = "darwin" ]; then
    verify_macho_64 "$dir/gorequest-tun-mac" "$arch" "staged macOS TUN helper"
    if [ "$(uname -s)" = "Darwin" ]; then
      codesign --verify --strict "$dir/gorequest-tun-mac" || \
        die "staged macOS TUN helper failed codesign verification: $dir/gorequest-tun-mac"
    fi
  else
    verify_pe_file "$dir/gorequest-tun-win.exe" "$arch" 0 "staged Windows TUN helper"
    verify_pe_file "$dir/wintun.dll" "$arch" 1 "staged Wintun DLL"
    require_regular_file "$dir/$WINTUN_LICENSE_NAME" "staged Wintun license"
  fi
  printf 'verified staged %s/%s manifest in %s\n' "$platform" "$arch" "$dir"
}

verify_windows_portable_zip() {
  zip_path=$1
  arch=$2
  require_regular_file "$zip_path" "Windows portable zip"

  entries=$(list_zip_entries "$zip_path")
  entry_count=$(printf '%s\n' "$entries" | awk 'NF {n++} END {print n+0}')
  [ "$entry_count" -eq 5 ] || \
    die "Windows portable zip $zip_path has $entry_count entries (expected exactly 5)"
  for req in GoRequest.exe LICENSE gorequest-tun-win.exe wintun.dll "$WINTUN_LICENSE_NAME"; do
    printf '%s\n' "$entries" | grep -Fx -- "$req" >/dev/null 2>&1 || \
      die "Windows portable zip $zip_path is missing required entry: $req"
  done

  TMP_DIR=$(make_temp_dir)
  for req in GoRequest.exe LICENSE gorequest-tun-win.exe wintun.dll "$WINTUN_LICENSE_NAME"; do
    extract_zip_entry "$zip_path" "$req" "$TMP_DIR/$req"
  done

  verify_pe_file "$TMP_DIR/GoRequest.exe" "$arch" 0 "portable GoRequest.exe"
  require_regular_file "$TMP_DIR/LICENSE" "portable LICENSE"
  verify_pe_file "$TMP_DIR/gorequest-tun-win.exe" "$arch" 0 "portable gorequest-tun-win.exe"
  verify_pe_file "$TMP_DIR/wintun.dll" "$arch" 1 "portable wintun.dll"
  require_regular_file "$TMP_DIR/$WINTUN_LICENSE_NAME" "portable $WINTUN_LICENSE_NAME"

  rm -rf "$TMP_DIR"
  TMP_DIR=""
}

verify_release_target() {
  platform=$1
  arch=$2
  version=$3
  out_dir=$4
  portable_zip=$5

  validate_target "$platform" "$arch"
  [ ! -L "$out_dir" ] || die "release output directory must not be a symlink: $out_dir"
  [ -d "$out_dir" ] || die "missing release output directory for $platform/$arch: $out_dir"

  if [ "$platform" = "darwin" ]; then
    app="$out_dir/GoRequest.app"
    [ ! -L "$app" ] || die "macOS application bundle must not be a symlink: $app"
    [ -d "$app" ] || die "missing macOS application bundle: $app"
    require_regular_file "$app/Contents/Info.plist" "macOS Info.plist"
    verify_macho_64 "$app/Contents/MacOS/GoRequest" "$arch" "macOS main executable"
    require_regular_file "$app/Contents/Resources/LICENSE" "macOS LICENSE"
    require_regular_file "$app/Contents/Resources/AppIcon.icns" "macOS AppIcon.icns"
    verify_macho_64 "$app/Contents/Resources/gorequest-tun-mac" "$arch" "macOS TUN helper"

    if [ "$(uname -s)" = "Darwin" ]; then
      plutil -lint "$app/Contents/Info.plist" >/dev/null || die "invalid Info.plist: $app/Contents/Info.plist"
      codesign --verify --strict "$app/Contents/Resources/gorequest-tun-mac" || \
        die "macOS TUN helper failed codesign verification: $app/Contents/Resources/gorequest-tun-mac"
      codesign --verify --deep --strict "$app" || \
        die "macOS app bundle failed deep codesign verification (helper must be bundled before signing): $app"
    fi

    dmg="$out_dir/gorequest-$version-$arch.dmg"
    require_regular_file "$dmg" "macOS DMG"
    printf 'verified release darwin/%s manifest (%s)\n' "$arch" "$out_dir"
  else
    verify_pe_file "$out_dir/GoRequest.exe" "$arch" 0 "Windows main executable"
    require_regular_file "$out_dir/LICENSE" "Windows LICENSE"
    verify_pe_file "$out_dir/gorequest-tun-win.exe" "$arch" 0 "Windows TUN helper"
    verify_pe_file "$out_dir/wintun.dll" "$arch" 1 "Windows Wintun DLL"
    require_regular_file "$out_dir/$WINTUN_LICENSE_NAME" "Windows Wintun license"

    installer="$out_dir/gorequest-setup-$version-$arch.exe"
    verify_pe_file "$installer" "any" 0 "Windows NSIS installer"

    if [ -n "$portable_zip" ]; then
      verify_windows_portable_zip "$portable_zip" "$arch"
    fi
    printf 'verified release windows/%s manifest (%s)\n' "$arch" "$out_dir"
  fi
}

verify_macos_dev_app() {
  app=$1
  arch=$2
  [ ! -L "$app" ] || die "macOS dev app bundle must not be a symlink: $app"
  [ -d "$app" ] || die "missing macOS dev app bundle: $app"
  require_regular_file "$app/Contents/Info.plist" "dev Info.plist"
  require_regular_file "$app/Contents/Resources/gorequest.icns" "dev gorequest.icns"
  verify_macho_64 "$app/Contents/MacOS/gorequest-desktop" "$arch" "dev macOS executable"
  verify_macho_64 "$app/Contents/Resources/gorequest-tun-mac" "$arch" "dev macOS TUN helper"

  if [ "$(uname -s)" = "Darwin" ]; then
    plutil -lint "$app/Contents/Info.plist" >/dev/null || die "invalid Info.plist: $app/Contents/Info.plist"
    codesign --verify --strict "$app/Contents/Resources/gorequest-tun-mac" || \
      die "dev macOS TUN helper failed codesign verification: $app/Contents/Resources/gorequest-tun-mac"
  fi
  printf 'verified macos-dev-app darwin/%s manifest (%s)\n' "$arch" "$app"
}

[ $# -ge 1 ] || usage
cmd=$1
shift

case "$cmd" in
  staged)
    PLATFORM=""
    ARCH=""
    DIR=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --platform) [ $# -ge 2 ] || usage; PLATFORM=$2; shift 2 ;;
        --arch)     [ $# -ge 2 ] || usage; ARCH=$2; shift 2 ;;
        --dir)      [ $# -ge 2 ] || usage; DIR=$2; shift 2 ;;
        *)          usage ;;
      esac
    done
    [ -n "$PLATFORM" ] && [ -n "$ARCH" ] || usage
    [ -n "$DIR" ] || DIR="$ROOT/resources/$PLATFORM-$ARCH"
    verify_staged "$PLATFORM" "$ARCH" "$DIR"
    ;;

  release)
    PLATFORM=""
    ARCH=""
    VERSION=""
    OUT_DIR=""
    PORTABLE_ZIP=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --platform)     [ $# -ge 2 ] || usage; PLATFORM=$2; shift 2 ;;
        --arch)         [ $# -ge 2 ] || usage; ARCH=$2; shift 2 ;;
        --version)      [ $# -ge 2 ] || usage; VERSION=$2; shift 2 ;;
        --out-dir)      [ $# -ge 2 ] || usage; OUT_DIR=$2; shift 2 ;;
        --portable-zip) [ $# -ge 2 ] || usage; PORTABLE_ZIP=$2; shift 2 ;;
        *)              usage ;;
      esac
    done
    [ -n "$PLATFORM" ] && [ -n "$ARCH" ] || usage
    [ -n "$VERSION" ] || VERSION=$(read_default_version)
    [ -n "$OUT_DIR" ] || OUT_DIR="$ROOT/bin/release/$PLATFORM-$ARCH"
    verify_release_target "$PLATFORM" "$ARCH" "$VERSION" "$OUT_DIR" "$PORTABLE_ZIP"
    ;;

  macos-dev-app)
    APP=""
    ARCH=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --app)  [ $# -ge 2 ] || usage; APP=$2; shift 2 ;;
        --arch) [ $# -ge 2 ] || usage; ARCH=$2; shift 2 ;;
        *)      usage ;;
      esac
    done
    [ -n "$APP" ] || usage
    if [ -z "$ARCH" ]; then
      case "$(uname -m)" in
        arm64|aarch64) ARCH=arm64 ;;
        x86_64|amd64)  ARCH=amd64 ;;
        *) die "unsupported host arch: $(uname -m) (pass --arch)" ;;
      esac
    fi
    validate_target darwin "$ARCH"
    verify_macos_dev_app "$APP" "$ARCH"
    ;;

  matrix)
    VERSION=""
    RELEASE_ROOT="$ROOT/bin/release"
    ASSETS_DIR="$ROOT/bin/release-assets"
    while [ $# -gt 0 ]; do
      case "$1" in
        --version)      [ $# -ge 2 ] || usage; VERSION=$2; shift 2 ;;
        --release-root) [ $# -ge 2 ] || usage; RELEASE_ROOT=$2; shift 2 ;;
        --assets-dir)   [ $# -ge 2 ] || usage; ASSETS_DIR=$2; shift 2 ;;
        *)              usage ;;
      esac
    done
    [ -n "$VERSION" ] || VERSION=$(read_default_version)
    for arch in arm64 amd64; do
      verify_release_target darwin "$arch" "$VERSION" "$RELEASE_ROOT/darwin-$arch" ""
    done
    for arch in amd64 arm64; do
      verify_release_target windows "$arch" "$VERSION" "$RELEASE_ROOT/windows-$arch" "$ASSETS_DIR/gorequest-$VERSION-windows-$arch.zip"
    done
    printf 'verified all four release targets (darwin/arm64, darwin/amd64, windows/amd64, windows/arm64)\n'
    ;;

  *)
    usage
    ;;
esac
