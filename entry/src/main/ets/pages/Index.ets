import { hilog } from '@kit.PerformanceAnalysisKit'
import { connection, socket, vpnExtension } from '@kit.NetworkKit'
import { BusinessError } from '@kit.BasicServicesKit'
import { util } from '@kit.ArkTS'
import { window } from '@kit.ArkUI'
import { DEBUG } from 'BuildProfile'
import { AccountRequest, Accounts, LOG_TAG, loadOptions, loadPolicy, loadRecovery, read, requestAccount, requestAction, requestExit, saveOptions, savePolicy, saveRecovery,
  directShortcuts, finishIntro, loadUserCAs, saveShortcuts, saveUserCAs, showIntro, update, VPN, vpnActive } from '../vpn/Session'
import { directAction } from '../vpn/Launcher'
import { CardReporter, openCardManager } from '../widget/Status'
import { ExternalAction, ExternalReview, ExternalState, reviewExternal, stillValid } from '../vpn/External'
import { START_TIMEOUT, stopMessage, VPNAuthorization } from '../vpn/Authorization'
import { PermissionsPanel } from './PermissionsPanel'
import { allApps, AppPolicy, policyIssue, policyLabel, samePolicy } from '../vpn/AppPolicy'
import { AppPolicyPanel } from './AppPolicyPanel'
import { DNSPanel } from './DNSPanel'
import { AccountsPanel } from './AccountsPanel'
import { LockPanel } from './LockPanel'
import { AlertsPanel } from './AlertsPanel'
import { startFailure } from '../vpn/Alerts'
import { SupportPanel } from './SupportPanel'
import { changedOptions, effectiveOptions, fixedApps, managedControls, management, Management } from '../vpn/Management'
import { LoginPanel } from './LoginPanel'
import { accountPage, allowedLink, browserLink, browserReady, deviceCode, firstParty, fitsQR, Login, loginRequest } from '../vpn/Login'
import { common } from '@kit.AbilityKit'
import { Document, DropState } from '../vpn/FileTransfers'
import { FilesPanel } from './FilesPanel'
import { SubnetPanel } from './SubnetPanel'
import { ExitChooser } from './ExitChooser'
import { DevicesPanel } from './DevicesPanel'
import { currentMenuPeer, findDevice, sessionUsage, traffic } from '../vpn/Devices'
import { LocalDevice, PausedExit, Peer, PingState, Snapshot, SubnetHostState, SupportStatus } from '../vpn/Client'
import { checkService, supportsHTTPSCheck } from '../vpn/ServiceCheck'
import probe from 'librouteprobe.so'

const BATCH = 100
const EXPECTED = '100.64.0.0/11,fd7a:115c:a1e0::/48'

interface Notice {
  name: string
  body: string
}

async function dnsCheck(host: string, label: string, peer: Peer): Promise<string> {
  try {
    const addresses = await connection.getAddressesByName(host)
    const match = addresses.some((a: connection.NetAddress) =>
      a.address === peer.IPv4 || a.address.toLowerCase() === peer.IPv6)
    return label + (match ? ' 正确' : ' 地址不匹配')
  } catch (e) {
    return label + ' 解析失败'
  }
}

// Use the UI process's normal IP stack, as another app would. Do not send
// any application data. The Go side has already matched each port to its IP.
async function tcpCheck(address: string, port: number, v6: boolean): Promise<string> {
  const label = v6 ? 'IPv6' : 'IPv4'
  if (!address || !port) {
    return label + ' 未提供'
  }
  let tcp: socket.TCPSocket | undefined = undefined
  try {
    tcp = socket.constructTCPSocketInstance()
    const started = Date.now()
    await tcp.connect({ address: { address: address, family: v6 ? 2 : 1, port: port }, timeout: 5000 })
    return label + ' ' + (Date.now() - started) + ' ms'
  } catch (e) {
    return label + ' 未连通 ' + (e as BusinessError).code
  } finally {
    if (tcp) {
      try {
        await tcp.close()
      } catch (e) {}
    }
  }
}

@Entry
@Component
struct Index {
  @State result: string = ''
  @State runs: number = 0

  @State core: string = ''
  @State local: string = ''
  @State busy: boolean = false
  @State detail: string = '只测试本应用到 192.0.2.2 的流量，完成后自动断开。'

  @State connected: boolean = false
  @State vpnAttached: boolean = false
  private authorization = new VPNAuthorization()
  private cards = new CardReporter()
  @State phase: string = '未连接'
  @State nodeIPs: string = ''
  @StorageLink('pendingShare') @Watch('onShare') pendingShare: string = ''
  @StorageLink('openSection') @Watch('navigate') openSection: string = ''
  @StorageLink('pendingExternal') @Watch('reviewRequest') pendingExternal: string = ''
  @State review?: ExternalReview = undefined
  @State reviewFailed: boolean = false
  @State quickRequest: string = ''
  @State oneTap: boolean = false
  private appeared: boolean = false
  @State exitFirst: boolean = false
  private scroll: Scroller = new Scroller()
  @State files?: DropState = undefined
  @State support?: SupportStatus = undefined
  @State section: string = '设备'
  @State focusInbox: boolean = false
  @State device?: LocalDevice = undefined
  @State ping?: PingState = undefined
  @State actionError: string = ''
  @State actionPending: number = 0
  @State actionSerial: number = 0
  @State peerList: Peer[] = []
  @State linkedDevice: string = ''
  @State linkError: string = ''
  @State exitList: Peer[] = []
  @State exitOpen: boolean = false
  @State exitAuto: boolean = false
  @State pausedExit?: PausedExit = undefined
  @State exitID: string = ''
  @State exitName: string = ''
  @State exitLAN: boolean = false
  @State exitAvailable: boolean = false
  @State exitActive: boolean = false
  @State exitPending: number = 0
  @State exitError: string = ''
  @State confirmHost: boolean = false
  @State hosting: boolean = false
  @State hostApproved: boolean = false
  @State hostActive: boolean = false
  @State hostDNS: boolean = false
  @State shared?: SubnetHostState = undefined
  @State shareTraffic: string = ''
  @State sessionStats: string = ''
  @State hostTraffic: string = ''
  @State exitSession: string = ''
  private exitSerial: number = 0
  @State ready: boolean = false
  @State testing: boolean = false
  @State testDevice: string = ''
  @State testResult: string = ''
  @State login: string = ''
  private loginEnvelope: string = ''
  private signIn?: Login
  @State @Watch('syncPrivacy') loginForm: boolean = false
  @State @Watch('syncPrivacy') loginQR: boolean = false
  @State privacyWarning: boolean = false
  private privacyRevision: number = 0
  @State loginServer: string = ''
  @State reauthenticating: boolean = false
  @State canRefreshLogin: boolean = false
  @State accounts?: Accounts = undefined
  @State accountStage: string = ''
  @State accountError: string = ''
  @State accountPending: number = 0
  @State offline: boolean = false
  @State recoverOnLaunch: boolean = false
  @State intro: boolean = false
  private recoveryWanted: boolean = false
  @State @Watch('labWindow') deviceLab: boolean = false
  @State diagnostics: boolean = false
  @State notices: Notice[] = []
  @State expandedNotice: string = ''
  @State noticesFailed: boolean = false
  @State policy: AppPolicy = allApps()
  @State admin: Management = {}
  @State appliedPolicy: AppPolicy = allApps()
  @State nameservers: string[] = []
  @State searchDomains: string[] = []
  @State acceptDNS: boolean = true
  @State acceptRoutes: boolean = true
  @State appliedDNS: boolean = true
  @State appliedRoutes: boolean = true
  @State magicDNS: boolean = false
  @State dnsActive: boolean = false
  @State subnets: string[] = []
  @State trafficText: string = ''
  @State applyingNetwork: boolean = false
  @State settingsError: string = ''
  @State userCAs: boolean = false
  @State caPrompt: boolean = false
  @State caCount: number = 0
  @State serviceOpen: boolean = false
  @State serviceHost: string = ''
  @State serviceResult: string = ''
  @State checkingService: boolean = false
  private serviceID: number = 0
  private timer: number = -1
  private since: number = 0
  private attempt: number = 0
  @State awaitingStart: boolean = false
  private previous: string = ''
  private lastTime: number = 0
  private stopping: boolean = false
  private testID: number = 0

  private clearTest(): void {
    this.testID++
    this.testDevice = ''
    this.testResult = ''
    this.testing = false
  }

  private clearService(): void {
    this.serviceID++
    this.checkingService = false
    this.serviceOpen = false
    this.serviceHost = ''
    this.serviceResult = ''
  }

  private async testService(): Promise<void> {
    if (!this.ready || this.checkingService || !this.serviceHost) {
      return
    }
    const id = ++this.serviceID
    this.checkingService = true
    this.serviceResult = '正在检查域名和连接…'
    try {
      const result = await checkService(this.serviceHost, this.subnets)
      if (this.serviceID === id) {
        this.serviceResult = result
      }
    } catch (e) {
      if (this.serviceID === id) {
        this.serviceResult = '未能完成测试'
      }
    } finally {
      if (this.serviceID === id) {
        this.checkingService = false
      }
    }
  }

  private async testPeer(peer: Peer): Promise<void> {
    if (!this.ready || this.testing || !peer.Online) {
      return
    }
    const id = ++this.testID
    this.testing = true
    this.testDevice = peer.IPv4 || peer.IPv6
    const tests = [tcpCheck(peer.IPv4, peer.Port4, false), tcpCheck(peer.IPv6, peer.Port6, true)]
    this.testResult = '正在测试 PeerAPI TCP 连接…'
    if (this.magicDNS && peer.DNSName && peer.DNSName.includes('.')) {
      this.testResult = '正在测试 TCP 连接和系统 DNS…'
      tests.push(dnsCheck(peer.DNSName, '完整域名', peer), dnsCheck(peer.Name, '短名称', peer))
    }
    const results = await Promise.all(tests)
    if (id === this.testID) {
      this.testResult = results.join('   ·   ')
      this.testing = false
    }
  }

  private dir(): string {
    return this.getUIContext().getHostContext()!.filesDir
  }

  private labWindow(): void {
    if (DEBUG) {
      // Only the isolated USB run needs the foreground test page to stay
      // awake. This is a window property and never changes system settings.
      try {
        window.getLastWindow(this.getUIContext().getHostContext()!).then((w: window.Window) => {
          return w.setWindowKeepScreenOn(this.deviceLab)
        }).catch(() => {})
      } catch (e) {}
    }
  }

