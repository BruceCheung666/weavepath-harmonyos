import { connection, vpnExtension } from '@kit.NetworkKit'
import { hilog } from '@kit.PerformanceAnalysisKit'
import { BusinessError } from '@kit.BasicServicesKit'
import { DEBUG } from 'BuildProfile'
import { Account, Accounts, APP, DeviceAction, loadUserCAs, LOG_TAG, Options, takeAccount, takeAction, takeExit, userCADirs, VpnRequest } from './Session'
import type { DropState } from './FileTransfers'
import type { Login } from './Login'
import type { Management } from './Management'
import type { AlertCenter } from './Alerts'
import type { CardReporter } from '../widget/Status'
import { allApps, AppPolicy, policyIssue, samePolicy } from './AppPolicy'
import probe from 'librouteprobe.so'

interface Network {
  Bundle?: string
  UserCADirs?: string[]
  PolicyRevision?: string
  LoginOnly?: boolean
  NetID: number
  Name: string
  IPs: string[]
  MTU: number
  Dir: string
  Nameservers: string[]
  Domains: string
  Options: Options
}

export interface Peer {
  ID: string
  OS?: string
  Owner?: string
  OwnerName?: string
  Mine?: boolean
  Location?: string
  Path?: string
  Region?: string
  LastSeen?: number
  KeyExpiry?: number
  Tags?: string[]
  Routes?: string[]
  Favorite?: boolean
  Expired?: boolean
  CanSend?: boolean
  OfflineTarget?: boolean
  AutoEligible?: boolean
  Mullvad?: boolean
  Country?: string
  CountryCode?: string
  City?: string
  Priority?: number
  ExitID?: string
  Name: string
  DNSName: string
  Online: boolean
  IPv4: string
  IPv6: string
  Port4: number
  Port6: number
}

export interface DNSRoute {
  Domain: string
  Resolvers?: string[]
  Builtin: boolean
}

export interface DNSDetails {
  Defaults?: string[]
  Search?: string[]
  Fallback?: string[]
  Routes?: DNSRoute[]
}

export interface LockStatus {
  Enabled: boolean
  Signed: boolean
  Trusted: boolean
  Node: string
  Public: string
  Filtered: number
}

export interface LocalDevice {
  Lock?: LockStatus
  DNS?: DNSDetails
  Node: Peer
  Hostname: string
  Version: string
  ShieldsUp: boolean
  TailnetOwner?: boolean
  Tailnet: string
  DNSSuffix: string
  Health?: string[]
  HealthHigh?: string[]
  HealthImpacts?: string[]
}

export interface PingPath {
  Path: string
  Region: string
}

export interface PingState {
  ID: string
  Serial?: number
  Running: boolean
  Path: string
  Region: string
  Times?: number[]
  Paths?: PingPath[]
}

interface ActionResult {
  Serial: number
  Error: string
}

export interface PausedExit {
  ID: string
  Name: string
  Auto: boolean
  AllowLAN: boolean
  Available: boolean
}

export interface ExitState {
  ID: string
  Name: string
  AllowLAN: boolean
  Auto?: boolean
  Offered: boolean
  Online: boolean
  Paused?: PausedExit
}

export interface PublishedRoute {
  Prefix: string
  Approved: boolean
  Active: boolean
}

export interface SubnetHostState {
  Routes?: PublishedRoute[]
  Suggestions?: string[]
}

interface ExitHostState {
  Advertising: boolean
  Approved: boolean
  Active: boolean
  DNSReady: boolean
}

interface ExitTraffic {
  Sent: number
  Received: number
  DNSQueries: number
  Flows: number
}

interface Plan {
  Exit?: boolean
  Addresses: string[]
  Routes: string[]
  Nameservers?: string[]
  SearchDomains?: string[]
  Subnets?: string[]
}

export interface SupportStatus {
  Until: number
  Sending: boolean
  Uploaded: number
  Report?: string
  Error?: string
}

