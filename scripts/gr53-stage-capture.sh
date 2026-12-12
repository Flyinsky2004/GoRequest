#!/bin/sh
# Stage or clean platform-specific GR53 capture helper components for MyGo v0.7.4.
#
# MyGo v0.7.4 automatically collects non-hidden files from resources/<platform>-<arch>/
# (ignoring dotfiles such as .gr53-staged-manifest; see cmd/mygo/resources.go) into:
#   - macOS:   GoRequest.app/Contents/Resources/ (before nested/bundle codesign)
#   - Windows: <output-dir>/ next to GoRequest.exe (before signing & NSIS bundling)
#
# Expected capture component layout per target:
#   - darwin/arm64, darwin/amd64:
#       cmd/gorequest-tun-mac -> gorequest-tun-mac (mode 0755, Mach-O matching arch,
#                               ad-hoc signed on macOS before bundling)
#   - windows/amd64, windows/arm64:
#       cmd/gorequest-tun-win -> gorequest-tun-win.exe (PE32+ matching arch)
#       wintun-0.14.1.zip     -> wintun.dll (signed PE32+ matching arch)
#                             -> WINTUN-LICENSE.txt (from wintun/LICENSE.txt)
#
# Ownership and safety guarantees:
#   - Never runs rm -rf on any repository or user directory.
#   - Rejects symlink directories, symlink destinations, and pre-existing files
#     (including same-name components) so non-GR53 resources are never overwritten
#     or deleted.
#   - Tracks exact filenames + SHA-256 digests + directory creation flags in
#     <target-dir>/.gr53-staged-manifest; rollback and clean remove only files
#     owned by this staging mechanism whose on-disk SHA-256 still matches, and
#     rmdir only empty directories created by this script.
#   - clean is idempotent: when no staging manifest exists, it exits 0 without
#     touching any pre-existing files.
#
# Usage:
#   sh scripts/gr53-stage-capture.sh stage --platform <darwin|windows> --arch <arm64|amd64> [--out-dir <dir>] [--wintun-zip <path>]
#   sh scripts/gr53-stage-capture.sh clean --platform <darwin|windows> --arch <arm64|amd64> [--out-dir <dir>]
#   sh scripts/gr53-stage-capture.sh clean --all
set -eu

WINTUN_VERSION="0.14.1"
WINTUN_URL="https://www.wintun.net/builds/wintun-0.14.1.zip"
WINTUN_SHA256="07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51"
WINTUN_LICENSE_NAME="WINTUN-LICENSE.txt"
MANIFEST_NAME=".gr53-staged-manifest"
MANIFEST_FORMAT="gr53-stage-manifest-v1"

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
CANONICAL_ROOT=$(CDPATH= cd -- "$ROOT" && pwd -P)

TMP_DIR=""
ROLLBACK_ACTIVE=0
ROLLBACK_DIR=""
ROLLBACK_FILES=""
ROLLBACK_MANIFEST=""
CREATED_RESOURCES_DIR=0
CREATED_TARGET_DIR=0

die() {
  printf 'gr53-stage-capture: error: %s\n' "$*" >&2
  exit 1
}