  private toggleNotices(): void {
    this.noticesFailed = false
    if (this.notices.length) {
      this.notices = []
      this.expandedNotice = ''
      return
    }
    try {
      const resources = this.getUIContext().getHostContext()!.resourceManager
      const content = resources.getRawFileContentSync('open_source.json')
      this.notices = JSON.parse(util.TextDecoder.create().decodeToString(content)) as Notice[]
      this.expandedNotice = 'tailscale.com'
    } catch (e) {
      this.noticesFailed = true
    }
  }

  private readSettings(): void {
    this.admin = management(probe.managed)
    this.policy = fixedApps(this.admin) || loadPolicy(this.dir())
    const options = effectiveOptions(this.admin, loadOptions(this.dir()))
    this.acceptDNS = options.AcceptDNS
    this.acceptRoutes = options.AcceptRoutes
  }

  private setAppPolicy(rule: AppPolicy): boolean {
    if (fixedApps(this.admin)) {
      return false
    }
    try {
      savePolicy(this.dir(), rule)
      this.policy = rule
      this.settingsError = ''
      return true
    } catch (e) {
      this.settingsError = '无法保存分流设置，请重试'
      return false
    }
  }

  private setOptions(dns: boolean, routes: boolean): void {
    try {
      const user = changedOptions(this.admin, loadOptions(this.dir()), dns, routes)
      saveOptions(this.dir(), user)
      const effective = effectiveOptions(this.admin, user)
      this.acceptDNS = effective.AcceptDNS
      this.acceptRoutes = effective.AcceptRoutes
      this.settingsError = ''
    } catch (e) {
      this.settingsError = '设置保存失败，请重试'
    }
  }

  private dnsState(): string {
    if (!this.ready) {
      return this.acceptDNS ? '连接后使用 MagicDNS 和域名设置' : '沿用系统 DNS'
    }
    if (this.magicDNS) {
      return 'MagicDNS 已启用'
    }
    if (this.dnsActive) {
      return '已应用 DNS · Tailnet 未开启 MagicDNS'
    }
    return this.appliedDNS ? '当前使用系统 DNS' : '已关闭 · 使用系统 DNS'
  }

  private exitState(): string {
    if (!this.ready) {
      return this.hosting ? '本机出口已暂停' : '连接后可选择或发布出口节点'
    }
    if (this.exitPending) {
      return '正在应用出口设置…'
    }
    if (this.hosting) {
      if (!this.hostApproved) {
        return '本机已发布 · 等待批准'
      }
      return this.hostActive ? '本机出口已启用' :
        (this.device?.ShieldsUp ? '已阻止入站连接 · 本机出口暂停' : '本机已获批 · 等待网络就绪')
    }
    if (!this.exitID) {
      if (this.pausedExit && !this.admin.HidePicker && !this.admin.ExitNode) {
        return '已暂停 · ' + (this.pausedExit.Auto ? '自动选择' : this.pausedExit.Name || '上次使用的节点')
      }
      return this.exitList.length ? '未使用 · 保留默认网络' : '未使用 · 暂无获批节点'
    }
    if (!this.exitActive) {
      return '等待出口路由生效'
    }
    if (!this.exitAvailable) {
      return '出口不可用 · 已保留出口路由'
    }
    return (this.exitAuto ? '自动选择 · ' : '使用中 · ') + (this.exitName || '已选节点')
  }

  private setExit(id: string, allowLAN: boolean, serve?: boolean, auto: boolean = false, use?: boolean): void {
    if (!this.ready || !this.exitSession || this.exitPending || this.accountPending || this.busy || this.applyingNetwork) {
      return
    }
    try {
      const serial = Math.max(Date.now(), this.exitSerial + 1)
      requestExit(this.dir(), { Session: this.exitSession, Serial: serial, ID: id, AllowLAN: allowLAN,
        Serve: serve, Auto: auto, Use: use })
      this.confirmHost = false
      this.exitPending = serial
      this.exitError = ''
      this.clearService()
      this.clearTest()
    } catch (e) {
      this.exitError = '出口请求发送失败，请重试'
    }
  }

  private navigate(): void {
    const route = this.openSection
    if (!route || !this.appeared) {
      return
    }
    this.openSection = ''
    this.review = undefined
    const page = route.startsWith('desktop/') ? route.substring(8) : route
    this.linkedDevice = ''
    this.linkError = ''
    if (page.startsWith('device/')) {
      this.refresh()
      this.section = '设备'
      if (this.device && this.ready && !this.accountPending && !this.stopping && !this.applyingNetwork) {
        this.linkedDevice = findDevice(page.substring(7), this.device.Node, this.peerList)
        if (!this.linkedDevice) {
          this.linkError = '当前网络找不到唯一匹配的设备，请从列表选择。'
        }
      } else {
        this.linkError = '请先连接到设备所在的网络，再打开链接。'
      }
    }
    this.quickRequest = page === 'connect' || page === 'disconnect' ? page : ''
    if (this.exitFirst && page !== 'exit') {
      this.exitOpen = false
    }
    this.exitFirst = page === 'exit'
    this.focusInbox = page === 'inbox'
    if (this.focusInbox) {
      this.section = '文件'
    }
    if (this.exitFirst) {
      this.section = '网络'
      this.exitOpen = true
    }
    const index = ['devices', 'network', 'files', 'settings'].indexOf(page)
    if (index >= 0) {
      this.section = ['设备', '网络', '文件', '设置'][index]
    }
    try {
      this.scroll.scrollEdge(Edge.Top)
    } catch (e) {}
    if (route.startsWith('desktop/')) {
      this.refresh()
      const action = directAction(route, {
        allowed: this.oneTap && directShortcuts(this.dir()), connected: this.connected, ready: this.ready,
        enforced: this.admin.ForceEnabled === true,
        blocked: this.commandBlocked()
      })
      if (action === 'connect') {
        this.quickRequest = ''
        this.connect()
      } else if (action === 'disconnect') {
        this.quickRequest = ''
        this.disconnect(true)
      }
    }
  }

  private commandBlocked(): boolean {
    const job = this.files?.Job
    return this.busy || this.stopping || this.applyingNetwork || this.deviceLab || this.admin.Invalid === true ||
      !!this.accountPending || !!this.exitPending || !!this.actionPending || !!this.pendingShare ||
      this.loginForm || this.reauthenticating || !!this.files?.Saving || !!this.files?.Receiving ||
      (!!job && !job.Finished)
  }

  private commandState(): ExternalState {
    return {
      admin: management(probe.managed), connected: this.connected, ready: this.ready,
      blocked: this.commandBlocked(), session: this.exitSession, hosting: this.hosting,
      exit: this.exitID, auto: this.exitAuto, lan: this.exitLAN,
      peers: this.peerList.concat(this.exitList.filter((p: Peer) => p.Mullvad === true))
    }
  }

  private reviewRequest(): void {
    if (!this.appeared || !this.pendingExternal) {
      return
    }
    const value = this.pendingExternal
    this.pendingExternal = ''
    if (this.review) {
      // Do not replace the action underneath a pending confirmation.
      return
    }
    this.refresh()
    this.quickRequest = ''
    this.reviewFailed = false
    this.review = reviewExternal(JSON.parse(value) as ExternalAction, this.commandState(), Date.now())
  }

  private confirmExternal(): void {
    const current = this.review
    if (!current || this.reviewFailed) {
      return
    }
    this.refresh()
    if (!stillValid(current, this.commandState(), Date.now())) {
      this.reviewFailed = true
      return
    }
    this.review = undefined
    if (current.request.action === 'CONNECT_VPN') {
      this.connect()
    } else if (current.request.action === 'DISCONNECT_VPN') {
      this.disconnect(true)
    } else if (current.request.action === 'USE_EXIT_NODE') {
      this.openSection = 'exit'
      this.setExit(current.target, current.request.lan)
    }
  }

  private setOneTap(enabled: boolean): void {
    if (enabled && (!this.ready || this.deviceLab || this.admin.ForceEnabled)) {
      return
    }
    try {
      saveShortcuts(this.dir(), enabled)
      this.oneTap = enabled
      this.settingsError = ''
    } catch (e) {
      this.settingsError = '无法保存桌面快捷方式设置'
    }
  }

  private connectionTitle(): string {
    if (this.ready && this.admin.ForceEnabled) {
      return '由组织保持连接'
    }
    if (this.quickRequest === 'connect') {
      return this.connected ? '已启动 · 返回' : '确认连接'
    }
    if (this.quickRequest === 'disconnect') {
      return this.connected ? '确认断开' : '已断开 · 返回'
    }
    if (this.awaitingStart) {
      return '取消连接'
    }
    return this.connected ? (this.accountStage === 'SignedOut' || this.accountStage === 'ChooseLogin' ?
      '关闭账号选择' : '断开连接') : '连接 Tailscale'
  }

  private toggleConnection(): void {
    if (this.ready && this.admin.ForceEnabled) {
      return
    }
    const requested = this.quickRequest
    this.quickRequest = ''
    if ((requested === 'connect' && this.connected) || (requested === 'disconnect' && !this.connected)) {
      return
    }
    if (this.connected) {
      this.disconnect(true)
    } else {
      this.connect()
    }
  }

  private onShare(): void {
    if (this.pendingShare) {
      this.review = undefined
      this.quickRequest = ''
      this.focusInbox = false
      this.section = '文件'
    }
  }

  private deviceAction(action: string, id: string, enabled: boolean, value: string, old: string = '',
    token: string = '', size: number = 0): number {
    if (!this.ready || !this.exitSession || this.actionPending || this.accountPending ||
      this.exitPending || this.busy || this.applyingNetwork) {
      return 0
    }
    try {
      const serial = Math.max(Date.now(), this.actionSerial + 1)
      requestAction(this.dir(), { Session: this.exitSession, Serial: serial, Action: action, ID: id,
        Enabled: enabled, Value: value, Old: old, Token: token, Size: size,
        Options: action === 'network-options' ? { AcceptDNS: this.acceptDNS, AcceptRoutes: this.acceptRoutes } : undefined,
        AppPolicy: action === 'network-options' ? (this.deviceLab ? this.appliedPolicy : this.policy) : undefined })
      this.actionPending = serial
      this.actionError = ''
      return serial
    } catch (e) {
      this.actionError = '未能发送操作，请重试'
      return 0
    }
  }