export interface Snapshot {
  ForceEnabled?: boolean
  Support?: SupportStatus
  State: string
  UserCAs?: number
  Login?: Login
  Accounts?: Accounts
  Local?: LocalDevice
  Files?: DropState
  Action?: ActionResult
  Ping?: PingState
  DeviceLab?: boolean
  Exit?: ExitState
  ExitHost?: ExitHostState
  ExitTraffic?: ExitTraffic
  SubnetHost?: SubnetHostState
  HostTraffic?: ExitTraffic
  ExitActive?: boolean
  ExitSession?: string
  ExitSerial?: number
  ExitError?: string
  Storage?: string
  URL?: string
  Error?: string
  Peers?: Peer[]
  IPs?: string[]
  Generation?: number
  Config?: Plan
  ConfigError?: string
  MagicDNSEnabled?: boolean
  DNSActive?: boolean
  Subnets?: string[]
  Options?: Options
  AppPolicy?: AppPolicy
  Nameservers?: string[]
  SearchDomains?: string[]
  Attached?: boolean
  Offline?: boolean
  Time?: number
  TunSent?: number
  TunReceived?: number
  SessionSeconds?: number
  EchoRequests?: number
  EchoReplies?: number
  SubnetSent?: number
  SubnetReceived?: number
}

function noUplink(dir: string, options: Options): Network {
  return { NetID: 0, Name: '', MTU: 0, IPs: [], Dir: dir, Options: options, Nameservers: [], Domains: '' }
}

// The system default is a physical network on HarmonyOS. Do not switch
// to a different (potentially metered) network to bypass a system block.
async function defaultNetwork(dir: string, options: Options, retries: number = 0): Promise<Network> {
  try {
    const net = await connection.getDefaultNet()
    if (net.netId === 0) {
      return noUplink(dir, options)
    }
    const caps = await connection.getNetCapabilities(net)
    if (caps.bearerTypes.includes(connection.NetBearType.BEARER_VPN)) {
      return noUplink(dir, options)
    }
    const info = await connection.getConnectionProperties(net)
    const ips = info.linkAddresses.filter((a: connection.LinkAddress) => !!a.address.address &&
      a.address.address !== '0.0.0.0' && a.address.address !== '::').map((a: connection.LinkAddress) =>
      a.address.address.split('%')[0] + '/' + a.prefixLength).sort()
    if (!info.interfaceName || !ips.length) {
      return noUplink(dir, options)
    }
    return {
      NetID: net.netId, Name: info.interfaceName, MTU: info.mtu || 1500,
      IPs: ips,
      Options: options, Dir: dir,
      Nameservers: (info.dnses || []).map((a: connection.NetAddress) => a.address),
      Domains: info.domains || ''
    }
  } catch (e) {
    const code = (e as BusinessError).code
    // During startup there is no network observer yet. A handoff may
    // invalidate a handle between the three calls. Always fetch a new one.
    if (retries > 0 && (code === 2100001 || code === 2100002 || code === 2100003)) {
      await new Promise<void>((resolve) => setTimeout(resolve, 400))
      return defaultNetwork(dir, options, retries - 1)
    }
    throw new Error('读取默认网络失败 ' + code)
  }
}

function address(cidr: string, fullRoute: boolean = false): connection.LinkAddress {
  const parts = cidr.split('/')
  const family = parts[0].includes(':') ? 2 : 1
  const bits = Number(parts[1])
  if (parts.length !== 2 || !parts[0] || !/^[0-9]+$/.test(parts[1]) ||
    !Number.isInteger(bits) || bits < (fullRoute ? 0 : 2) || bits > (family === 1 ? 32 : 128)) {
    throw new Error('Invalid address prefix')
  }
  return { address: { address: parts[0], family: family }, prefixLength: bits }
}

