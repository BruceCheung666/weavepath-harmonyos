import { allApps, AppPolicy, policyIssue } from './AppPolicy'
import { server } from './Login'
import { Want } from '@kit.AbilityKit'
import { connection } from '@kit.NetworkKit'
import { fileIo as fs } from '@kit.CoreFileKit'
import { util } from '@kit.ArkTS'
import { certificateManager as cm } from '@kit.DeviceCertificateKit'
import { BusinessError } from '@kit.BasicServicesKit'
import { BUNDLE_NAME, DEBUG } from 'BuildProfile'

export const LOG_TAG = 'WeavePath'
export const APP = BUNDLE_NAME
export const VPN: Want = { bundleName: APP, abilityName: 'ProbeVpn' }

export interface Options {
  AcceptDNS: boolean
  AcceptRoutes: boolean
}

// The preference contains no certificates or paths. Obtain fresh read-only
// store locations from the system only after the user has opted in.
export function loadUserCAs(dir: string): boolean {
  try {
    return fs.readTextSync(dir + '/user-ca') === 'enabled'
  } catch (e) {}
  return false
}

export function userCADirs(): string[] {
  try {
    const current = cm.getCertificateStorePath({ certType: cm.CertType.CA_CERT_USER,
      certScope: cm.CertScope.CURRENT_USER })
    const global = cm.getCertificateStorePath({ certType: cm.CertType.CA_CERT_USER,
      certScope: cm.CertScope.GLOBAL_USER })
    if (/^\/data\/certificates\/user_cacerts\/(0|[1-9][0-9]{0,9})$/.test(current) &&
      global === '/data/certificates/user_cacerts/0') {
      return [current, global]
    }
  } catch (e) {}
  throw new Error('无法获取用户 CA 目录，请检查系统设置或关闭用户 CA 信任')
}

export function saveUserCAs(dir: string, enabled: boolean): void {
  if (enabled) {
    userCADirs()
  }
  writeFile(dir + '/user-ca', enabled ? 'enabled' : 'disabled')
  if (loadUserCAs(dir) !== enabled) {
    throw new Error('无法保存用户 CA 设置')
  }
}

// Installed application identifiers stay in this private file. They are
// never part of the Go networking options or sent to the control server.
export function loadPolicy(dir: string): AppPolicy {
  try {
    const path = dir + '/app-policy'
    if (!fs.accessSync(path)) {
      return allApps()
    }
    const policy = JSON.parse(fs.readTextSync(path)) as AppPolicy
    if (!policyIssue(policy)) {
      return { Mode: policy.Mode, Bundles: policy.Bundles }
    }
  } catch (e) {}
  return { Mode: 'invalid', Bundles: [] }
}

export function savePolicy(dir: string, policy: AppPolicy): void {
  const issue = policyIssue(policy)
  if (issue) {
    throw new Error(issue)
  }
  writeFile(dir + '/app-policy', JSON.stringify(policy))
}

export interface ExitRequest {
  Session: string
  Serial: number
  ID: string
  AllowLAN: boolean
  Auto?: boolean
  Serve?: boolean
  Use?: boolean
}

export interface DeviceAction {
  Session: string
  Serial: number
  Action: string
  ID: string
  Enabled: boolean
  Value: string
  Old?: string
  Token?: string
  Size?: number
  Options?: Options
  AppPolicy?: AppPolicy
}

export function requestAction(dir: string, req: DeviceAction): void {
  writeFile(dir + '/device-action', JSON.stringify(req))
}

export function takeAction(dir: string): DeviceAction | undefined {
  try {
    const req = JSON.parse(consume(dir + '/device-action')) as DeviceAction
    if (req && typeof req.Session === 'string' && req.Session && Number.isSafeInteger(req.Serial) &&
      req.Serial > 0 && typeof req.ID === 'string' && typeof req.Enabled === 'boolean' &&
      typeof req.Value === 'string' && req.Value.length <= 256 &&
      (req.Old === undefined || (typeof req.Old === 'string' && req.Old.length <= 64)) &&
      (req.Token === undefined || (typeof req.Token === 'string' && (!req.Token || /^[a-f0-9]{32}$/.test(req.Token)))) &&
      (req.Size === undefined || (Number.isSafeInteger(req.Size) && req.Size >= 0)) &&
      ['ping', 'stop-ping', 'favorite', 'rename', 'shields', 'publish-route', 'withdraw-route', 'lock-status',
        'send-file', 'save-file', 'delete-file', 'cancel-file', 'read-inbox', 'downloads', 'diagnostics',
        'bug-report', 'network-options'].includes(req.Action)) {
      if (req.Action === 'network-options') {
        if (typeof req.Options?.AcceptDNS !== 'boolean' || typeof req.Options?.AcceptRoutes !== 'boolean' ||
          !req.AppPolicy || req.ID || req.Enabled || req.Value || req.Old || req.Size || req.Token) {
          return undefined
        }
      } else if (req.Options !== undefined || req.AppPolicy !== undefined) {
        return undefined
      }
      return req
    }
  } catch (e) {}
  return undefined
}