cleanup() {
  rc=$?
  set +e
  if [ -n "$TMP_DIR" ] && [ ! -L "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR"
  fi
  if [ "$ROLLBACK_ACTIVE" = "1" ] && [ -n "$ROLLBACK_DIR" ] && [ ! -L "$ROLLBACK_DIR" ] && [ -d "$ROLLBACK_DIR" ]; then
    old_ifs=$IFS
    IFS=' '
    set -f
    for rel in $ROLLBACK_FILES; do
      p="$ROLLBACK_DIR/$rel"
      if [ ! -L "$p" ] && [ -f "$p" ]; then
        rm -f "$p"
      fi
    done
    set +f
    IFS=$old_ifs
    if [ -n "$ROLLBACK_MANIFEST" ] && [ ! -L "$ROLLBACK_MANIFEST" ] && [ -f "$ROLLBACK_MANIFEST" ]; then
      rm -f "$ROLLBACK_MANIFEST"
    fi
    if [ "$CREATED_TARGET_DIR" = "1" ]; then
      rmdir "$ROLLBACK_DIR" 2>/dev/null || true
    fi
    if [ "$CREATED_RESOURCES_DIR" = "1" ] && [ ! -L "$ROOT/resources" ] && [ -d "$ROOT/resources" ]; then
      rmdir "$ROOT/resources" 2>/dev/null || true
    fi
  fi
  return "$rc"
}

trap cleanup EXIT
trap 'cleanup; exit 130' INT
trap 'cleanup; exit 143' TERM

usage() {
  cat >&2 <<'EOF'
Usage:
  gr53-stage-capture.sh stage --platform <darwin|windows> --arch <arm64|amd64> [--out-dir <dir>] [--wintun-zip <path>]
  gr53-stage-capture.sh clean --platform <darwin|windows> --arch <arm64|amd64> [--out-dir <dir>]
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

is_allowed_filename() {
  platform=$1
  name=$2
  case "$platform:$name" in
    darwin:gorequest-tun-mac) return 0 ;;
    windows:gorequest-tun-win.exe|windows:wintun.dll|windows:"$WINTUN_LICENSE_NAME") return 0 ;;
    *) return 1 ;;
  esac
}

is_sha256_hex() {
  val=$1
  [ "${#val}" -eq 64 ] || return 1
  case "$val" in
    *[!0-9a-f]*) return 1 ;;
    *) return 0 ;;
  esac
}

strip_trailing_slashes() {
  p=$1
  while [ "$p" != "/" ] && [ "${p%/}" != "$p" ]; do
    p=${p%/}
  done
  printf '%s\n' "$p"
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
  base=$(strip_trailing_slashes "$base")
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
  [ ! -L "$file" ] || die "Mach-O binary must not be a symlink: $file"
  [ -f "$file" ] && [ -s "$file" ] || die "missing or empty Mach-O binary: $file"
  [ -x "$file" ] || die "macOS binary is not executable: $file"

  case "$arch" in
    arm64) want="cffaedfe0c000001" ;;
    amd64) want="cffaedfe07000001" ;;
    *) die "unsupported macOS arch: $arch" ;;
  esac

  got=$(od -v -An -tx1 -j 0 -N 8 "$file" 2>/dev/null | tr -cd '0-9a-fA-F' | tr '[:upper:]' '[:lower:]') || got=""
  [ "$got" = "$want" ] || die "$file: unexpected Mach-O header '$got' (expected '$want' for darwin/$arch)"
}

