// Injected by emulator_core.py only into the disposable QA application.
import { common } from '@kit.AbilityKit'
import { BusinessError } from '@kit.BasicServicesKit'
import { hilog } from '@kit.PerformanceAnalysisKit'
import { fileIo as fs } from '@kit.CoreFileKit'
import { connection, socket } from '@kit.NetworkKit'
import { BUNDLE_NAME } from 'BuildProfile'
import { browserLink, loginRequest } from './vpn/Login'
import { AccountRequest, DeviceAction, ExitRequest, Options } from './vpn/Session'
import type { Peer, PingPath, Snapshot } from './vpn/Client'
import { discard, Document, enableDownloads, inlineItem, newToken, prepareUpload, transferPath } from './vpn/FileTransfers'
import probe from 'librouteprobe.so'

const origin: string = 'https://127.0.0.1:QA_HTTPS_PORT'
const proofPort: number = QA_AUTH_PORT
const inboxName: string = 'QA_TEST_INBOX_NAME'
const responseText: string = '来自电脑\nQA ✓'
const savedPath: string = '/storage/Users/currentUser/Download/' + BUNDLE_NAME + '/' + inboxName

interface Uplink {
  NetID: number
  Name: string
  MTU: number
  IPs: string[]
  Nameservers: string[]
}

interface Bootstrap extends Uplink {
  Dir: string
  Options: Options
  Bundle: string
  LoginOnly: boolean
}

// SDK errors may include paths or authorization metadata. Report only
// the operation and its numeric result to the host's phase recorder.
function qaExists(path: string): boolean {
  try {
    return fs.accessSync(path)
  } catch (e) {
    throw new Error('file access ' + (e as BusinessError).code)
  }
}

function qaText(path: string): string {
  try {
    return fs.readTextSync(path)
  } catch (e) {
    throw new Error('file read ' + (e as BusinessError).code)
  }
}

async function physicalID(): Promise<number> {
  try {
    const net = await connection.getDefaultNet()
    if (net.netId && !(await connection.getNetCapabilities(net)).bearerTypes.includes(connection.NetBearType.BEARER_VPN)) {
      return net.netId
    }
  } catch (e) {
    throw new Error('default network ' + (e as BusinessError).code)
  }
  throw new Error('ordinary emulator network required')
}

function receipt(dir: string, message: string): void {
  // API 20 emulator images may deny hdc shell -b access to the QA sandbox.
  // Publish only the phase, outcome and root count under a per-build test ID.
  if (message.startsWith('PASS ')) {
    const roots = Number(qaText(dir + '/qa-roots'))
    if (!Number.isSafeInteger(roots) || roots < 1) {
      throw new Error('root count')
    }
    message += ' ' + roots
  }
  hilog.info(0x0001, 'WPTest', '%{public}s %{public}s', inboxName.slice(3, 17), message)
}

async function awaitState(dir: string, step: string, condition: (s: Snapshot) => boolean): Promise<Snapshot> {
  let last = ''
  for (let i = 0; i < 120; i++) {
    const raw = probe.snapshot()
    const s = JSON.parse(raw) as Snapshot
    if (raw.includes('/auth/') || raw.includes('wp-hw-v1-') || raw.includes('hwattestpub:')) {
      throw new Error('unsealed material')
    }
    if (s.Files?.SaveError || s.Files?.Job?.Error || s.Action?.Error) {
      throw new Error(step + ' action error')
    }
    if (s.State === 'Failed') {
      throw new Error('failed backend ' + (s.Error || '').split(':')[0])
    }
    const state = step + ' ' + s.State
    if (state !== last) {
      receipt(dir, state)
      last = state
    }
    if (condition(s)) {
      return s
    }
    await new Promise<void>((resolve) => setTimeout(resolve, 200))
  }
  throw new Error('timeout ' + last)
}

function action(req: DeviceAction): void {
  if (probe.action(JSON.stringify(req)) !== 0) {
    throw new Error(req.Action + ' rejected')
  }
}

