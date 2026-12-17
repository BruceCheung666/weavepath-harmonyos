#!/bin/bash
set -euo pipefail
# Go matches overlay paths literally. Use the same physical path as pathlib.resolve().
cd -P "$(dirname "$0")"
studio="${DEVECO_HOME:-/Applications/DevEco-Studio.app/Contents}"
export DEVECO_SDK_HOME="${DEVECO_SDK_HOME:-$studio/sdk}"
export JAVA_HOME="${DEVECO_JAVA_HOME:-$studio/jbr/Contents/Home}"
export PATH="$studio/tools/node/bin:$studio/tools/ohpm/bin:$studio/tools/hvigor/bin:$JAVA_HOME/bin:$PATH"
export OHOS_NATIVE_HOME="${OHOS_NATIVE_HOME:-$DEVECO_SDK_HOME/default/openharmony/native}"
export GOTOOLCHAIN=go1.27.5
usage() {
  echo "Usage: ./build.sh [--release [--signed] | --prepare-signing | --device-lab PORT]" >&2
  echo "       ./build.sh --verify-release [--signed] [--expected-sha256 HEX]" >&2
  exit 2
}

strict=''
lab=false
case "${1:-}" in
  '') [[ $# == 0 ]] || usage ;;
  --prepare-signing)
    [[ $# == 1 ]] || usage
    exec python3 -B scripts/release_key.py
    ;;
  --release)
    if [[ $# == 2 && $2 == --signed ]]; then
      strict=--signed
    elif [[ $# != 1 ]]; then
      usage
    fi
    set -- --release
    python3 -B scripts/release.py check ${strict:+"$strict"}
    python3 -B -m unittest discover -s tests -p 'test_*.py'
    ;;
  --verify-release) ;; # Wait for any active build before inspecting the candidate.
  --device-lab)
    [[ $# == 2 && $2 =~ ^[1-9][0-9]{3,4}$ && $2 -ge 1024 && $2 -le 65535 ]] || usage
    lab=true
    ;;
  *) usage ;;
esac

# The Go overlays and Hvigor library staging area are shared by all builds.
mkdir -p probe/out
exec 9>probe/out/build.lock
python3 -c 'import fcntl; fcntl.flock(9, fcntl.LOCK_EX)'
if [[ ${1:-} == --verify-release ]]; then
  shift
  exec python3 -B scripts/release.py verify "$@"
fi
node --test tests/vpn-client.cjs
(
  cd probe
  python3 -B ohos/dns_overlay.py
  go test -mod=readonly -tags=harmony_dns,ts_omit_netlog -overlay=out/dns-overlay.json ./... github.com/tailscale/tailscale-android/libtailscale/ranges_calc
  go test -mod=readonly -tags=harmony_dns,ts_omit_netlog -overlay=out/dns-overlay.json -run '^TestHarmony' tailscale.com/feature/taildrop
  if [[ ${1:-} == --release ]]; then
    go test -mod=readonly -tags=harmony_dns,ts_omit_netlog,harmony_release -overlay=out/dns-overlay.json .
  fi
  ./build.sh "$@"
)
cp probe/bridge/index.d.ts entry/src/main/cpp/types/librouteprobe/
ohpm install
if [[ ${1:-} == --release ]]; then
  hvigorw --mode project -p product=apptest -p buildMode=release assembleApp --no-daemon
  python3 -B scripts/release.py package ${strict:+"$strict"}
  exit 0
fi
hvigorw --mode module -p module=entry@default -p product=default -p buildMode=debug -p deviceLab="$lab" assembleHap --no-daemon
if [[ $lab == true ]]; then
  mv entry/build/default/outputs/default/entry-default-signed.hap probe/out/device-lab-signed.hap
  mv entry/build/default/outputs/default/entry-default-unsigned.hap probe/out/device-lab-unsigned.hap
fi