function config(plan: Plan, selected: boolean, lab: boolean, policy: AppPolicy): vpnExtension.VpnConfig {
  if (!plan.Routes.length || !plan.Addresses.length) {
    throw new Error('Missing routes')
  }
  const full = plan.Exit === true && selected
  if ((plan.Exit === true) !== selected) {
    throw new Error('Exit preference and route plan disagree')
  }
  let routes: connection.RouteInfo[] = []
  for (let cidr of plan.Routes) {
    const target = address(cidr, full)
    const v4 = target.address.family === 1
    routes.push({
      interface: '',
      destination: target,
      // A non-empty next hop becomes RTA_GATEWAY even with hasGateway=false.
      // This point-to-point TUN has no gateway. In particular, '::' fails.
      gateway: { address: '', family: v4 ? 1 : 2 },
      hasGateway: false,
      isDefaultRoute: target.prefixLength === 0
    })
  }
  const addresses = plan.Addresses.map((cidr: string) => address(cidr))
  const cfg: vpnExtension.VpnConfig = {
    addresses: addresses, routes: routes, mtu: 1280, isBlocking: false,
    isIPv4Accepted: addresses.some((a: connection.LinkAddress) => a.address.family === 1),
    isIPv6Accepted: addresses.some((a: connection.LinkAddress) => a.address.family === 2)
  }
  if (full && (!cfg.isIPv4Accepted || !cfg.isIPv6Accepted ||
    !routes.some((r: connection.RouteInfo) => r.destination.address.family === 1) ||
    !routes.some((r: connection.RouteInfo) => r.destination.address.family === 2))) {
    throw new Error('Incomplete dual-stack exit routes')
  }
  if (lab && !DEBUG) {
    throw new Error('Test network disabled')
  }
  if (lab) {
    // The isolated USB lab never captures traffic from unrelated applications.
    cfg.trustedApplications = [APP, 'com.huawei.hmos.browser']
  } else if (policy.Mode === 'include') {
    cfg.trustedApplications = [APP].concat(policy.Bundles)
  } else if (policy.Mode === 'exclude') {
    cfg.blockedApplications = policy.Bundles.slice()
  }
  if (plan.Nameservers && plan.Nameservers.length) {
    cfg.dnsAddresses = plan.Nameservers
  }
  if (plan.SearchDomains && plan.SearchDomains.length) {
    cfg.searchDomains = plan.SearchDomains
  }
  return cfg
}

export class Client {
  private stopped: boolean = false
  private attached: boolean = false
  private generation: number = 0
  private conn: vpnExtension.VpnConnection
  private request: VpnRequest
  private dir: string
  private last: string = ''
  private lastView: string = ''
  private lastWrite: number = 0
  private lastEcho: string = '0/0'
  private link?: connection.NetConnection
  private checkLink: boolean = false
  private offline: boolean = false
  private lastNetwork: string = ''
  private currentNetID: number = 0
  private lostNetID: number = 0
  private readFailures: number = 0
  private blockedNets: Set<number> = new Set<number>()
  private nextCheck: number = 0
  private storageReady: boolean = false
  private rejectedExit: number = 0
  private rejectedAction: number = 0
  private rejectedAccount: number = 0
  private switching: number = 0
  private switchStart: number = 0
  private options: Options
  private policy: AppPolicy
  private policyFixed: boolean
  private pendingNetwork?: DeviceAction
  private loginOnly: boolean
  private policyRevision: string
  private enforced: boolean
  private alerts?: AlertCenter
  private cards?: CardReporter

  constructor(conn: vpnExtension.VpnConnection, dir: string, request: VpnRequest, options: Options, policy: AppPolicy = allApps(),
    loginOnly: boolean = false, alerts?: AlertCenter, admin: Management = {}, cards?: CardReporter) {
    this.policyRevision = admin.Revision || ''
    this.enforced = admin.ForceEnabled === true
    this.policyFixed = !!admin.Include?.length || !!admin.Exclude?.length
    this.loginOnly = loginOnly
    this.alerts = alerts
    this.cards = cards
    this.policy = policy
    this.conn = conn
    this.request = request
    this.dir = dir
    this.options = options
  }

  private watchNetwork(): void {
    try {
      const link = connection.createNetConnection()
      link.on('netAvailable', (net: connection.NetHandle) => {
        if (net?.netId === this.lostNetID) {
          this.lostNetID = 0
        }
        this.checkLink = true
      })
      link.on('netLost', (net: connection.NetHandle) => {
        if (net?.netId) {
          this.blockedNets.delete(net.netId)
          if (net.netId === this.currentNetID) {
            this.lostNetID = net.netId
          }
        }
        this.checkLink = true
      })
      link.on('netCapabilitiesChange', () => { this.checkLink = true })
      link.on('netBlockStatusChange', (event: connection.NetBlockStatusInfo) => {
        if (event.blocked) {
          this.blockedNets.add(event.netHandle.netId)
        } else {
          this.blockedNets.delete(event.netHandle.netId)
        }
        this.checkLink = true
      })
      link.on('netConnectionPropertiesChange', () => { this.checkLink = true })
      link.register((err: BusinessError) => {
        if (!err) {
          if (this.stopped) {
            link.unregister(() => {})
          } else {
            this.link = link
            this.checkLink = true
          }
        }
      })
    } catch (e) {
      hilog.warn(0x0001, LOG_TAG, 'Using periodic network checks')
    }
  }