// The emulator-only library ignores the fd and connects a real datagram
// pair to the normal client. No OS tunnel or permission is involved.
async function packets(dir: string, cold: boolean, s: Snapshot): Promise<void> {
  if (!s.Generation || probe.attach(s.Generation, 0) !== 0) {
    throw new Error('QA attach')
  }
  const result = dir + '/qa-node/qa-tun'
  const prefix = (cold ? 'opened ' : 'created ') + s.Generation + ' '
  let lost = false
  let restored = false
  try {
    for (let i = 0; i < 275; i++) {
      await new Promise<void>((resolve) => setTimeout(resolve, 150))
      if (qaExists(result)) {
        const receiptText = qaText(result)
        if (receiptText.startsWith(prefix)) {
          if (receiptText === prefix + 'DOWN') {
            if (!lost) {
              const empty: Uplink = { NetID: 0, Name: '', MTU: 0, IPs: [], Nameservers: [] }
              if (probe.networkChanged(JSON.stringify(empty)) !== 0) {
                throw new Error('QA link loss')
              }
              lost = true
            }
            continue
          }
          if (receiptText === prefix + 'UP') {
            if (!restored) {
              const physical = await physicalID()
              const back: Uplink = { NetID: physical, Name: 'qa0', MTU: 1500,
                IPs: ['192.0.2.23/24'], Nameservers: ['192.0.2.54'] }
              if (!lost || !physical || probe.networkChanged(JSON.stringify(back)) !== 0) {
                throw new Error('QA link recovery')
              }
              restored = true
            }
            continue
          }
          if (!lost || !restored || receiptText !== prefix + 'PASS') {
            throw new Error(receiptText)
          }
          const view = JSON.parse(probe.snapshot()) as Snapshot
          if (view.Generation !== s.Generation || view.ExitSession !== s.ExitSession) {
            throw new Error('QA handoff replaced session or plan')
          }
          if (!(view.TunSent && view.TunReceived && view.TunSent > (s.TunSent || 0) &&
            view.TunReceived > (s.TunReceived || 0))) {
            throw new Error('QA traffic')
          }
          if (s.Config?.Exit ? (view.SubnetSent || view.SubnetReceived) :
            !(view.SubnetSent && view.SubnetReceived && view.TunSent > view.SubnetSent && view.TunReceived > view.SubnetReceived)) {
            throw new Error('QA subnet accounting')
          }
          receipt(dir, 'PACKETS ' + prefix.trim())
          return
        }
      }
    }
    throw new Error('QA timeout')
  } finally {
    probe.detach()
  }
}

async function changeNetwork(dir: string, before: Snapshot, serial: number, dns: boolean, routes: boolean,
  replacement: boolean): Promise<Snapshot> {
  action({ Session: before.ExitSession!, Serial: serial, Action: 'network-options', ID: '', Value: '', Enabled: false,
    Options: { AcceptDNS: dns, AcceptRoutes: routes } })
  const next = await awaitState(dir, 'network ' + serial, (s: Snapshot) => s.Action?.Serial === serial)
  const plan = next.Config
  if (!plan || (before.Generation !== next.Generation) !== replacement || before.ExitSession !== next.ExitSession ||
    before.Accounts?.Current !== next.Accounts?.Current || before.Exit?.ID !== next.Exit?.ID ||
    before.Exit?.Paused?.ID !== next.Exit?.Paused?.ID || before.Config?.Exit !== plan.Exit ||
    next.Options?.AcceptDNS !== dns || next.Options?.AcceptRoutes !== routes ||
    (dns ? !plan.Nameservers?.includes('100.100.100.100') : !!plan.Nameservers?.length || !!plan.SearchDomains?.length) ||
    (plan.Subnets?.length || 0) !== (routes ? 2 : 0)) {
    throw new Error('live network edit ' + serial)
  }
  return next
}

