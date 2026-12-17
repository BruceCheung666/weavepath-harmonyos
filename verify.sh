#!/bin/bash
# Run only on the explicitly selected device. The application is restarted.
set -euo pipefail
cd "$(dirname "$0")"
sdk=${DEVECO_SDK_HOME:-/Applications/DevEco-Studio.app/Contents/sdk}
hdc="$sdk/default/openharmony/toolchains/hdc"
target=${1:?Usage: ./verify.sh TARGET [signed|unsigned]}
kind=${2:-signed}
case "$kind" in signed|unsigned) ;; *) exit 2 ;; esac
bundle=dev.tailnet.harmonyprobe
device() { "$hdc" -t "$target" "$@"; }
device shell 'param get const.product.model; param get const.ohos.apiversion'
hap="entry/build/default/outputs/default/entry-default-$kind.hap"
shasum -a 256 "$hap"
device install -r "$hap" | tee /dev/stderr | grep 'install bundle successfully' >/dev/null
for pass in 1 2 3; do
  device shell "aa force-stop $bundle" >/dev/null
  launch=$(device shell "aa start -a EntryAbility -b $bundle")
  echo "$launch"
  grep -q 'start ability successfully' <<<"$launch" || exit 1
  found=""
  for attempt in {1..15}; do
    sleep 0.4
    pid=$(device shell "pidof $bundle" | tr -d '[:space:]')
    [[ "$pid" =~ ^[0-9]+$ ]] || continue
    log=$(device shell "hilog -x -T WeavePath -P $pid")
    [[ "$log" == *"CORE_PROBE PASS wgengine ipnlocal node_box"* ]] || continue
    [[ "$log" == *"FD_PROBE PASS socketpair"* ]] || continue
    found=$(echo "$log" | grep -F 'GO_PROBE PASS calls=100 result=100.64.0.0/11,fd7a:115c:a1e0::/48' | tail -1 || true)
    [[ -n "$found" ]] && break
  done
  if [[ -z "$found" ]]; then
    echo "No passing result for launch $pass" >&2
    exit 1
  fi
  echo "$log" | grep -E '(FD|CORE|GO)_PROBE PASS' 
  sleep 1
  [[ "$(device shell "pidof $bundle" | tr -d '[:space:]')" == "$pid" ]]
done