  private async refreshNetwork(): Promise<void> {
    this.checkLink = false
    const dir = this.dir + '/node'
    let n: Network
    try {
      n = await defaultNetwork(dir, this.options)
      this.readFailures = 0
    } catch (e) {
      // A handle can vanish between getDefaultNet and its properties.
      // Do not keep binding to a lost network while its replacement warms up.
      this.nextCheck = Date.now() + 2000
      this.readFailures++
      if (this.readFailures < 3 && !this.lostNetID && !this.blockedNets.has(this.currentNetID)) {
        return
      }
      n = noUplink(dir, this.options)
    }
    if (this.blockedNets.has(n.NetID) || (this.lostNetID && n.NetID === this.lostNetID)) {
      n = noUplink(dir, this.options)
    }
    // Some systems return the old default long after netLost. Keep it
    // retired until netAvailable or the selection of a new live default.
    if (n.NetID) {
      this.lostNetID = 0
    }
    this.nextCheck = Date.now() + (!n.NetID ? 2000 :
      (!this.link || (this.options.AcceptDNS && !n.Nameservers.length) ? 5000 : 60000))
    const raw = JSON.stringify(n)
    if (this.stopped || raw === this.lastNetwork) {
      return
    }
    if (probe.networkChanged(raw) !== 0) {
      this.nextCheck = Date.now() + 2000
      return
    }
    this.lastNetwork = raw
    this.currentNetID = n.NetID
    this.offline = n.NetID === 0
    hilog.info(0x0001, LOG_TAG, 'Network %{public}s', this.offline ? 'lost' : 'updated')
  }

  private logStatus(s: Snapshot, phase: string): void {
    if (s.Storage && !this.storageReady) {
      hilog.info(0x0001, LOG_TAG, 'Encrypted storage %{public}s', s.Storage)
      this.storageReady = true
    }
    if (phase !== this.last) {
      hilog.info(0x0001, LOG_TAG, 'CLIENT %{public}s', phase)
    }
    const echo = (s.EchoRequests || 0) + '/' + (s.EchoReplies || 0)
    if (echo !== this.lastEcho) {
      hilog.info(0x0001, LOG_TAG, 'TUN IPv4 echo toOS/fromOS %{public}s', echo)
      this.lastEcho = echo
    }
  }