verify_pe32plus() {
  file=$1
  arch=$2
  require_signed=$3
  [ ! -L "$file" ] || die "PE file must not be a symlink: $file"
  [ -f "$file" ] && [ -s "$file" ] || die "missing or empty PE file: $file"

  mz=$(od -v -An -tx1 -j 0 -N 2 "$file" 2>/dev/null | tr -cd '0-9a-fA-F' | tr '[:upper:]' '[:lower:]') || mz=""
  [ "$mz" = "4d5a" ] || die "$file: not a PE image (missing MZ signature)"

  lfanew_bytes=$(od -v -An -tx1 -j 60 -N 4 "$file" 2>/dev/null | tr '\t\r\n' '   ' | tr -cd '0-9a-fA-F ' | tr '[:upper:]' '[:lower:]') || lfanew_bytes=""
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

  pe_bytes=$(od -v -An -tx1 -j "$pe_off" -N 26 "$file" 2>/dev/null | tr '\t\r\n' '   ' | tr -cd '0-9a-fA-F ' | tr '[:upper:]' '[:lower:]') || pe_bytes=""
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

    count_bytes=$(od -v -An -tx1 -j $(( pe_off + 132 )) -N 4 "$file" 2>/dev/null | tr '\t\r\n' '   ' | tr -cd '0-9a-fA-F ' | tr '[:upper:]' '[:lower:]') || count_bytes=""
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

    sec_bytes=$(od -v -An -tx1 -j $(( pe_off + 168 )) -N 8 "$file" 2>/dev/null | tr '\t\r\n' '   ' | tr -cd '0-9a-fA-F ' | tr '[:upper:]' '[:lower:]') || sec_bytes=""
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
    [ -n "$file_size" ] && [ "$file_size" -gt 0 ] || die "$file: could not determine file size"
    sec_off=$(( 0x$1 + (0x$2 << 8) + (0x$3 << 16) + (0x$4 << 24) ))
    sec_size=$(( 0x$5 + (0x$6 << 8) + (0x$7 << 16) + (0x$8 << 24) ))
    [ "$sec_off" -gt 0 ] && [ "$sec_size" -gt 0 ] && \
      [ "$sec_off" -le "$file_size" ] && [ "$sec_size" -le $(( file_size - sec_off )) ] || \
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

  [ ! -L "$dest" ] && [ -f "$dest" ] && [ -s "$dest" ] || die "extracted entry $entry is missing or empty"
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
  [ ! -L "$zip_path" ] || die "Wintun archive must not be a symlink: $zip_path"
  [ -f "$zip_path" ] && [ -s "$zip_path" ] || die "missing or empty Wintun archive: $zip_path"
  actual=$(sha256_file "$zip_path")
  if ! is_sha256_hex "$actual" || [ "$actual" != "$WINTUN_SHA256" ]; then
    die "Wintun $WINTUN_VERSION ZIP SHA-256 mismatch: expected $WINTUN_SHA256, got $actual (refusing to extract)"
  fi
}

check_target_boundary() {
  platform=$1
  arch=$2
  out_dir=$3
  use_default_dir=$4

  if [ "$use_default_dir" = "1" ]; then
    res_dir="$ROOT/resources"
    [ ! -L "$res_dir" ] || die "refusing symlink resources directory: $res_dir"
    if [ -e "$res_dir" ]; then
      [ -d "$res_dir" ] || die "resources path is not a directory: $res_dir"
      res_real=$(CDPATH= cd -- "$res_dir" && pwd -P)
      [ "$res_real" = "$CANONICAL_ROOT/resources" ] || \
        die "resources directory escapes repository boundary: $res_dir -> $res_real"
    fi
  fi

  [ ! -L "$out_dir" ] || die "refusing symlink target directory: $out_dir"
  if [ "$use_default_dir" != "1" ]; then
    cur=$(dirname -- "$out_dir")
    while [ -n "$cur" ] && [ "$cur" != "/" ] && [ "$cur" != "." ]; do
      case "$cur" in
        /tmp|/var|/private/tmp|/private/var|"$ROOT"|"$CANONICAL_ROOT") break ;;
      esac
      [ ! -L "$cur" ] || die "refusing symlink ancestor directory: $cur"
      next=$(dirname -- "$cur")
      [ "$next" != "$cur" ] || break
      cur=$next
    done
  fi
  if [ -e "$out_dir" ]; then
    [ -d "$out_dir" ] || die "target path is not a directory: $out_dir"
    if [ "$use_default_dir" = "1" ]; then
      out_real=$(CDPATH= cd -- "$out_dir" && pwd -P)
      [ "$out_real" = "$CANONICAL_ROOT/resources/$platform-$arch" ] || \
        die "target directory escapes repository boundary: $out_dir -> $out_real"
    fi
  fi
}

