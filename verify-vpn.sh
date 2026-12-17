#!/bin/bash
# Observe only new self-test events. Never grant VPN permission or change settings.
set -euo pipefail
cd "$(dirname "$0")"
sdk=${DEVECO_SDK_HOME:-/Applications/DevEco-Studio.app/Contents/sdk}
hdc="$sdk/default/openharmony/toolchains/hdc"
target=${1:?Usage: ./verify-vpn.sh TARGET}
device() { "$hdc" -t "$target" "$@"; }
device shell 'param get const.product.model; param get const.ohos.apiversion'
log=$(mktemp)
trap 'rm -f "$log"' EXIT
results() {
  device shell 'hilog -x -T WeavePath' | grep -E 'WeavePath: VPN_(PROBE|UI) ' || true
}
results >"$log"
launch=$(device shell 'aa start -a EntryAbility -b dev.tailnet.harmonyprobe')
echo "$launch"
grep -q 'start ability successfully' <<<"$launch" || exit 1
echo '请先断开当前 VPN，在「设置」页展开「网络诊断」，点击「启动 VPN 自测」并按系统提示授权。'
for attempt in {1..90}; do
  sleep 1
  lines=$(results | grep -Fvx -f "$log" || true)
  [[ -n "$lines" ]] || continue
  echo "$lines"
  echo "$lines" >>"$log"
  if grep -Eq 'VPN_PROBE PASS tun_read=[1-9][0-9]* tun_write=[1-9][0-9]* udp_echo=16 protect=ok released' <<<"$lines"; then
    exit 0
  fi
  if grep -Eq 'VPN_PROBE (FAIL|PASS)|VPN_UI ' <<<"$lines"; then
    exit 1
  fi
done
echo '没有收到新的 VPN 往返成功记录。' >&2
exit 1