  private publish(s: Snapshot): void {
    const phase = s.State + (s.URL ? '/login-ready' : '') + (this.attached ? '/attached' : '')
    if (DEBUG) {
      this.logStatus(s, phase)
    }
    this.last = phase
    const dns = this.attached && (s.Config?.Nameservers?.length || 0) > 0
    const rejected = this.rejectedExit > (s.ExitSerial || 0)
    let accounts = s.Accounts
    if (accounts && this.rejectedAccount > accounts.Serial) {
      accounts = { Current: accounts.Current, Profiles: accounts.Profiles, Serial: this.rejectedAccount,
        Error: '账号状态已变化，请重试' }
    }
    let action = s.Action
    if (this.rejectedAction > (s.Action?.Serial || 0)) {
      action = { Serial: this.rejectedAction, Error: '设备操作未能提交，请刷新后重试' }
    }
    const view: Snapshot = { Support: s.State === 'Running' && !s.DeviceLab && this.attached && !this.offline ?
      s.Support : undefined, Login: s.Login, Files: s.Files, AppPolicy: this.policy, Nameservers: dns ? s.Config?.Nameservers : undefined,
      SearchDomains: dns ? s.Config?.SearchDomains : undefined, Local: s.Local, Action: action, Ping: s.Ping, State: s.State, URL: s.URL, IPs: s.IPs, Peers: s.Peers, Accounts: accounts,
      DeviceLab: DEBUG && s.DeviceLab === true, UserCAs: s.UserCAs, ForceEnabled: this.enforced,
      Exit: s.Exit, ExitActive: this.attached && s.Config?.Exit === true && !!s.Exit?.ID,
      ExitHost: s.ExitHost, SubnetHost: s.SubnetHost,
      ExitSession: s.ExitSession, ExitSerial: rejected ? this.rejectedExit : s.ExitSerial,
      ExitError: rejected ? '出口请求未能提交，请重试' : s.ExitError,
      Error: s.Error, Attached: this.attached, Offline: this.offline, Options: this.options,
      DNSActive: dns, MagicDNSEnabled: dns && s.MagicDNSEnabled === true,
      Subnets: this.attached ? s.Config?.Subnets || [] : [] }
    const content = JSON.stringify(view)
    const now = Date.now()
    // Publish changes immediately. A quiet connection still gets a heartbeat.
    if (content === this.lastView && now >= this.lastWrite && now - this.lastWrite < 6000) {
      return
    }
    view.Time = now
    // Changing traffic counts alone must not cause a disk write every poll.
    if (this.attached) {
      view.TunSent = s.TunSent || 0
      view.TunReceived = s.TunReceived || 0
      view.SessionSeconds = s.SessionSeconds || 0
    }
    if (this.attached && !this.offline && s.SubnetHost?.Routes?.length) {
      view.HostTraffic = s.HostTraffic
    }
    if (this.attached && !this.offline && s.ExitHost?.Active) {
      view.ExitTraffic = s.ExitTraffic
    }
    if (this.attached && view.Subnets?.length) {
      view.SubnetSent = s.SubnetSent || 0
      view.SubnetReceived = s.SubnetReceived || 0
    }
    if (!this.request.publish(JSON.stringify(view))) {
      this.stopped = true
      return
    }
    this.alerts?.observe(view)
    this.cards?.observe(this.dir, view)
    this.lastView = content
    this.lastWrite = now
  }

  private async detach(): Promise<void> {
    if (!this.attached) {
      return
    }
    this.attached = false
    probe.detach()
    try {
      await this.conn.destroy()
    } catch (e) {
      throw new Error('VPN destroy ' + (e as BusinessError).code)
    }
  }

  private async handleAccount(s: Snapshot): Promise<boolean> {
    const a = s.Accounts
    if (this.switching) {
      if (a && a.Serial >= this.switching && s.State !== 'Switching') {
        this.switching = 0
        this.rejectedAccount = 0
        this.rejectedAction = 0
        this.rejectedExit = 0
      } else {
        if (Date.now() - this.switchStart > 20000) {
          throw new Error('切换账号超时，请重新连接')
        }
        // An in-flight snapshot may still refer to the old TUN after detach.
        this.publish({ State: 'Switching' })
        return true
      }
    }
    if (!a || !s.ExitSession) {
      return false
    }
    const req = takeAccount(this.dir)
    if (!req || req.Session !== s.ExitSession || req.Serial <= Math.max(a.Serial, this.rejectedAccount) ||
      req.From !== a.Current) {
      return false
    }
    const known = (a.Profiles || []).some((p: Account) => p.ID === req.ID)
    const valid = (req.Action === 'add' && req.ID === '' && (!s.DeviceLab || !req.Control) &&
      ['Running', 'SignedOut', 'ChooseLogin', 'NeedsLogin'].includes(s.State)) ||
      (req.Action === 'reauth' && req.ID === a.Current && !s.Login?.WithKey && !s.DeviceLab &&
        (s.State === 'NeedsLogin' || (!!a.Current && s.State === 'Running' && !s.Login?.Reauth))) ||
      (req.Action === 'logout' && !!a.Current && req.ID === a.Current && s.State === 'Running') ||
      ((req.Action === 'switch' || req.Action === 'remove') && known && req.ID !== a.Current)
    if (!valid || this.offline || Math.abs(Date.now() - req.Serial) > 15000) {
      this.rejectedAccount = req.Serial
      return false
    }
    const changingProfile = req.Action !== 'remove' && req.Action !== 'reauth'
    if (changingProfile) {
      await this.detach()
      this.generation = -1
      if (this.stopped) {
        return true
      }
    }
    if (probe.account(JSON.stringify(req)) !== 0) {
      this.rejectedAccount = req.Serial
      return false
    }
    if (!changingProfile) {
      return false
    }
    this.switching = req.Serial
    this.switchStart = Date.now()
    this.publish({ State: 'Switching' })
    return true
  }

