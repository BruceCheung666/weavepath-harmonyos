import type { Want } from '@kit.AbilityKit'
import type { Management } from './Management'
import type { Peer } from './Client'

// Explicit local Wants only. A caller may propose an action but can never
// supply a profile ID, key, server, session, command serial or approval.
const PREFIX = 'pub.cld.weavepath.action.'

export interface ExternalAction {
  action: string
  source: string
  node: string
  lan: boolean
  created: number
}

// The only value forwarded into AppStorage is our own short JSON record.
// Return a generic error for unknown actions in this namespace, never fall
// through to a shortcut or display untrusted fields from malformed inputs.
export function externalRequest(want: Want, now: number): string {
  if (!want.action?.startsWith(PREFIX)) {
    return ''
  }
  const action = want.action.substring(PREFIX.length)
  const name = want.parameters?.['exitNode']
  const lan = want.parameters?.['allowLanAccess']
  const bundle = want.parameters?.['ohos.aafwk.param.callerBundleName']
  const valid = !want.uri && !want.deviceId && !want.parameters?.['weavePage'] &&
    Object.keys(want.parameters || {}).every((k: string) => k === 'exitNode' || k === 'allowLanAccess' ||
      k.startsWith('ohos.') || k.startsWith('component.') || k === 'moduleName' ||
      k === 'isCallBySCB' || k === 'isShellCall') &&
    ((action === 'USE_EXIT_NODE' && (lan === undefined || typeof lan === 'boolean') &&
      (name === undefined || (typeof name === 'string' && name.length <= 255 && name.trim() === name &&
        !/[\x00-\x1f\x7f-\x9f\u200b-\u200f\u2028-\u202e\u2066-\u2069\ufeff]/.test(name))) &&
      (!!name || !lan)) || ((action === 'CONNECT_VPN' || action === 'DISCONNECT_VPN') &&
      name === undefined && lan === undefined))
  const req: ExternalAction = {
    action: valid ? action : '',
    source: typeof bundle === 'string' && /^[A-Za-z][A-Za-z0-9_.]{1,127}$/.test(bundle) ? bundle : '',
    node: valid && typeof name === 'string' ? name : '', lan: valid && lan === true, created: now
  }
  return JSON.stringify(req)
}

export interface ExternalState {
  admin: Management
  connected: boolean
  ready: boolean
  blocked: boolean
  session: string
  hosting: boolean
  exit: string
  auto: boolean
  lan: boolean
  peers: Peer[]
}

export interface ExternalReview {
  request: ExternalAction
  session: string
  before: string
  target: string
  title: string
  detail: string
  error: string
}

export function reviewExternal(req: ExternalAction, state: ExternalState, now: number): ExternalReview {
  const review: ExternalReview = {
    request: req, session: state.session, before: JSON.stringify([state.exit, state.auto, state.lan]),
    target: '', title: '外部应用请求', detail: '', error: ''
  }
  if (now < req.created || now - req.created > 60000) {
    review.error = '操作已过期，请在来源应用中重试。'
  } else if (state.blocked || state.admin.Invalid) {
    review.error = '当前无法处理外部操作，请稍后重试。'
  } else if (req.action === 'CONNECT_VPN') {
    review.title = '连接 VPN'
    review.detail = '使用本机当前的账号和网络设置连接。'
    if (state.connected) {
      review.error = 'VPN 已启动，无需重复连接。'
    }
  } else if (req.action === 'DISCONNECT_VPN') {
    review.title = '断开 VPN'
    review.detail = '设备将停止使用当前的 VPN，其他应用的网络连接也会受到影响。'
    if (state.admin.ForceEnabled) {
      review.error = '组织要求保持连接。'
    } else if (!state.ready || !state.session) {
      review.error = '当前没有可断开的就绪连接。'
    }
  } else if (req.action === 'USE_EXIT_NODE') {
    if (!state.ready || !state.session || state.hosting) {
      review.error = '请先连接 VPN，并确认本机未发布为出口节点。'
    } else if (state.admin.ExitNode || state.admin.HidePicker ||
      (req.node && typeof state.admin.LAN === 'boolean' && state.admin.LAN !== req.lan)) {
      review.error = '组织策略不允许此出口设置。'
    } else if (!req.node) {
      review.title = '停止使用出口节点'
      review.detail = '互联网流量将改用本地网络，VPN 保持连接。'
      if (!state.exit && !state.auto) {
        review.error = '当前没有使用出口节点。'
      }
    } else {
      // Android resolves by exact display name and rejects duplicates,
      // including collisions with peers that do not advertise an exit.
      const matches = state.peers.filter((p: Peer) => p.Name === req.node)
      const peer = matches[0]
      if (matches.length > 1) {
        review.error = '存在同名设备，请到网络页手动选择。'
      } else if (!peer?.ExitID || !peer.Online || peer.Expired) {
        review.error = '没有匹配的在线出口节点。'
      } else if (!state.auto && peer.ExitID === state.exit && req.lan === state.lan) {
        review.error = '已使用此出口和局域网设置。'
      } else {
        review.title = '使用出口节点'
        review.target = peer.ExitID
        review.detail = '互联网流量将经过 ' + peer.Name + '（' + (peer.IPv4 || peer.IPv6) + '）。' +
          (req.lan ? '允许直接访问当前局域网。' : '局域网流量也会经过该出口。')
      }
    }
  } else {
    review.error = '不支持此操作或参数无效。'
  }
  return review
}

// Re-resolve at confirmation. A renamed/replaced device, changed account or
// changed exit preference must never inherit the user's earlier approval.
export function stillValid(review: ExternalReview, state: ExternalState, now: number): boolean {
  if (review.error) {
    return false
  }
  const current = reviewExternal(review.request, state, now)
  return !current.error && current.session === review.session && current.before === review.before &&
    current.target === review.target && current.detail === review.detail
}