  private refreshDevices(s: Snapshot): void {
    this.sessionStats = s.Attached && s.State === 'Running' ?
      sessionUsage(s.SessionSeconds || 0, s.TunSent || 0, s.TunReceived || 0) : ''
    if (this.exitSession !== (s.ExitSession || '')) {
      this.linkedDevice = ''
      this.linkError = ''
      this.actionPending = 0
      this.actionError = ''
      this.clearTest()
    }
    this.files = s.Files
    this.support = s.Support
    this.shared = s.SubnetHost
    this.shareTraffic = s.HostTraffic ? '转发流量  ↑ ' + traffic(s.HostTraffic.Sent) + '   ↓ ' +
      traffic(s.HostTraffic.Received) + '  ·  ' + s.HostTraffic.Flows + ' 条连接' : ''
    this.device = s.Local
    this.ping = s.Ping
    this.peerList = (s.Peers || []).filter((p: Peer) => !p.Mullvad)
    if (this.linkedDevice && this.linkedDevice !== 'self' &&
      !this.peerList.some((p: Peer) => p.ID === this.linkedDevice)) {
      this.linkedDevice = ''
      this.linkError = '该设备已不在当前列表中。'
    }
    this.actionSerial = s.Action?.Serial || 0
    if (this.actionPending && this.actionSerial >= this.actionPending) {
      this.actionPending = 0
      this.actionError = s.Action?.Error || ''
    } else if (this.actionPending && Date.now() - this.actionPending > 15000) {
      this.actionPending = 0
      this.actionError = '操作未确认，请核对设备状态'
    }
    if (!this.actionPending) {
      this.applyingNetwork = false
    }
  }

  private refreshExit(s: Snapshot): void {
    if (this.exitSession !== (s.ExitSession || '')) {
      if (this.exitSession) {
        this.focusInbox = false
      }
      this.exitSession = s.ExitSession || ''
      this.exitPending = 0
      this.exitOpen = this.exitFirst
      this.confirmHost = false
      this.exitError = ''
    }
    this.exitList = (s.Peers || []).filter((p: Peer) => !!p.ExitID)
    this.exitAuto = s.Exit?.Auto === true
    this.pausedExit = s.Exit?.Paused
    this.exitID = s.Exit?.ID || ''
    this.exitName = s.Exit?.Name || ''
    this.exitLAN = s.Exit?.AllowLAN === true
    this.exitAvailable = s.Exit?.Offered === true && s.Exit?.Online === true
    this.exitActive = s.ExitActive === true
    this.hosting = s.ExitHost?.Advertising === true
    this.hostApproved = this.hosting && s.ExitHost?.Approved === true
    this.hostActive = this.ready && this.hostApproved && s.ExitHost?.Active === true
    this.hostDNS = this.hostActive && s.ExitHost?.DNSReady === true
    this.hostTraffic = '出口流量  ↑ ' + traffic(s.ExitTraffic?.Sent || 0) +
      '   ↓ ' + traffic(s.ExitTraffic?.Received || 0) + '  ·  ' + (s.ExitTraffic?.Flows || 0) + ' 条连接'
    if (!this.ready || this.hosting || this.exitID) {
      this.confirmHost = false
    }
    this.exitSerial = s.ExitSerial || 0
    if (this.exitPending && this.exitSerial >= this.exitPending) {
      this.exitPending = 0
      this.exitError = s.ExitError || ''
    } else if (this.exitPending && Date.now() - this.exitPending > 12000) {
      this.exitPending = 0
      this.exitError = '未收到出口设置结果，请检查当前状态'
    }
  }

  private manageAccount(action: string, id: string, control: string = '', secret: string = ''): void {
    if (!this.accounts || !this.exitSession || this.accountPending || this.exitPending || this.busy ||
      this.applyingNetwork || this.offline) {
      return
    }
    try {
      const serial = Math.max(Date.now(), this.accounts.Serial + 1)
      let req: AccountRequest = { Session: this.exitSession, Serial: serial, From: this.accounts.Current, Action: action, ID: id }
      if (action === 'add') {
        req = loginRequest(req, control, this.signIn?.Public || '', secret, probe.sealLogin)
      }
      if (!this.deviceLab && action !== 'remove' && action !== 'reauth' && this.recoveryWanted) {
        this.setRecovery(this.recoverOnLaunch, false)
      }
      requestAccount(this.dir(), req)
      this.loginForm = false
      this.loginQR = false
      this.accountPending = serial
      this.accountError = ''
      this.clearTest()
      this.clearService()
    } catch (e) {
      this.accountError = '账号操作提交失败，请重试'
    }
  }

  private refreshAccounts(s: Snapshot): void {
    if (this.exitSession !== (s.ExitSession || '') || this.accountStage !== s.State) {
      this.loginForm = s.State === 'ChooseLogin'
      this.loginQR = false
    }
    this.signIn = s.Login
    this.loginServer = s.Login?.Control || ''
    const envelope = browserReady(s.State, s.Login, Date.now()) ? s.URL || '' : ''
    this.reauthenticating = s.Login?.Reauth === true
    this.canRefreshLogin = !!s.Login && !s.Login.WithKey && !this.admin.HasKey && !s.DeviceLab &&
      s.State === 'NeedsLogin' && (!envelope && (!!s.URL || !!s.Error))
    if (envelope !== this.loginEnvelope || this.exitSession !== (s.ExitSession || '') || (!this.login && envelope)) {
      this.loginQR = false
      this.loginEnvelope = envelope
      this.login = browserLink(envelope, s.ExitSession || '', this.loginServer, probe.openLogin)
    }
    this.accountStage = s.State
    this.offline = s.Offline === true
    if (s.DeviceLab && !this.deviceLab) {
      this.section = '网络'
    }
    this.deviceLab = s.DeviceLab === true
    if (s.State === 'SignedOut' && this.oneTap && !this.deviceLab) {
      this.setOneTap(false)
    }
    if (this.recoverOnLaunch && !this.deviceLab && !this.accountPending) {
      if (this.ready && !this.recoveryWanted) {
        this.setRecovery(true, true)
      } else if (this.recoveryWanted &&
        (s.State === 'Switching' || s.State === 'SignedOut' || s.State === 'NeedsLogin' || s.State === 'Stopped')) {
        this.setRecovery(true, false)
      }
    }
    this.accounts = s.Accounts
    if (this.accountPending && s.Accounts && s.Accounts.Serial >= this.accountPending) {
      this.accountError = s.Accounts.Error || ''
      this.accountPending = 0
    } else if (this.accountPending && Date.now() - this.accountPending > 22000) {
      this.accountError = '账号操作未完成，请核对当前登录状态'
      this.accountPending = 0
    } else if (!this.connected) {
      this.accountError = ''
      this.accountPending = 0
    }
  }

  private setRecovery(enabled: boolean, wanted: boolean): void {
    try {
      saveRecovery(this.dir(), enabled, wanted && !this.deviceLab)
      this.recoverOnLaunch = enabled
      this.recoveryWanted = enabled && wanted && !this.deviceLab
    } catch (e) {
      this.settingsError = '无法保存连接恢复设置'
    }
  }

  private applyOptions(): void {
    if (!this.ready || this.offline || this.admin.Invalid || policyIssue(this.policy)) {
      return
    }
    this.applyingNetwork = this.deviceAction('network-options', '', false, '') > 0
  }

  private refresh(): void {
    if (this.login && !browserReady(this.accountStage, this.signIn, Date.now())) {
      this.login = ''
      this.loginQR = false
      this.loginEnvelope = ''
    }
    if (this.stopping) {
      return
    }
    try {
      const raw = read(this.dir())
      if (!raw.startsWith('{')) {
        this.previous = ''
        if (this.connected && (Date.now() < this.since || Date.now() - this.since > 45000)) {
          this.phase = this.awaitingStart ? START_TIMEOUT : '扩展无响应，请重新连接'
          if (this.awaitingStart) {
            startFailure(this.dir())
          }
          this.disconnect(false)
        }
        return
      }
      if (raw === this.previous && Date.now() >= this.lastTime && Date.now() - this.lastTime < 15000) {
        return
      }
      const s = JSON.parse(raw) as Snapshot
      if (!s.Time || s.Time > Date.now() || Date.now() - s.Time > 15000) {
        this.cards.observe(this.dir(), s)
        if (this.connected) {
          this.phase = '扩展无响应，请重新连接'
          this.disconnect(false)
        }
        return
      }
      this.previous = raw
      this.lastTime = s.Time
      this.authorization.clear()
      if (this.awaitingStart) {
        // The extension took over. Ignore late results from the start request.
        this.attempt++
        this.awaitingStart = false
        this.busy = false
      }
      this.connected = s.State !== 'Failed' && s.State !== 'Stopped'
      this.vpnAttached = this.connected && s.Attached === true
      this.caCount = s.UserCAs || 0
      if (this.connected) {
        this.caPrompt = false
      }
      this.ready = s.State === 'Running' && s.Attached === true && !s.Offline
      if (!this.ready && this.testDevice) {
        this.clearTest()
      }
      this.nodeIPs = (s.IPs || []).join('  ·  ')
      this.refreshDevices(s)
      this.refreshAccounts(s)
      this.refreshExit(s)
      this.magicDNS = this.ready && s.MagicDNSEnabled === true
      this.dnsActive = this.ready && s.DNSActive === true
      const subnets = this.ready ? s.Subnets || [] : []
      if (this.serviceOpen && (!this.ready || this.subnets.join() !== subnets.join())) {
        this.clearService()
      }
      this.subnets = subnets
      this.trafficText = '子网流量  ↑ ' + traffic(s.SubnetSent || 0) + '   ↓ ' + traffic(s.SubnetReceived || 0)
      this.appliedPolicy = s.AppPolicy || allApps()
      this.nameservers = s.Nameservers || []
      this.searchDomains = s.SearchDomains || []
      this.appliedDNS = s.Options?.AcceptDNS === true
      this.appliedRoutes = s.Options?.AcceptRoutes === true
      if (s.State === 'Failed') {
        this.readSettings()
        this.phase = '连接失败 · ' + s.Error
      } else if (s.State === 'Stopped') {
        this.phase = '未连接'
      } else if (s.State === 'Switching') {
        this.phase = '正在更新登录状态…'
      } else if (s.State === 'ChooseLogin') {
        this.phase = '选择登录方式'
      } else if (s.State === 'SignedOut') {
        this.phase = '已退出 · 可切换或添加账号'
      } else if (s.State === 'WaitingForNetwork') {
        this.phase = '正在等待可用网络…'
      } else if (s.Offline) {
        this.phase = '已暂停 · 等待网络恢复'
      } else if (s.State === 'NeedsLogin') {
        this.phase = this.login ? '请登录以连接网络' : s.Error || (s.URL ? '登录链接不可用，请重新登录' :
          (s.Login?.WithKey ? '正在验证授权密钥…' : '正在获取登录链接…'))
      } else if (s.State === 'Running') {
        this.phase = s.Attached ? '已连接 · VPN 已就绪' : '节点在线 · 等待路由'
      } else if (s.State === 'NeedsMachineAuth') {
        this.phase = '请在管理控制台批准此设备'
      } else {
        this.phase = '连接中 · ' + s.State
      }
    } catch (e) {
      // No snapshot exists on first launch.
    }
  }