async function checkRouting(dir: string, cold: boolean): Promise<void> {
  const s = await awaitState(dir, 'routes', (v: Snapshot) => v.State === 'Running' &&
    v.MagicDNSEnabled === true && !!v.Config?.Nameservers?.includes('100.100.100.100') &&
    v.Config?.Subnets?.length === 2 && v.Peers?.length === 1 && !!v.Peers[0].ExitID &&
    (!cold || v.Exit?.Paused?.Available === true))
  const id = s.Peers![0].ExitID!
  if (s.Exit?.ID || s.Config?.Exit || (cold ? s.Exit?.Paused?.ID !== id : !!s.Exit?.Paused)) {
    throw new Error('unexpected exit on startup')
  }
  const disabled = await changeNetwork(dir, s, 1, false, false, true)
  const restored = await changeNetwork(dir, disabled, 2, true, true, true)
  await packets(dir, cold, restored)
  const use: ExitRequest = { Session: s.ExitSession!, Serial: 1, ID: id, AllowLAN: false, Use: cold ? true : undefined }
  if (probe.setExit(JSON.stringify(use)) !== 0) {
    throw new Error('activate exit')
  }
  const full = await awaitState(dir, 'exit', (v: Snapshot) => v.ExitSerial === 1 && !v.ExitError &&
    v.Exit?.ID === id && v.Config?.Exit === true && v.Generation !== s.Generation &&
    v.Config.Routes.includes('0.0.0.0/0') && v.Config.Routes.includes('::/0'))
  const withoutPeers = await changeNetwork(dir, full, 3, true, false, false)
  const withPeers = await changeNetwork(dir, withoutPeers, 4, true, true, false)
  await packets(dir, cold, withPeers)
  // Check encrypted persistence by pausing before the restart, resuming on
  // the second launch, then forgetting the choice altogether.
  const stop: ExitRequest = { Session: full.ExitSession!, Serial: 2, ID: cold ? '' : id, AllowLAN: false,
    Use: cold ? undefined : false }
  if (probe.setExit(JSON.stringify(stop)) !== 0) {
    throw new Error('deactivate exit')
  }
  await awaitState(dir, 'split', (v: Snapshot) => v.ExitSerial === 2 && !v.ExitError && !v.Exit?.ID &&
    (cold ? !v.Exit?.Paused : v.Exit?.Paused?.ID === id) &&
    !!v.Config && !v.Config.Exit && v.Config.Subnets?.length === 2 && v.Generation !== full.Generation)
}

async function checkPing(dir: string): Promise<void> {
  const s = await awaitState(dir, 'ping target', (v: Snapshot) => !!v.Peers?.some((p: Peer) => !!p.CanSend && p.Online))
  const id = s.Peers!.find((p: Peer) => !!p.CanSend && p.Online)!.ID
  const serial = (s.Action?.Serial || 0) + 1
  action({ Session: s.ExitSession!, Serial: serial, Action: 'ping', ID: id, Enabled: false, Value: '' })
  const result = await awaitState(dir, 'ping', (v: Snapshot) => v.Ping?.ID === id && v.Ping?.Serial === serial &&
    v.Action?.Serial === serial && (v.Ping?.Times?.length || 0) >= 2 && !!v.Ping?.Times?.some((t: number) => t >= 0))
  const times = result.Ping!.Times!
  const paths = result.Ping!.Paths
  if (!paths || paths.length !== times.length || paths.some((p: PingPath, i: number) => times[i] < 0 ? !!p.Path :
    !['direct', 'peer-relay', 'derp'].includes(p.Path))) {
    throw new Error('missing ping paths')
  }
  action({ Session: s.ExitSession!, Serial: serial + 1, Action: 'stop-ping', ID: id, Enabled: false, Value: '' })
  await awaitState(dir, 'stop ping', (v: Snapshot) => !v.Ping && v.Action?.Serial === serial + 1)
}