preflight_no_overwrite() {
  platform=$1
  arch=$2
  out_dir=$3
  use_default_dir=$4
  shift 4

  check_target_boundary "$platform" "$arch" "$out_dir" "$use_default_dir"

  manifest="$out_dir/$MANIFEST_NAME"
  if [ -L "$manifest" ]; then
    die "refusing symlink staging manifest: $manifest"
  fi
  if [ -e "$manifest" ]; then
    die "existing staging manifest found at $manifest (run clean first before staging again)"
  fi

  for name in "$@"; do
    dst="$out_dir/$name"
    if [ -L "$dst" ]; then
      die "refusing to overwrite symlink destination: $dst"
    fi
    if [ -e "$dst" ]; then
      die "refusing to overwrite pre-existing non-GR53 resource: $dst"
    fi
  done
}

prepare_stage_dir() {
  platform=$1
  arch=$2
  out_dir=$3
  use_default_dir=$4

  ROLLBACK_ACTIVE=1
  ROLLBACK_DIR="$out_dir"
  ROLLBACK_FILES=""
  ROLLBACK_MANIFEST=""
  CREATED_RESOURCES_DIR=0
  CREATED_TARGET_DIR=0

  if [ "$use_default_dir" = "1" ]; then
    res_dir="$ROOT/resources"
    if [ ! -e "$res_dir" ]; then
      mkdir "$res_dir"
      CREATED_RESOURCES_DIR=1
    fi
    if [ ! -e "$out_dir" ]; then
      mkdir "$out_dir"
      CREATED_TARGET_DIR=1
    fi
  else
    if [ ! -e "$out_dir" ]; then
      mkdir -p "$out_dir"
      CREATED_TARGET_DIR=1
    fi
  fi

  check_target_boundary "$platform" "$arch" "$out_dir" "$use_default_dir"
}

install_owned_file() {
  src=$1
  out_dir=$2
  name=$3
  mode=$4
  dst="$out_dir/$name"

  [ ! -L "$dst" ] && [ ! -e "$dst" ] || die "refusing to overwrite existing path: $dst"
  # Atomically reserve dst with O_CREAT|O_EXCL before copying bytes so a racing
  # file or symlink cannot be clobbered and partial writes still roll back cleanly.
  ( set -C; : > "$dst" ) || die "failed to create staged file without overwriting: $dst"
  ROLLBACK_FILES="${ROLLBACK_FILES:+$ROLLBACK_FILES }$name"
  cat "$src" > "$dst" || die "failed to write staged file: $dst"
  chmod "$mode" "$dst"
}

write_manifest() {
  out_dir=$1
  tmp_manifest=$2
  manifest="$out_dir/$MANIFEST_NAME"

  [ ! -L "$manifest" ] && [ ! -e "$manifest" ] || die "refusing to overwrite existing staging manifest: $manifest"
  ( set -C; : > "$manifest" ) || die "failed to create staging manifest: $manifest"
  ROLLBACK_MANIFEST="$manifest"
  cat "$tmp_manifest" > "$manifest" || die "failed to write staging manifest: $manifest"
  chmod 0644 "$manifest"
}

ensure_darwin_signed_and_executable() {
  bin=$1
  arch=$2

  chmod 0755 "$bin"
  verify_macho_64 "$bin" "$arch"

  # Go's linker automatically emits an ad-hoc LC_CODE_SIGNATURE only on
  # darwin/arm64 (cmd/link/internal/ld/lib.go: NeedCodeSign). On darwin/amd64
  # (Intel), go build outputs an unsigned Mach-O binary. Ad-hoc sign it on
  # macOS before MyGo bundles and seals GoRequest.app, and re-apply 0755 so
  # execution permissions are guaranteed before packaging.
  if [ "$(uname -s)" = "Darwin" ]; then
    command -v codesign >/dev/null 2>&1 || die "codesign is required on macOS to verify/sign gorequest-tun-mac"
    if ! codesign --verify --strict "$bin" >/dev/null 2>&1; then
      codesign --force --sign - "$bin" || die "failed to ad-hoc sign $bin for darwin/$arch"
    fi
    chmod 0755 "$bin"
    verify_macho_64 "$bin" "$arch"
    codesign --verify --strict "$bin" || die "macOS TUN helper failed codesign verification after signing: $bin"
  fi
}