  private async connect(loginOnly: boolean = false): Promise<void> {
    if (this.connected || this.busy) {
      return
    }
    this.busy = true
    const attempt = ++this.attempt
    try {
      this.readSettings()
      if (this.admin.Invalid) {
        this.phase = '企业配置无效，请联系管理员'
        return
      }
      const invalidPolicy = policyIssue(this.policy)
      if (invalidPolicy) {
        this.phase = invalidPolicy
        this.section = '网络'
        return
      }
      if (await vpnActive()) {
        this.phase = '已有 VPN 正在运行'
        return
      }
      this.dismissIntro()
      this.since = Date.now()
      this.connected = true
      this.awaitingStart = true
      this.phase = '等待系统授权…'
      const request = loginOnly ? 'CHOOSE_LOGIN' : 'CONNECT'
      update(this.dir(), request)
      this.authorization.observe(() => {
        try {
          if (attempt !== this.attempt || read(this.dir()) !== request) {
            return
          }
          this.attempt++
          this.awaitingStart = false
          this.busy = false
          this.connected = false
          this.phase = '已取消 VPN 授权，可再次点连接重试'
          update(this.dir(), 'STOP')
        } catch (e) {}
      })
      await vpnExtension.startVpnExtensionAbility(VPN)
      if (DEBUG && attempt === this.attempt) {
        hilog.info(0x0001, LOG_TAG, 'VPN start requested')
      }
    } catch (e) {
      if (attempt !== this.attempt) {
        return
      }
      this.awaitingStart = false
      this.authorization.clear()
      this.phase = '无法启动 VPN · ' + (e as BusinessError).code
      this.connected = false
      try {
        if (read(this.dir()) === (loginOnly ? 'CHOOSE_LOGIN' : 'CONNECT')) {
          update(this.dir(), 'STOP')
          await startFailure(this.dir())
        }
      } catch (ignored) {}
    } finally {
      if (attempt === this.attempt) {
        this.busy = false
      }
    }
  }

  private async disconnect(reset: boolean): Promise<void> {
    this.attempt++
    this.awaitingStart = false
    this.authorization.clear()
    this.vpnAttached = false
    this.ready = false
    this.applyingNetwork = false
    this.clearTest()
    this.clearService()
    this.stopping = true
    this.busy = true
    this.previous = ''
    this.login = ''
    this.nodeIPs = ''
    this.refreshDevices({ State: 'Stopped' })
    this.refreshExit({ State: 'Stopped' })
    this.subnets = []
    this.magicDNS = false
    this.dnsActive = false
    this.connected = false
    this.refreshAccounts({ State: reset ? 'Stopped' : 'Interrupted' })
    if (reset) {
      if (this.recoveryWanted) {
        this.setRecovery(this.recoverOnLaunch, false)
      }
      this.phase = '未连接'
    }
    let reason = reset ? '' : this.phase
    try {
      update(this.dir(), 'STOP')
      this.cards.observe(this.dir())
    } catch (e) {
      reason = (reason ? reason + '。' : '') + '停止请求未能保存'
      this.phase = reason
    }
    try {
      await vpnExtension.stopVpnExtensionAbility(VPN)
    } catch (e) {
      if (DEBUG) {
        hilog.warn(0x0001, LOG_TAG, 'VPN stop result %{public}d', (e as BusinessError).code)
      }
      this.phase = await stopMessage(reason, vpnActive)
    } finally {
      this.stopping = false
      this.busy = false
    }
  }

  private async browse(): Promise<void> {
    this.refresh()
    if (!this.connected || this.offline || !browserReady(this.accountStage, this.signIn, Date.now()) || this.accountPending ||
      !allowedLink(this.login, this.loginServer)) {
      return
    }
    try {
      const ctx = this.getUIContext().getHostContext() as common.UIAbilityContext
      await ctx.openLink(this.login, { appLinkingOnly: false })
    } catch (e) {
      this.phase = '浏览器打开失败 · ' + (e as BusinessError).code
    }
  }

  private dismissIntro(): void {
    if (this.intro) {
      this.intro = false
      try {
        finishIntro(this.dir())
      } catch (e) {
        this.settingsError = '未能保存引导设置'
      }
    }
  }

  private async organizationHelp(): Promise<void> {
    const url = this.admin.Support || ''
    if (!this.admin.Active || !url.startsWith('https://')) {
      return
    }
    try {
      const ctx = this.getUIContext().getHostContext() as common.UIAbilityContext
      await ctx.openLink(url, { appLinkingOnly: false })
    } catch (e) {
      this.settingsError = '组织支持页面打开失败'
    }
  }

  private async accountWeb(target: string): Promise<void> {
    const url = accountPage(this.loginServer, target, this.ready && this.device?.TailnetOwner === true)
    if (!url || this.deviceLab || !this.connected || this.accountPending || this.stopping) {
      return
    }
    try {
      const ctx = this.getUIContext().getHostContext() as common.UIAbilityContext
      await ctx.openLink(url, { appLinkingOnly: false })
    } catch (e) {
      this.accountError = '浏览器打开失败'
    }
  }

  aboutToDisappear(): void {
    this.appeared = false
    this.authorization.clear()
    clearInterval(this.timer)
  }

  onPageHide(): void {
    this.loginQR = false
    this.review = undefined
  }

  onPageShow(): void {
    if (this.appeared) {
      this.readSettings()
      this.refresh()
      this.cards.observe(this.dir())
    }
  }

  onBackPress(): boolean {
    if (this.loginQR) {
      this.loginQR = false
      return true
    }
    if (this.review) {
      this.review = undefined
      return true
    }
    if (this.linkedDevice || this.linkError) {
      this.linkedDevice = ''
      this.linkError = ''
      return true
    }
    if (this.focusInbox && this.section === '文件') {
      this.focusInbox = false
      return true
    }
    return false
  }

  private syncPrivacy(): void {
    const revision = ++this.privacyRevision
    const sensitive = this.loginForm || this.loginQR
    this.privacyWarning = false
    try {
      window.getLastWindow(this.getUIContext().getHostContext()!).then((w: window.Window) => {
        if (this.privacyRevision === revision) {
          return w.setWindowPrivacyMode(sensitive)
        }
        return Promise.resolve()
      }).catch(() => {
        if (this.privacyRevision === revision) {
          this.privacyWarning = sensitive
        }
      })
    } catch (e) {
      this.privacyWarning = sensitive
    }
  }

  private async runVpn(): Promise<void> {
    if (this.busy || this.connected) {
      return
    }
    this.busy = true
    let requested = false
    let error = ''
    const started = Date.now()
    try {
      if (await vpnActive()) {
        this.detail = '已有 VPN 连接，未启动测试。'
        return
      }
      const dir = this.getUIContext().getHostContext()!.filesDir
      update(dir, 'RUNNING 等待系统授权')
      this.detail = '等待系统授权'
      this.authorization.observe(() => { error = '已取消 VPN 授权' })
      vpnExtension.startVpnExtensionAbility(VPN).catch((e: BusinessError) => {
        error = '启动失败 ' + e.code + ' ' + e.message
      })
      requested = true
      while (Date.now() - started < 45000) {
        if (error.length > 0) {
          this.detail = error
          return
        }
        await new Promise<void>((resolve) => setTimeout(resolve, 250))
        const value = read(dir)
        if (value.startsWith('RUNNING ')) {
          this.detail = value.substring(8)
          continue
        }
        this.detail = value
        if (value.startsWith('PASS') && value.endsWith(' released')) {
          this.detail = 'UDP 往返成功 · VPN 已释放\n' + value
        }
        return
      }
      this.detail = '未收到测试结果，请检查 VPN 授权。'
      update(dir, 'FAIL timeout')
    } catch (e) {
      const err = e as BusinessError
      this.detail = '启动失败 ' + err.code + ' ' + err.message
    } finally {
      this.authorization.clear()
      if (requested) {
        try {
          vpnExtension.stopVpnExtensionAbility(VPN).catch((err: BusinessError) => {
            hilog.debug(0x0001, LOG_TAG, 'Stop result %{public}d', err.code)
          })
        } catch (err) {
          hilog.warn(0x0001, LOG_TAG, 'Stop request failed')
        }
      }
      this.busy = false
      hilog.info(0x0001, LOG_TAG, 'VPN_UI %{public}s', this.detail)
    }
  }

  aboutToAppear(): void {
    const direct = AppStorage.get<boolean>('launcherStart') === true &&
      !this.openSection && !this.pendingShare && !this.quickRequest && !this.pendingExternal
    AppStorage.setOrCreate('launcherStart', false)
    this.readSettings()
    this.userCAs = loadUserCAs(this.dir())
    this.oneTap = directShortcuts(this.dir())
    const recovery = loadRecovery(this.dir())
    this.recoverOnLaunch = recovery.enabled
    this.recoveryWanted = recovery.wanted
    if (DEBUG) {
      this.check()
    }
    this.refresh()
    this.cards.observe(this.dir())
    this.appeared = true
    this.navigate()
    this.reviewRequest()
    this.onShare()
    this.intro = !this.admin.HideIntro && !this.admin.AutoLogin && !this.pendingShare &&
      !this.quickRequest && showIntro(this.dir())
    if (policyIssue(this.policy)) {
      this.section = '网络'
    }
    if (direct && this.admin.AutoLogin && !this.connected && !this.busy) {
      this.connect()
    } else if (direct && this.recoverOnLaunch && this.recoveryWanted && !this.connected && !this.busy) {
      // A single foreground launch may resume a previous successful connection.
      // User disconnect, account changes and a denied attempt all disarm it.
      this.setRecovery(true, false)
      this.connect()
    }
    this.timer = setInterval(() => this.refresh(), 600)
  }