async function exchange(context: common.UIAbilityContext, cold: boolean): Promise<void> {
  const dir = context.filesDir
  const s = await awaitState(dir, 'target', (s: Snapshot) => !!s.Files?.Enabled &&
    !!s.Peers?.some((peer: Peer) => !!peer.CanSend) && s.Config?.Subnets?.length === 2)
  const id = s.Peers!.find((p: Peer) => !!p.CanSend)!.ID
  const session = s.ExitSession!
  const base = s.Action?.Serial || 0
  const token = newToken()
  const path = transferPath(dir, session, token, !cold).replace('/node/file-transfer/', '/qa-node/file-transfer/')
  if (!cold) {
    if (s.Files?.Automatic || !(await enableDownloads(context)) || qaExists(savedPath)) {
      throw new Error('downloads setup')
    }
    action({ Session: session, Serial: base + 1, Action: 'downloads', ID: '', Enabled: true, Value: '' })
    await awaitState(dir, 'downloads', (s: Snapshot) => !!s.Files?.Automatic && s.Action?.Serial === base + 1)
    const item = inlineItem('来自鸿蒙\n第二行 😀')
    await prepareUpload(item, path)
    action({ Session: session, Serial: base + 2, Action: 'send-file', ID: id, Enabled: false, Value: item.Name,
      Token: token, Size: item.Size })
    await awaitState(dir, 'send', (s: Snapshot) => !!s.Files?.Job?.Finished && s.Files.Job.Bytes === item.Size)
    if (qaExists(path)) {
      throw new Error('stale upload')
    }
  }
  const done = await awaitState(dir, 'receive', (s: Snapshot) => !!s.Files?.Automatic &&
    s.Files.Recent?.[0] === id && !!s.Files.Saved?.includes(inboxName) && !s.Files.Saving &&
    !!s.Files.Inbox?.some((d: Document) => d.Name === inboxName))
  if (qaText(savedPath) !== responseText) {
    throw new Error('download mismatch')
  }
  if (!cold) {
    if (done.Files?.Unread?.length !== 1 || done.Files.Unread[0] !== inboxName || !done.Files.InboxRevision) {
      throw new Error('received file not flagged')
    }
    action({ Session: session, Serial: base + 3, Action: 'read-inbox', ID: '', Enabled: false, Value: '',
      Token: done.Files.InboxRevision })
    await awaitState(dir, 'mark read', (s: Snapshot) => s.Action?.Serial === base + 3 &&
      s.Files?.Unread?.length === 0 && s.Files?.Inbox?.length === 1)
  }
  if (cold) {
    if (done.Files?.Unread?.length !== 0 || done.Files.InboxRevision) {
      throw new Error('read state lost on restart')
    }
    const doc = done.Files!.Inbox!.find((d: Document) => d.Name === inboxName)!
    action({ Session: session, Serial: base + 1, Action: 'save-file', ID: '', Enabled: false, Value: doc.Name,
      Token: token, Size: doc.Size })
    await awaitState(dir, 'export', (s: Snapshot) => !!s.Files?.Job?.Finished && s.Files.Job.Bytes === doc.Size)
    if (qaText(path) !== responseText) {
      throw new Error('export mismatch')
    }
    await discard(path)
    action({ Session: session, Serial: base + 2, Action: 'delete-file', ID: '', Enabled: false, Value: doc.Name, Size: doc.Size })
    await awaitState(dir, 'remove', (s: Snapshot) => s.Action?.Serial === base + 2 && !s.Files?.Inbox?.length)
    action({ Session: session, Serial: base + 3, Action: 'downloads', ID: '', Enabled: false, Value: '' })
    await awaitState(dir, 'disable', (s: Snapshot) => s.Action?.Serial === base + 3 && !s.Files?.Automatic)
    if (qaText(savedPath) !== responseText) {
      throw new Error('public copy changed on delete')
    }
    try {
      await fs.unlink(savedPath)
    } catch (e) {
      if ((e as BusinessError).code !== 13900012 || qaText(savedPath) !== responseText) {
        throw new Error('download unlink ' + (e as BusinessError).code)
      }
      // Some API 20 images grant create and read but deny unlink even after
      // re-opening the picker. Only the host can opt into discarding the
      // whole disposable emulator. A regular run must fail on retained data.
      receipt(dir, 'RETAINED 13900012')
      return
    }
    for (let wait = 0; wait < 10 && qaExists(savedPath); wait++) {
      await new Promise<void>((resolve) => setTimeout(resolve, 150))
    }
    if (qaExists(savedPath)) {
      throw new Error('download cleanup')
    }
  }
}