export interface Account {
  ID: string
  Login: string
  Tailnet: string
  Control?: string
}

export interface Accounts {
  Current: string
  Profiles?: Account[]
  Serial: number
  Error: string
}

export interface AccountRequest {
  Session: string
  Serial: number
  From: string
  Action: string
  ID: string
  Control?: string
  Sealed?: string
}

export function requestAccount(dir: string, req: AccountRequest): void {
  writeFile(dir + '/account-request', JSON.stringify(req))
}

export function takeAccount(dir: string): AccountRequest | undefined {
  try {
    const req = JSON.parse(consume(dir + '/account-request')) as AccountRequest
    if (req && typeof req.Session === 'string' && req.Session && Number.isSafeInteger(req.Serial) &&
      req.Serial > 0 && typeof req.From === 'string' && typeof req.ID === 'string' &&
      (req.Control === undefined || (req.Action === 'add' && typeof req.Control === 'string' &&
        (!req.Control || req.Control === server(req.Control)))) &&
      (req.Sealed === undefined || (req.Action === 'add' && typeof req.Sealed === 'string' &&
        /^[a-zA-Z0-9_-]{64,4096}$/.test(req.Sealed))) &&
      ['switch', 'remove', 'add', 'logout', 'reauth'].includes(req.Action)) {
      return req
    }
  } catch (e) {}
  return undefined
}

// The extension and UI have distinct processes. Only a single command is
// outstanding at a time. The active Go client verifies session and serial.
export function requestExit(dir: string, req: ExitRequest): void {
  writeFile(dir + '/exit-request', JSON.stringify(req))
}

export function takeExit(dir: string): ExitRequest | undefined {
  try {
    const req = JSON.parse(consume(dir + '/exit-request')) as ExitRequest
    if (!req || typeof req.Session !== 'string' || !req.Session || !Number.isSafeInteger(req.Serial) ||
      req.Serial <= 0 || typeof req.ID !== 'string' || typeof req.AllowLAN !== 'boolean' ||
      (req.Auto !== undefined && (typeof req.Auto !== 'boolean' || (req.Auto && (req.Serve !== undefined || !!req.ID)))) ||
      (req.Use !== undefined && (typeof req.Use !== 'boolean' || req.Serve !== undefined || (!req.Auto && !req.ID))) ||
      (req.Serve !== undefined && (typeof req.Serve !== 'boolean' || req.ID !== '' || req.AllowLAN))) {
      return undefined
    }
    return req
  } catch (e) {
    // A malformed or stale command must never tear down an active VPN.
    return undefined
  }
}

// Rename before reading so a newly posted command cannot be deleted in finally.
export function consume(path: string): string {
  try {
    if (!fs.accessSync(path)) {
      return 'null'
    }
    const pending = path + '.reading'
    fs.renameSync(path, pending)
    try {
      return fs.readTextSync(pending)
    } finally {
      fs.unlinkSync(pending)
    }
  } catch (e) {
    return 'null'
  }
}

export interface Recovery {
  enabled: boolean
  wanted: boolean
}

export interface Alerts {
  status: boolean
  health: boolean
  files: boolean
  expiry: boolean
}

export function loadAlerts(dir: string): Alerts {
  try {
    const raw = JSON.parse(fs.readTextSync(dir + '/alerts')) as Alerts
    return { status: raw.status === true, health: raw.health === true,
      files: raw.files === true, expiry: raw.expiry === true }
  } catch (e) {
    return { status: false, health: false, files: false, expiry: false }
  }
}

export function saveAlerts(dir: string, value: Alerts): void {
  writeFile(dir + '/alerts', JSON.stringify(value))
}

export interface ExpiryReminder {
  time: number
  mode: string
  window?: number
  quota?: boolean
}

export function loadExpiry(dir: string): ExpiryReminder {
  try {
    const raw = JSON.parse(fs.readTextSync(dir + '/key-reminder')) as ExpiryReminder
    if (Number.isSafeInteger(raw.time) && raw.time > 0 && ['scheduled', 'sent', 'connected'].includes(raw.mode)) {
      return raw
    }
  } catch (e) {}
  return { time: 0, mode: '' }
}

export function saveExpiry(dir: string, value: ExpiryReminder): void {
  writeFile(dir + '/key-reminder', JSON.stringify(value))
}

export function loadRecovery(dir: string): Recovery {
  try {
    const value = JSON.parse(fs.readTextSync(dir + '/launch-recovery')) as Recovery
    return { enabled: value.enabled === true, wanted: value.enabled === true && value.wanted === true }
  } catch (e) {
    return { enabled: false, wanted: false }
  }
}

export function saveRecovery(dir: string, enabled: boolean, wanted: boolean): void {
  const value: Recovery = { enabled: enabled, wanted: enabled && wanted }
  writeFile(dir + '/launch-recovery', JSON.stringify(value))
}