  private check(): void {
    let completed = 0
    let value = ''
    try {
      for (let i = 0; i < BATCH; i++) {
        value = probe.routes()
        if (value !== EXPECTED) {
          break
        }
        completed++
      }
      this.result = value
      this.core = probe.core()
      hilog.info(0x0001, LOG_TAG, 'CORE_PROBE %{public}s', this.core)
      this.local = probe.localFD()
      hilog.info(0x0001, LOG_TAG, 'FD_PROBE %{public}s', this.local)
    } catch (e) {
      this.result = (e as Error).message
    }
    this.runs += completed
    hilog.info(0x0001, LOG_TAG, 'GO_PROBE %{public}s calls=%{public}d result=%{public}s',
      completed === BATCH ? 'PASS' : 'FAIL', completed, this.result)
  }

  @Builder
  hostPanel() {
    if (this.hosting) {
      if (this.hostActive) {
        Text(this.hostTraffic).id('hostTraffic').fontSize(14).fontColor('#E2FAF5')
        Text(this.hostDNS ? '出口 DNS 使用本机当前网络的解析服务。' : '当前网络没有可用的 DNS，其他设备可能无法解析域名。')
          .id('hostDNS').fontSize(14).lineHeight(21).fontColor(this.hostDNS ? '#B7CFD4' : '#FFD5C2')
      } else if (!this.hostApproved) {
        Text('请在 Tailscale 管理控制台批准本机作为出口节点。获批后，其他设备可选择本机上网。')
          .fontSize(14).lineHeight(21).fontColor('#B7CFD4')
      }
      Button('停止发布本机出口').id('hostStop').width('100%').height(42)
        .enabled(!this.exitPending && !this.applyingNetwork).backgroundColor('#DFEBE9').fontColor('#102D37')
        .onClick(() => { this.setExit('', false, false) })
    } else if (this.confirmHost) {
      Text('获批后，获授权的设备可通过本机的公网 IP 上网，会消耗流量和电量。重新连接后将继续发布。')
        .fontSize(14).lineHeight(21).fontColor('#FFD5C2')
      Row({ space: 12 }) {
        Button('取消').id('hostCancel').height(42).layoutWeight(1)
          .backgroundColor('#28525C').fontColor('#E2FAF5')
          .onClick(() => { this.confirmHost = false })
        Button('确认发布').id('hostConfirm').height(42).layoutWeight(1)
          .enabled(!this.exitPending && !this.applyingNetwork).backgroundColor('#63E5C5').fontColor('#102D37')
          .onClick(() => { this.setExit('', false, true) })
      }.width('100%')
    } else {
      Button('发布本机为出口节点').id('hostStart').width('100%').height(42)
        .enabled(!this.exitPending && !this.applyingNetwork).backgroundColor('#28525C').fontColor('#E2FAF5')
        .onClick(() => { this.confirmHost = true })
    }
  }

  @Builder
  exitPanel() {
    Column({ space: 12 }) {
      Row({ space: 12 }) {
        Column({ space: 4 }) {
          Text('出口节点').fontSize(17).fontWeight(FontWeight.Medium).fontColor('#F4FBFA')
          Text(this.exitState()).id('exitState').fontSize(14)
            .fontColor(this.exitID && !this.exitAvailable ? '#FFD5C2' :
              this.exitActive || this.hostActive ? '#63E5C5' : '#B7CFD4')
        }.alignItems(HorizontalAlign.Start).layoutWeight(1)
        if (this.ready && !this.admin.ExitNode) {
          Button(this.exitOpen ? '收起' : '管理').id('exitPanel').height(36)
            .fontSize(14).backgroundColor('#28525C').fontColor('#E2FAF5')
            .onClick(() => {
              this.exitOpen = !this.exitOpen
              this.confirmHost = false
            })
        }
      }.width('100%')
      if (this.admin.ExitNode) {
        Text(this.ready && !this.exitAvailable ? '组织指定的出口暂不可用，互联网访问可能中断。请联系管理员。' :
          '组织已指定出口节点。').fontSize(14).lineHeight(21).fontColor('#B7CFD4')
      } else if (this.ready && this.exitID && !this.exitAvailable) {
        Text((this.exitName ? this.exitName + ' 暂不可用。' : '') +
          '互联网访问可能中断。可等待节点恢复、改选其他出口，或停止使用。')
          .fontSize(14).fontColor('#FFD5C2')
      }
      if (this.ready && !this.admin.ExitNode && !this.admin.HidePicker && !this.hosting && !this.confirmHost) {
        if (this.exitID) {
          Button('暂停使用出口').id('exitPause').height(36).fontSize(14).backgroundColor('#28525C')
            .enabled(!this.exitPending && !this.applyingNetwork && !this.accountPending && !this.busy)
            .onClick(() => { this.setExit(this.exitAuto ? '' : this.exitID, this.exitLAN, undefined, this.exitAuto, false) })
          if (this.exitOpen) {
            Text('暂停后互联网流量将改走本地网络，保留本次选择和局域网设置。').fontSize(14)
              .lineHeight(21).fontColor('#CDE4E8')
          }
        } else if (this.pausedExit) {
          Text('互联网流量当前走本地网络。' + (this.pausedExit.Available ?
            (this.pausedExit.AllowLAN ? '恢复后允许直连局域网。' : '恢复后局域网流量也通过出口。') :
            '上次选择的出口暂不可用。')).id('pausedDetails').fontSize(14).lineHeight(21).fontColor('#CDE4E8')
          Row({ space: 8 }) {
            Button('恢复使用').id('exitResume').height(36).fontSize(14).backgroundColor('#00715F')
              .enabled(this.pausedExit.Available && !this.exitPending && !this.applyingNetwork && !this.accountPending && !this.busy)
              .onClick(() => {
                const p = this.pausedExit
                if (p?.Available) {
                  this.setExit(p.ID, p.AllowLAN, undefined, p.Auto, true)
                }
              })
            Button('清除选择').id('exitForget').height(36).fontSize(14).backgroundColor('#28525C')
              .enabled(!this.exitPending && !this.applyingNetwork && !this.accountPending && !this.busy)
              .onClick(() => { this.setExit('', false) })
          }
        }
      }
      if (this.ready && this.exitOpen && !this.admin.ExitNode) {
        if (this.exitID) {
          Button('停止使用出口节点').id('exitStop').width('100%').height(42)
            .enabled(!this.exitPending && !this.applyingNetwork).backgroundColor('#DFEBE9').fontColor('#102D37')
            .onClick(() => { this.setExit('', false) })
          Row({ space: 12 }) {
            Column({ space: 4 }) {
              Text('允许访问本地局域网').fontSize(16).fontColor('#F4FBFA')
              Text(this.exitLAN ? '直连当前网络中的设备' : '局域网流量也通过出口')
                .id('exitLANState').fontSize(13).fontColor('#B7CFD4')
            }.alignItems(HorizontalAlign.Start).layoutWeight(1)
            Toggle({ type: ToggleType.Switch, isOn: this.exitLAN }).id('exitLAN')
              .enabled(this.exitAvailable && !this.exitPending && !this.applyingNetwork &&
                typeof this.admin.LAN !== 'boolean').selectedColor('#007F6E')
              .onChange((value: boolean) => {
                if (value !== this.exitLAN) {
                  this.setExit(this.exitAuto ? '' : this.exitID, value, undefined, this.exitAuto)
                }
              })
          }.width('100%')
        }
        if (!this.exitID && (this.hosting || !this.admin.HideHosting)) {
          this.hostPanel()
        }
        if (!this.admin.HidePicker && !this.hosting && !this.confirmHost && this.exitList.length > 0) {
          Text('选择后，互联网流量将通过该节点。下次连接会沿用本次选择。')
            .fontSize(14).lineHeight(21).fontColor('#B7CFD4')
          if (!this.dnsActive) {
            Text('当前使用系统 DNS，域名查询可能不经过出口。').fontSize(14).fontColor('#FFD5C2')
          } else if (this.exitActive) {
            Text('域名解析遵循 Tailscale 的出口 DNS 策略。').fontSize(14).fontColor('#B7CFD4')
          }
          ExitChooser({ nodes: this.exitList, selected: this.exitID, automatic: this.exitAuto,
            locked: !!this.exitPending || this.applyingNetwork || !!this.accountPending,
            choose: (id: string, auto: boolean) => this.setExit(id, this.exitLAN, undefined, auto) })
        } else if (!this.admin.HidePicker && !this.hosting && !this.confirmHost && !this.exitID) {
          Text('如需使用其他设备的出口，请先在该设备上发布，并在 Tailscale 管理控制台批准。')
            .fontSize(14).lineHeight(21).fontColor('#B7CFD4')
        }
      }
      if (this.exitError) {
        Text(this.exitError).id('exitError').fontSize(14).fontColor('#FFD5C2')
      }
    }.width('100%').alignItems(HorizontalAlign.Start).padding(18).backgroundColor('#173B45').borderRadius(18)
  }