async function authorize(s: Snapshot): Promise<void> {
  if (!s.ExitSession || s.Login?.Control !== origin || !s.URL) {
    throw new Error('wrong control')
  }
  const link = browserLink(s.URL, s.ExitSession, origin, probe.openLogin)
  if (!link.startsWith(origin + '/auth/') || link.length > 200 ||
    browserLink(s.URL, 'wrong-session', origin, probe.openLogin)) {
    throw new Error('login envelope')
  }
  const tcp = socket.constructTCPSocketInstance()
  try {
    await tcp.connect({ address: { address: '127.0.0.1', family: 1, port: proofPort }, timeout: 5000 })
    await tcp.send({ data: link + '\n' })
  } catch (e) {
    throw new Error('authorization callback ' + (e as BusinessError).code)
  } finally {
    try {
      await tcp.close()
    } catch (e) {
      throw new Error('authorization close ' + (e as BusinessError).code)
    }
  }
}

export async function runCoreChecks(context: common.UIAbilityContext): Promise<void> {
  const dir = context.filesDir
  let phase = 'start'
  if (BUNDLE_NAME !== 'pub.cld.weavepath.uitest') {
    return
  }
  try {
    const cold = qaExists(dir + '/qa-node/client.state')
    const settings: Bootstrap = { Bundle: BUNDLE_NAME, Dir: dir + '/qa-node', NetID: await physicalID(),
      Name: 'qa0', IPs: ['192.0.2.22/24'], Nameservers: ['192.0.2.53'], MTU: 1500,
      Options: { AcceptDNS: true, AcceptRoutes: true },
      LoginOnly: !cold }
    phase = 'clientStart'
    const code = probe.clientStart(JSON.stringify(settings))
    if (code !== 0) {
      throw new Error('bootstrap ' + code)
    }
    if (!cold) {
      const s = await awaitState(dir, 'chooser', (s: Snapshot) => s.State === 'ChooseLogin')
      const add = loginRequest({ Action: 'add', ID: '', From: '', Session: s.ExitSession!, Serial: 1 },
        origin, s.Login?.Public || '', '', probe.sealLogin)
      phase = 'add'
      if (probe.account(JSON.stringify(add)) !== 0) {
        throw new Error('add rejected')
      }
      phase = 'browser'
      await authorize(await awaitState(dir, phase, (q: Snapshot) => q.State === 'NeedsLogin' && !!q.URL))
    }
    phase = 'online'
    const ready = await awaitState(dir, phase, (s: Snapshot) => s.State === 'Running' && !!s.Config &&
      !!s.Accounts?.Current && !!s.Local && !!s.IPs?.length)
    if (ready.Storage !== (cold ? 'opened' : 'created') || ready.Login?.Control !== origin || ready.URL ||
      !ready.MagicDNSEnabled || ready.Accounts?.Profiles?.length !== 1) {
      throw new Error('unexpected profile or DNS')
    }
    if (!cold) {
      phase = 'reauth'
      const cur = ready.Accounts!.Current
      const req: AccountRequest = { Action: 'reauth', Session: ready.ExitSession!, From: cur, ID: cur, Serial: 2 }
      if (probe.account(JSON.stringify(req)) !== 0) {
        throw new Error('reauth rejected')
      }
      await authorize(await awaitState(dir, phase, (s: Snapshot) => !!s.Login?.Reauth && !!s.URL))
      await awaitState(dir, phase, (s: Snapshot) => !s.Login?.Reauth && !s.URL && s.Accounts?.Current === cur &&
        s.Accounts?.Serial === 2 && s.State === 'Running')
    }
    phase = 'traffic'
    await checkRouting(dir, cold)
    phase = 'taildrop'
    await exchange(context, cold)
    phase = 'ping'
    await checkPing(dir)
    phase = 'shutdown'
    probe.stop()
    await awaitState(dir, phase, (s: Snapshot) => s.State === 'Stopped')
    receipt(dir, cold ? 'PASS cold' : 'PASS login')
  } catch (e) {
    probe.stop()
    try {
      if (qaExists(savedPath) && qaText(savedPath) === responseText) {
        await discard(savedPath)
      }
    } catch (ignored) {}
    const msg = (e as Error).message || 'error'
    receipt(dir, 'FAIL ' + phase + ' ' + (/^[A-Za-z0-9 ._-]{1,96}$/.test(msg) ? msg : 'platform API'))
  }
}
