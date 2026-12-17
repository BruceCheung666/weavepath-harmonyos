#!/bin/sh
set -eu
# Go matches overlay paths literally. Use the same physical path as pathlib.resolve().
cd -P "$(dirname "$0")"
sdk=${OHOS_NATIVE_HOME:-/Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/native}
export CC="$sdk/llvm/bin/clang --target=aarch64-linux-ohos --sysroot=$sdk/sysroot"
export GOOS=linux GOARCH=arm64 CGO_ENABLED=1
mkdir -p out
export GOTOOLCHAIN=go1.27.5
goroot=$(go env GOROOT)
# The downloaded Go toolchain is itself under GOMODCACHE. Keep the
# runtime overlay outside the module path used for dependency resolution.
cache=$(go env GOMODCACHE)
if [ ! -L out/cache-link ]; then ln -s "$cache" out/cache-link; fi
test "$(readlink out/cache-link)" = "$cache"
export PATH="$goroot/bin:$PATH" GOTOOLCHAIN=local GOMODCACHE="$PWD/out/cache-link"
# Flow logging is deliberately excluded. Only a time-limited, explicitly
# enabled diagnostics session can invoke the stateless Go logtail uploader.
tags=ohos,netcgo,ts_omit_netlog
dest=out
ldflags="-extldflags=-Wl,-soname,libprobe.so,-z,relro,-z,now"
cflags=""
case "${1:-}" in
  --release)
    [ "$#" -eq 1 ] || { echo "Release cannot include lab options" >&2; exit 2; }
    shift
    dest=out/release
    mkdir -p "$dest"
    tags="$tags,harmony_release"
    ldflags="-s -w $ldflags"
    cflags="-DHARMONY_RELEASE -O2 -s"
    ;;
  --device-lab)
    tags="$tags,harmony_lab"
    dest=out/device-lab
    mkdir -p "$dest"
    ;;
  --emulator-qa)
    [ "$#" -eq 2 ] || exit 2
    tags="$tags,harmony_emulator"
    dest=out/emulator-core
    mkdir -p "$dest"
    ;;
esac
python3 -B ohos/overlay.py "$(go env GOROOT)" "$@"
go build -mod=readonly -trimpath -buildvcs=false -tags="$tags" -overlay=out/overlay.json -buildmode=c-shared \
  -ldflags="$ldflags" -o "$dest/libprobe.so" .
if [ "$dest" = out/release ]; then
  go list -mod=readonly -deps -tags="$tags" -overlay=out/overlay.json \
    -f '{{if and .Module (not .Module.Main)}}{{.Module.Path}}|{{.Module.Dir}}|{{.Dir}}{{end}}' . > "$dest/modules.txt"
  python3 -B ../scripts/notices.py "$goroot" "$dest/modules.txt"
fi
"$sdk/llvm/bin/llvm-readelf" -d "$dest/libprobe.so" | grep NEEDED
"$sdk/llvm/bin/llvm-nm" -D "$dest/libprobe.so" > "$dest/symbols.txt"
grep ' T ClientStart$' "$dest/symbols.txt"
if [ "$dest" != out/release ]; then
  grep ' T HarmonyRoutes$' "$dest/symbols.txt"
elif grep ' T Harmony' "$dest/symbols.txt"; then
  echo "Diagnostic entry point in Release" >&2
  exit 1
fi
"$sdk/llvm/bin/clang" --target=aarch64-linux-ohos --sysroot="$sdk/sysroot" \
  -shared -fPIC $cflags -Wl,-z,defs,-z,relro,-z,now -I"$dest" bridge/entry.c \
  -L"$dest" -lprobe -lace_napi.z -o "$dest/librouteprobe.so"
"$sdk/llvm/bin/llvm-readelf" -d "$dest/librouteprobe.so" | grep NEEDED
"$sdk/llvm/bin/llvm-readelf" -r "$dest/libprobe.so" > "$dest/relocations.txt"
grep R_AARCH64_TLSDESC "$dest/relocations.txt"
if grep -q R_AARCH64_TLS_TPREL "$dest/relocations.txt"; then
  echo "Incompatible initial-exec TLS relocation" >&2
  exit 1
fi
