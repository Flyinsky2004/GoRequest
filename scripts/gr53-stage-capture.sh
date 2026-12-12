#!/bin/sh
# Stage or clean platform-specific GR53 capture helper components for MyGo v0.7.4.
#
# MyGo v0.7.4 automatically collects files from resources/<platform>-<arch>/ into:
#   - macOS:   GoRequest.app/Contents/Resources/ (before nested/bundle codesign)
#   - Windows: <output-dir>/ next to GoRequest.exe (before signing & NSIS bundling)
#
# Expected capture component layout per target:
#   - darwin/arm64, darwin/amd64:
#       cmd/gorequest-tun-mac -> gorequest-tun-mac (mode 0755, Mach-O matching arch)
#   - windows/amd64, windows/arm64:
#       cmd/gorequest-tun-win -> gorequest-tun-win.exe (PE32+ matching arch)
#       wintun-0.14.1.zip     -> wintun.dll (signed PE32+ matching arch)
#                             -> WINTUN-LICENSE.txt (from wintun/LICENSE.txt)
#
# Usage:
#   sh scripts/gr53-stage-capture.sh stage --platform <darwin|windows> --arch <arm64|amd64> [--out-dir <dir>] [--wintun-zip <path>]
#   sh scripts/gr53-stage-capture.sh clean --platform <darwin|windows> --arch <arm64|amd64>
#   sh scripts/gr53-stage-capture.sh clean --all
#
# All intermediate build/download/extract artifacts live in an isolated temporary
# directory outside the repository and are removed on exit or signal.
set -eu

WINTUN_VERSION="0.14.1"
WINTUN_URL="https://www.wintun.net/builds/wintun-0.14.1.zip"
WINTUN_SHA256="07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51"
WINTUN_LICENSE_NAME="WINTUN-LICENSE.txt"

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
TMP_DIR=""
PARTIAL_DIR=""

die() {
  printf 'gr53-stage-capture: error: %s\n' "$*" >&2
  exit 1
}

cleanup() {
  if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR"
  fi
  if [ -n "$PARTIAL_DIR" ] && [ -d "$PARTIAL_DIR" ]; then
    rm -rf "$PARTIAL_DIR"
    rmdir "$ROOT/resources" 2>/dev/null || true
  fi
}

trap cleanup EXIT
trap 'cleanup; exit 130' INT
trap 'cleanup; exit 143' TERM

usage() {
  cat >&2 <<'EOF'
Usage:
  gr53-stage-capture.sh stage --platform <darwin|windows> --arch <arm64|amd64> [--out-dir <dir>] [--wintun-zip <path>]
  gr53-stage-capture.sh clean --platform <darwin|windows> --arch <arm64|amd64>
  gr53-stage-capture.sh clean --all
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
  mktemp -d "$base/gr53-stage-XXXXXX"
}

sha256_file() {
  file=$1
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$file" | awk '{print tolower($1)}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$file" | awk '{print tolower($1)}'
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$file" | awk '{print tolower($NF)}'
  elif command -v python3 >/dev/null 2>&1; then
    python3 -c 'import hashlib, sys; print(hashlib.sha256(open(sys.argv[1], "rb").read()).hexdigest())' "$file"
  else
    die "no SHA-256 tool available (need sha256sum, shasum, openssl, or python3)"
  fi
}

verify_macho_64() {
  file=$1
  arch=$2
  [ -f "$file" ] && [ -s "$file" ] || die "missing or empty Mach-O binary: $file"
  [ -x "$file" ] || die "macOS binary is not executable: $file"

  case "$arch" in
    arm64) want="cffaedfe0c000001" ;;
    amd64) want="cffaedfe07000001" ;;
    *) die "unsupported macOS arch: $arch" ;;
  esac

  got=$(od -v -An -tx1 -j 0 -N 8 "$file" 2>/dev/null | tr -cd '0-9a-fA-F' | tr '[:upper:]' '[:lower:]')
  [ "$got" = "$want" ] || die "$file: unexpected Mach-O header '$got' (expected '$want' for darwin/$arch)"
}

