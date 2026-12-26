#!/bin/sh
# Build a separate readonly DWG-to-DXF CLI; never link it into the Aide binary.
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
destination=${1:-/opt/aide/dwg}
metadata=${2:-docker/libredwg/source.json}
metadata=$(python3 -c 'import os,sys;print(os.path.abspath(sys.argv[1]))' "$metadata")
cache=${AIDE_DWG_SOURCE_CACHE:-/root/.cache/aide/libredwg}
version=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["version"])' "$metadata")
url=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["url"])' "$metadata")
digest=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["sha256"])' "$metadata")
china_url="https://mirrors.tuna.tsinghua.edu.cn/gnu/${url#https://ftp.gnu.org/gnu/}"
source_mode=${AIDE_GNU_SOURCE:-${AIDE_APT_SOURCE:-standard}}
mkdir -p "$cache" "$destination/bin" "$destination/source"
archive="$cache/libredwg-$version.tar.xz"
download_archive() {
  download_url=$1
  curl -fSL --proto "=https" --proto-redir "=https" --connect-timeout 8 --speed-limit 1 --speed-time 16 --max-time 180 \
    "$download_url" -o "$archive.partial" || return $?
  printf '%s  %s\n' "$digest" "$archive.partial" | sha256sum -c -
}
if ! printf '%s  %s\n' "$digest" "$archive" | sha256sum -c - >/dev/null 2>&1; then
  if [ "$source_mode" = "china" ]; then
    echo "[Aide] China build source selected; downloading LibreDWG from the TUNA GNU mirror first." >&2
    if download_archive "$china_url"; then
      :
    else
      china_result=$?
      if [ "${AIDE_CN_SOURCE_FALLBACK:-1}" != "0" ]; then
        echo '[Aide] TUNA GNU mirror download failed; trying the official GNU source.' >&2
        download_archive "$url"
      else
        exit "$china_result"
      fi
    fi
  elif download_archive "$url"; then
    :
  else
    result=$?
    case "$result:${AIDE_CN_SOURCE_FALLBACK:-1}:$url" in
      1:1:https://ftp.gnu.org/gnu/*|5:1:https://ftp.gnu.org/gnu/*|6:1:https://ftp.gnu.org/gnu/*|7:1:https://ftp.gnu.org/gnu/*|18:1:https://ftp.gnu.org/gnu/*|22:1:https://ftp.gnu.org/gnu/*|28:1:https://ftp.gnu.org/gnu/*|35:1:https://ftp.gnu.org/gnu/*|52:1:https://ftp.gnu.org/gnu/*|56:1:https://ftp.gnu.org/gnu/*)
        echo '[Aide] GNU source download failed; matching the same archive in the mainland TUNA GNU mirror.' >&2
        download_archive "$china_url"
        ;;
      *) exit "$result" ;;
    esac
  fi
  mv "$archive.partial" "$archive"
fi
build=$(mktemp -d /tmp/aide-libredwg-build.XXXXXX)
trap 'rm -rf "$build"' EXIT HUP INT TERM
tar -xf "$archive" -C "$build"
cd "$build/libredwg-$version"
# Verify and apply the exact corresponding-source patches before compilation.
python3 - "$metadata" "$destination/source" <<'PY_PATCH'
import hashlib, json, pathlib, shutil, subprocess, sys
metadata = pathlib.Path(sys.argv[1])
for patch in json.loads(metadata.read_text()).get("patches", []):
    name = patch["file"]
    if pathlib.Path(name).name != name:
        raise SystemExit("invalid source patch name")
    source = metadata.parent / name
    if hashlib.sha256(source.read_bytes()).hexdigest() != patch["sha256"]:
        raise SystemExit("source patch digest mismatch")
    subprocess.run(["git", "apply", "--check", str(source)], check=True)
    subprocess.run(["git", "apply", str(source)], check=True)
    shutil.copyfile(source, pathlib.Path(sys.argv[2]) / name)
PY_PATCH
CFLAGS='-O1 -g0' ./configure --disable-shared --enable-static --disable-write \
  --disable-json --disable-bindings --disable-python --disable-docs --disable-dependency-tracking
make -C src -j2
make -C programs -j2 dwg2dxf
python3 "$script_dir/test_libredwg_strings.py" "$PWD"
cp "$script_dir/test_libredwg_strings.py" "$destination/"
install -m 0755 programs/dwg2dxf "$destination/bin/dwg2dxf"
strip "$destination/bin/dwg2dxf"
cp COPYING AUTHORS "$destination/"
cp "$archive" "$destination/source/"
printf '%s  libredwg-%s.tar.xz\n' "$digest" "$version" > "$destination/source/SHA256SUMS"
"$destination/bin/dwg2dxf" --version