  private submitAction(command: DeviceAction, data: Snapshot): boolean {
    if (command.Action !== 'network-options') {
      return !command.AppPolicy && !command.Options && probe.action(JSON.stringify(command)) === 0
    }
    const apps = command.AppPolicy
    const options = command.Options
    if (!this.attached || !apps || !options || policyIssue(apps) ||
      ((this.policyFixed || data.DeviceLab) && !samePolicy(this.policy, apps))) {
      return false
    }
    // Only the two booleans cross the native bridge. Keep the application
    // list local until Go confirms both preferences for the same session.
    const change: DeviceAction = { Session: command.Session, Serial: command.Serial, Action: command.Action,
      ID: '', Enabled: false, Value: '',
      Options: { AcceptDNS: options.AcceptDNS, AcceptRoutes: options.AcceptRoutes } }
    if (probe.action(JSON.stringify(change)) !== 0) {
      return false
    }
    this.pendingNetwork = command
    return true
  }

  private waitingForNetworkEdit(s: Snapshot): boolean {
    const req = this.pendingNetwork
    if (!req) {
      return false
    }
    if (req.Session !== s.ExitSession || s.State !== 'Running') {
      this.pendingNetwork = undefined
      this.rejectedAction = req.Serial
      return false
    }
    if (!s.Action || s.Action.Serial < req.Serial) {
      if (Math.abs(Date.now() - req.Serial) > 12000) {
        throw new Error('更新网络设置超时，请重新连接')
      }
      return true
    }
    this.pendingNetwork = undefined
    const actual = s.Options
    if (!actual || typeof actual.AcceptDNS !== 'boolean' || typeof actual.AcceptRoutes !== 'boolean') {
      throw new Error('未能核对网络设置，请重新连接')
    }
    this.options = actual
    // A local preference change must not look like a physical link handoff.
    const previous = JSON.parse(this.lastNetwork) as Network
    previous.Options = actual
    this.lastNetwork = JSON.stringify(previous)
    if (s.Action.Serial !== req.Serial || s.Action.Error || !req.AppPolicy ||
      req.Options?.AcceptDNS !== actual.AcceptDNS || req.Options?.AcceptRoutes !== actual.AcceptRoutes) {
      if (!s.Action.Error) {
        throw new Error('网络设置与已确认的配置不一致，请重新连接')
      }
      return false
    }
    if (!samePolicy(this.policy, req.AppPolicy)) {
      this.policy = req.AppPolicy
      // A policy-only edit does not change Go's route generation.
      this.generation = -1
    }
    return false
  }