verify_pe32plus() {
  file=$1
  arch=$2
  require_signed=$3
  [ -f "$file" ] && [ -s "$file" ] || die "missing or empty PE file: $file"

  mz=$(od -v -An -tx1 -j 0 -N 2 "$file" 2>/dev/null | tr -cd '0-9a-fA-F' | tr '[:upper:]' '[:lower:]')
  [ "$mz" = "4d5a" ] || die "$file: not a PE image (missing MZ signature)"

  lfanew_bytes=$(od -v -An -tx1 -j 60 -N 4 "$file" 2>/dev/null | tr '\t\r\n' '   ' | tr -cd '0-9a-fA-F ' | tr '[:upper:]' '[:lower:]')
  old_ifs=$IFS
  IFS=' '
  set -f
  # shellcheck disable=SC2086
  set -- $lfanew_bytes
  set +f
  IFS=$old_ifs
  [ $# -eq 4 ] || die "$file: truncated DOS header"
  [ "$4" = "00" ] || die "$file: invalid PE header offset"
  pe_off=$(( 0x$1 + (0x$2 << 8) + (0x$3 << 16) ))
  [ "$pe_off" -ge 64 ] && [ "$pe_off" -le 1048576 ] || die "$file: out-of-range PE header offset ($pe_off)"

  pe_bytes=$(od -v -An -tx1 -j "$pe_off" -N 26 "$file" 2>/dev/null | tr '\t\r\n' '   ' | tr -cd '0-9a-fA-F ' | tr '[:upper:]' '[:lower:]')
  old_ifs=$IFS
  IFS=' '
  set -f
  # shellcheck disable=SC2086
  set -- $pe_bytes
  set +f
  IFS=$old_ifs
  [ $# -eq 26 ] || die "$file: truncated PE header"

  [ "$1$2$3$4" = "50450000" ] || die "$file: missing PE\\0\\0 signature"
  machine="$5$6"
  case "$arch" in
    amd64) want_machine="6486" ;;
    arm64) want_machine="64aa" ;;
    *) die "unsupported Windows arch: $arch" ;;
  esac
  [ "$machine" = "$want_machine" ] || die "$file: PE machine '$machine' does not match windows/$arch (expected '$want_machine')"

  opt_size=$(( 0x${21} + (0x${22} << 8) ))
  opt_magic="${25}${26}"
  [ "$opt_magic" = "0b02" ] || die "$file: expected PE32+ optional header (0b02), got '$opt_magic'"

  if [ "$require_signed" = "1" ]; then
    # PE32+ data directories start at optional header + 112 (pe_off + 24 + 112).
    # NumberOfRvaAndSizes is at pe_off + 132; Security Directory (index 4) is at pe_off + 168.
    [ "$opt_size" -ge 152 ] || die "$file: PE optional header too small for Security Directory ($opt_size)"

    count_bytes=$(od -v -An -tx1 -j $(( pe_off + 132 )) -N 4 "$file" 2>/dev/null | tr '\t\r\n' '   ' | tr -cd '0-9a-fA-F ' | tr '[:upper:]' '[:lower:]')
    old_ifs=$IFS
    IFS=' '
    set -f
    # shellcheck disable=SC2086
    set -- $count_bytes
    set +f
    IFS=$old_ifs
    [ $# -eq 4 ] || die "$file: truncated NumberOfRvaAndSizes"
    [ "$4" = "00" ] && [ "$3" = "00" ] || die "$file: invalid NumberOfRvaAndSizes"
    num_dirs=$(( 0x$1 + (0x$2 << 8) ))
    [ "$num_dirs" -gt 4 ] || die "$file: missing PE Security Directory entry (count=$num_dirs)"

    sec_bytes=$(od -v -An -tx1 -j $(( pe_off + 168 )) -N 8 "$file" 2>/dev/null | tr '\t\r\n' '   ' | tr -cd '0-9a-fA-F ' | tr '[:upper:]' '[:lower:]')
    old_ifs=$IFS
    IFS=' '
    set -f
    # shellcheck disable=SC2086
    set -- $sec_bytes
    set +f
    IFS=$old_ifs
    [ $# -eq 8 ] || die "$file: truncated PE Security Directory"
    sec_off_hex="$1$2$3$4"
    sec_size_hex="$5$6$7$8"
    [ "$sec_off_hex" != "00000000" ] && [ "$sec_size_hex" != "00000000" ] || \
      die "$file: missing Authenticode certificate table (unsigned DLL)"

    file_size=$(wc -c < "$file" | tr -d ' \t\r\n')
    sec_off=$(( 0x$1 + (0x$2 << 8) + (0x$3 << 16) + (0x$4 << 24) ))
    sec_size=$(( 0x$5 + (0x$6 << 8) + (0x$7 << 16) + (0x$8 << 24) ))
    [ "$sec_off" -gt 0 ] && [ "$sec_size" -gt 0 ] && [ $(( sec_off + sec_size )) -le "$file_size" ] || \
      die "$file: PE Security Directory exceeds file bounds"
  fi
}

extract_zip_entry() {
  zip_path=$1
  entry=$2
  dest=$3
  rm -f "$dest"

  if command -v unzip >/dev/null 2>&1; then
    if ! unzip -Z1 "$zip_path" 2>/dev/null | tr -d '\r' | grep -Fx -- "$entry" >/dev/null 2>&1; then
      die "ZIP archive $zip_path is missing required entry: $entry"
    fi
    unzip -p "$zip_path" "$entry" > "$dest" || {
      rm -f "$dest"
      die "failed to extract $entry from $zip_path"
    }
  elif command -v python3 >/dev/null 2>&1; then
    python3 - "$(to_mixed_path "$zip_path")" "$entry" "$(to_mixed_path "$dest")" <<'PY'
import sys, zipfile
zip_path, entry, dest = sys.argv[1], sys.argv[2], sys.argv[3]
with zipfile.ZipFile(zip_path, "r") as zf:
    try:
        info = zf.getinfo(entry)
    except KeyError:
        sys.stderr.write(f"missing entry: {entry}\n")
        sys.exit(1)
    if info.is_dir():
        sys.stderr.write(f"entry is a directory: {entry}\n")
        sys.exit(1)
    with zf.open(info, "r") as src, open(dest, "wb") as dst:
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

  [ -f "$dest" ] && [ -s "$dest" ] || die "extracted entry $entry is missing or empty"
}

download_wintun_zip() {
  dest=$1
  command -v curl >/dev/null 2>&1 || die "curl is required to fetch official Wintun $WINTUN_VERSION archive"
  curl \
    --fail \
    --silent \
    --show-error \
    --location \
    --proto '=https' \
    --proto-redir '=https' \
    --tlsv1.2 \
    --retry 3 \
    --connect-timeout 30 \
    --max-time 180 \
    --output "$(to_mixed_path "$dest")" \
    "$WINTUN_URL"
}

verify_wintun_zip_sha256() {
  zip_path=$1
  [ -f "$zip_path" ] && [ -s "$zip_path" ] || die "missing or empty Wintun archive: $zip_path"
  actual=$(sha256_file "$zip_path")
  if [ "${#actual}" -ne 64 ] || [ "$actual" != "$WINTUN_SHA256" ]; then
    die "Wintun $WINTUN_VERSION ZIP SHA-256 mismatch: expected $WINTUN_SHA256, got $actual (refusing to extract)"
  fi
}

stage_darwin() {
  arch=$1
  out_dir=$2
  use_default_dir=$3

  src_dir="$ROOT/cmd/gorequest-tun-mac"
  [ -d "$src_dir" ] || die "missing macOS TUN helper source directory: cmd/gorequest-tun-mac (delivered by GR53-M)"

  TMP_DIR=$(make_temp_dir)
  built="$TMP_DIR/gorequest-tun-mac"

  (
    cd "$ROOT"
    CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" \
      go build -trimpath -ldflags "-s -w" -o "$(to_mixed_path "$built")" ./cmd/gorequest-tun-mac
  ) || die "failed to compile ./cmd/gorequest-tun-mac for darwin/$arch"

  chmod 0755 "$built"
  verify_macho_64 "$built" "$arch"

  if [ "$use_default_dir" = "1" ]; then
    rm -rf "$out_dir"
    PARTIAL_DIR="$out_dir"
    mkdir -p "$out_dir"
  else
    mkdir -p "$out_dir"
    rm -f "$out_dir/gorequest-tun-mac"
  fi

  cp "$built" "$out_dir/gorequest-tun-mac"
  chmod 0755 "$out_dir/gorequest-tun-mac"
  verify_macho_64 "$out_dir/gorequest-tun-mac" "$arch"
  PARTIAL_DIR=""

  printf 'staged darwin/%s capture component into %s\n' "$arch" "$out_dir"
}

stage_windows() {
  arch=$1
  out_dir=$2
  use_default_dir=$3
  wintun_zip_arg=$4

  src_dir="$ROOT/cmd/gorequest-tun-win"
  [ -d "$src_dir" ] || die "missing Windows TUN helper source directory: cmd/gorequest-tun-win (delivered by GR53-W)"

  if [ -n "$wintun_zip_arg" ]; then
    verify_wintun_zip_sha256 "$wintun_zip_arg"
  fi

  TMP_DIR=$(make_temp_dir)
  helper_out="$TMP_DIR/gorequest-tun-win.exe"
  dll_out="$TMP_DIR/wintun.dll"
  lic_out="$TMP_DIR/$WINTUN_LICENSE_NAME"

  (
    cd "$ROOT"
    CGO_ENABLED=0 GOOS=windows GOARCH="$arch" \
      go build -trimpath -ldflags "-s -w" -o "$(to_mixed_path "$helper_out")" ./cmd/gorequest-tun-win
  ) || die "failed to compile ./cmd/gorequest-tun-win for windows/$arch"

  verify_pe32plus "$helper_out" "$arch" 0

  if [ -n "$wintun_zip_arg" ]; then
    wintun_zip="$wintun_zip_arg"
  else
    wintun_zip="$TMP_DIR/wintun-$WINTUN_VERSION.zip"
    download_wintun_zip "$wintun_zip"
  fi

  # Mandatory integrity gate before any archive extraction.
  verify_wintun_zip_sha256 "$wintun_zip"

  extract_zip_entry "$wintun_zip" "wintun/bin/$arch/wintun.dll" "$dll_out"
  extract_zip_entry "$wintun_zip" "wintun/LICENSE.txt" "$lic_out"

  verify_pe32plus "$dll_out" "$arch" 1

  if [ "$use_default_dir" = "1" ]; then
    rm -rf "$out_dir"
    PARTIAL_DIR="$out_dir"
    mkdir -p "$out_dir"
  else
    mkdir -p "$out_dir"
    rm -f "$out_dir/gorequest-tun-win.exe" "$out_dir/wintun.dll" "$out_dir/$WINTUN_LICENSE_NAME"
  fi

  cp "$helper_out" "$out_dir/gorequest-tun-win.exe"
  cp "$dll_out" "$out_dir/wintun.dll"
  cp "$lic_out" "$out_dir/$WINTUN_LICENSE_NAME"
  chmod 0644 "$out_dir/$WINTUN_LICENSE_NAME"

  verify_pe32plus "$out_dir/gorequest-tun-win.exe" "$arch" 0
  verify_pe32plus "$out_dir/wintun.dll" "$arch" 1
  [ -f "$out_dir/$WINTUN_LICENSE_NAME" ] && [ -s "$out_dir/$WINTUN_LICENSE_NAME" ] || \
    die "staged $WINTUN_LICENSE_NAME is missing or empty"
  PARTIAL_DIR=""

  printf 'staged windows/%s capture components into %s\n' "$arch" "$out_dir"
}

clean_target_dir() {
  platform=$1
  arch=$2
  validate_target "$platform" "$arch"
  target_dir="$ROOT/resources/$platform-$arch"
  if [ -d "$target_dir" ]; then
    rm -rf "$target_dir"
  fi
  rmdir "$ROOT/resources" 2>/dev/null || true
}

[ $# -ge 1 ] || usage
cmd=$1
shift

case "$cmd" in
  stage)
    PLATFORM=""
    ARCH=""
    OUT_DIR=""
    WINTUN_ZIP="${GR53_WINTUN_ZIP:-}"
    while [ $# -gt 0 ]; do
      case "$1" in
        --platform)
          [ $# -ge 2 ] || usage
          PLATFORM=$2
          shift 2
          ;;
        --arch)
          [ $# -ge 2 ] || usage
          ARCH=$2
          shift 2
          ;;
        --out-dir)
          [ $# -ge 2 ] || usage
          OUT_DIR=$2
          shift 2
          ;;
        --wintun-zip)
          [ $# -ge 2 ] || usage
          WINTUN_ZIP=$2
          shift 2
          ;;
        *)
          usage
          ;;
      esac
    done
    [ -n "$PLATFORM" ] && [ -n "$ARCH" ] || usage
    validate_target "$PLATFORM" "$ARCH"

    USE_DEFAULT_DIR=0
    if [ -z "$OUT_DIR" ]; then
      OUT_DIR="$ROOT/resources/$PLATFORM-$ARCH"
      USE_DEFAULT_DIR=1
    else
      case "$OUT_DIR" in
        "/"|"$ROOT"|".")
          die "refusing unsafe --out-dir: $OUT_DIR"
          ;;
      esac
    fi

    if [ "$PLATFORM" = "darwin" ]; then
      stage_darwin "$ARCH" "$OUT_DIR" "$USE_DEFAULT_DIR"
    else
      stage_windows "$ARCH" "$OUT_DIR" "$USE_DEFAULT_DIR" "$WINTUN_ZIP"
    fi
    ;;

  clean)
    PLATFORM=""
    ARCH=""
    CLEAN_ALL=0
    while [ $# -gt 0 ]; do
      case "$1" in
        --platform)
          [ $# -ge 2 ] || usage
          PLATFORM=$2
          shift 2
          ;;
        --arch)
          [ $# -ge 2 ] || usage
          ARCH=$2
          shift 2
          ;;
        --all)
          CLEAN_ALL=1
          shift
          ;;
        *)
          usage
          ;;
      esac
    done
    if [ "$CLEAN_ALL" = "1" ]; then
      clean_target_dir darwin arm64
      clean_target_dir darwin amd64
      clean_target_dir windows arm64
      clean_target_dir windows amd64
    else
      [ -n "$PLATFORM" ] && [ -n "$ARCH" ] || usage
      clean_target_dir "$PLATFORM" "$ARCH"
    fi
    ;;

  *)
    usage
    ;;
esac
