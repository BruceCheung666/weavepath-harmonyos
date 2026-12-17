import { deviceInfo } from '@kit.BasicServicesKit'
import { vpnExtension } from '@kit.NetworkKit'

// A start may already have returned, even though the OS is still deciding
// whether to launch the extension. A stop in that window may legitimately fail.
export const START_TIMEOUT = '系统未确认 VPN 启动，请检查授权后重试'

export async function stopMessage(reason: string, activeVPN: () => Promise<boolean>): Promise<string> {
  try {
    if (!await activeVPN()) {
      return reason || '未连接'
    }
  } catch (e) {}
  return (reason ? reason + '。' : '') + '请检查系统 VPN 状态'
}

// The API 26 native observer must outlive individual permission requests.
// On PCE-W30 releasing the wrapper after offAuthorizationResult led to a
// VpnObserverInstance::GetEventManager crash in ArkFinalizersPack during
// idle GC. Keep ONE wrapper strongly reachable for the whole UI process.
// Unregister its callback promptly, without retaining the old page or VPN.
let processObserver: vpnExtension.VpnObserver | undefined = undefined
let active: ((allowed: boolean) => void) | undefined = undefined

function unsubscribe(callback?: (allowed: boolean) => void): void {
  if (callback && callback === active) {
    active = undefined
    try {
      processObserver?.offAuthorizationResult(callback)
    } catch (e) {}
  }
}

export class VPNAuthorization {
  private subscription?: (allowed: boolean) => void

  clear(): void {
    unsubscribe(this.subscription)
    this.subscription = undefined
  }

  observe(refused: () => void): void {
    this.clear()
    if (deviceInfo.sdkApiVersion < 26) {
      return
    }
    try {
      if (!processObserver) {
        processObserver = vpnExtension.createVpnObserver()
      }
      unsubscribe(active)
      const result = (allowed: boolean): void => {
        if (active !== result || this.subscription !== result) {
          return
        }
        this.clear()
        if (!allowed) {
          refused()
        }
      }
      this.subscription = result
      active = result
      processObserver.onAuthorizationResult(result)
    } catch (e) {
      // Previously granted starts have no result. A live extension
      // snapshot is authoritative even when the observer is unavailable.
      this.clear()
    }
  }
}
