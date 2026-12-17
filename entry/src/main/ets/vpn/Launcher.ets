import { AbilityConstant, Want } from '@kit.AbilityKit'
import { DEBUG } from 'BuildProfile'

// Mirror Android's navigate paths under our own product-specific scheme.
// A link cannot request an action or change a preference. Do not retain the
// URI in state, logs or navigation history.
export function navigationLink(uri: string, debug: boolean): string {
  const prefix = (debug ? 'weavepathlab' : 'weavepath') + '://navigate/'
  if (!uri.startsWith(prefix) || uri.length > 1024 || /[?#\\\u0000-\u0020\u007f]/.test(uri)) {
    return ''
  }
  const parts = uri.substring(prefix.length).replace(/\/$/, '').split('/')
  for (let i = 0; i < parts.length; i++) {
    try {
      const value = decodeURIComponent(parts[i])
      if (!value || value.trim() !== value || value.length > 255 || value === '.' || value === '..' ||
        /[/:\\?#%\u0000-\u001f\u007f-\u009f\u200b-\u200f\u2028-\u202e\u2066-\u2069\ufeff]/.test(value)) {
        return ''
      }
      parts[i] = value
    } catch (e) {
      return ''
    }
  }
  if (parts[0] === 'settings') {
    return 'settings'
  }
  if (parts[0] !== 'main') {
    return ''
  }
  if (parts[1] === 'devices' && parts.length <= 3) {
    return parts.length === 3 ? 'device/' + parts[2] : 'devices'
  }
  if (parts[1] === 'exit-nodes' && (parts.length <= 3 || (parts[2] === 'location' && parts.length === 4))) {
    return 'exit'
  }
  return parts[1] === 'files' && parts.length === 2 ? 'files' : ''
}

// HarmonyOS 6.0.2's SceneBoard does not always set launchReasonMessage
// on a warm shortcut launch. The framework overwrites callerBundleName
// with the actual origin. Do not trust lookalike application parameters.
function systemDesktop(want: Want, launch: AbilityConstant.LaunchParam): boolean {
  return !want.deviceId && !want.uri && !launch.launchReasonMessage &&
    launch.launchReason === AbilityConstant.LaunchReason.START_ABILITY &&
    want.parameters?.['ohos.aafwk.param.callerBundleName'] === 'com.ohos.sceneboard'
}

export function launcherStart(want: Want, launch: AbilityConstant.LaunchParam): boolean {
  return systemDesktop(want, launch) && !want.parameters?.['weavePage'] &&
    (!want.action || want.action === 'ohos.want.action.home')
}

// The extra "desktop/" marker is private to this UI process.
export function launcherRoute(want: Want, launch: AbilityConstant.LaunchParam): string {
  if (want.action === 'ohos.want.action.viewData') {
    return !want.deviceId && typeof want.uri === 'string' ? navigationLink(want.uri, DEBUG) : ''
  }
  const page = want.parameters?.['weavePage']
  // A notification or widget can only present the in-app confirmation.
  // Even a trusted launcher cannot turn these into one-tap shortcuts.
  if ((page === 'reviewConnect' || page === 'reviewDisconnect') &&
    !want.deviceId && !want.uri && want.action !== 'ohos.want.action.sendData') {
    return page === 'reviewConnect' ? 'connect' : 'disconnect'
  }
  if (typeof page !== 'string' || !['devices', 'network', 'files', 'inbox', 'settings', 'connect',
    'disconnect', 'exit'].includes(page) || want.action === 'ohos.want.action.sendData') {
    return ''
  }
  if ((page === 'connect' || page === 'disconnect') && !want.uri && !want.deviceId &&
    (launch.launchReasonMessage === AbilityConstant.REASON_MESSAGE_DESKTOP_SHORTCUT ||
      systemDesktop(want, launch))) {
    return 'desktop/' + page
  }
  return page
}

export interface ShortcutState {
  allowed: boolean
  connected: boolean
  ready: boolean
  blocked: boolean
  enforced: boolean
}

// Actions are idempotent. A stale “connect” must never disconnect a session
// that was established while the command was in flight (and vice versa).
export function directAction(route: string, s: ShortcutState): string {
  if (!s.allowed || s.blocked) {
    return ''
  }
  if (route === 'desktop/connect' && !s.connected && !s.ready) {
    return 'connect'
  }
  if (route === 'desktop/disconnect' && s.connected && s.ready && !s.enforced) {
    return 'disconnect'
  }
  return ''
}