export function directShortcuts(dir: string): boolean {
  try {
    return fs.readTextSync(dir + '/launcher-shortcuts') === 'direct'
  } catch (e) {}
  return false
}

export function saveShortcuts(dir: string, enabled: boolean): void {
  writeFile(dir + '/launcher-shortcuts', enabled ? 'direct' : 'confirm')
}

export function showIntro(dir: string): boolean {
  try {
    return !fs.accessSync(dir + '/intro-complete') && !fs.accessSync(dir + '/node/client.state')
  } catch (e) {
    return false
  }
}

export function finishIntro(dir: string): void {
  writeFile(dir + '/intro-complete', '1')
}

export function loadOptions(dir: string): Options {
  try {
    const path = dir + '/network-options'
    if (!fs.accessSync(path)) {
      return { AcceptDNS: true, AcceptRoutes: true }
    }
    const saved = JSON.parse(fs.readTextSync(path)) as Options
    return { AcceptDNS: saved.AcceptDNS === true, AcceptRoutes: saved.AcceptRoutes === true }
  } catch (e) {
    // A malformed preference must not silently opt a device into DNS or routes.
    return { AcceptDNS: false, AcceptRoutes: false }
  }
}

export function saveOptions(dir: string, value: Options): void {
  writeFile(dir + '/network-options', JSON.stringify(value))
}

export async function vpnActive(): Promise<boolean> {
  try {
    const nets = await connection.getAllNets()
    for (let net of nets) {
      const caps = await connection.getNetCapabilities(net)
      if (caps.bearerTypes.includes(connection.NetBearType.BEARER_VPN)) {
        return true
      }
    }
    return false
  } catch (e) {
    throw new Error('无法确认现有 VPN 状态 ' + (e as BusinessError).code)
  }
}

// Only the UI writes connection requests. Give every extension invocation
// its own report file: a heartbeat already in progress must never replace a
// STOP, or be mistaken for the first frame of a later connection.
function reportPath(dir: string, request: string): string {
  if (!/^(CONNECT|CHOOSE_LOGIN|PROBE):[0-9a-f]{32}$/.test(request)) {
    return ''
  }
  return dir + '/tun-report.' + request.slice(-32)
}

function removeReport(path: string): void {
  if (path) {
    try {
      fs.unlinkSync(path)
    } catch (ignored) {}
    try {
      fs.unlinkSync(path + '.tmp')
    } catch (ignored) {}
  }
}

export function update(dir: string, value: string): void {
  const path = dir + '/tun-state'
  let previous = ''
  try {
    previous = reportPath(dir, fs.readTextSync(path))
  } catch (ignored) {}
  const command = DEBUG && value === 'RUNNING 等待系统授权' ? 'PROBE' : value
  if (command === 'CONNECT' || command === 'CHOOSE_LOGIN' || (DEBUG && command === 'PROBE')) {
    value = command + ':' + util.generateRandomUUID(true).replace(/-/g, '').toLowerCase()
  }
  writeFile(path, value)
  removeReport(previous)
}

// Bind once, before the extension starts any asynchronous work. Never read
// a later attempt's identifier to decide where this client can publish.
export class VpnRequest {
  private dir: string
  private request: string
  private path: string

  constructor(dir: string) {
    this.dir = dir
    this.request = fs.readTextSync(dir + '/tun-state')
    this.path = reportPath(dir, this.request)
  }

  current(): boolean {
    try {
      return !!this.path && fs.readTextSync(this.dir + '/tun-state') === this.request
    } catch (e) {
      return false
    }
  }

  read(): string {
    if (!this.path) {
      return this.request
    }
    try {
      if (fs.accessSync(this.path)) {
        return fs.readTextSync(this.path)
      }
    } catch (e) {
      throw new Error('无法读取 VPN 快照 ' + (e as BusinessError).code)
    }
    const action = this.request.split(':')[0]
    return DEBUG && action === 'PROBE' ? 'RUNNING 等待系统授权' : action
  }

  publish(value: string): boolean {
    if (!this.current()) {
      return false
    }
    try {
      writeFile(this.path, value)
    } catch (e) {
      // STOP can retire a staging file between close and rename.
      if (!this.current()) {
        removeReport(this.path)
        return false
      }
      throw new Error((e as Error).message)
    }
    if (!this.current()) {
      removeReport(this.path)
      return false
    }
    return true
  }
}

function writeFile(path: string, value: string): void {
  try {
    const f = fs.openSync(path + '.tmp', fs.OpenMode.WRITE_ONLY | fs.OpenMode.CREATE | fs.OpenMode.TRUNC)
    try {
      fs.writeSync(f.fd, value)
    } finally {
      fs.closeSync(f)
    }
    fs.renameSync(path + '.tmp', path)
  } catch (e) {
    throw new Error('无法写入 VPN 状态 ' + (e as BusinessError).code)
  }
}

export function read(dir: string): string {
  try {
    return new VpnRequest(dir).read()
  } catch (e) {
    throw new Error('无法读取 VPN 状态 ' + (e as BusinessError).code)
  }
}