stage_darwin() {
  arch=$1
  out_dir=$2
  use_default_dir=$3

  preflight_no_overwrite darwin "$arch" "$out_dir" "$use_default_dir" gorequest-tun-mac

  src_dir="$ROOT/cmd/gorequest-tun-mac"
  [ -d "$src_dir" ] || die "missing macOS TUN helper source directory: cmd/gorequest-tun-mac (delivered by GR53-M)"

  TMP_DIR=$(make_temp_dir)
  built="$TMP_DIR/gorequest-tun-mac"

  (
    cd "$ROOT"
    CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" \
      go build -trimpath -ldflags "-s -w" -o "$(to_mixed_path "$built")" ./cmd/gorequest-tun-mac
  ) || die "failed to compile ./cmd/gorequest-tun-mac for darwin/$arch"

  ensure_darwin_signed_and_executable "$built" "$arch"
  helper_sha=$(sha256_file "$built")
  is_sha256_hex "$helper_sha" || die "failed to compute SHA-256 for $built"

  prepare_stage_dir darwin "$arch" "$out_dir" "$use_default_dir"
  install_owned_file "$built" "$out_dir" "gorequest-tun-mac" 0755

  verify_macho_64 "$out_dir/gorequest-tun-mac" "$arch"
  if [ "$(uname -s)" = "Darwin" ]; then
    codesign --verify --strict "$out_dir/gorequest-tun-mac" || \
      die "staged macOS TUN helper failed codesign verification: $out_dir/gorequest-tun-mac"
  fi

  tmp_manifest="$TMP_DIR/$MANIFEST_NAME"
  cat > "$tmp_manifest" <<EOF
format=$MANIFEST_FORMAT
platform=darwin
arch=$arch
created_resources_dir=$CREATED_RESOURCES_DIR
created_target_dir=$CREATED_TARGET_DIR
file=$helper_sha:gorequest-tun-mac
EOF
  write_manifest "$out_dir" "$tmp_manifest"

  ROLLBACK_ACTIVE=0
  printf 'staged darwin/%s capture component into %s\n' "$arch" "$out_dir"
}

stage_windows() {
  arch=$1
  out_dir=$2
  use_default_dir=$3
  wintun_zip_arg=$4

  preflight_no_overwrite windows "$arch" "$out_dir" "$use_default_dir" \
    gorequest-tun-win.exe wintun.dll "$WINTUN_LICENSE_NAME"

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

  helper_sha=$(sha256_file "$helper_out")
  dll_sha=$(sha256_file "$dll_out")
  lic_sha=$(sha256_file "$lic_out")
  is_sha256_hex "$helper_sha" && is_sha256_hex "$dll_sha" && is_sha256_hex "$lic_sha" || \
    die "failed to compute SHA-256 digests for Windows capture artifacts"

  prepare_stage_dir windows "$arch" "$out_dir" "$use_default_dir"
  install_owned_file "$helper_out" "$out_dir" "gorequest-tun-win.exe" 0755
  install_owned_file "$dll_out" "$out_dir" "wintun.dll" 0644
  install_owned_file "$lic_out" "$out_dir" "$WINTUN_LICENSE_NAME" 0644

  verify_pe32plus "$out_dir/gorequest-tun-win.exe" "$arch" 0
  verify_pe32plus "$out_dir/wintun.dll" "$arch" 1
  [ ! -L "$out_dir/$WINTUN_LICENSE_NAME" ] && [ -f "$out_dir/$WINTUN_LICENSE_NAME" ] && [ -s "$out_dir/$WINTUN_LICENSE_NAME" ] || \
    die "staged $WINTUN_LICENSE_NAME is missing or empty"

  tmp_manifest="$TMP_DIR/$MANIFEST_NAME"
  cat > "$tmp_manifest" <<EOF
format=$MANIFEST_FORMAT
platform=windows
arch=$arch
created_resources_dir=$CREATED_RESOURCES_DIR
created_target_dir=$CREATED_TARGET_DIR
file=$helper_sha:gorequest-tun-win.exe
file=$dll_sha:wintun.dll
file=$lic_sha:$WINTUN_LICENSE_NAME
EOF
  write_manifest "$out_dir" "$tmp_manifest"

  ROLLBACK_ACTIVE=0
  printf 'staged windows/%s capture components into %s\n' "$arch" "$out_dir"
}