  @Builder
  networkPanel() {
    if (this.exitFirst) {
      this.exitPanel()
    }
    Column({ space: 12 }) {
      Row({ space: 12 }) {
        Column({ space: 4 }) {
          Text('Tailscale DNS').fontSize(17).fontWeight(FontWeight.Medium).fontColor('#F4FBFA')
          Text(this.dnsState()).id('dnsState').fontSize(14).fontColor('#B7CFD4')
        }.alignItems(HorizontalAlign.Start).layoutWeight(1)
        Toggle({ type: ToggleType.Switch, isOn: this.acceptDNS }).id('dnsToggle')
          .enabled(!this.busy && !this.applyingNetwork && typeof this.admin.DNS !== 'boolean').selectedColor('#007F6E')
          .onChange((value: boolean) => { this.setOptions(value, this.acceptRoutes) })
      }.width('100%')
      if (this.device?.DNS) {
        DNSPanel({ dns: this.device.DNS, suffix: this.device.DNSSuffix, addresses: this.nameservers,
          search: this.searchDomains, active: this.dnsActive })
      }
      Divider().color('#34545D')
      Row({ space: 12 }) {
        Column({ space: 4 }) {
          Text('接受子网路由').fontSize(17).fontWeight(FontWeight.Medium).fontColor('#F4FBFA')
          Text(this.ready ? (this.appliedRoutes ? '已应用 ' + this.subnets.length + ' 条路由' : '已关闭') :
            (this.acceptRoutes ? '使用其他设备共享并获批的网段' : '连接后不接收子网路由'))
            .id('routeState').fontSize(14).fontColor('#B7CFD4')
        }.alignItems(HorizontalAlign.Start).layoutWeight(1)
        Toggle({ type: ToggleType.Switch, isOn: this.acceptRoutes }).id('routeToggle')
          .enabled(!this.busy && !this.applyingNetwork && typeof this.admin.Routes !== 'boolean').selectedColor('#007F6E')
          .onChange((value: boolean) => { this.setOptions(this.acceptDNS, value) })
      }.width('100%')
      if (this.subnets.length) {
        Text(this.subnets.join('  ·  ')).id('subnets').fontSize(14).fontColor('#DEECEF')
          .copyOption(CopyOptions.LocalDevice)
        Text(this.trafficText).id('subnetBytes').fontSize(13).fontColor('#B7CFD4')
      }
      if (this.ready) {
        Button(this.serviceOpen ? '收起服务测试' : '测试服务路由').id('servicePanel').height(36)
          .fontSize(14).backgroundColor('#28525C').fontColor('#E2FAF5')
          .onClick(() => {
            if (this.serviceOpen) {
              this.clearService()
            } else {
              this.serviceOpen = true
            }
          })
        if (this.serviceOpen) {
          Text(supportsHTTPSCheck() ? '域名使用 HTTPS HEAD，不跟随重定向。子网 IP 和端口只测试 TCP 握手。' :
            '域名测试 TCP 443。子网 IP 需指定端口。').fontSize(13).fontColor('#B7CFD4')
          TextInput({ text: this.serviceHost, placeholder: '域名或子网 IP:端口' }).id('serviceHost')
            .maxLength(262).enabled(!this.checkingService).backgroundColor('#F4FBFA').fontColor('#102D37')
            .onChange((text: string) => {
              this.serviceHost = text
              this.serviceResult = ''
            })
          Button('开始测试').id('serviceCheck')
            .enabled(!this.checkingService && this.serviceHost.length > 0).height(42).width('100%')
            .backgroundColor('#63E5C5').fontColor('#102D37').onClick(() => { this.testService() })
          if (this.serviceResult) {
            Text(this.serviceResult).id('serviceResult').fontSize(14).lineHeight(22).fontColor('#DEECEF')
          }
        }
      }
      if (!this.deviceLab) {
        Divider().color('#34545D')
        if (fixedApps(this.admin)) {
          Text('组织应用分流 · ' + policyLabel(this.policy)).fontColor('#CDE4E8').fontSize(15)
          Text(this.policy.Bundles.join('、')).fontSize(14).fontColor('#B7CFD4')
        } else {
          AppPolicyPanel({ rule: this.policy, locked: this.busy || this.applyingNetwork,
            save: (rule: AppPolicy) => this.setAppPolicy(rule) })
        }
      }
      if (this.settingsError) {
        Text(this.settingsError).fontSize(14).fontColor('#FFD5C2')
      }
      if (this.connected && (this.acceptDNS !== this.appliedDNS || this.acceptRoutes !== this.appliedRoutes ||
        (!this.deviceLab && !samePolicy(this.policy, this.appliedPolicy)))) {
        Text(this.ready ? '保留当前账号和会话。更新系统路由或应用名单时，流量可能短暂经过普通网络。' :
          '设置已保存，连接就绪后可应用。')
          .fontSize(14).fontColor('#FFD5C2')
        Button(this.applyingNetwork ? '正在应用…' : '应用网络设置').id('applyOptions').height(44).width('100%')
          .backgroundColor('#63E5C5').fontColor('#102D37')
          .enabled(this.ready && !this.busy && !this.applyingNetwork && !this.accountPending && !this.exitPending &&
            !this.actionPending && !this.admin.Invalid && !policyIssue(this.policy))
          .onClick(() => { this.applyOptions() })
      }
    }.width('100%').alignItems(HorizontalAlign.Start).padding(18).backgroundColor('#173B45').borderRadius(18)
    if (!this.exitFirst) {
      this.exitPanel()
    }
    if (this.ready && this.shared) {
      SubnetPanel({ host: this.shared, traffic: this.shareTraffic, blocked: this.device?.ShieldsUp === true,
        locked: !!this.actionPending || !!this.exitPending || !!this.accountPending || this.applyingNetwork || this.busy,
        submit: (old: string, value: string) => this.deviceAction(value ? 'publish-route' : 'withdraw-route',
          '', false, value, old) })
    }
  }

  @Builder
  trustPanel() {
    Column({ space: 9 }) {
      Row({ space: 10 }) {
        Column({ space: 4 }) {
          Text('用户安装的 CA 证书').fontSize(17).fontColor('#F4FBFA')
          Text(this.userCAs ? (this.connected ? '本次连接已加载 ' + this.caCount + ' 个用户 CA' : '下次连接时加载') :
            '默认关闭。仅在自建服务器使用私有证书时开启。')
            .fontSize(14).lineHeight(20).fontColor('#B7CFD4')
        }.alignItems(HorizontalAlign.Start).layoutWeight(1)
        Button(this.userCAs ? '关闭' : '启用').id('caToggle').height(36).fontSize(14)
          .enabled(!this.connected && !this.busy && !this.applyingNetwork && !this.caPrompt)
          .backgroundColor('#28525C').onClick(() => {
            if (this.userCAs) {
              this.setUserCAs(false)
            } else {
              this.caPrompt = true
            }
          })
      }.width('100%')
      if (this.connected) {
        Text('断开后可更改。系统证书有更新时请重新连接。').fontSize(14).fontColor('#B7CFD4')
      }
      if (this.caPrompt) {
        Text('所有账号连接协调服务器和中继时，将额外信任当前用户和设备管理员安装的 CA。能签发这些证书的人可能冒充服务器。请先核实证书来源。')
          .id('caWarning').fontSize(14).lineHeight(21).fontColor('#FFD5C2')
        Row({ space: 12 }) {
          Button('取消').id('cancelCA').layoutWeight(1).height(38).fontSize(15).backgroundColor('#28525C')
            .onClick(() => { this.caPrompt = false })
          Button('确认信任').id('confirmCA').layoutWeight(1).height(38).fontSize(15).backgroundColor('#007F6E')
            .onClick(() => { this.setUserCAs(true) })
        }.width('100%')
      }
    }.width('100%').alignItems(HorizontalAlign.Start)
  }

  private setUserCAs(enabled: boolean): void {
    this.caPrompt = false
    if (this.connected || this.busy || this.applyingNetwork) {
      return
    }
    try {
      saveUserCAs(this.dir(), enabled)
      this.userCAs = enabled
      this.settingsError = ''
    } catch (e) {
      this.settingsError = '更改用户 CA 信任失败，请检查系统证书设置'
    }
  }