  async run(): Promise<void> {
    try {
      const issue = policyIssue(this.policy)
      if (issue) {
        throw new Error(issue)
      }
      this.publish({ State: 'Initializing' })
      if (this.stopped) {
        return
      }
      let n = await defaultNetwork(this.dir + '/node', this.options, 2)
      const waitStart = Date.now()
      while (n.NetID === 0 || !n.IPs.length) {
        if (this.stopped) {
          return
        }
        if (Date.now() - waitStart >= 600000) {
          throw new Error('等待网络超时，请联网后重新连接')
        }
        this.offline = true
        this.publish({ State: 'WaitingForNetwork' })
        await new Promise<void>((resolve) => setTimeout(resolve, 2000))
        if (this.stopped) {
          return
        }
        n = await defaultNetwork(this.dir + '/node', this.options, 2)
      }
      this.offline = false
      if (this.stopped) {
        return
      }
      this.lastNetwork = JSON.stringify(n)
      this.currentNetID = n.NetID
      n.Bundle = APP
      if (loadUserCAs(this.dir)) {
        n.UserCADirs = userCADirs()
      }
      if (this.loginOnly) {
        n.LoginOnly = true
      }
      if (this.policyRevision) {
        n.PolicyRevision = this.policyRevision
      }
      const rc = probe.clientStart(JSON.stringify(n))
      if (rc === -3) {
        throw new Error('企业配置无效，请联系管理员')
      }
      if (rc !== 0) {
        throw new Error('Backend start ' + rc)
      }
      this.watchNetwork()
      let loginStart = Date.now()
      while (!this.stopped) {
        if (this.checkLink || Date.now() >= this.nextCheck) {
          await this.refreshNetwork()
          if (this.stopped) {
            return
          }
        }
        const s = JSON.parse(probe.snapshot()) as Snapshot
        if (s.ConfigError) {
          throw new Error(s.ConfigError)
        }
        if (s.State === 'Failed' || s.State === 'Stopped') {
          this.publish(s)
          return
        }
        // An engine snapshot can expose the new plan before its action
        // acknowledgement. Never create a TUN with half of the edit applied.
        if (this.waitingForNetworkEdit(s)) {
          await new Promise<void>((resolve) => setTimeout(resolve, 150))
          continue
        }
        if (await this.handleAccount(s)) {
          loginStart = Date.now()
          await new Promise<void>((resolve) => setTimeout(resolve, 200))
          continue
        }
        if (this.stopped) {
          return
        }
        if (s.State === 'Running') {
          loginStart = Date.now()
          if (s.ExitSession) {
            const command = takeAction(this.dir)
            if (command && command.Session === s.ExitSession &&
              command.Serial > Math.max(s.Action?.Serial || 0, this.rejectedAction) &&
              (Math.abs(Date.now() - command.Serial) > 15000 || this.offline ||
                !this.submitAction(command, s))) {
              this.rejectedAction = command.Serial
            }
            const req = this.pendingNetwork ? undefined : takeExit(this.dir)
            if (req && req.Session === s.ExitSession && req.Serial > (s.ExitSerial || 0)) {
              if (this.offline || Math.abs(Date.now() - req.Serial) > 15000 || probe.setExit(JSON.stringify(req)) !== 0) {
                this.rejectedExit = req.Serial
              }
            }
          }
        }
        if (Date.now() - loginStart > 600000) {
          throw new Error('Login timeout')
        }
        if (s.Generation !== undefined && s.Generation !== this.generation) {
          if (s.ExitHost?.Advertising && (s.Exit?.ID || s.Config?.Exit)) {
            throw new Error('Conflicting exit roles')
          }
          const next = s.Config ? config(s.Config, !!s.Exit?.ID, s.DeviceLab === true, this.policy) : undefined
          await this.detach()
          if (s.Config && next && !this.stopped) {
            const fd = await this.conn.create(next)
            this.attached = true
            if (this.stopped) {
              await this.detach()
              return
            }
            const result = probe.attach(s.Generation, fd)
            if (result !== 0) {
              await this.detach()
              if (result !== 1) {
                throw new Error('TUN attach failed')
              }
              // A new route plan arrived while VpnConnection.create was pending.
              continue
            }
            if (DEBUG) {
              hilog.info(0x0001, LOG_TAG, 'PLAN dns=%{public}d domains=%{public}d subnets=%{public}d',
                s.Config.Nameservers?.length || 0, s.Config.SearchDomains?.length || 0, s.Config.Subnets?.length || 0)
              hilog.info(0x0001, LOG_TAG, 'EXIT enabled=%{public}d lan=%{public}d routes=%{public}d',
                s.Config.Exit ? 1 : 0, s.Exit?.AllowLAN ? 1 : 0, s.Config.Routes.length)
            }
          }
          this.generation = s.Generation
        }
        if (!this.stopped) {
          this.publish(s)
        }
        await new Promise<void>((resolve) => setTimeout(resolve, 500))
      }
    } catch (e) {
      const err = e as BusinessError
      if (!this.stopped) {
        this.publish({ State: 'Failed', Error: (err.code || '') + ' ' + err.message })
      }
    } finally {
      this.stopped = true
      if (this.link) {
        this.link.unregister(() => {})
        this.link = undefined
      }
      probe.stop()
      await this.detach()
      await this.alerts?.stop()
    }
  }

  async stop(): Promise<void> {
    this.stopped = true
    probe.stop()
    await this.detach()
    if (!this.last.startsWith('Failed')) {
      this.publish({ State: 'Stopped' })
    }
  }
}