clean_target_dir() {
  platform=$1
  arch=$2
  target_dir=$3
  use_default_dir=$4

  validate_target "$platform" "$arch"

  if [ "$use_default_dir" = "1" ]; then
    res_dir="$ROOT/resources"
    if [ -L "$res_dir" ]; then
      die "refusing to clean through symlink resources directory: $res_dir"
    fi
    if [ ! -e "$res_dir" ]; then
      return 0
    fi
    [ -d "$res_dir" ] || die "resources path is not a directory: $res_dir"
  fi

  if [ -L "$target_dir" ]; then
    die "refusing to clean through symlink target directory: $target_dir"
  fi
  if [ ! -e "$target_dir" ]; then
    return 0
  fi
  [ -d "$target_dir" ] || die "target path is not a directory: $target_dir"

  check_target_boundary "$platform" "$arch" "$target_dir" "$use_default_dir"

  manifest="$target_dir/$MANIFEST_NAME"
  if [ -L "$manifest" ]; then
    die "refusing symlink staging manifest: $manifest"
  fi
  if [ ! -e "$manifest" ]; then
    # Idempotent no-op: no GR53 ownership manifest means we must not delete anything here.
    return 0
  fi
  [ -f "$manifest" ] || die "staging manifest is not a regular file: $manifest"

  m_format=""
  m_platform=""
  m_arch=""
  m_created_res=""
  m_created_target=""
  m_entries=""

  while IFS= read -r line || [ -n "$line" ]; do
    line=$(printf '%s' "$line" | tr -d '\r')
    case "$line" in
      format=*)                m_format=${line#format=} ;;
      platform=*)              m_platform=${line#platform=} ;;
      arch=*)                  m_arch=${line#arch=} ;;
      created_resources_dir=*) m_created_res=${line#created_resources_dir=} ;;
      created_target_dir=*)    m_created_target=${line#created_target_dir=} ;;
      file=*)
        spec=${line#file=}
        sha=${spec%%:*}
        name=${spec#*:}
        [ "$sha:$name" = "$spec" ] || die "malformed file entry in $manifest"
        is_sha256_hex "$sha" || die "invalid SHA-256 in $manifest for $name"
        is_allowed_filename "$platform" "$name" || die "disallowed filename in $manifest: $name"
        m_entries="${m_entries:+$m_entries }$spec"
        ;;
      "") ;;
      *) die "unexpected line in $manifest: $line" ;;
    esac
  done < "$manifest"

  [ "$m_format" = "$MANIFEST_FORMAT" ] || die "unsupported manifest format in $manifest: '$m_format'"
  [ "$m_platform" = "$platform" ] && [ "$m_arch" = "$arch" ] || \
    die "manifest target '$m_platform/$m_arch' does not match '$platform/$arch' in $manifest"
  case "$m_created_res:$m_created_target" in
    0:0|0:1|1:0|1:1) ;;
    *) die "invalid directory ownership flags in $manifest" ;;
  esac
  [ -n "$m_entries" ] || die "staging manifest lists no files: $manifest"

  preserved=0
  old_ifs=$IFS
  IFS=' '
  set -f
  for spec in $m_entries; do
    sha=${spec%%:*}
    name=${spec#*:}
    p="$target_dir/$name"
    if [ -L "$p" ]; then
      printf 'gr53-stage-capture: warning: refusing to remove symlink %s\n' "$p" >&2
      preserved=1
      continue
    fi
    if [ ! -e "$p" ]; then
      # Already absent: idempotent.
      continue
    fi
    if [ ! -f "$p" ]; then
      printf 'gr53-stage-capture: warning: refusing to remove non-regular path %s\n' "$p" >&2
      preserved=1
      continue
    fi
    actual_sha=$(sha256_file "$p")
    if [ "$actual_sha" != "$sha" ]; then
      printf 'gr53-stage-capture: warning: preserving modified non-GR53 file %s (sha256 mismatch)\n' "$p" >&2
      preserved=1
      continue
    fi
    rm -f "$p"
  done
  set +f
  IFS=$old_ifs

  if [ "$preserved" != "0" ]; then
    die "clean preserved modified or non-owned path(s) in $target_dir; manifest kept at $manifest"
  fi

  rm -f "$manifest"
  if [ "$m_created_target" = "1" ]; then
    rmdir "$target_dir" 2>/dev/null || true
  fi
  if [ "$use_default_dir" = "1" ] && [ "$m_created_res" = "1" ]; then
    rmdir "$ROOT/resources" 2>/dev/null || true
  fi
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
      OUT_DIR=$(strip_trailing_slashes "$OUT_DIR")
      case "$OUT_DIR" in
        ""|"/"|"$ROOT"|"$CANONICAL_ROOT"|"."|"..")
          die "refusing unsafe --out-dir: $OUT_DIR"
          ;;
        "$ROOT/resources/$PLATFORM-$ARCH"|"$CANONICAL_ROOT/resources/$PLATFORM-$ARCH")
          OUT_DIR="$ROOT/resources/$PLATFORM-$ARCH"
          USE_DEFAULT_DIR=1
          ;;
        "resources/$PLATFORM-$ARCH"|"./resources/$PLATFORM-$ARCH")
          if [ "$(pwd -P)" = "$CANONICAL_ROOT" ]; then
            OUT_DIR="$ROOT/resources/$PLATFORM-$ARCH"
            USE_DEFAULT_DIR=1
          fi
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
    OUT_DIR=""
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
        --out-dir)
          [ $# -ge 2 ] || usage
          OUT_DIR=$2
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
      [ -z "$OUT_DIR" ] || usage
      clean_target_dir darwin arm64 "$ROOT/resources/darwin-arm64" 1
      clean_target_dir darwin amd64 "$ROOT/resources/darwin-amd64" 1
      clean_target_dir windows arm64 "$ROOT/resources/windows-arm64" 1
      clean_target_dir windows amd64 "$ROOT/resources/windows-amd64" 1
    else
      [ -n "$PLATFORM" ] && [ -n "$ARCH" ] || usage
      validate_target "$PLATFORM" "$ARCH"
      USE_DEFAULT_DIR=0
      if [ -z "$OUT_DIR" ]; then
        OUT_DIR="$ROOT/resources/$PLATFORM-$ARCH"
        USE_DEFAULT_DIR=1
      else
        OUT_DIR=$(strip_trailing_slashes "$OUT_DIR")
        case "$OUT_DIR" in
          ""|"/"|"$ROOT"|"$CANONICAL_ROOT"|"."|"..")
            die "refusing unsafe --out-dir: $OUT_DIR"
            ;;
          "$ROOT/resources/$PLATFORM-$ARCH"|"$CANONICAL_ROOT/resources/$PLATFORM-$ARCH"|"resources/$PLATFORM-$ARCH")
            OUT_DIR="$ROOT/resources/$PLATFORM-$ARCH"
            USE_DEFAULT_DIR=1
            ;;
        esac
      fi
      clean_target_dir "$PLATFORM" "$ARCH" "$OUT_DIR" "$USE_DEFAULT_DIR"
    fi
    ;;

  *)
    usage
    ;;
esac