  @Builder
  settingsPanel() {
    if (this.admin.Active) {
      Column({ space: 8 }) {
        Text(this.admin.Organization || '组织管理').fontSize(17).fontColor('#F4FBFA')
        if (this.admin.Caption) {
          Text(this.admin.Caption).fontSize(14).fontColor('#B7CFD4')
        }
        if (managedControls(this.admin)) {
          Text('组织管理的设置  ·  ' + managedControls(this.admin)).fontSize(14).lineHeight(21).fontColor('#B7CFD4')
        }
        if (this.admin.Support) {
          Text(this.admin.Support + ' ↗').fontSize(14).fontColor('#63E5C5')
            .onClick(() => { this.organizationHelp() })
        }
        if (this.admin.Hardware) {
          Text('设备认证已启用。系统密钥库为此设备签名，私钥保留在本机。').fontSize(14)
            .lineHeight(21).fontColor('#CDE4E8')
        }
        if (this.admin.Posture) {
          Text('组织开启了设备状态检查。协调服务器可请求组织提供的设备序列号。').fontSize(14)
            .lineHeight(21).fontColor('#CDE4E8')
        }
      }.width('100%').alignItems(HorizontalAlign.Start)
      Divider().color('#34545D')
    }
      Row({ space: 12 }) {
        Column({ space: 4 }) {
          Text('打开应用时恢复连接').fontSize(17).fontColor('#F4FBFA')
          Text('仅恢复上次意外中断的连接，手动断开后保持关闭。').fontSize(14).fontColor('#B7CFD4')
        }.alignItems(HorizontalAlign.Start).layoutWeight(1)
        Toggle({ type: ToggleType.Switch, isOn: this.recoverOnLaunch }).id('resumeToggle')
          .selectedColor('#007F6E').enabled(!this.busy && !this.applyingNetwork && !this.deviceLab)
          .onChange((value: boolean) => this.setRecovery(value, this.ready))
      }.width('100%')
    if (!this.deviceLab) {
      Row({ space: 12 }) {
        Column({ space: 4 }) {
          Text('桌面快捷方式一步连接或断开').fontSize(17).fontColor('#F4FBFA')
          Text(!this.ready && !this.oneTap ? '成功连接后可开启。默认需要在应用内确认。' :
            '长按应用图标选择连接或断开，跳过应用内确认。传输文件时仍需确认。系统授权不受影响。')
            .fontSize(14).lineHeight(20).fontColor('#B7CFD4')
        }.alignItems(HorizontalAlign.Start).layoutWeight(1)
        Toggle({ type: ToggleType.Switch, isOn: this.oneTap }).id('shortcutToggle')
          .selectedColor('#007F6E').enabled(!this.busy && !this.applyingNetwork &&
            (this.oneTap || (this.ready && !this.admin.ForceEnabled))).onChange((v: boolean) => this.setOneTap(v))
      }.width('100%')
      Row({ space: 12 }) {
        Column({ space: 4 }) {
          Text('桌面服务卡片').fontSize(17).fontColor('#F4FBFA')
          Text('显示上次更新的连接状态，点按可管理连接或切换出口。').fontSize(14)
            .lineHeight(20).fontColor('#B7CFD4')
        }.alignItems(HorizontalAlign.Start).layoutWeight(1)
        Button('添加卡片').id('addCard').fontSize(14).backgroundColor('#245662').onClick(() => {
          this.settingsError = ''
          if (!openCardManager()) {
            this.settingsError = '请长按桌面应用图标，选择服务卡片。'
          }
        })
      }.width('100%')
      Divider().color('#34545D')
      this.trustPanel()
    }
    if (this.settingsError) {
      Text(this.settingsError).fontSize(14).fontColor('#FFD5C2')
    }
    Divider().color('#34545D')
    if (!this.admin.HideLock) {
      LockPanel({ status: this.device?.Lock, ready: this.ready, locked: this.busy || this.applyingNetwork ||
        !!this.actionPending || !!this.exitPending || !!this.accountPending,
        refresh: () => { this.deviceAction('lock-status', '', false, '') } })
      Divider().color('#34545D')
    }
    if (!this.deviceLab) {
      PermissionsPanel({ attached: this.vpnAttached, automatic: this.files?.Automatic === true })
      Divider().color('#34545D')
      AlertsPanel({ lead: this.admin.NoticeMS ?? 86400000 })
      Divider().color('#34545D')
      SupportPanel({ session: this.exitSession, managed: this.admin.Active === true, remote: this.support,
        locked: !this.ready || this.busy || this.applyingNetwork || !!this.actionPending || !!this.exitPending ||
          !!this.accountPending || this.reauthenticating,
        submit: (session: string, command: string, on: boolean) => {
          if (session && session === this.exitSession && this.support && !this.admin.Active && !this.deviceLab) {
            this.deviceAction(command, '', on, '')
          }
        } })
      Divider().color('#34545D')
    }
    if (DEBUG && !this.admin.HideTests) {
      Button(this.diagnostics ? '收起诊断' : '网络诊断').backgroundColor('#214652').fontColor('#CDE4E8')
        .onClick(() => { this.diagnostics = !this.diagnostics })
    } else {
      Row() {
        Text('开源组件与版权声明').fontSize(15).fontColor('#B7CFD4').layoutWeight(1)
        Button(this.notices.length ? '收起许可' : '开源许可').id('notices').fontSize(14).height(40)
          .backgroundColor('#214652').fontColor('#CDE4E8').onClick(() => this.toggleNotices())
      }.width('100%')
      if (this.noticesFailed) {
        Text('无法读取开源许可').fontSize(14).fontColor('#F7BCAC')
      }
      ForEach(this.notices, (notice: Notice) => {
        Column({ space: 10 }) {
          Text(notice.name).fontSize(15).fontColor('#63E5C5').width('100%').padding({ top: 8, bottom: 8 })
            .onClick(() => { this.expandedNotice = this.expandedNotice === notice.name ? '' : notice.name })
          if (this.expandedNotice === notice.name) {
            Text(notice.body).fontSize(14).lineHeight(21).fontColor('#CDE4E8').copyOption(CopyOptions.LocalDevice)
          }
        }.width('100%').alignItems(HorizontalAlign.Start)
      }, (notice: Notice) => notice.name)
    }
    if (DEBUG && this.diagnostics && !this.admin.HideTests) {
      Text('ArkTS  →  N-API  →  Go  ·  ARM64').fontSize(15).fontColor('#B7CFD4')
      Column({ space: 14 }) {
        Text(this.result === EXPECTED ? '✓  路由计算通过' : '调用结果异常')
          .fontSize(22).fontWeight(FontWeight.Bold).fontColor(this.result === EXPECTED ? '#00715F' : '#AD3422')
        Text('Go 返回的 IPv4 / IPv6 前缀').fontSize(14).fontColor('#48636C')
        Text(this.result.replace(',', '\n')).fontSize(19).lineHeight(30).fontFamily('monospace').fontColor('#102D37')
        Text(this.core.startsWith('PASS') ? '✓  Tailscale 核心加载与节点密钥自检通过' : '核心自检异常 ' + this.core)
          .fontSize(15).fontColor(this.core.startsWith('PASS') ? '#00715F' : '#AD3422')
        Text(this.local === 'PASS socketpair' ? '✓  本地文件描述符收发通过' : '本地收发异常 ' + this.local)
          .fontSize(15).fontColor(this.local === 'PASS socketpair' ? '#00715F' : '#AD3422')
        Divider().color('#D6E5E3')
        Text('本次启动已通过 ' + this.runs + ' 次').fontColor('#48636C').fontSize(14)
      }.width('100%').alignItems(HorizontalAlign.Start).padding(24).backgroundColor('#F4FBFA').borderRadius(24)
      Button('再次验证 100 次').width('100%').height(54).backgroundColor('#63E5C5').fontColor('#102D37')
        .fontWeight(FontWeight.Bold).onClick(() => this.check())
      Divider().color('#34545D')
      Text('TUN 数据通路').fontSize(21).fontWeight(FontWeight.Bold).fontColor(Color.White)
      Text(this.detail).fontSize(15).lineHeight(23).fontColor('#CDE4E8')
      Button(this.busy ? '等待验证完成…' : '启动 VPN 自测').id('vpnTest').enabled(!this.busy && !this.connected && !this.applyingNetwork)
        .width('100%').height(54).backgroundColor('#E2FAF5').fontColor('#102D37')
        .fontWeight(FontWeight.Bold).onClick(() => { this.runVpn() })
    }
  }

  @Builder
  externalPrompt(review: ExternalReview) {
    Scroll() {
      Column({ space: 16 }) {
        Text(review.request.source ? '来自 ' + review.request.source + ' 的请求' : '来源应用未识别').id('externalSource')
          .fontSize(14).fontColor('#426270').maxLines(4)
        Text(review.title).id('externalTitle').fontSize(23).fontWeight(FontWeight.Bold).fontColor('#102D37')
        if (this.reviewFailed || review.error) {
          Text(this.reviewFailed ? '请求已过期或连接状态已变化，请重新发起操作。' : review.error)
            .id('externalError').fontColor('#AD3422').lineHeight(24)
        } else {
          Text(review.detail).id('externalDetail').fontSize(16).lineHeight(24).fontColor('#264653')
          Text('仅在你主动发起此操作时确认。').fontSize(14).fontColor('#87512E')
          Button('确认本次操作').id('externalApprove').width('100%').height(48)
            .fontColor(Color.White).backgroundColor('#0B5D51').onClick(() => this.confirmExternal())
        }
        Button(this.reviewFailed || review.error ? '返回' : '取消').id('externalCancel').width('100%').height(44)
          .fontColor('#102D37').backgroundColor('#DFEBE9').onClick(() => { this.review = undefined })
      }.width('90%').constraintSize({ maxWidth: 430 }).padding(24).alignItems(HorizontalAlign.Start)
        .backgroundColor('#F4FBFA').borderRadius(24)
    }.width('100%').height('100%').backgroundColor('#DD102D37')
  }

  build() {
    Stack() {
      this.workspace()
      if (this.review) {
        this.externalPrompt(this.review)
      }
    }.width('100%').height('100%')
  }

  // Both layouts keep the same component instances. Resizing a window
  // must not discard a draft, restart a transfer or lose a confirmation.
  @Builder
  workspace() {
    Scroll(this.scroll) {
      GridRow({ columns: 12, gutter: { x: 24, y: 14 },
        breakpoints: { value: ['760vp'], reference: BreakpointsReference.ComponentSize } }) {
        GridCol({ span: { xs: 12, sm: 5 } }) {
          this.connectionPanel()
        }
        GridCol({ span: { xs: 12, sm: 7 } }) {
          this.sectionPanel()
        }
      }.width('100%').constraintSize({ maxWidth: 1080 }).alignItems(ItemAlign.Start)
        .padding({ left: 20, right: 20, top: 18, bottom: 36 })
    }.width('100%').height('100%').align(Alignment.Top).backgroundColor('#102D37').enabled(!this.review)
      .accessibilityLevel(this.review ? 'no-hide-descendants' : 'auto')
  }

  @Builder
  connectionButton(compact: boolean) {
    Button(this.connectionTitle()).id('connect').width(compact ? 94 : '100%').height(compact ? 38 : 50)
      .fontSize(compact ? 14 : 16).backgroundColor(this.connected ? '#DFEBE9' : '#102D37')
      .fontColor(this.connected ? '#102D37' : '#FFFFFF')
      .enabled(!this.applyingNetwork && (!this.busy || this.connected) && !(this.ready && this.admin.ForceEnabled))
      .onClick(() => { this.toggleConnection() })
  }

  @Builder
  connectionPanel() {
    Column({ space: 14 }) {
      Row({ space: 8 }) {
        Image($r('app.media.weave_icon')).width(40).height(40)
          .accessibilityLevel('no')
        Text('织径').fontSize(26).fontWeight(FontWeight.Bold).fontColor(Color.White)
        Blank()
        Text('WEAVEPATH').fontSize(13).letterSpacing(2)
          .fontWeight(FontWeight.Medium).fontColor('#63E5C5')
      }.width('100%')
      if (!DEBUG) {
        Text('独立开发的非官方 Tailscale 客户端').fontSize(14).fontColor('#B7CFD4')
      }
      Column({ space: 12 }) {
        if (this.ready && !this.quickRequest && !this.admin.ForceEnabled) {
          Row({ space: 8 }) {
            Text(this.phase).fontSize(18).fontWeight(FontWeight.Bold).fontColor('#0B5D51').layoutWeight(1)
            this.connectionButton(true)
          }.width('100%')
        } else {
          Text(this.phase).id('connectingPhase').fontSize(20).fontWeight(FontWeight.Bold).fontColor('#0B5D51')
        }
        if (this.support?.Until) {
          Button('远程诊断已开启 · 停止上传').id('stopDiagnostics').fontSize(14).height(38)
            .backgroundColor('#FFE0CD').fontColor('#773819')
            .enabled(this.ready && !this.actionPending && !this.exitPending && !this.accountPending && !this.busy)
            .onClick(() => { this.deviceAction('diagnostics', '', false, '') })
        }
        if (this.admin.Invalid || this.admin.Active) {
          Text(this.admin.Invalid ? '企业配置无效，请联系管理员' :
            '由 ' + (this.admin.Organization || '组织') + ' 管理').id('managedBanner')
            .fontSize(14).fontColor(this.admin.Invalid ? '#AD3422' : '#264653')
          if (this.admin.Hardware || this.admin.Posture) {
            Text((this.admin.Hardware ? '使用系统密钥库进行设备认证。' : '') +
              (this.admin.Posture ? '组织允许上报配置中的设备序列号。' : '')).fontSize(14).fontColor('#264653')
          }
        }
        if (this.privacyWarning) {
          Text('系统未能开启防截屏，请勿在共享屏幕时登录。').fontSize(14).fontColor('#AD3422')
        }
        if (this.nodeIPs) {
          Text(this.nodeIPs).fontSize(15).fontColor('#264653').copyOption(CopyOptions.LocalDevice)
        }
        if (this.ready && this.appliedPolicy.Mode !== 'all' && !this.deviceLab) {
          Text('分流中  ·  ' + policyLabel(this.appliedPolicy)).id('policyActive').fontSize(14).fontColor('#0B5D51')
        }
        if (this.reauthenticating && !this.loginForm) {
          Text(this.login ? '请在浏览器或其他设备上完成重新认证' : '正在获取重新认证链接…')
            .id('reauthProgress').fontSize(15).fontColor('#264653')
        }
        if (this.canRefreshLogin && !this.loginForm && this.accounts) {
          Button('重新获取登录链接').id('retryLogin').enabled(!this.offline && !this.accountPending)
            .onClick(() => this.manageAccount('reauth', this.accounts?.Current || ''))
        }
        if (this.accountStage === 'NeedsMachineAuth' && !this.deviceLab && firstParty(this.loginServer)) {
          Button('打开管理控制台 ↗').id('approvalAdmin').onClick(() => this.accountWeb('admin'))
        }
        if (this.login && !this.loginForm && !this.accountPending) {
          if (this.loginServer) {
            Text(this.loginServer).fontSize(14).fontColor('#264653')
          }
          Button('打开浏览器登录').id('login').width('100%').height(50).backgroundColor('#00715F')
            .enabled(!this.offline).onClick(() => { this.browse() })
          if (fitsQR(this.login)) {
            Button(this.loginQR ? '隐藏二维码' : '使用其他设备扫码登录').id('toggleQR').width('100%').height(40)
              .enabled(!this.offline).backgroundColor('#DFEBE9').fontColor('#102D37')
              .onClick(() => { this.loginQR = !this.loginQR })
            if (this.loginQR) {
              Column({ space: 10 }) {
                QRCode(this.login).id('loginQR').width(204).height(204).backgroundColor(Color.White)
                  .color(Color.Black)
                if (deviceCode(this.login, this.loginServer)) {
                  Text('也可在管理控制台添加设备时输入设备码').fontSize(14).fontColor('#264653')
                  Text(deviceCode(this.login, this.loginServer)).id('deviceCode').fontSize(20)
                    .fontWeight(FontWeight.Bold).fontColor('#102D37').copyOption(CopyOptions.None)
                }
                Text('请用自己的设备扫码。登录信息仅供本人使用，请勿转发。').fontSize(14).fontColor('#264653')
              }.width('100%').padding(14).backgroundColor(Color.White).borderRadius(12)
            }
          }
        }
        if (!this.ready || this.quickRequest || this.admin.ForceEnabled) {
          this.connectionButton(false)
        }
        if (this.quickRequest) {
          Button('取消快捷操作').id('cancelShortcut').width('100%').height(36).fontSize(14)
            .fontColor('#0B5D51').backgroundColor('#DFEBE9').onClick(() => { this.quickRequest = '' })
        } else if (!this.connected || (this.accountStage === 'NeedsLogin' && !this.loginForm && !this.deviceLab)) {
          Button('其他登录方式').id('otherLogin').width('100%').height(38).fontSize(15)
            .fontColor('#0B5D51').backgroundColor('#DFEBE9')
            .enabled(!this.busy && !this.applyingNetwork && !this.accountPending)
            .onClick(() => {
              if (this.connected) {
                this.loginForm = true
                this.loginQR = false
              } else {
                this.connect(true)
              }
            })
        }
      }.width('100%').alignItems(HorizontalAlign.Start).padding(18).backgroundColor('#F4FBFA').borderRadius(24)
      if (this.connected && this.accounts && (this.loginForm || this.accountStage === 'ChooseLogin')) {
        LoginPanel({ session: this.exitSession, active: this.ready, error: this.accountError,
          fixedServer: this.admin.Control || '', enrolled: !!this.admin.HasKey,
          locked: this.offline || this.busy || this.applyingNetwork || !!this.accountPending || !!this.exitPending,
          cancel: () => {
            if (this.accountStage === 'ChooseLogin') {
              this.disconnect(false)
              this.phase = '未连接'
            } else {
              this.loginForm = false
            }
          },
          submit: (control: string, key: string) => this.manageAccount('add', '', control, key) })
      }
      Row({ space: 6 }) {
        ForEach(['设备', '网络', '文件', '设置'], (label: string, i: number) => {
          Button(label === '文件' && (this.files?.Unread?.length || this.pendingShare) ? '文件 •' : label)
            .id('section' + i).layoutWeight(1).height(38).fontSize(14)
            .padding({ left: 4, right: 4 })
            .backgroundColor(this.section === label ? '#63E5C5' : '#173B45')
            .fontColor(this.section === label ? '#102D37' : '#CDE4E8')
            .onClick(() => {
              if (label !== this.section && this.ping?.Running) {
                this.deviceAction('stop-ping', this.ping.ID, false, '')
              }
              this.section = label
              this.focusInbox = false
              this.linkedDevice = ''
              this.linkError = ''
              this.caPrompt = false
              this.exitFirst = false
              this.quickRequest = ''
            })
        })
      }.width('100%')
      if (this.connected && this.accounts && !this.loginForm && this.accountStage !== 'ChooseLogin' &&
        (this.accountStage === 'SignedOut' || (this.accounts.Profiles || []).length > 0)) {
        AccountsPanel({ accounts: this.accounts, stage: this.accountStage, error: this.accountError,
          allowReauth: !this.reauthenticating && !this.deviceLab && !this.admin.HasKey,
          tailnetOwner: this.ready && !this.accountPending && this.device?.TailnetOwner === true,
          official: firstParty(this.loginServer) && !this.deviceLab, openWeb: (target: string) => this.accountWeb(target),
          locked: this.offline || this.busy || this.applyingNetwork || !!this.accountPending || !!this.exitPending,
          add: () => { this.loginForm = true },
          submit: (action: string, id: string) => this.manageAccount(action, id) })
      }
    }.width('100%').alignItems(HorizontalAlign.Start)
  }

  @Builder
  sectionPanel() {
    Column({ space: 14 }) {
      if (this.actionError) {
        Text(this.actionError).id('actionError').fontSize(14).fontColor('#FFD5C2')
      }
      if (this.linkError && this.section === '设备') {
        Text(this.linkError).id('linkError').fontSize(14).fontColor('#FFD5C2')
      }
      if (this.section === '网络') {
        this.networkPanel()
      } else if (this.section === '设置') {
        this.settingsPanel()
      } else if (this.section === '文件') {
        if (!this.files) {
          Text(this.pendingShare ? '连接后选择接收设备并确认分享。' : '连接后可使用 Taildrop 收发文件。')
            .fontSize(15).fontColor('#B7CFD4')
          if (this.pendingShare) {
            Button('取消分享').height(38).fontSize(14).backgroundColor('#28525C')
              .onClick(() => { this.pendingShare = '' })
          }
        }
      } else if (this.device) {
        if (this.files?.Unread?.length && this.ready && !this.linkedDevice && !this.accountPending) {
          Row({ space: 10 }) {
            Column({ space: 4 }) {
              Text('Taildrop').fontSize(14).fontColor('#B7CFD4')
              Text(this.files.Unread.length + ' 项新收件').id('newFiles').fontSize(17).fontColor('#F4FBFA')
            }.layoutWeight(1).alignItems(HorizontalAlign.Start)
            Button('查看收件箱').id('viewInbox').height(38).fontSize(14)
              .backgroundColor('#63E5C5').fontColor('#102D37').onClick(() => { this.openSection = 'inbox' })
          }.width('100%').padding(16).backgroundColor('#173B45').borderRadius(18)
        }
        DevicesPanel({ local: this.device, peers: this.peerList, ping: this.ping, usage: this.sessionStats,
          session: this.exitSession,
          allowMenu: (session: string, p: Peer) => this.ready && !this.accountPending &&
            currentMenuPeer(session, this.exitSession, p, this.peerList),
          focusID: this.linkedDevice, closeFocus: () => { this.linkedDevice = '' },
          managedName: !!this.admin.Hostname, managedIncoming: typeof this.admin.Incoming === 'boolean',
          locked: !this.ready || this.busy || this.applyingNetwork || !!this.accountPending || !!this.exitPending ||
            !!this.actionPending,
          testing: this.testing, testDevice: this.testDevice, testResult: this.testResult,
          testPeer: (peer: Peer) => { this.testPeer(peer) },
          submit: (action: string, id: string, enabled: boolean, value: string) =>
            this.deviceAction(action, id, enabled, value) })
      } else if (!this.connected && this.intro) {
        Column({ space: 10 }) {
          Text('第一次连接').id('introTitle').fontSize(19).fontWeight(FontWeight.Medium).fontColor('#F4FBFA')
          Text('1  ·  点上方的“连接 Tailscale”，按系统提示允许建立 VPN。已有其他 VPN 时，请先断开。')
            .lineHeight(22).fontSize(15).fontColor('#CDE4E8')
          Text('2  ·  用浏览器登录，或通过“其他登录方式”选择自己的协调服务器。完成后返回此页面查看设备。')
            .lineHeight(22).fontSize(15).fontColor('#CDE4E8')
          Text('3  ·  在“网络”里调整 DNS、子网和应用分流。使用出口节点前，请确认你信任它。')
            .lineHeight(22).fontSize(15).fontColor('#CDE4E8')
          Button('知道了').id('dismissIntro').height(38).fontSize(15).backgroundColor('#28525C')
            .onClick(() => { this.dismissIntro() })
        }.width('100%').alignItems(HorizontalAlign.Start).padding(18).backgroundColor('#173B45').borderRadius(18)
      } else if (!this.connected) {
        Text('连接后查看本机与网络中的其他设备。').fontSize(15).fontColor('#B7CFD4')
      }
      if (this.files && this.exitSession) {
        FilesPanel({ files: this.files, session: this.exitSession, peers: this.peerList, ack: this.actionSerial,
          inboxFirst: this.focusInbox, showSend: () => { this.focusInbox = false }, visible: this.section === '文件',
          read: (session: string, name: string, revision: string) => {
            if (session === this.exitSession && revision && revision === this.files?.InboxRevision) {
              this.deviceAction('read-inbox', '', false, name, '', revision)
            }
          },
          setAutomatic: (session: string, on: boolean) => session === this.exitSession ?
            this.deviceAction('downloads', '', on, '') : 0,
          blocked: this.device?.ShieldsUp === true, lab: this.deviceLab,
          locked: !this.ready || this.busy || this.applyingNetwork || !!this.accountPending || !!this.exitPending ||
            !!this.actionPending,
          submit: (session: string, action: string, id: string, item: Document, token: string) =>
            session === this.exitSession ?
              this.deviceAction(action, id, false, item.Name, '', token, item.Size) : 0 })
          .visibility(this.section === '文件' ? Visibility.Visible : Visibility.None)
      }
    }.width('100%').alignItems(HorizontalAlign.Start)
  }
}
