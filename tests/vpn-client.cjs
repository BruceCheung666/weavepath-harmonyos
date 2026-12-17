// Run the production ArkTS client against a simulated SDK and native bridge.
// No account, real network, live VPN or timing assumptions are needed.
const assert = require('node:assert/strict')
const path = require('node:path')
const fs = require('node:fs')
const { test } = require('node:test')
const studio = process.env.DEVECO_HOME || '/Applications/DevEco-Studio.app/Contents'
const sdk = process.env.DEVECO_SDK_HOME || path.join(studio, 'sdk')
const ts = require(path.join(sdk, 'default/openharmony/ets/build-tools/ets-loader/node_modules/typescript'))
function compile(name, extra = '') {
  const src = fs.readFileSync(path.join(__dirname, '../entry/src/main/ets/vpn/' + name + '.ets'), 'utf8') + extra
  const js = ts.transpileModule(src, {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS }
  }).outputText
  return new Function('exports', 'require', 'setTimeout', 'Date', 'canIUse', js)
}
const load = compile('Client')
const releaseBundle = JSON.parse(fs.readFileSync(path.join(__dirname, '../AppScope/app.json5'))).app.bundleName

test('both VPN extension wants use the bundle resolved for this product', () => {
  const loadSession = compile('Session')
  const debug = JSON.parse(fs.readFileSync(path.join(__dirname, '../build-profile.json5')))
    .app.products.find(p => p.name === 'default')
  assert.equal(debug.bundleName, 'dev.tailnet.harmonyprobe')
  assert.notEqual(releaseBundle, debug.bundleName)
  for (const bundleName of [debug.bundleName, releaseBundle]) {
    const ex = {}
    loadSession(ex, k => k === 'BuildProfile' ? { BUNDLE_NAME: bundleName, DEBUG: bundleName === debug.bundleName } : {})
    assert.deepEqual(ex.VPN, { bundleName, abilityName: 'ProbeVpn' })
    assert.equal(ex.APP, bundleName)
  }
})

function policies(version = 22, bundleName = 'dev.tailnet.harmonyprobe') {
  const ex = {}
  compile('AppPolicy')(ex, name => name === 'BuildProfile' ? { BUNDLE_NAME: bundleName } :
    { deviceInfo: { sdkApiVersion: version } })
  return ex
}

const dual = {
  Addresses: ['100.70.1.1/32', 'fd7a:115c:a1e0::1/128'],
  Routes: ['100.70.1.2/32', 'fd7a:115c:a1e0::/48']
}
const v4 = { Addresses: dual.Addresses.slice(0, 1), Routes: dual.Routes.slice(0, 1) }
function running(Generation, Config) {
  return { State: 'Running', Generation, Config }
}

async function run(frames, attachCodes = [], events = {}, options = { AcceptDNS: true, AcceptRoutes: true }, vpn = false, commands = [], debug = true, accounts = [], actions = [], policy, api = 22, admin = {}) {
  const calls = [], configs = [], updates = [], views = [], listeners = {}
  const networks = [], changes = [], nativeActions = []
  const initial = typeof events[0] === 'object' ? events[0] : { id: events[0] }
  let now = 10000, id = initial.id ?? 1, steps = 0
  let pending = false, failure = initial.failure, dns = '192.0.2.53'
  const connection = {
    getDefaultNet: async () => ({ netId: id }),
    getNetCapabilities: async () => ({ bearerTypes: [vpn ? 3 : 1] }),
    NetBearType: { BEARER_VPN: 3 },
    getConnectionProperties: async () => {
      if (failure) throw Object.assign(new Error('disappeared'), { code: failure === true ? 2100003 : failure })
      return {
        interfaceName: 'test', mtu: 1500,
        dnses: [{ address: dns }], domains: 'lan.test',
        linkAddresses: pending ? [] : [{ address: { address: '192.0.2.7' }, prefixLength: 24 }]
      }
    },
    createNetConnection: () => ({
      on: (k, f) => { listeners[k] = f },
      register: cb => cb(),
      unregister: () => calls.push('unregister')
    })
  }
  const bridge = {
    clientStart: raw => { networks.push(JSON.parse(raw)); return 0 },
    snapshot: () => JSON.stringify(frames.shift() || { State: 'Stopped' }),
    networkChanged: raw => { changes.push(JSON.parse(raw)); updates.push(JSON.parse(raw).NetID); return 0 },
    setExit: raw => { calls.push('exit ' + JSON.parse(raw).Serial); return 0 },
    action: raw => { nativeActions.push(JSON.parse(raw)); calls.push('action ' + JSON.parse(raw).Action); return 0 },
    account: raw => { calls.push('account ' + JSON.parse(raw).Action); return 0 },
    attach: (gen, fd) => { calls.push('attach ' + gen + '/' + fd); return attachCodes.shift() || 0 },
    detach: () => calls.push('detach'),
    stop: () => calls.push('stop')
  }
  const modules = {
    BuildProfile: { DEBUG: debug },
    './AppPolicy': policies(api, debug ? 'dev.tailnet.harmonyprobe' : releaseBundle),
    '@kit.NetworkKit': { connection },
    '@kit.PerformanceAnalysisKit': { hilog: { info() {}, warn() {} } },
    './Session': { APP: debug ? 'dev.tailnet.harmonyprobe' : releaseBundle,
      loadUserCAs: () => false, takeExit: () => commands.shift(), takeAccount: () => accounts.shift(), takeAction: () => actions.shift() },
    'librouteprobe.so': { default: bridge }
  }
  const ex = {}
  load(ex, k => modules[k], (callback, ms) => {
    now += ms
    steps++
    if (steps in events) {
      const event = events[steps]
      const prev = id
      if (typeof event === 'object') {
        id = event.id ?? id
        pending = !!event.pending
        failure = event.failure
        dns = event.dns || dns
        if (event.block !== undefined) {
          listeners.netBlockStatusChange({ netHandle: { netId: event.blockID ?? id }, blocked: event.block })
        } else if (event.lost) {
          listeners.netLost({ netId: prev })
        } else {
          listeners.netCapabilitiesChange?.({ netHandle: { netId: id } })
        }
      } else {
        id = event
        listeners[id ? 'netAvailable' : 'netLost']?.({ netId: id || prev })
      }
    }
    callback()
  }, { now: () => now })
  const conn = {
    create: async config => {
      calls.push('create')
      configs.push(config)
      return 100 + configs.length
    },
    destroy: async () => calls.push('destroy')
  }
  const request = { publish: value => { views.push(JSON.parse(value)); return true } }
  await new ex.Client(conn, '/private', request, options, policy, false, undefined, admin).run()
  return { calls, configs, views, updates, networks, changes, nativeActions }
}

test('Release accepts normal routes and refuses a USB lab network', async () => {
  const { configs, views } = await run([running(1, dual), { ...running(2, dual), DeviceLab: true }],
    [], {}, undefined, false, [], false)
  assert.equal(configs.length, 1)
  assert.equal(configs[0].trustedApplications, undefined)
  assert.equal(views.at(-1).State, 'Failed')
  assert.match(views.at(-1).Error, /Test network disabled/)
})

const profileA = { ...running(1, dual), IPs: ['100.70.1.1'], ExitSession: 'token-a',
  Accounts: { Current: 'a', Profiles: [{ ID: 'a' }, { ID: 'b' }], Serial: 0 } }
const switchToB = { Session: 'token-a', Serial: 1, From: 'a', Action: 'switch', ID: 'b' }

test('switching profiles destroys the old tunnel before signaling and drops stale frames', async () => {
  const b = { ...running(3, v4), ExitSession: 'token-b', Accounts: { ...profileA.Accounts, Current: 'b', Serial: 1 } }
  const result = await run([profileA, profileA, profileA, { State: 'Switching' }, b, b],
    [], {}, undefined, false, [], false, [undefined, switchToB, switchToB])
  assert.deepEqual(result.calls.slice(0, 7), ['create', 'attach 1/101', 'detach', 'destroy', 'account switch', 'create', 'attach 3/102'])
  assert.equal(result.calls.filter(c => c === 'account switch').length, 1)
  const view = result.views.find(v => v.State === 'Switching')
  assert.equal(view.Attached, false)
  for (const key of ['Accounts', 'IPs', 'Peers', 'Exit', 'URL', 'Local', 'Ping']) assert.equal(view[key], undefined)
})

test('device actions require a fresh command and matching session and do not reset the VPN', async () => {
  const req = { Session: 'token-a', Serial: 10000, ID: 'router', Action: 'ping', Enabled: false, Value: '' }
  const sample = { ID: 'router', Path: 'direct', Times: [2.5], Running: true }
  const ack = { ...profileA, Ping: sample, Action: { Serial: 10000, Error: '' } }
  const result = await run([profileA, profileA, ack, ack, ack], [], {}, undefined, false, [], false,
    [undefined, undefined, undefined, undefined, { ...switchToB, Serial: 60000 }],
    [{ ...req, Session: 'old' }, req, req, { ...req, Serial: 60000 }])
  assert.deepEqual(result.calls.filter(c => /^(action|account) /.test(c)), ['action ping'])
  assert.equal(result.configs.length, 1)
  assert.deepEqual(result.views.find(v => v.Ping).Ping, sample)
  assert.match(result.views.at(-2).Accounts.Error, /变化/)
})

test('an invalid profile command cannot tear down the current tunnel', async () => {
  const requests = [{ ...switchToB, From: 'b' }, { ...switchToB, Session: 'old' },
    { ...switchToB, Action: 'logout' }, { ...switchToB, ID: 'missing', Serial: 2 },
    { ...switchToB, Action: 'remove', Serial: 3 }]
  const result = await run(Array(5).fill(profileA), [], {}, undefined, false, [], true, requests)
  assert.equal(result.configs.length, 1)
  assert.deepEqual(result.calls.filter(c => c.startsWith('account ')), ['account remove'])
  assert.ok(result.calls.indexOf('account remove') < result.calls.indexOf('destroy'))
})

test('renewal stays on the same server and leaves an attached TUN in place', async () => {
  const request = { ...switchToB, ID: 'a', Serial: 10, Action: 'reauth' }
  const renewed = { ...profileA, Login: { Reauth: true, Expires: 100000 }, URL: 'sealed',
    Accounts: { ...profileA.Accounts, Serial: 10 } }
  const result = await run([profileA, profileA, profileA, renewed, renewed],
    [], {}, undefined, false, [], false, [undefined, { ...request, ID: 'b', Serial: 1 }, request,
      { ...request, Serial: 11 }])
  assert.equal(result.configs.length, 1)
  assert.deepEqual(result.calls.filter(c => c.startsWith('account ')), ['account reauth'])
  assert.ok(result.calls.indexOf('account reauth') < result.calls.indexOf('destroy'))
  assert.ok(result.views.some(s => s.Attached && s.URL === 'sealed' && s.Login.Reauth))
  assert.ok(!result.views.some(s => s.State === 'Switching'))
})

test('VPN gets effective DNS and approved routes, backend receives the physical DNS', async () => {
  const plan = {
    ...dual, Routes: [...dual.Routes, '10.1.0.0/16'], Nameservers: ['100.100.100.100'],
    SearchDomains: ['lab.test'], Subnets: ['10.1.0.0/16']
  }
  const { networks, configs, views } = await run([{ ...running(1, plan), MagicDNSEnabled: true }])
  assert.deepEqual(networks[0].Nameservers, ['192.0.2.53'])
  assert.equal(networks[0].Domains, 'lan.test')
  assert.deepEqual(networks[0].Options, { AcceptDNS: true, AcceptRoutes: true })
  assert.deepEqual(configs[0].dnsAddresses, plan.Nameservers)
  assert.deepEqual(configs[0].searchDomains, plan.SearchDomains)
  assert.equal(configs[0].routes.at(-1).destination.prefixLength, 16)
  assert.equal(views[1].MagicDNSEnabled, true)
  assert.deepEqual(views[1].Subnets, plan.Subnets)
  assert.equal(views.at(-1).DNSActive, false)
  assert.deepEqual(views.at(-1).Subnets, [])
})

test('failed route calculation terminates the old tunnel', async () => {
  const { calls, views } = await run([running(1, dual), { State: 'Running', ConfigError: 'invalid plan' }])
  assert.equal(views.at(-1).State, 'Failed')
  assert.equal(calls.at(-1), 'destroy')
})

test('dual-stack on-link routes, no gateway, no DNS, no default route', async () => {
  const { configs, views } = await run([running(1, dual), running(1, dual)])
  assert.equal(configs.length, 1)
  const [cfg] = configs
  assert.equal(cfg.isIPv4Accepted && cfg.isIPv6Accepted, true)
  assert.equal(cfg.isBlocking, false)
  assert.equal(cfg.mtu, 1280)
  assert.equal(cfg.dnsAddresses, undefined)
  assert.deepEqual(cfg.addresses.map(a => a.prefixLength), [32, 128])
  assert.deepEqual(cfg.routes.map(r => r.destination.prefixLength), [32, 48])
  assert.deepEqual(cfg.routes.map(r => r.gateway.family), [1, 2])
  for (const r of cfg.routes) {
    assert.equal(r.interface, '')
    assert.equal(r.gateway.address, '')
    assert.equal(r.hasGateway || r.isDefaultRoute, false)
  }
  assert.equal(views.filter(s => s.State === 'Running').length, 1)
})

test('configuration replacement closes the old descriptor first', async () => {
  const { configs, calls } = await run([running(1, dual), running(2, v4), running(3, null)])
  assert.equal(configs[1].isIPv6Accepted, false)
  assert.deepEqual(calls, ['create', 'attach 1/101', 'detach', 'destroy',
    'create', 'attach 2/102', 'detach', 'destroy', 'unregister', 'stop'])
})

test('empty and default routes are rejected before VPN creation', async () => {
  for (const Routes of [[], ['0.0.0.0/0'], ['::/0'], ['0.0.0.0/1'], ['8000::/1'], ['100.70.1.2/33'], ['fd7a:115c:a1e0::/129']]) {
    const { views, configs } = await run([running(1, { ...dual, Routes })])
    assert.equal(views.at(-1).State, 'Failed')
    assert.equal(configs.length, 0)
  }
})

const selected = { ID: 'lab', Name: 'router', AllowLAN: false, Online: true, Offered: true }
const exitPlan = { ...dual, Exit: true, Routes: ['0.0.0.0/0', '::/0'], Subnets: ['198.51.100.0/24'] }
test('dual defaults require an exit preference, a matching plan and both address families', async () => {
  for (const frame of [
    running(1, exitPlan),
    { ...running(1, dual), Exit: selected },
    { ...running(1, { ...exitPlan, Addresses: v4.Addresses }), Exit: selected },
    { ...running(1, { ...exitPlan, Addresses: ['0.0.0.0/0', dual.Addresses[1]] }), Exit: selected },
    { ...running(1, { ...exitPlan, Routes: ['::/0'] }), Exit: selected },
    { ...running(1, { ...exitPlan, Routes: ['0.0.0.0/', '::/0'] }), Exit: selected }
  ]) {
    const { configs, views } = await run([frame])
    assert.equal(configs.length, 0)
    assert.equal(views.at(-1).State, 'Failed')
  }
})

test('live exit, withdrawn option, LAN exceptions and split tunnel use the current TUN generation', async () => {
  const frames = [
    running(1, dual),
    { ...running(2, exitPlan), Exit: selected },
    { ...running(2, exitPlan), Exit: { ...selected, Offered: false } },
    { ...running(3, { ...exitPlan, Routes: ['0.0.0.0/1', '128.0.0.0/2', '::/0'] }),
      Exit: { ...selected, AllowLAN: true }, DeviceLab: true },
    running(4, dual)
  ]
  const { configs, views } = await run(frames)
  assert.equal(configs.length, 4)
  assert.equal(configs[1].trustedApplications, undefined)
  assert.deepEqual(configs[1].routes.map(r => [r.isDefaultRoute, r.hasGateway, r.gateway.address, r.destination.prefixLength]),
    [[true, false, '', 0], [true, false, '', 0]])
  assert.deepEqual(configs[2].routes.map(r => r.isDefaultRoute), [false, false, true])
  assert.deepEqual(configs[2].trustedApplications, ['dev.tailnet.harmonyprobe', 'com.huawei.hmos.browser'])
  assert.deepEqual(views.filter(v => v.State === 'Running').map(v => v.ExitActive), [false, true, true, true, false])
  assert.deepEqual(views.find(v => v.ExitActive).Subnets, exitPlan.Subnets)
})

test('the extension ignores stale and replayed exit requests', async () => {
  const frame = { ...running(1, dual), ExitSession: 'new', ExitSerial: 7 }
  const { calls } = await run(Array(4).fill(frame), [], {}, undefined, false,
    [{ Session: 'old', Serial: 8 }, { Session: 'new', Serial: 7 }, { Session: 'new', Serial: 9 }])
  assert.deepEqual(calls.filter(v => v.startsWith('exit ')), ['exit 9'])
})

test('hosting preserves split routes and publishes approval immediately, counters only on heartbeat', async () => {
  const frame = { ...running(1, dual), ExitSession: 's' }
  const pending = { Advertising: true, Approved: false, Active: false, DNSReady: false }
  const serving = { Advertising: true, Approved: true, Active: true, DNSReady: true }
  const samples = Array.from({ length: 14 }, (_, i) => ({ ...frame, ExitHost: serving,
    ExitTraffic: { Sent: i, Received: 2 * i, Flows: 1, DNSQueries: 1 } }))
  const { configs, views } = await run([{ ...frame, ExitHost: pending }, ...samples,
    { ...frame, ExitHost: pending, ExitTraffic: samples[13].ExitTraffic }, frame])
  assert.equal(configs.length, 1)
  assert.ok(configs[0].routes.every(r => r.destination.prefixLength > 0))
  const states = views.filter(s => s.State === 'Running')
  assert.ok(states.every(s => !s.ExitActive))
  assert.deepEqual(states.map(s => s.ExitHost), [pending, serving, serving, pending, undefined])
  assert.deepEqual(states.map(s => s.ExitTraffic?.Sent), [undefined, 0, 12, undefined, undefined])
})

test('hosting never authorizes a local default route, even with an inconsistent selection', async () => {
  for (const Exit of [undefined, selected]) {
    const { configs, views } = await run([{ ...running(1, exitPlan), Exit, ExitHost: { Advertising: true } }])
    assert.equal(configs.length, 0)
    assert.equal(views.at(-1).State, 'Failed')
  }
})

test('only complete exit commands are consumed once, never interpreted as an implicit removal', () => {
  const storage = new Map()
  const files = {
    OpenMode: { WRITE_ONLY: 1, CREATE: 2, TRUNC: 4 },
    accessSync: k => storage.has(k),
    readTextSync: k => storage.get(k),
    openSync: k => ({ fd: k }),
    writeSync: (k, v) => storage.set(k, v),
    closeSync: () => {},
    renameSync: (src, dst) => {
      storage.set(dst, storage.get(src))
      storage.delete(src)
    },
    unlinkSync: k => storage.delete(k)
  }
  const session = {}
  compile('Session')(session, name => name === '@kit.CoreFileKit' ? { fileIo: files } : {})
  const select = { Session: 'a', Serial: 1, ID: 'lab', AllowLAN: true }
  const clear = { Session: 'a', Serial: 2, ID: '', AllowLAN: false }
  for (const req of [select, clear, { ...clear, Serve: true }, { ...clear, Serve: false },
    { ...select, Use: false }, { ...clear, Auto: true, Use: true }]) {
    session.requestExit('/private', req)
    assert.deepEqual(session.takeExit('/private'), req)
    assert.equal(session.takeExit('/private'), undefined)
    assert.equal(storage.size, 0)
  }
  for (const bad of ['null', 'bad json', '{"Session":"a","Serial":3}', '{"Session":"a","Serial":3,"ID":""}',
    JSON.stringify({ ...select, Serial: -1 }), JSON.stringify({ ...select, AllowLAN: 0 }),
    JSON.stringify({ ...select, Serve: false }), JSON.stringify({ ...clear, Serve: 'true' }),
    JSON.stringify({ ...select, Use: 'true' }), JSON.stringify({ ...clear, Use: false }),
    JSON.stringify({ ...select, Use: null }), JSON.stringify({ ...select, Use: false, Serve: false }),
    JSON.stringify({ ...clear, Serve: null }), JSON.stringify({ ...clear, Serve: true, AllowLAN: true })]) {
    storage.set('/private/exit-request', bad)
    assert.equal(session.takeExit('/private'), undefined)
    assert.equal(storage.size, 0)
  }
})

test('only an obsolete generation retries, an invalid fd stops', async () => {
  const { calls, views } = await run([running(1, dual), running(2, dual)], [1, -1])
  assert.equal(views.at(-1).State, 'Failed')
  assert.equal(views.some(s => s.Attached), false)
  assert.equal(calls.filter(c => c === 'destroy').length, 2)
})

test('an offline start waits for a real network and can time out without starting Go', async () => {
  const { configs, views, networks } = await run([running(1, dual)], [], { 0: 0, 2: 3 })
  assert.deepEqual(networks.map(n => n.NetID), [3])
  assert.equal(configs.length, 1)
  assert.equal(views.find(v => v.State === 'WaitingForNetwork').Offline, true)
  assert.equal(views.find(v => v.State === 'Running').Offline, false)
  const timeout = await run([], [], { 0: 0 })
  assert.equal(timeout.networks.length, 0)
  assert.match(timeout.views.at(-1).Error, /等待网络超时/)
})

test('startup re-acquires a replaced default before the observer exists and bounds transient retries', async () => {
  const result = await run([running(1, dual)], [], {
    0: { failure: 2100001 }, 1: { failure: 2100002 }, 2: { id: 7, dns: '192.0.2.99' }
  })
  assert.deepEqual(result.networks.map(n => [n.NetID, n.Nameservers]), [[7, ['192.0.2.99']]])
  const later = await run([running(1, dual)], [], { 0: 0, 1: { id: 2, failure: true }, 2: { id: 3 } })
  assert.deepEqual(later.networks.map(n => n.NetID), [3])
  for (const code of [201, 401, 2100003]) {
    const limit = code === 2100003 ? 3 : 1
    const stopped = await run([], [], { 0: { failure: code }, [limit]: { id: 4 } })
    assert.equal(stopped.networks.length, 0)
    assert.match(stopped.views.at(-1).Error, new RegExp('读取默认网络失败 ' + code))
  }
})

test('user CA trust requires explicit opt-in and both certificate manager scopes', () => {
  let saved, temp, reads = 0, current = '/data/certificates/user_cacerts/100'
  const files = {
    OpenMode: { WRITE_ONLY: 1, CREATE: 2, TRUNC: 4 },
    readTextSync: () => saved,
    openSync: () => ({fd: 43}), writeSync: (_, value) => { temp = value }, closeSync: () => {},
    renameSync: () => { saved = temp }
  }
  const global = '/data/certificates/user_cacerts/0'
  const cm = { CertScope: { CURRENT_USER: 1, GLOBAL_USER: 2 }, CertType: { CA_CERT_USER: 1 },
    getCertificateStorePath: props => {
      reads++
      assert.equal(props.certType, 1)
      return props.certScope === 1 ? current : global
    } }
  const session = {}
  compile('Session')(session, k => k === '@kit.CoreFileKit' ? { fileIo: files } : { certificateManager: cm })
  for (saved of [undefined, 'true', 'enabled ', 'enabled\n', 'disabled']) {
    assert.equal(session.loadUserCAs('/private'), false)
  }
  assert.equal(reads, 0)
  session.saveUserCAs('/private', true)
  assert.equal(session.loadUserCAs('/private'), true)
  assert.deepEqual(session.userCADirs(), [current, global])
  assert.equal(saved, 'enabled')
  current = '/private'
  session.saveUserCAs('/private', false)
  assert.throws(() => session.saveUserCAs('/private', true))
  assert.equal(session.loadUserCAs('/private'), false)
})

test('stopping a pending VPN request keeps the original error and handles uncertain state', async () => {
  const m = {}
  compile('Authorization')(m, () => ({}))
  const failed = m.START_TIMEOUT
  assert.match(failed, /检查授权后重试/)
  assert.equal(await m.stopMessage(failed, async () => false), failed)
  assert.equal(await m.stopMessage('', async () => false), '未连接')
  assert.equal(await m.stopMessage('', async () => true), '请检查系统 VPN 状态')
  assert.equal(await m.stopMessage(failed, async () => { throw new Error('query unavailable') }),
    failed + '。请检查系统 VPN 状态')
})

test('VPN permission callback is one-shot, attempt-scoped and optional on API 20–25', () => {
  const m = {}, deviceInfo = { sdkApiVersion: 22 }
  const started = [], released = []
  let denied = 0, created = 0
  const vpnExtension = { createVpnObserver: () => {
    created++
    return {
    onAuthorizationResult: cb => started.push(cb),
    offAuthorizationResult: cb => released.push(cb)
    }
  } }
  compile('Authorization')(m, name => name === '@kit.NetworkKit' ? { vpnExtension } : { deviceInfo })
  const listener = new m.VPNAuthorization()
  const observe = () => listener.observe(() => denied++)
  observe()
  assert.equal(started.length, 0)
  deviceInfo.sdkApiVersion = 26
  observe()
  observe()
  started[0](false)
  started[1](true)
  started[1](false)
  assert.equal(denied, 0)
  observe()
  started[2](false)
  started[2](false)
  assert.equal(denied, 1)
  observe()
  listener.clear()
  started[3](false)
  assert.equal(denied, 1)
  assert.deepEqual(released, started)
  const other = new m.VPNAuthorization()
  observe()
  other.observe(() => denied++)
  listener.clear()
  started[4](false)
  assert.equal(denied, 1)
  started[5](false)
  assert.equal(denied, 2)
  assert.equal(created, 1)
  assert.deepEqual(released, started)
  vpnExtension.createVpnObserver = () => { throw new Error('not supported') }
  const unsupported = {}
  compile('Authorization')(unsupported, name => name === '@kit.NetworkKit' ? { vpnExtension } : { deviceInfo })
  assert.doesNotThrow(() => new unsupported.VPNAuthorization().observe(() => denied++))
})

test('only system desktop launches can enter one-tap mode and the action is idempotent', () => {
  const m = {}
  const desktop = 'ReasonMessage_DesktopShortcut'
  compile('Launcher')(m, () => ({ AbilityConstant: { REASON_MESSAGE_DESKTOP_SHORTCUT: desktop, LaunchReason: { START_ABILITY: 1 } } }))
  const sys = { launchReasonMessage: desktop }
  const want = { parameters: { weavePage: 'disconnect', launchReasonMessage: desktop } }
  assert.equal(m.launcherRoute(want, {}), 'disconnect')
  const notice = { parameters: { weavePage: 'reviewDisconnect', 'ohos.aafwk.param.callerBundleName': 'com.ohos.sceneboard' } }
  assert.equal(m.launcherRoute(notice, sys), 'disconnect')
  assert.equal(m.launcherRoute({ parameters: { weavePage: 'reviewConnect' } }, sys), 'connect')
  assert.equal(m.launcherRoute(notice, { launchReason: 1 }), 'disconnect')
  assert.equal(m.launcherRoute({ ...notice, deviceId: 'remote' }, sys), '')
  assert.equal(m.launcherRoute({ parameters: { weavePage: 'desktop/disconnect' } }, sys), '')
  assert.equal(m.launcherRoute({ ...want, action: 'ohos.want.action.sendData' }, sys), '')
  assert.equal(m.launcherRoute({ ...want, uri: 'file://docs/item' }, sys), 'disconnect')
  assert.equal(m.launcherRoute({ parameters: { weavePage: 'exit' } }, sys), 'exit')
  assert.equal(m.launcherRoute({ parameters: { weavePage: 'inbox' } }, sys), 'inbox')
  assert.equal(m.launcherRoute(want, sys), 'desktop/disconnect')
  const scene = { 'ohos.aafwk.param.callerBundleName': 'com.ohos.sceneboard' }
  const warm = { launchReason: 1, launchReasonMessage: '' }
  const shortcut = { parameters: { ...scene, weavePage: 'disconnect' } }
  assert.equal(m.launcherRoute(shortcut, warm), 'desktop/disconnect')
  assert.equal(m.launcherRoute({ ...shortcut, deviceId: 'other' }, warm), 'disconnect')
  assert.equal(m.launcherRoute(shortcut, { ...warm, launchReasonMessage: 'ReasonMessage_Notification' }), 'disconnect')
  assert.equal(m.launcherStart({ parameters: scene }, warm), true)
  assert.equal(m.launcherStart(shortcut, warm), false)
  assert.equal(m.launcherStart({ action: 'ohos.want.action.home' }, warm), false)
  const ready = { allowed: true, connected: true, ready: true, blocked: false, enforced: false }
  const off = { ...ready, connected: false, ready: false }
  assert.equal(m.directAction('disconnect', ready), '')
  assert.equal(m.directAction('connect', off), '')
  assert.equal(m.directAction('desktop/disconnect', ready), 'disconnect')
  assert.equal(m.directAction('desktop/connect', off), 'connect')
  assert.equal(m.directAction('desktop/disconnect', off), '')
  assert.equal(m.directAction('desktop/connect', ready), '')
  for (const opt of [{ allowed: false }, { blocked: true }, { enforced: true }, { ready: false }]) {
    assert.equal(m.directAction('desktop/disconnect', { ...ready, ...opt }), '')
  }
  for (const opt of [{ allowed: false }, { blocked: true }, { connected: true }]) {
    assert.equal(m.directAction('desktop/connect', { ...off, ...opt }), '')
  }
})

test('launch recovery requires opt-in AND a previous successful connection', () => {
  let saved, temp
  const files = {
    OpenMode: { WRITE_ONLY: 1, CREATE: 2, TRUNC: 4 },
    readTextSync: () => saved,
    openSync: () => ({fd: 43}), writeSync: (_, value) => { temp = value }, closeSync: () => {},
    renameSync: () => { saved = temp }
  }
  const session = {}
  compile('Session')(session, name => name === '@kit.CoreFileKit' ? { fileIo: files } : {})
  for (saved of [undefined, 'bad json', '{"enabled":"true","wanted":true}', '{"wanted":true}']) {
    assert.deepEqual(session.loadRecovery('/private'), { enabled: false, wanted: false })
  }
  for (const [enabled, wanted] of [[true, false], [true, true], [true, false], [false, true]]) {
    session.saveRecovery('/private', enabled, wanted)
    assert.deepEqual(session.loadRecovery('/private'), { enabled, wanted: enabled && wanted })
  }
})

test('link loss and recovery are sent once without replacing the TUN', async () => {
  const { updates, views, configs } = await run(Array(5).fill(running(1, dual)), [], { 1: 0, 2: 0, 3: 2, 4: 2 })
  assert.deepEqual(updates, [0, 2])
  assert.deepEqual(views.filter(s => s.State === 'Running').map(s => s.Offline), [false, true, false])
  assert.equal(configs.length, 1)
})

test('a lost netId in stale properties stays retired until the system reports availability', async () => {
  const { changes, configs } = await run(Array(12).fill(running(1, dual)), [], {
    1: { lost: true }, 2: {}, 3: { dns: '192.0.2.99' }, 9: 1
  })
  assert.deepEqual(changes.map(n => [n.NetID, n.Nameservers]), [[0, []], [1, ['192.0.2.99']]])
  assert.equal(configs.length, 1)
})

test('system blocks and incomplete replacement networks pause the active TUN in place', async () => {
  const frames = Array(10).fill(running(1, dual))
  const { updates, changes, views, configs } = await run(frames, [], {
    1: { block: true, blockID: 5 },
    2: { block: true },
    3: { block: true },
    4: { block: false },
    5: { id: 2, lost: true, failure: true },
    6: { id: 2, pending: true },
    7: { dns: '192.0.2.54' },
    8: { dns: '192.0.2.55' }
  })
  assert.deepEqual(updates, [0, 1, 0, 2, 2])
  assert.deepEqual(changes.map(x => x.Nameservers), [[], ['192.0.2.53'], [], ['192.0.2.54'], ['192.0.2.55']])
  assert.deepEqual(views.filter(s => s.State === 'Running').map(s => s.Offline), [false, true, false, true, false])
  assert.ok(views.filter(s => s.State === 'Running').every(s => s.Attached))
  assert.equal(configs.length, 1)
})

test('a transient properties failure is retried and repeated failures retire the stale binding', async () => {
  const { updates } = await run(Array(8).fill(running(1, dual)), [], {
    1: { failure: true }, 2: {}, 3: { failure: true }, 4: { failure: true }, 5: { failure: true },
    6: { id: 3, pending: true }, 7: { id: 3 }
  })
  assert.deepEqual(updates, [0, 3])
})

test('idle status gets a heartbeat instead of a file write on each poll', async () => {
  const { views } = await run(Array(14).fill(running(1, dual)))
  assert.deepEqual(views.filter(s => s.State === 'Running').map(s => s.Time), [10000, 16000])
})

test('reportable totals share the ordinary heartbeat even with constant traffic', async () => {
  const frames = Array.from({ length: 14 }, (_, i) => ({ ...running(1, dual), TunSent: i * 123, TunReceived: i * 456,
    SessionSeconds: Math.floor(i / 2) }))
  const { views } = await run(frames)
  assert.deepEqual(views.filter(s => s.State === 'Running').map(s => [s.TunSent, s.TunReceived, s.SessionSeconds]),
    [[0, 0, 0], [12 * 123, 12 * 456, 6]])
})

test('session usage formats TUN counters and elapsed time without a wall clock', () => {
  const m = {}
  compile('Devices')(m, () => ({}))
  assert.equal(m.sessionUsage(59, 0, 1024), '本次连接  不到 1 分钟\n本机流量  ↑ 0 B   ↓ 1.0 KiB')
  assert.match(m.sessionUsage(60, 0, 0), / 1 分钟/)
  assert.equal(m.sessionUsage(3785, 1.25 * 2 ** 20, 1.5 * 2 ** 30),
    '本次连接  1 小时 3 分钟\n本机流量  ↑ 1.3 MiB   ↓ 1.5 GiB')
  assert.equal(m.sessionUsage(-1, 20, 20), '')
  assert.equal(m.traffic(-1), '—')
  assert.equal(m.traffic(Number.NaN), '—')
  assert.equal(m.traffic(2 ** 40), '1.0 TiB')
})

test('diagnostics are a local allowlist and never display a stale snapshot or free-form errors', () => {
  const result = {}, device = {}
  compile('Devices')(device, () => ({}))
  compile('Diagnostics')(result, () => device, setTimeout, Date)
  const s = JSON.parse(fs.readFileSync(path.join(__dirname, 'demo-network.json')))
  const secret = 'testing-secret'
  s.Time = 40000
  s.ExitSession = s.Error = s.URL = s.ExitError = s.ConfigError = secret
  s.Local.Health = [secret, 'dns-os-config', 'no-derp-home']
  s.Local.Version = '1.99.0-dev-' + secret
  s.Local.Lock = { Public: 'tlpub:' + secret, Node: 'nodekey:' + secret }
  s.AppPolicy = { Mode: 'include', Bundles: ['org.private.mobile'] }
  s.Login = { Control: 'https://control.example', Public: secret, WithKey: true }
  s.TunSent = 3141
  const report = result.reportText(s, 45000, '0.2.0', 22, true)
  for (const v of ['WeavePath 0.2.0', 'API 22', 'Tailscale 核心 1.99.0', '其他核心警告', 'DNS 配置', '中继服务',
      '健康告警 3', '仅所选应用', '3141', '组织管理 开']) assert.ok(report.includes(v), v)
  for (const v of [secret, 'org.private', 'http', 'control.example', 'example.test', 'report.txt', '@', 'alice',
      '192.0.2', '100.76', 'fd7a:', 'nodekey', 'tlpub', 'testpeer1', 'Laptop']) assert.ok(!report.includes(v), v)
  for (const now of [39999, 55001]) assert.match(result.reportText(s, now, 'fake', 22, false), /无有效/)
  const invalid = result.reportText({ ...s, State: secret }, 40000, secret, 22, false)
  assert.ok(!invalid.includes(secret))
})

test('a VPN network cannot become its own DNS upstream', async () => {
  const { networks, configs, views } = await run([running(1, dual)], [], {}, undefined, true)
  assert.equal(networks.length, 0)
  assert.equal(configs.length, 0)
  assert.equal(views.at(-1).State, 'Failed')
})

test('subnet counters use the heartbeat and disappear on route withdrawal', async () => {
  const plan = { ...dual, Subnets: ['192.0.2.0/24'], Routes: [...dual.Routes, '192.0.2.0/24'] }
  const frames = Array.from({ length: 14 }, (_, i) => ({ ...running(1, plan), SubnetSent: i, SubnetReceived: 2 * i }))
  const { views } = await run([...frames, running(2, dual)])
  assert.deepEqual(views.filter(s => s.State === 'Running').map(s => [s.SubnetSent, s.SubnetReceived]),
    [[0, 0], [12, 24], [undefined, undefined]])
})

test('options survive a restart and invalid files do not enable either feature', () => {
  let saved, temp
  const files = {
    OpenMode: { WRITE_ONLY: 1, CREATE: 2, TRUNC: 4 },
    accessSync: () => saved !== undefined,
    readTextSync: () => saved,
    openSync: pathname => { assert.equal(pathname, '/private/network-options.tmp'); return { fd: 42 } },
    writeSync: (_, v) => { temp = v },
    closeSync: () => {},
    renameSync: (_, dest) => { assert.equal(dest, '/private/network-options'); saved = temp }
  }
  const reload = () => {
    const ex = {}
    compile('Session')(ex, name => name === '@kit.CoreFileKit' ? { fileIo: files } : {})
    return ex
  }
  assert.deepEqual(reload().loadOptions('/private'), { AcceptDNS: true, AcceptRoutes: true })
  const value = { AcceptDNS: false, AcceptRoutes: true }
  reload().saveOptions('/private', value)
  assert.deepEqual(reload().loadOptions('/private'), value)
  for (saved of ['broken', '{"AcceptDNS":"true","AcceptRoutes":1}', 'null']) {
    assert.deepEqual(reload().loadOptions('/private'), { AcceptDNS: false, AcceptRoutes: false })
  }
})

const loadService = compile('ServiceCheck')
function serviceSDK(version) {
  const calls = [], ex = {}
  const modules = {
    '@kit.NetworkKit': {
      connection: {
        async getAddressesByName(host) {
          calls.push(['resolve', host])
          return [{ address: '192.0.2.1' }]
        }
      },
      http: {
        RequestMethod: { HEAD: 'HEAD' },
        createHttp: () => ({
          async request(url, options) {
            calls.push(['HTTP', url, options])
            return { responseCode: 401, connectionExtraInfo: { remoteAddress: '203.0.113.1' } }
          },
          destroy: () => calls.push('destroy')
        })
      },
      socket: {
        constructTCPSocketInstance: () => ({
          async connect({ address }) { calls.push(['TCP', address.address, address.port]) },
          async close() { calls.push('close') }
        })
      }
    },
    '@kit.BasicServicesKit': { deviceInfo: { sdkApiVersion: version } },
    'librouteprobe.so': { default: {
      routeIndex: raw => {
        const { Address, Routes } = JSON.parse(raw)
        if (Address === '192.0.2.1' && Routes.includes('192.0.2.0/24')) return 1
        if (Address === '2001:db8::1' && Routes.includes('2001:db8::/64')) return 2
        return 0
      }
    } }
  }
  loadService(ex, name => modules[name])
  return { calls, check: value => ex.checkService(value, ['192.0.2.0/24', '2001:db8::/64']) }
}

test('service test rejects paths, credentials and endpoints outside accepted subnets', async () => {
  const { calls, check } = serviceSDK(26)
  for (const input of ['', 'http://lab.test', 'https://lab.test/private', 'user:pass@nas.lab.test',
    'test?foo', 'test#key', '198.51.100.8:443', '192.0.2.1:0', '192.0.2.1:65536', '[2001:db8:2::1]:80']) {
    await check(input)
  }
  assert.deepEqual(calls, [])
})

test('service test checks a single HTTPS origin and distinguishes DNS from the real endpoint', async () => {
  const { calls, check } = serviceSDK(26)
  const result = await check(' https://LAB.test/ ')
  assert.deepEqual(calls[0], ['resolve', 'lab.test'])
  assert.equal(calls[1][1], 'https://lab.test/')
  assert.equal(calls[1][2].method, 'HEAD')
  assert.equal(calls[1][2].maxRedirects, 0)
  assert.equal(calls[1][2].usingCache || calls[1][2].usingProxy, false)
  assert.equal(calls[2], 'destroy')
  assert.match(result, /匹配 192\.0\.2\.0\/24\nHTTPS 401 · 未匹配子网路由/)
})

test('TCP diagnostics for both subnet families and for API 20–22 without maxRedirects', async () => {
  const { calls, check } = serviceSDK(22)
  await check('lab.test')
  await check('192.0.2.1:8080')
  await check('[2001:db8::1]:8443')
  assert.deepEqual(calls, [
    ['resolve', 'lab.test'], ['TCP', '192.0.2.1', 443], 'close',
    ['TCP', '192.0.2.1', 8080], 'close', ['TCP', '2001:db8::1', 8443], 'close'
  ])
})

test('devices group by owner after filtering, preserve pin order, and validate open menus', () => {
  const d = {}
  compile('Devices')(d, () => ({}), null, Date)
  const device = { ID: 'a', Name: 'Tablet', Online: true, IPv4: '100.70.0.1', IPv6: '', DNSName: 'tab.lab.' }
  const peers = [
    { ...device, ID: 'z', Tags: ['tag:router'] }, { ...device, ID: 'mine', Mine: true, Owner: 'me' },
    { ...device, ID: 'other', Owner: 'owner.two', OwnerName: 'Bob' },
    { ...device, ID: 'pin2', Favorite: true, OwnerName: 'Alice' },
    { ...device, ID: 'pin1', Favorite: true, Mine: true },
    { ...device, ID: 'other2', Owner: 'owner.one', OwnerName: 'Bob' },
    { ...device, ID: 'other3', Owner: 'owner.two', OwnerName: 'Bob' }, device
  ]
  const list = d.deviceRows(peers, 100)
  assert.deepEqual(list.map(r => r.peer.ID), ['pin2', 'pin1', 'mine', 'other2', 'other', 'other3', 'z', 'a'])
  assert.deepEqual(list.map(r => r.heading), ['收藏的设备  ·  2', '', '我的其他设备  ·  1', 'Bob  ·  1',
    'Bob  ·  2', '', '带标签的设备  ·  1', '其他设备  ·  1'])
  assert.deepEqual(d.deviceRows(peers, 1), list.slice(0, 1))
  assert.equal(d.filterPeers(peers, 'BOB', '全部').length, 3)
  assert.equal(d.currentMenuPeer('a', 'a', device, peers), true)
  assert.equal(d.currentMenuPeer('a', 'b', device, peers), false)
  assert.equal(d.currentMenuPeer('a', 'a', device, peers.concat([device])), false)
  assert.equal(d.currentMenuPeer('a', 'a', device, [{ ...device, IPv4: '100.70.0.2' }]), false)
  assert.equal(d.currentMenuPeer('a', 'a', device, [{ ...device, Favorite: true }]), false)
})

test('ping chart preserves per-probe route changes and separates zero, loss and future slots', () => {
  const d = {}
  compile('Devices')(d, () => ({}), null, Date)
  const chart = d.pingBars({ Running: true, Path: 'direct', Times: [100, -1, 0, 15, NaN, Infinity],
    Paths: [{ Path: 'derp', Region: 'SEA' }, {}, { Path: 'direct' }, { Path: 'peer-relay' }] })
  assert.equal(chart.length, 10)
  assert.match(chart[0].label, /100.0 ms.*SEA/)
  assert.match(chart[1].label, /超时/)
  assert.match(chart[2].label, /0.0 ms.*直连/)
  assert.match(chart[3].label, /对等节点中继/)
  assert.equal(chart[4].timeout && chart[5].timeout, true)
  assert.match(chart[6].label, /等待中/)
  assert.equal(chart[9].pending, true)
  assert.ok(chart[0].height > chart[3].height && chart[3].height > chart[2].height && chart[2].height > chart[6].height)
  assert.ok(chart.every(b => Number.isFinite(b.height)))
  assert.match(d.pingBars({})[0].label, /未测试/)
  assert.doesNotMatch(d.pingBars({ Path: 'direct', Times: [1] })[0].label, /直连/)
  assert.doesNotMatch(d.pingLabel({ Times: [NaN, Infinity] }), /平均|NaN/)
})

test('device filtering, path, key, and ping summaries handle incomplete or missing replies', () => {
  const d = {}
  compile('Devices')(d, () => ({}), null, Date)
  const peers = [
    { Name: 'ThinkPad', DNSName: 'thinkpad.example.test', IPv4: '100.70.0.1',
      Owner: 'USER@example.test', IPv6: 'fd7a:115c::a', Online: true, Favorite: false, OS: 'Linux' },
    { Name: 'iMac', IPv4: '100.70.0.2', IPv6: '', Tags: ['tag:Mac'], Routes: ['10.0.0.0/8'], Favorite: true }
  ]
  for (const term of ['  pad  ', 'user@', 'FD7A:115C', 'LiNuX', '100.70.0.1']) {
    assert.deepEqual(d.filterPeers(peers, term, '在线'), [peers[0]])
  }
  for (const term of ['tag:mac', '10.0.0.0/8', '  ']) {
    assert.deepEqual(d.filterPeers(peers, term, '收藏'), [peers[1]])
  }
  assert.deepEqual(d.filterPeers(peers, 'pad', '收藏'), [])
  assert.match(d.pathLabel('derp', 'SEA'), /SEA/)
  assert.match(d.pingLabel({ Times: [0, -1, 3.2] }), /应答 2\/3.*1.6 ms/)
  assert.doesNotMatch(d.pingLabel({ Times: [-1, -1] }), /平均|NaN/)
  assert.equal(d.dateLabel(1000).includes('NaN'), false)
  assert.equal(d.validDeviceName('lab-pad01'), true)
  for (const name of ['-a', 'a-', 'hi.there', '', 'a'.repeat(64)]) assert.equal(d.validDeviceName(name), false)
})

test('split rules are mutually exclusive and never copied into Go network settings', async () => {
  const policy = { Mode: 'include', Bundles: ['com.example.one', 'com.huawei.hmos.browser'] }
  const clients = (p, api = 22) => run([running(1, dual), running(2, v4)], [], {}, undefined, false, [],
    false, [], [], p, api)
  const included = await clients(policy)
  assert.deepEqual(included.configs[0].trustedApplications, [releaseBundle, ...policy.Bundles])
  assert.equal(included.configs[0].blockedApplications, undefined)
  assert.deepEqual(included.configs[1].trustedApplications, [releaseBundle, ...policy.Bundles])
  assert.deepEqual(included.views[0].AppPolicy, policy)
  assert.doesNotMatch(JSON.stringify(included.networks), /example|browser|Bundles|include/)
  const excluded = await clients({ ...policy, Mode: 'exclude' })
  assert.equal(excluded.configs[0].trustedApplications, undefined)
  assert.deepEqual(excluded.configs[0].blockedApplications, policy.Bundles)
  const names = Array.from({ length: 64 }, (_, i) => 'org.lab.app' + i)
  assert.equal((await clients({ Mode: 'include', Bundles: names }, 23)).configs.length, 2)
  assert.equal((await clients({ Mode: 'exclude', Bundles: names })).configs.length, 2)
  for (const mode of ['invalid', 'all', '']) {
    assert.equal((await clients({ ...policy, Mode: mode })).configs.length, 0)
  }
  for (const Bundles of [[], ['no space.allowed'], [releaseBundle], ['a.b', 'a.b'], [123], ['a..b'], null, names]) {
    const invalid = await clients({ Mode: 'include', Bundles })
    assert.equal(invalid.networks.length, 0)
    assert.equal(invalid.views.at(-1).State, 'Failed')
  }
  const lab = await run([{...running(1, dual), DeviceLab: true}], [], {}, undefined, false, [], true, [], [], policy)
  assert.deepEqual(lab.configs[0].trustedApplications, ['dev.tailnet.harmonyprobe', 'com.huawei.hmos.browser'])
})

test('live DNS, routes and policy wait for one ack, change TUN once and keep the physical link and account', async () => {
  const apps = { Mode: 'include', Bundles: ['com.example.one'] }
  const options = { AcceptDNS: false, AcceptRoutes: false }
  const cmd = { Action: 'network-options', Session: profileA.ExitSession, Serial: 10500, ID: '', Value: '',
    Enabled: false, Options: options, AppPolicy: apps }
  const interim = { ...profileA, Generation: 2, Config: v4, Options: options }
  const applied = { ...interim, Action: { Serial: cmd.Serial, Error: '' } }
  const { calls, configs, views, networks, nativeActions, updates } = await run(
    [profileA, profileA, interim, applied, applied], [], { 4: 1 }, undefined, false, [], false, [], [null, cmd])
  assert.deepEqual(calls.filter(x => x.startsWith('attach ')), ['attach 1/101', 'attach 2/102'])
  assert.equal(networks.length, 1)
  assert.equal(configs.length, 2)
  assert.equal(configs[0].trustedApplications, undefined)
  assert.deepEqual(configs[1].trustedApplications, [releaseBundle, 'com.example.one'])
  assert.deepEqual(nativeActions, [{ Action: cmd.Action, Session: cmd.Session, Serial: cmd.Serial,
    ID: '', Value: '', Enabled: false, Options: options }])
  assert.doesNotMatch(JSON.stringify(nativeActions), /Bundles|com.example/)
  assert.deepEqual(updates, [])
  const changed = views.filter(v => v.State === 'Running' && !v.Options.AcceptDNS)
  assert.equal(changed.length, 1)
  assert.deepEqual(changed[0].AppPolicy, apps)
  assert.equal(changed[0].Action.Serial, cmd.Serial)
  assert.equal(changed[0].ExitSession, profileA.ExitSession)
  assert.ok(changed[0].Attached)
})

test('policy-only edits refresh the TUN, no-op and failed changes leave it alone', async () => {
  const options = { AcceptDNS: true, AcceptRoutes: true }
  const apps = { Mode: 'exclude', Bundles: ['com.example.one'] }
  const cmd = { Action: 'network-options', Session: profileA.ExitSession, Serial: 10500, ID: '', Value: '',
    Enabled: false, Options: options, AppPolicy: apps }
  async function edit(want, error = '', admin = {}) {
    const applied = { ...profileA, Action: { Serial: cmd.Serial, Error: error }, Options: options }
    return run([profileA, profileA, applied], [], {}, options, false, [], false, [], [null, { ...cmd, AppPolicy: want }],
      undefined, 22, admin)
  }
  const allowed = await edit(apps)
  assert.equal(allowed.configs.length, 2)
  assert.deepEqual(allowed.configs[1].blockedApplications, ['com.example.one'])
  assert.equal((await edit({ Mode: 'all', Bundles: [] })).configs.length, 1)
  assert.equal((await edit(apps, 'policy rejected')).configs.length, 1)
  for (const r of [await edit({ Mode: 'exclude', Bundles: [releaseBundle] }),
                   await edit(apps, '', { Exclude: ['com.example.locked'] })]) {
    assert.equal(r.nativeActions.length, 0)
    assert.equal(r.configs.length, 1)
  }
  const stale = await run([profileA, profileA, ...Array(84).fill(profileA)], [], {}, options, false, [], false, [], [null, cmd])
  assert.match(stale.views.at(-1).Error, /更新网络设置超时/)
  assert.equal(stale.configs.length, 1)
})

test('split tunneling accepts a batch or app icon records only as an all-or-nothing draft', () => {
  const p = policies(20, releaseBundle)
  const draft = { Mode: 'include', Bundles: ['pub.cld.first'] }
  const added = p.pasteBundles(draft, 'foo.a, bar.b\nzoo.c； ab.tb、 test.Q_1')
  assert.deepEqual(added, { list: [...draft.Bundles, 'foo.a', 'bar.b', 'zoo.c', 'ab.tb', 'test.Q_1'], error: '' })
  assert.deepEqual(draft.Bundles, ['pub.cld.first'])
  for (const input of ['', 'foo.a bad', 'foo.a foo.a', 'foo.a ' + releaseBundle, 'foo.a pub.cld.first',
    Array.from({ length: 63 }, (_, i) => 'foo.app' + i).join('\n')]) {
    const edit = p.pasteBundles(draft, input)
    assert.equal(edit.list, draft.Bundles)
    assert.ok(edit.error)
  }
  const type = 'openharmony.app-item'
  const a = { getType: () => type, bundleName: 'foo.a' }
  const b = { getType: () => type, getValue: () => ({ uniformDataType: type, bundleName: 'bar.b' }) }
  assert.deepEqual(p.droppedBundles(draft, [a, b]), { list: [...draft.Bundles, 'foo.a', 'bar.b'], error: '' })
  for (const item of [{ ...a, bundleName: 'foo.a,foo.b' }, { ...a, getType: () => 'general.plain-text' },
    { getType: () => type, getValue: () => 'pub.cld.test' }, { getType: () => { throw new Error() } },
    { ...a, bundleName: releaseBundle }, a]) {
    const edit = p.droppedBundles(draft, [a, item])
    assert.equal(edit.list, draft.Bundles)
    assert.ok(edit.error)
  }
})

test('a malformed app list must be repaired before reconnecting', () => {
  const appPolicy = policies()
  let saved
  const files = { OpenMode: {}, accessSync: () => saved !== undefined, readTextSync: () => saved,
    openSync: () => ({ fd: 1 }), writeSync: (_, v) => { saved = v }, closeSync() {}, renameSync() {} }
  const ex = {}
  compile('Session')(ex, name => name === './AppPolicy' ? appPolicy : { fileIo: files })
  assert.deepEqual(ex.loadPolicy('/private'), appPolicy.allApps())
  ex.savePolicy('/private', { Mode: 'exclude', Bundles: ['lab.test'] })
  assert.deepEqual(ex.loadPolicy('/private'), { Mode: 'exclude', Bundles: ['lab.test'] })
  for (saved of ['{', 'null', '{"Mode":"include","Bundles":[]}', '{"Mode":"exclude","Bundles":[null]}']) {
    assert.equal(ex.loadPolicy('/private').Mode, 'invalid')
  }
  assert.throws(() => ex.savePolicy('/private', { Mode: 'invalid', Bundles: [] }))
})

test('Mullvad groups keep a selected city and choose the highest priority online server', () => {
  const ex = {}
  compile('ExitGroups')(ex, () => ({}))
  const node = { CountryCode: 'SE', City: 'Malmo', Name: 'one', ExitID: 'one', Mullvad: true, Priority: 4, Online: true }
  const peers = [node, { ...node, Name: 'two', ExitID: 'two', Priority: 7 },
    { ...node, Name: 'three', ExitID: 'three', City: 'Stockholm', Priority: 15, Online: false },
    { ...node, CountryCode: 'DK', City: 'Copenhagen', ExitID: 'four' }, { ...node, Mullvad: false }]
  const groups = ex.countries(peers, 'one')
  assert.deepEqual(groups.map(g => g.Code), ['DK', 'SE'])
  assert.equal(groups[1].Cities.length, 1)
  assert.equal(groups[1].Cities[0].ExitID, 'one')
  assert.equal(groups[1].Best, 'two')
  assert.deepEqual(ex.countries(peers, 'three')[1].Cities.map(n => n.ExitID), ['two', 'three'])
})

function documents(debug = false) {
  const ex = {}, open = new Set(), contents = new Map(), pickerData = { input: [], output: [] }
  const fileIo = {
    OpenMode: { READ_ONLY: 0, WRITE_ONLY: 1, CREATE: 2, TRUNC: 4 },
    async open(uri, mode) {
      if (mode === 0 && !contents.has(uri)) throw new Error('no permission')
      if (mode & 4) contents.set(uri, Buffer.alloc(0))
      open.add(uri)
      return { fd: uri }
    },
    async close({ fd }) { open.delete(fd) },
    async stat(fd) {
      assert(open.has(fd))
      return { size: contents.get(fd).length, isFile: () => true }
    },
    async copyFile(src, dst) {
      assert(open.has(src) && open.has(dst))
      contents.set(dst, Buffer.from(contents.get(src)))
    },
    async write(fd, data, opts) {
      assert(open.has(fd))
      contents.set(fd, Buffer.from(data, 0, opts.length))
      return opts.length
    },
    async readText(name, opts) { return contents.get(name).subarray(0, opts.length).toString() },
    async unlink(k) { contents.delete(k) }
  }
  const modules = {
    BuildProfile: { BUNDLE_NAME: releaseBundle, DEBUG: debug },
    '@kit.ArkTS': { util: { TextEncoder: class { encodeInto(s) { return new TextEncoder().encode(s) } },
      generateRandomUUID: () => require('node:crypto').randomUUID() } },
    'librouteprobe.so': { default: {
      inlineFileID: bytes => require('node:crypto').createHash('md5').update(bytes).digest('hex')
    } },
    '@kit.CoreFileKit': {
      fileIo,
      fileUri: { FileUri: class { constructor(uri) {
        this.name = decodeURIComponent(uri.split('/').pop())
        this.path = uri.replace('file://docs', '')
      } } },
      picker: {
        DocumentSelectOptions: class {},
        DocumentSaveOptions: class {},
        DocumentPickerMode: { DOWNLOAD: 1 },
        DocumentViewPicker: class {
          async select(opts) { assert.equal(opts.maxSelectNumber, ex.MAX_BATCH); return pickerData.input }
          async save(opts) {
            if (opts.pickerMode === 1) assert.equal(opts.newFileNames, undefined)
            else pickerData.name = opts.newFileNames[0]
            return pickerData.output
          }
        }
      }
    }
  }
  const inline = {}
  modules['./Login'] = login
  compile('Inline')(inline, k => modules[k], undefined, undefined, () => true)
  modules['./Inline'] = inline
  compile('FileTransfers')(ex, k => modules[k])
  return { ex, contents, open, pickerData, fileIo, inline }
}

test('message acknowledgements bind the selected unread item and the original revision', () => {
  const { ex } = documents()
  const a = { Name: 'a', Size: 3 }, b = { Name: 'b', Size: 8 }, c = { Name: 'c', Size: 0 }
  const files = { Inbox: [a, b, c], Unread: ['c', 'a'], InboxRevision: 'a'.repeat(32) }
  assert.deepEqual(ex.inboxItems(files, true), [a, c])
  assert.deepEqual(ex.inboxItems(files, false), [a, b, c])
  assert.deepEqual(ex.inboxItems({}, true), [])
  assert.deepEqual(ex.inboxItems({ ...files, Unread: [] }, true), [])
  assert(ex.canAcknowledge(files, a, files.InboxRevision))
  assert(!ex.canAcknowledge(files, b, files.InboxRevision))
  assert(!ex.canAcknowledge(files, a, 'b'.repeat(32)))
  assert(!ex.canAcknowledge(files, { ...a, Size: 4 }, files.InboxRevision))
  assert(!ex.canAcknowledge({ ...files, Inbox: [] }, a, files.InboxRevision))
  assert(!ex.canAcknowledge({ ...files, InboxRevision: '' }, a, ''))
})

test('local clipboard reports OS failures without reading back or distributing the message', async () => {
  const clipboard = {}
  let result, fail = true
  const pasteboard = {
    ShareOption: { LOCALDEVICE: 2 },
    MIMETYPE_TEXT_PLAIN: 'text/plain',
    createData(type, text) {
      assert.equal(type, 'text/plain')
      return { text, getProperty() { return {} }, setProperty(p) { this.local = p.shareOption === 2 } }
    },
    getSystemPasteboard() {
      return { async setData(data) {
        if (fail) throw new Error('denied')
        assert.equal(data.local, true)
        result = data.text
      } }
    }
  }
  compile('Clipboard')(clipboard, () => ({ pasteboard }))
  assert.equal(await clipboard.writeLocal('one'), false)
  assert.equal(await clipboard.copyLocal('two'), '无法复制，请重试')
  assert.equal(result, undefined)
  fail = false
  assert.equal(await clipboard.writeLocal('three'), true)
  assert.equal(result, 'three')
  assert.equal(await clipboard.copyLocal('four'), '已复制到本机')
  assert.equal(result, 'four')
})

test('incoming status distinguishes known size from bytes-only progress', () => {
  const { ex } = documents()
  const active = { Receiving: 2, ReceivedBytes: 1536, ReceivingSize: 4096 }
  assert.equal(ex.incomingLabel(active), '正在接收 2 个文件  ·  1.5 KiB / 4.0 KiB')
  assert.equal(ex.incomingLabel({ ...active, ReceivingSize: 0 }), '正在接收 2 个文件  ·  已接收 1.5 KiB')
  assert.equal(ex.incomingLabel({ Receiving: 1 }), '正在接收 1 个文件…')
})

test('document preview limits file types, stays inside the session and cleans up on dismissal or account change', async () => {
  const { ex, contents, inline, fileIo } = documents()
  const code = {}, calls = []
  const ctx = { filesDir: '/private' }
  const item = { Name: '报告.PDF', Size: 8 }
  const staging = ex.transferPath(ctx.filesDir, 'session', ex.newToken(), false)
  const displayed = []
  let cancelled = false, supported = true, missing = false
  fileIo.lstat = async path => ({ isFile: () => !missing, size: contents.get(path).length })
  fileIo.rename = async (src, dst) => {
    assert.equal(src, staging)
    assert.equal(dst, staging + '.pdf')
    contents.set(dst, contents.get(src))
    contents.delete(src)
  }
  const kit = {
    hasDisplayed: async () => displayed.shift() ?? false,
    canPreview: async (_, uri) => supported && uri.endsWith('.pdf'),
    openPreview: async (_, params) => {
      calls.push(params)
      assert.equal(params.mimeType, 'application/pdf')
      assert.equal(params.uri, 'file://client' + staging + '.pdf')
      assert.equal(params.title, item.Name)
    },
    closePreview: async () => { calls.push('close') }
  }
  const modules = {
    './FileTransfers': ex, './Inline': inline, '@kit.PreviewKit': { filePreview: kit },
    '@kit.CoreFileKit': { fileIo, fileUri: { getUriFromPath: value => 'file://client' + value } }
  }
  compile('DocumentPreview')(code, k => modules[k], cb => cb(), Date, () => true)
  for (const bad of ['a.url', 'a.svg', 'a.html', 'a.hap', 'a.js', 'a.exe', 'a.docm', 'b'.repeat(32) + '.txt',
    '.hidden.txt', '../a.txt', 'a\u202e.pdf']) {
    assert.equal(code.previewMime({ ...item, Name: bad }), '')
  }
  assert.equal(code.previewMime({ ...item, Size: 0 }), '')
  assert.equal(code.previewMime({ ...item, Name: '照片.JpG' }), 'image/jpeg')
  for (const path of ['/private/node/client.state', staging + '.pdf', staging.replace('session', '..'), '/a' + staging]) {
    assert.equal(await code.previewDocument(ctx, item, path, () => true), false)
  }
  contents.set(staging, Buffer.from('12345678'))
  missing = true
  assert.equal(await code.previewDocument(ctx, item, staging, () => true), false)
  missing = false
  assert.equal(await code.previewDocument(ctx, { ...item, Size: 7 }, staging, () => true), false)
  supported = false
  assert.equal(await code.previewDocument(ctx, item, staging, () => true), false)
  assert.equal(contents.size, 0)
  assert.equal(calls.length, 0)
  supported = true
  contents.set(staging, Buffer.from('12345678'))
  displayed.push(false, true, false)
  assert(await code.previewDocument(ctx, item, staging, () => true))
  assert.equal(contents.size, 0)
  assert.equal(calls.length, 1)
  contents.set(staging, Buffer.from('12345678'))
  kit.openPreview = async () => { cancelled = true }
  await code.previewDocument(ctx, item, staging, () => !cancelled)
  assert.equal(calls.at(-1), 'close')
  assert.equal(contents.size, 0)
})

test('received links expose only an unambiguous origin for user-confirmed navigation', () => {
  const { inline } = documents()
  for (const [url, origin] of [
    ['HTTPS://ExAmPle.test:443/a?b#credentials', 'https://example.test:443'],
    ['http://nas/tools/', 'http://nas'], ['https://192.0.2.5', 'https://192.0.2.5'],
    ['https://[2001:db8::1]:8443/a', 'https://[2001:db8::1]:8443']
  ]) assert.equal(inline.browserOrigin(url), origin)
  for (const bad of ['file:///a', 'javascript:alert(1)', 'https://host@evil.test', 'https://ex.test\\@evil.test',
    'https://a..b', 'http://-a.b', 'https://x:65536', 'https://x:0', 'http://a:01', 'http://127.1',
    'https://010.0.0.1', 'http://0x7f000001', 'http://0x7f.0.0.0x1', 'http://[1::2::3]', 'https://[:::1]',
    'http://[1:2:3]', 'http://[1:2:3:4:5:6:7:8::]', 'http://[::]', 'http://[f0000::1]',
    'http://abc/test%0d%0a', 'https://x/a%aa%', 'https://abc/\u202e', 'https://abc/\u200b']) {
    assert.equal(inline.browserOrigin(bad), '', bad)
  }
})

test('Android inline text and InternetShortcut use UTF-8 names, CRLF and strict previews', async () => {
  const { ex, inline, open, contents } = documents()
  for (const [value, filename, utd] of [
    ['来自鸿蒙\n第二行 😀', '091916c2cb89352e3846e085fe57abec.txt', 'general.plain-text'],
    ['https://example.test/a?b=1&c=2', '6345f305c70d978d6f0b57250005198f.url', 'general.hyperlink']
  ]) {
    const payload = ex.sharePayload([{ utd, content: value }])
    const [item] = await ex.choose({}, payload)
    assert.equal(item.Name, filename)
    const stage = ex.transferPath('/private', 'QA', ex.newToken(), true)
    await ex.prepareUpload(item, stage)
    const expected = filename.endsWith('.url') ? '[InternetShortcut]\r\nURL=' + value + '\r\n' : value
    assert.equal(contents.get(stage).toString(), expected)
    assert.equal(item.Size, Buffer.byteLength(expected))
    assert.equal((await inline.previewContent(stage, filename, item.Size)).text, value)
    assert.equal(await inline.previewContent(stage, filename, item.Size - 1), undefined)
    assert.equal(inline.decodeInline('a'.repeat(32) + '.url', item.Size, expected), undefined)
  }
  assert.equal(open.size, 0)
  const file = { uri: 'file://docs/a.txt', utd: 'general.file' }
  const text = { content: 'hi', utd: 'general.text' }
  assert.equal(ex.sharePayload([file]), '["file://docs/a.txt"]')
  for (const entries of [[file, text], [text, text], [{ ...text, utd: 'general.html' }],
      [{ ...text, content: '坏'.repeat(30000) }], [{ ...text, content: '\u0000' }]]) {
    assert.equal(ex.sharePayload(entries), '[]')
  }
  for (const v of ['file:///private', 'javascript:alert(0)', 'https://foo@evil.test/', 'https://example.test\n[extra]', 'intent:open']) {
    assert.equal(ex.inlineItem(v).message.link, false)
  }
  assert.throws(() => ex.inlineItem(' '))
  assert.throws(() => ex.inlineItem('invalid\u202e'))
})

test('only quoted browser highlights in incoming shares omit their source, with a reversible preview', async () => {
  const { ex, contents } = documents()
  const quote = '选段\n第二行'
  const link = 'https://example.test/share?q=1#:~:text=highlight'
  const raw = '"' + quote + '"\r\n ' + link + '\r\n'
  const [item] = await ex.choose({}, ex.sharePayload([{ utd: 'general.plain-text', content: raw }]))
  assert.equal(item.message.text, quote)
  assert.equal(item.highlightSource, raw)
  const path = ex.transferPath('/private', 'QA', ex.newToken(), true)
  await ex.prepareUpload(item, path)
  assert.equal(contents.get(path).toString(), quote)
  const complete = ex.sharedText(raw, true)
  assert.equal(complete.message.text, raw)
  assert.equal(complete.highlightSource, raw)
  assert.equal(ex.inlineItem(raw).message.text, raw)
  for (const other of ['hi\n' + link, '"x"\nhttps://example.test', '"x"\nhttps://example.test/#:~:text=',
    '"x"\nfile:///tmp/test#:~:text=foo', '"x"\n' + link + '\nmore', '"\n' + link, '""\n' + link]) {
    assert.equal(ex.sharedText(other).message.text, other)
    assert.equal(ex.sharedText(other).highlightSource, undefined)
  }
})

test('automatic downloads require the system folder of this exact product', async () => {
  const { ex, pickerData } = documents()
  const own = 'file://docs/storage/Users/currentUser/Download/' + releaseBundle
  for (const items of [[], [own + '.other'], [own, own], [own + '/nested'], [own + '/../foreign']]) {
    pickerData.output = items
    assert(!await ex.enableDownloads({}))
  }
  pickerData.output = [own + '/']
  assert(await ex.enableDownloads({}))
  const attempts = []
  assert(await ex.openDownloads({ openLink: async (...args) => attempts.push(args) }))
  assert.deepEqual(attempts, [['filemanager://openDirectory', { parameters: { fileUri: own } }]])
  assert(!await ex.openDownloads({ openLink: async () => { throw new Error('not installed') } }))
  const peers = ['d', 'c', 'a', 'b'].map(ID => ({ ID, Name: ID, CanSend: ID !== 'c', IPv4: '100.64.0.' + ID }))
  assert.deepEqual(ex.recipients(peers, ['c', 'b'], '').map(p => p.ID), ['b', 'a', 'd'])
  assert.equal(ex.recipients(peers, [], '.b')[0].ID, 'b')
  peers[1].OfflineTarget = true
  peers[1].DNSName = 'sleep.demo.example'
  assert.deepEqual(ex.recipients(peers, [], '').map(p => p.ID), ['a', 'b', 'd', 'c'])
  assert.deepEqual(ex.recipients(peers, ['c'], '').map(p => p.ID), ['c', 'a', 'b', 'd'])
  assert.equal(ex.recipients(peers, [], 'SLEEP')[0].ID, 'c')
  assert.equal(peers[0].ID, 'd')
})

test('shares reject internal paths, untrusted schemes and invalid names before reading data', async () => {
  const { ex, open, contents } = documents()
  for (const uri of ['https://example.test/x', 'file:///data/secret', 'file://localhost/x',
      'file://docs/tmp/%2e%2e%2fsecret', 'file://docs/%252E%252E/secret', 'file://docs/x%5Cy',
      'file://docs/x%00y', 'file://docs/../?x', 'file://docs./x', 'file://docs/tmp/%GG',
      'file://docs/x%0ay', 'file://docs/path/', 'file://docs/tmp/%E2%80%AEabc.pdf',
      'file://' + releaseBundle + '/files/secret', 'file://docs/../secret', 'file://docs/dir/%2e./x', 'file://a@b/test']) {
    assert(!ex.documentUri(uri), uri)
    await assert.rejects(ex.choose({}, JSON.stringify([uri])))
  }
  for (const bad of ['', '..', 'folder/name', 'report.partial', '..\\test', '.deleted', '\u202e.pdf', 'a\0b', '文'.repeat(86)]) {
    assert(!ex.allowedName(bad), bad)
  }
  assert(ex.allowedName('📄 报告.txt'))
  assert(ex.documentUri('file://docs/%E5%AE%9E%E9%AA%8C%20A%25.txt'))
  const uri = 'file://docs/documents/a.txt'
  contents.set(uri, Buffer.from('ok'))
  assert.deepEqual(await ex.choose({}, JSON.stringify([uri])), [{ Name: 'a.txt', Size: 2, uri }])
  await assert.rejects(ex.choose({}, JSON.stringify(Array(21).fill(uri))))
  assert.throws(() => ex.transferPath('/private', '../bad', ex.newToken(), true))
  assert.throws(() => ex.transferPath('/private', 's', 'x'.repeat(32), false))
  assert.equal(open.size, 0)
})

test('Taildrop document picker copies exact bytes, empty files and retains the inbox on cancel or error', async () => {
  const { ex, open, contents, pickerData, fileIo } = documents()
  const src = 'file://docs/documents/实验.txt', dst = 'file://docs/downloads/out.txt'
  for (const value of [Buffer.alloc(0), Buffer.from('HarmonyOS 内容')]) {
    pickerData.input = [src]
    contents.set(src, value)
    const [item] = await ex.choose({}, '')
    assert.equal(item.Name, '实验.txt')
    const stage = ex.transferPath('/private', 'qa-only', ex.newToken(), true)
    assert.match(stage, /^\/private\/node\/file-transfer\/qa-only\/send-[a-f0-9]{32}$/)
    await ex.prepareUpload(item, stage)
    assert.deepEqual(contents.get(stage), value)
    pickerData.output = []
    assert.equal(await ex.saveDocument({}, item, stage, () => true), false)
    pickerData.output = [dst]
    assert.equal(await ex.saveDocument({}, item, stage, () => false), false)
    assert.equal(contents.has(dst), false)
    assert(await ex.saveDocument({}, item, stage, () => true))
    assert.equal(pickerData.name, item.Name)
    assert.deepEqual(contents.get(dst), value)
    contents.delete(dst)
    contents.set(src, Buffer.from('new!'))
    await assert.rejects(ex.prepareUpload(item, stage))
    assert.deepEqual(contents.get(stage), value)
    if (value.length) {
      fileIo.copyFile = async () => {}
      await assert.rejects(ex.saveDocument({}, item, stage, () => true))
      fileIo.copyFile = async () => { throw new Error('disk full') }
      await assert.rejects(ex.saveDocument({}, item, stage, () => true))
    }
    assert.equal(open.size, 0)
    await ex.discard(stage)
    assert(!contents.has(stage))
    assert(contents.has(src))
  }
})

const login = {}
compile('Login')(login, () => ({}))

test('account help checks control and owner role, and only opens fixed pages', () => {
  for (const domain of ['', 'https://controlplane.tailscale.com', 'https://login.tailscale.com']) {
    assert.equal(login.accountPage(domain, 'admin', false), 'https://login.tailscale.com/admin')
    assert.equal(login.accountPage(domain, 'general', false), '')
    assert.equal(login.accountPage(domain, 'general', true), 'https://login.tailscale.com/admin/settings/general')
    assert.equal(login.accountPage(domain, 'support', false), 'https://tailscale.com/contact/support?type=accountdeletion')
  }
  for (const page of ['general', 'admin', 'support']) {
    assert.equal(login.accountPage('https://login.tailscale.com.example.test', page, true), '')
  }
  assert.equal(login.accountPage('', 'https://example.test/', true), '')
})

test('an encrypted link is shown only for a live login or explicit renewal', () => {
  const token = { WithKey: false, Expires: 601000 }
  assert(login.browserReady('NeedsLogin', token, 1000))
  assert(!login.browserReady('Running', token, 1000))
  assert(login.browserReady('Running', { ...token, Reauth: true }, 1000))
  assert(!login.browserReady('NeedsLogin', token, 601000))
  assert(!login.browserReady('NeedsLogin', token, 999))
  assert(!login.browserReady('Switching', { ...token, Reauth: true }, 1000))
  assert(!login.firstParty('https://login.tailscale.com.evil.invalid'))
  assert(login.firstParty(''))
})

test('self-hosted sign-in requires an HTTPS origin and checks browser links before display', () => {
  const site = 'https://mesh.example.test:9443'
  assert.equal(login.server('  HTTPS://Mesh.Example.test:9443/ '), site)
  for (const bad of ['http://test', 'https://x@host', 'https://host:000', 'https://127.1',
    'https://1.2.3.999', 'https://host:65536', site + '//', site + '?token', site + '/register/a']) {
    assert.equal(login.server(bad), '')
  }
  const url = site + '/register/abc'
  assert(login.allowedLink(url, site))
  assert(!login.allowedLink(url, ''))
  assert(login.allowedLink('https://login.tailscale.com/a/a', 'https://controlplane.tailscale.com'))
  assert(!login.allowedLink('https://login.tailscale.com/a/a', site))
  assert(!login.allowedLink(site + '@another.test/login', site))
  assert(!login.allowedLink(site + '/\\x', site))
  assert(login.fitsQR('a'.repeat(512)))
  assert(!login.fitsQR('a'.repeat(513)))
  const official = 'https://login.tailscale.com/a/Ab1c2345'
  assert.equal(login.deviceCode(official, ''), 'Ab1c2345')
  assert.equal(login.deviceCode(official, 'https://controlplane.tailscale.com'), 'Ab1c2345')
  assert.equal(login.deviceCode(official, site), '')
  for (const invalid of [url, official + '?secret=123', official + '#abc', official + '/a', official + 'a'.repeat(70),
    official.replace('login.', 'evil.login.'), official.replace('https:', 'http:'), official.replace('a/', 'b/')]) {
    assert.equal(login.deviceCode(invalid, ''), '')
  }
  assert.equal(login.browserLink(url, 's', site, () => url), '')
  const envelope = 'A'.repeat(100)
  assert.equal(login.browserLink(envelope, 's', site, raw => {
    assert.deepEqual(JSON.parse(raw), { URL: envelope, Control: site, Session: 's' })
    return url
  }), url)
  assert.equal(login.browserLink(envelope, 's', site, () => 'https://evil.test/'), '')
  assert.equal(login.browserLink(envelope, 's', site, () => { throw new Error('asset unavailable') }), '')
})

test('login secrets are passed separately to native code and never become command fields', () => {
  const req = { Action: 'add', ID: '', From: 'a', Session: 'S', Serial: 1 }
  const site = 'https://mesh.example.test'
  const synthetic = 'test-only-secret'
  const result = login.loginRequest(req, site, 'public', synthetic, (raw, key) => {
    assert(!raw.includes(synthetic))
    assert.equal(key, synthetic)
    assert.deepEqual(JSON.parse(raw), { ...req, Control: site, Public: 'public' })
    return 'b'.repeat(90)
  })
  assert.deepEqual(result, { ...req, Control: site, Sealed: 'b'.repeat(90) })
  assert.deepEqual(login.loginRequest(req, '', '', '', assert.fail), { ...req, Control: '' })
  assert.throws(() => login.loginRequest(req, site, 'public', synthetic, () => ''))
  assert.throws(() => login.loginRequest(req, site, '', synthetic, assert.fail))
  assert.throws(() => login.loginRequest(req, site, 'public', 'a b', assert.fail))
  assert.throws(() => login.loginRequest({ ...req, Action: 'switch' }, site, 'public', synthetic, assert.fail))
})

test('malformed login or file commands do not reach the backend or repeat', () => {
  let raw
  const files = { accessSync: () => !!raw, renameSync() {}, readTextSync: () => raw, unlinkSync: () => { raw = '' } }
  const ex = {}
  compile('Session')(ex, k => k === './Login' ? login : { fileIo: files })
  const acc = { Action: 'add', ID: '', From: 'a', Session: 'S', Serial: 1, Control: 'https://mesh.test', Sealed: 'b'.repeat(100) }
  const file = { Action: 'send-file', Session: 'S', Serial: 2, ID: 'n', Value: 'file', Size: 0,
    Token: 'a'.repeat(32), Enabled: false }
  const network = { Action: 'network-options', Session: 'S', Serial: 3, ID: '', Value: '', Enabled: false,
    Options: { AcceptDNS: true, AcceptRoutes: false }, AppPolicy: { Mode: 'all', Bundles: [] } }
  for (const [take, good, invalid] of [
    [ex.takeAction, network, [{ Options: { AcceptDNS: true } }, { Options: {} }, { ID: 'n' }, { AppPolicy: null },
      { Options: { AcceptDNS: 'false', AcceptRoutes: true } }, { Action: 'favorite' }]],
    [ex.takeAccount, acc, [{ Action: 'logout' }, { Control: 'http://host' }, { Control: 1 }, { Sealed: false }, { Sealed: 'clear' }]],
    [ex.takeAction, file, [{ Token: '..' }, { Token: 123 }, { Size: -1 }, { Size: 0.5 }, { Size: 2 ** 53 }, { Action: 'rename-file' }]]
  ]) {
    raw = JSON.stringify(good)
    assert.deepEqual(take('/sandbox'), good)
    assert.equal(take('/sandbox'), undefined)
    for (const bad of invalid) {
      raw = JSON.stringify({ ...good, ...bad })
      assert.equal(take('/sandbox'), undefined)
      assert.equal(raw, '')
    }
  }
})

function alertService(settings = {}) {
  const events = [], scheduled = new Map()
  const fixture = {
    now: 1765401010101, prefs: { status: false, files: false, expiry: false, ...settings },
    marker: { time: 0, mode: '' }, failTimer: false, failStatus: false
  }
  let id = 10000
  const api = {
    './Session': {
      APP: releaseBundle, loadAlerts: () => ({ ...fixture.prefs }),
      loadExpiry: () => ({ ...fixture.marker }), saveExpiry: (_, value) => { fixture.marker = value }
    },
    '@kit.AbilityKit': {
      wantAgent: {
        OperationType: { START_ABILITY: 1 }, WantAgentFlags: { UPDATE_PRESENT_FLAG: 1, CONSTANT_FLAG: 2 },
        getWantAgent: async spec => spec
      }
    },
    '@kit.NotificationKit': { notificationManager: {
      SlotType: { SERVICE_INFORMATION: 1 }, ContentType: { NOTIFICATION_CONTENT_BASIC_TEXT: 1 },
      publish: async obj => {
        if (fixture.noButtons && obj.actionButtons) throw new Error('action buttons unavailable')
        if (fixture.failStatus && obj.id === 401) throw new Error('permission')
        events.push(obj)
      },
      cancel: async n => events.push({ cancel: n })
    } },
    '@kit.BackgroundTasksKit': { reminderAgentManager: {
      ReminderType: { REMINDER_TYPE_TIMER: 0 },
      getAllValidReminders: async () => {
        if (fixture.failQuery) throw new Error('query failed')
        return [...scheduled].map(([reminderId, reminderReq]) => ({ reminderId, reminderReq }))
      },
      cancelReminder: async n => scheduled.delete(n),
      publishReminder: async item => {
        if (fixture.failTimer) throw Object.assign(new Error('not allowed'), { code: fixture.failTimer })
        scheduled.set(++id, item)
        return id
      }
    } }
  }
  const ex = {}
  compile('Alerts')(ex, k => api[k], setTimeout, { now: () => fixture.now })
  const center = new ex.AlertCenter('/sandbox')
  const frame = { State: 'Running', Attached: true, ExitSession: 'private-session', Accounts: { Current: 'alice@test' },
    Files: { Inbox: [] }, Local: { Node: { KeyExpiry: fixture.now + 172800000, Name: 'private-node' } } }
  const send = async (patch = {}) => {
    center.observe({ ...frame, ...patch })
    await center.worker
  }
  return { events, scheduled, fixture, center, frame, send, ex }
}

test('acknowledging the last unread item clears its notification without deleting files', async () => {
  const { events, send } = alertService({ files: true })
  const file = { Name: 'private.pdf', Size: 17 }
  await send()
  await send({ Files: { Inbox: [file], Unread: [file.Name] } })
  await send({ Files: { Inbox: [file], Unread: [] } })
  assert.equal(events.at(-1).cancel, 402)
  await send({ Files: { Inbox: [file], Unread: [] } })
  assert.equal(events.filter(e => e.id === 402).length, 1)
  assert(!JSON.stringify(events).includes(file.Name))
})

test('notifications are opt-in and do not include file names, server, peer or account data', async () => {
  const silent = alertService()
  await silent.send()
  await silent.send({ State: 'Switching' })
  await silent.center.stop()
  assert.deepEqual(silent.events, [])
  assert.equal(silent.scheduled.size, 0)

  const { fixture, send, events, center } = alertService({ status: true, files: true })
  const files = [{ Name: 'private-document.txt', Size: 123 }]
  await send()
  await send({ Files: { Inbox: files } })
  await send({ Files: { Inbox: files } })
  const messages = events.filter(e => e.id)
  assert.deepEqual(messages.map(e => e.id), [401,402])
  for (const m of messages) {
    assert.equal(m.distributedOption.isDistributed, false)
    assert.equal(m.wantAgent.wants[0].bundleName, releaseBundle)
    assert.deepEqual(Object.keys(m.wantAgent.wants[0].parameters), ['weavePage'])
  }
  assert(!/private-|alice/.test(JSON.stringify(messages)))
  assert.equal(messages[1].wantAgent.wants[0].parameters.weavePage, 'inbox')
  const buttons = messages[0].actionButtons.map(b => b.wantAgent)
  assert.deepEqual(messages[0].wantAgent.wants[0].parameters, { weavePage: 'devices' })
  assert.deepEqual(buttons.map(b => b.wants[0].parameters), [{ weavePage: 'reviewDisconnect' }, { weavePage: 'exit' }])
  const agents = [...messages.map(m => m.wantAgent), ...buttons]
  assert.equal(new Set(agents.map(a => a.requestCode)).size, agents.length)
  for (const a of agents) {
    assert.deepEqual(a.actionFlags, [1, 2])
    assert.equal(a.wants[0].bundleName, releaseBundle)
    assert.equal(a.wants[0].abilityName, 'EntryAbility')
  }
  fixture.noButtons = true
  await send({ Offline: true })
  assert.equal(events.findLast(e => e.id === 401).actionButtons, undefined)
  assert(events.some(e => e.cancel === 402))
  assert.match(events.findLast(e => e.id === 401).content.normal.text, /等待网络/)
  fixture.prefs.status = false
  fixture.now += 3000
  await send()
  assert.equal(events.at(-1).cancel, 401)
  await center.stop()
})

test('login prompts wait for manual action, never contain login material, and clear on recovery', async () => {
  const { fixture, send, events } = alertService({ status: true })
  const login = { State: 'NeedsLogin', URL: 'sealed-private-link', Attached: false }
  const sent = () => events.filter(e => e.id === 408)
  await send({ ...login, Login: { WithKey: true } })
  fixture.now += 9000
  await send({ ...login, Login: { WithKey: true } })
  await send(login)
  fixture.now += 7999
  await send(login)
  assert.equal(sent().length, 0)
  fixture.now += 1
  await send(login)
  fixture.now += 30001
  await send(login)
  assert.equal(sent().length, 1)
  const m = sent()[0]
  assert.equal(m.tapDismissed, true)
  assert.equal(m.distributedOption.isDistributed, false)
  assert.equal(m.actionButtons, undefined)
  assert.deepEqual(m.wantAgent.wants[0].parameters, { weavePage: 'devices' })
  assert.doesNotMatch(JSON.stringify(m), /private|alice|sealed/)
  await send()
  assert(events.slice(events.indexOf(m)).some(e => e.cancel === 408))
})

test('start failures survive extension shutdown, clear on retry and respect status opt-in', async () => {
  const silent = alertService()
  const error = { State: 'Failed', Error: 'private coordination server URL' }
  await silent.send(error)
  assert.equal(await silent.ex.startFailure('/sandbox'), false)
  assert.deepEqual(silent.events, [])
  const { center, frame, events, ex } = alertService({ status: true })
  center.observe(frame)
  center.observe(error)
  await center.stop()
  const m = events.find(e => e.id === 408)
  assert(m && !events.slice(events.indexOf(m)).some(e => e.cancel === 408))
  assert.doesNotMatch(JSON.stringify(m), /private|alice|server/)
  const next = new ex.AlertCenter('/sandbox')
  next.observe({ State: 'Initializing' })
  await next.stop()
  assert(events.slice(events.indexOf(m)).some(e => e.cancel === 408))
  assert.equal(events.filter(e => e.id === 408).length, 1)
  await ex.disableAlert('/sandbox', 'status')
  assert.deepEqual(events.slice(-2), [{ cancel: 408 }, { cancel: 401 }])
  const lab = alertService({ status: true })
  await lab.send({ DeviceLab: true })
  await lab.send(error)
  assert(!lab.events.some(e => e.id))
})

test('status does not offer disconnect for managed-always-on or unattached clients', async () => {
  const { events, send } = alertService({ status: true })
  await send({ ForceEnabled: true })
  await send({ State: 'WaitingForNetwork', Attached: false })
  await send({ Offline: true })
  assert.deepEqual(events.filter(e => e.id === 401).map(e => e.actionButtons[0].wantAgent.wants[0].parameters.weavePage),
    ['devices', 'devices', 'reviewDisconnect'])
})

test('scheduled expiry is deduplicated, replaced on renewal, retained on disconnect and cleared on profile change', async () => {
  const { fixture, send, scheduled, center, ex } = alertService({ expiry: true })
  scheduled.set(2, { notificationId: 900 })
  await send()
  assert.equal(scheduled.size, 2)
  assert.equal(scheduled.get(10001).triggerTimeInSeconds, 86400)
  assert.equal(fixture.marker.mode, 'scheduled')
  await send()
  assert(scheduled.has(10001))
  await send({ Local: { Node: { KeyExpiry: fixture.now + 3 * 86400000 } } })
  assert(!scheduled.has(10001))
  assert.equal(scheduled.get(10002).triggerTimeInSeconds, 172800)
  await center.stop()
  assert(scheduled.has(10002))
  const next = new ex.AlertCenter('/sandbox')
  next.observe({ State: 'Switching' })
  next.observe({ State: 'SignedOut' })
  await next.worker
  assert.deepEqual([...scheduled.keys()], [2])
  assert.equal(fixture.marker.time, 0)
})

test('delegated reminder restrictions fall back to one in-session notice in the last 24 hours', async () => {
  const { fixture, send, events, scheduled } = alertService({ expiry: true, status: true })
  fixture.failTimer = true
  fixture.failStatus = true
  await send()
  assert.equal(fixture.marker.mode, 'connected')
  assert.equal(scheduled.size, 0)
  fixture.now += 86400001
  await send()
  assert.equal(fixture.marker.mode, 'sent')
  fixture.now += 60001
  await send()
  assert.deepEqual(events.filter(e => e.id).map(e => e.id), [403])
  await send({ Local: { Node: {} } })
  assert.equal(fixture.marker.time, 0)
})

test('expired reminder quota is retried after 15 minutes, without polling the service on every tick', async () => {
  const { fixture, send, scheduled, events } = alertService({ expiry: true })
  fixture.failTimer = 1700002
  await send()
  assert.equal(fixture.marker.mode, 'connected')
  assert.equal(fixture.marker.quota, true)
  fixture.failTimer = false
  fixture.now += 14 * 60000
  await send()
  assert.equal(scheduled.size, 0)
  fixture.now += 60000
  await send()
  assert.equal(scheduled.size, 1)
  assert.equal(fixture.marker.mode, 'scheduled')
  assert.equal(scheduled.get(10001).triggerTimeInSeconds, 86400 - 900)
  assert.equal(events.filter(e => e.id).length, 0)
})

test('only a missing future job is repaired, never one already due or with an unknown query result', async () => {
  const { fixture, send, scheduled, events } = alertService({ expiry: true })
  await send()
  assert.equal(scheduled.size, 1)
  scheduled.clear()
  fixture.failQuery = true
  fixture.now += 15 * 60000
  await send()
  assert.equal(scheduled.size, 0)
  fixture.failQuery = false
  fixture.now += 15 * 60000
  await send()
  assert.equal(scheduled.size, 1)
  assert.equal(scheduled.get(10002).triggerTimeInSeconds, 86400 - 1800)
  scheduled.clear()
  fixture.now += 86400000
  await send()
  assert.equal(scheduled.size, 0)
  assert.equal(events.filter(e => e.id).length, 0)
  fixture.now += 86400000
  await send()
  assert.equal(fixture.marker.time, 0)
})

test('when a delegation fails just before its deadline, the connected fallback fires at the window', async () => {
  const { fixture, send, events, frame } = alertService({ expiry: true })
  fixture.failTimer = 1700002
  frame.Local.Node.KeyExpiry = fixture.now + 86400000 + 30000
  await send()
  fixture.now += 29999
  await send()
  assert.equal(events.filter(e => e.id).length, 0)
  fixture.now++
  await send()
  assert.equal(events.filter(e => e.id === 403).length, 1)
})

test('HEM configuration overrides are precise and personal settings survive removal', () => {
  const ex = {}
  compile('Management')(ex, () => policies(22, releaseBundle))
  const valid = { Active: true, Revision: 'a'.repeat(64), DNS: false, Routes: null, Hostname: 'managed',
    Include: ['org.test.chat'], Incoming: true, ExitNode: 'auto:any', ForceEnabled: true }
  const policy = ex.management(() => JSON.stringify(valid))
  assert.deepEqual(ex.fixedApps(policy), { Mode: 'include', Bundles: ['org.test.chat'] })
  const personal = { AcceptDNS: true, AcceptRoutes: true }
  assert.deepEqual(ex.effectiveOptions(policy, personal), { AcceptDNS: false, AcceptRoutes: true })
  const saved = ex.changedOptions(policy, personal, false, false)
  assert.deepEqual(saved, { AcceptDNS: true, AcceptRoutes: false })
  assert.deepEqual(ex.effectiveOptions({}, saved), saved)
  const labels = ex.managedControls(policy)
  for (const expected of ['DNS', '出口节点', '应用分流', '设备名称', '入站连接']) {
    assert(labels.includes(expected))
  }
  assert(!labels.includes('子网路由'))
  assert.deepEqual(ex.management(() => '{}'), {})
  assert.equal(ex.fixedApps({}), undefined)
  assert.deepEqual(ex.management(() => { throw new Error('unavailable') }), { Invalid: true })
  for (const bad of [{ Active: true, Revision: '' }, { ...valid, Exclude: ['org.test.app'] },
    { ...valid, Include: [releaseBundle] }, { ...valid, Include: ['bad'] }, { Invalid: true }]) {
    assert(ex.management(() => JSON.stringify(bad)).Invalid)
  }
})

test('HEM key reminder interval replaces an existing scheduled reminder', async () => {
  const { fixture, send, scheduled, ex, frame } = alertService({ expiry: true })
  await send()
  const next = new ex.AlertCenter('/sandbox', 7200000)
  next.observe(frame)
  await next.worker
  assert(!scheduled.has(10001))
  assert.equal(scheduled.get(10002).triggerTimeInSeconds, 46 * 3600)
  assert.equal(fixture.marker.window, 7200000)
  assert(!scheduled.get(10002).content.includes('24'))
  const off = new ex.AlertCenter('/sandbox', 0)
  off.observe(frame)
  await off.worker
  assert.equal(scheduled.size, 0)
})

function externalActions() {
  const ex = {}
  compile('External')(ex, () => ({}))
  const at = Date.UTC(2026, 8, 23)
  function action(name, params, extra) {
    const raw = ex.externalRequest({ action: 'pub.cld.weavepath.action.' + name, parameters: params, ...extra }, at)
    return JSON.parse(raw)
  }
  const exit = { Name: 'laptop', ID: 'one', ExitID: 'one', Online: true, IPv4: '100.80.1.4' }
  const state = { admin: {}, session: 'profile-one', connected: true, ready: true, hosting: false, exit: '',
    auto: false, lan: false, blocked: false, peers: [exit] }
  return { ...ex, at, action, state, exit }
}

test('external Want accepts only typed local actions and never forwards credentials, commands or grants', () => {
  const { externalRequest, at, action } = externalActions()
  assert.equal(externalRequest({ action: 'ohos.want.action.home' }, at), '')
  assert.equal(externalRequest({ action: 'com.tailscale.ipn.CONNECT_VPN' }, at), '')
  assert.equal(action('CONNECT_VPN', { moduleName: 'other', 'isCallBySCB': true,
    'ohos.aafwk.param.callerBundleName': 'com.example.controller' }).source, 'com.example.controller')
  assert.equal(action('DISCONNECT_VPN', { 'ohos.aafwk.param.callerBundleName': 'a\nb' }).source, '')
  const invalid = [action('INTEGRATION_LOGIN', { authKey: 'discard-me' }),
    action('CONNECT_VPN', {}, { uri: 'https://example.test' }),
    action('DISCONNECT_VPN', {}, { deviceId: 'remote' }), action('CONNECT_VPN', { exitNode: 's' }),
    action('DISCONNECT_VPN', { allowLanAccess: false })]
  for (const params of [{ exitNode: null }, { exitNode: [] }, { exitNode: ' laptop' }, { exitNode: 'x\n' },
      { exitNode: 'x\u202ey' }, { exitNode: 'A'.repeat(256) }, { allowLanAccess: 'true' },
      { allowLanAccess: true }, { exitNode: 'laptop', weavePage: 'desktop/disconnect' },
      { target: 'one' }, { session: 'any' }, { allowSilent: true }, { serve: true },
      { login: 'discard-me' }, { exitNode: 'laptop', authKey: 'discard-me' }]) {
    invalid.push(action('USE_EXIT_NODE', params))
  }
  for (const value of invalid) {
    assert.equal(value.action, '')
    assert.equal(value.node, '')
    assert.equal(JSON.stringify(value).includes('discard-me'), false)
  }
})

test('external exit review requires a unique eligible name and a stable target at approval', () => {
  const { reviewExternal, stillValid, at, action, state, exit } = externalActions()
  const req = action('USE_EXIT_NODE', { exitNode: 'laptop', allowLanAccess: true })
  const ok = reviewExternal(req, state, at)
  assert.equal(ok.target, 'one')
  assert.match(ok.detail, /100\.80\.1\.4/)
  assert.equal(stillValid(ok, state, at + 59999), true)
  assert.equal(stillValid(ok, state, at - 1), false)
  assert.equal(stillValid(ok, state, at + 60001), false)
  for (const change of [{ session: '' }, { session: 'other' }, { ready: false }, { hosting: true }, { blocked: true },
      { peers: [exit, { Name: 'laptop' }] }, { peers: [{ ...exit, Name: 'Laptop' }] },
      { peers: [{ ...exit, Online: false }] }, { peers: [{ ...exit, Expired: true }] },
      { peers: [{ ...exit, ExitID: 'two' }] }, { peers: [{ ...exit, IPv4: '100.80.2.4' }] },
      { exit: 'one' }, { auto: true }, { lan: true }, { admin: { LAN: false } }, { admin: { Invalid: true } },
      { admin: { ExitNode: 'one' } }, { admin: { HidePicker: true } }]) {
    assert.equal(stillValid(ok, { ...state, ...change }, at), false, JSON.stringify(change))
  }
  const off = action('USE_EXIT_NODE')
  assert.ok(reviewExternal(off, state, at).error)
  assert.equal(reviewExternal(off, { ...state, exit: 'one', lan: true }, at).error, '')
  assert.equal(reviewExternal(off, { ...state, auto: true }, at).error, '')
})

test('external VPN actions are idempotent, policy-aware and cannot cross accounts', () => {
  const { reviewExternal, stillValid, at, action, state } = externalActions()
  const stop = action('DISCONNECT_VPN')
  const go = action('CONNECT_VPN')
  const idle = { ...state, connected: false, ready: false, session: '' }
  const active = reviewExternal(stop, state, at)
  assert.equal(stillValid(active, state, at), true)
  assert.equal(stillValid(active, { ...state, admin: { ForceEnabled: true } }, at), false)
  assert.equal(stillValid(active, { ...state, session: 'new' }, at), false)
  assert.ok(reviewExternal(stop, idle, at).error)
  assert.ok(reviewExternal(go, state, at).error)
  const start = reviewExternal(go, idle, at)
  assert.equal(stillValid(start, idle, at), true)
  assert.equal(stillValid(start, state, at), false)
})

test('remote status is hidden outside an attached online human session and is cleared on failures', async () => {
  const Support = { Uploaded: 1, Until: 900001, Sending: false, Report: 'BUG-SYNTHETIC' }
  const active = { ...profileA, Support }
  const { views } = await run([active, { ...active, DeviceLab: true }, { ...active, State: 'Failed' }])
  assert.deepEqual(views.filter(v => v.Support).map(v => v.Support), [Support])
  assert.equal(views.find(v => v.DeviceLab).Support, undefined)
  assert.equal(views.at(-1).Support, undefined)
  const first = await run([{ ...active, Config: undefined }])
  assert.equal(first.views.some(v => v.Support), false)
})

function widget(now, fs, provider) {
  const ex = {}
  const session = {}
  compile('Session')(session, name => name === '@kit.CoreFileKit' ? { fileIo: fs } : {})
  class Time extends Date {
    static now() { return now }
  }
  compile('../widget/Status')(ex, name => ({
    '../vpn/Session': session,
    BuildProfile: { BUNDLE_NAME: releaseBundle },
    '@kit.FormKit': { formBindingData: { createFormBindingData: data => data },
      formInfo: { FormDimension: { Dimension_2_2: 2 } }, formProvider: provider },
    '@kit.CoreFileKit': { fileIo: fs }
  }[name]), setTimeout, Time)
  return ex
}

test('desktop card reflects only fresh, attached state and never exposes private fields', () => {
  const now = 1700000000000
  const {cardState} = widget(now)
  const active = { State: 'Running', Time: now, Attached: true, Login: { URL: 'secret' },
    Accounts: { Current: 'secret' }, Error: 'secret', Local: { Hostname: 'secret' }, IPs: ['secret'] }
  const check = (changes, label, route = 'devices') => {
    const data = cardState({ ...active, ...changes }, now)
    assert.equal(data.stateText, label)
    assert.equal(data.destination, route)
    assert.match(data.stamp, /^更新于 \d\d:\d\d$/)
    assert.equal(JSON.stringify(data).includes('secret'), false)
    assert.deepEqual(Object.keys(data).sort(), ['accent', 'actionText', 'destination', 'stamp', 'stateText'])
  }
  check({}, '已连接', 'reviewDisconnect')
  check({ ExitHost: { Active: true } }, '提供出口', 'reviewDisconnect')
  check({ Exit: { ID: 'secret', Offered: true, Online: true }, ExitActive: true }, '使用出口', 'reviewDisconnect')
  check({ Exit: { ID: 'secret', Online: false }, ExitActive: true }, '出口不可用', 'reviewDisconnect')
  check({ ForceEnabled: true }, '已连接')
  check({ ForceEnabled: true, Exit: { ID: 'secret', Online: false } }, '出口不可用')
  assert.equal(cardState({ ...active, ForceEnabled: true }, now).actionText, '查看')
  check({ Time: now - 15001 }, '状态待刷新')
  check({ Time: now + 1 }, '状态待刷新')
  check({ Attached: false }, '连接中')
  check({ Offline: true }, '等待网络')
  check({ State: 'NeedsLogin' }, '等待登录')
  check({ DeviceLab: true }, '测试模式')
  check({ State: 'Stopped' }, '未连接', 'reviewConnect')
  check({ State: 'Failed' }, '连接失败', 'reviewConnect')
})

test('desktop card reads after enumeration, coalesces states and targets only matching forms', async () => {
  const now = Date.now()
  const view = { State: 'Running', Attached: true, Time: now }
  let raw = JSON.stringify(view), queries = 0, requested, release
  const updates = []
  const info = { bundleName: releaseBundle, formName: 'connection', moduleName: 'entry',
    abilityName: 'ConnectionForm', formId: '112233' }
  const provider = {
    getPublishedRunningFormInfos: async () => {
      if (++queries === 1) await new Promise(resolve => { release = resolve })
      return [info, { ...info, formId: 'other', bundleName: 'other' }, { ...info, formId: 'deleted' },
        { ...info, formId: 'other2', formName: 'different' }]
    },
    updateForm: async (id, data) => {
      if (id === 'deleted') throw new Error('already removed')
      updates.push([id, data.stateText])
    },
    openFormManager: want => { requested = want }
  }
  const api = widget(now, { readTextSync: () => raw }, provider)
  const reporter = new api.CardReporter()
  reporter.observe('/private', view)
  reporter.observe('/private', { ...view, Time: now - 1000 })
  assert.equal(queries, 1)
  raw = 'STOP'
  reporter.observe('/private')
  release()
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(updates, [['112233', '未连接']])
  raw = '{malformed'
  assert.equal(api.cardData('/private').stateText, '状态待刷新')
  assert.equal(api.openCardManager(), true)
  assert.equal(requested.bundleName, releaseBundle)
  assert.equal(requested.parameters['ohos.extra.param.key.form_name'], info.formName)
  assert.equal(widget(now, {}, {}).openCardManager(), false)
})

test('high severity alerts debounce on a second snapshot, respect consent and clear on recovery or switch', async () => {
  const { fixture, events, send, center } = alertService({ health: true })
  const problem = { Local: { HealthHigh: ['login-state', 'private-warning'] } }
  const sent = () => events.filter(e => e.id === 404)
  await send(problem)
  fixture.now += 2750
  await send(problem)
  assert.equal(sent().length, 0)
  await send()
  fixture.now += 5000
  await send(problem)
  assert.equal(sent().length, 0)
  fixture.now += 6000
  await send(problem)
  assert.equal(sent().length, 1)
  assert(!JSON.stringify(sent()).includes('private'))
  assert.equal(sent()[0].wantAgent.wants[0].parameters.weavePage, 'devices')
  fixture.now += 7000
  await send(problem)
  assert.equal(sent().length, 1)
  await send({ ...problem, Offline: true })
  assert.equal(events.at(-1).cancel, 404)
  await send(problem)
  fixture.now += 5000
  await send({ ...problem, ExitSession: 'next-profile' })
  assert.equal(sent().length, 1)
  fixture.now += 5000
  await send({ ...problem, ExitSession: 'next-profile' })
  await send({ State: 'Switching' })
  assert.equal(events.at(-1).cancel, 404)
  fixture.prefs.health = false
  fixture.now += 5000
  await send(problem)
  fixture.now += 5000
  await send(problem)
  await center.stop()
  assert.equal(sent().length, 2)
})

test('USB transfer staging is debug-only, session-bound and never falls back to an existing node', () => {
  for (const debug of [true, false]) {
    const { ex, fileIo } = documents(debug)
    const id = ex.newToken()
    const testPath = () => ex.transferPath('/app', 'qa', id, true, true)
    assert.throws(testPath)
    fileIo.listFileSync = () => ['node', 'usb-lab-1', 'usb-lab-321', 'usb-lab-2/../node']
    fileIo.accessSync = p => p === '/app/usb-lab-321/file-transfer/qa'
    if (debug) assert.equal(testPath(), '/app/usb-lab-321/file-transfer/qa/send-' + id)
    else assert.throws(testPath)
    fileIo.accessSync = () => true
    assert.throws(testPath)
    assert.equal(ex.transferPath('/app', 'qa', id, false), '/app/node/file-transfer/qa/save-' + id)
  }
})

test('navigation links never take actions, trust other app schemes or preserve unsafe path data', () => {
  const api = {}
  compile('Launcher')(api, name => name === 'BuildProfile' ? { DEBUG: false } :
    { AbilityConstant: { REASON_MESSAGE_DESKTOP_SHORTCUT: 'shortcut' } })
  const link = (path, fields = {}) => api.launcherRoute({
    action: 'ohos.want.action.viewData', uri: 'weavepath://navigate/' + path,
    parameters: { weavePage: 'connect' }, ...fields
  }, { launchReasonMessage: 'shortcut' })
  for (const [path,page] of [['main/devices','devices'], ['main/devices/name%20here','device/name here'],
    ['main/devices/%E5%B9%B3%E6%9D%BF','device/平板'], ['main/exit-nodes', 'exit'],
    ['main/exit-nodes/name','exit'], ['main/exit-nodes/location/br','exit'], ['settings/dns','settings'],
    ['main/files/','files']]) assert.equal(link(path), page)
  for (const path of ['connect', 'main/disconnect', 'main/devices/a%2Fb', 'main/devices/%00',
    'main/devices/../bad', 'main/devices/invalid%', 'main/devices/%2e%2e', 'main/devices/%252f',
    'main/devices/%E2%80%AE', 'main/devices/user?key=abc', 'main/exit-nodes/bad/segments', 'settings//',
    'main/devices/' + 'N'.repeat(256)]) assert.equal(link(path), '')
  for (const scheme of ['tailscale', 'http', 'weavepathlab']) {
    assert.equal(link('', { uri: scheme + '://navigate/main/devices' }), '')
  }
  assert.equal(link('main/devices', { deviceId: 'remote' }), '')
  assert.equal(api.navigationLink('weavepathlab://navigate/main/files', true), 'files')
  const d = {}
  compile('Devices')(d, () => ({}))
  const self = { ID: 'me-id', Name: 'local' }, p = { ID: 'nodeA', Name: 'My Tablet' }
  assert.equal(d.findDevice('me-id', self, [p]), 'self')
  assert.equal(d.findDevice('mY TABLET', self, [p]), 'nodeA')
  assert.equal(d.findDevice('nodeA', self, [p]), 'nodeA')
  assert.equal(d.findDevice('My Tablet', self, [p, { ...p, ID: 'other' }]), '')
  assert.equal(d.findDevice('nodea', self, [p]), '')
  assert.equal(d.findDevice('nodeA', self, []), '')
})

function requestFiles(t) {
  const dir = fs.mkdtempSync(path.join(require('node:os').tmpdir(), 'weave-request-'))
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }))
  const io = {
    OpenMode: { WRITE_ONLY: 1, CREATE: 2, TRUNC: 4 },
    openSync: p => ({ fd: fs.openSync(p, 'w', 0o600) }),
    readTextSync: p => fs.readFileSync(p, 'utf8'),
    writeSync: fs.writeSync, accessSync: fs.existsSync, unlinkSync: fs.unlinkSync,
    closeSync: file => fs.closeSync(file.fd), renameSync: fs.renameSync
  }
  function process(debug = true) {
    const ex = {}
    compile('Session')(ex, name => ({
      BuildProfile: { DEBUG: debug }, '@kit.CoreFileKit': { fileIo: io },
      '@kit.ArkTS': { util: { generateRandomUUID: () => require('node:crypto').randomUUID() } }
    }[name] || {}))
    return ex
  }
  return { dir, io, ui: process(), extension: process(), release: process(false) }
}

test('an in-flight VPN heartbeat cannot undo STOP, including interruption during rename', t => {
  for (const phase of ['before', 'after']) {
    const { dir, io, ui, extension } = requestFiles(t)
    ui.update(dir, 'CONNECT')
    const writer = new extension.VpnRequest(dir)
    assert.equal(writer.current(), true)
    assert.equal(writer.read(), 'CONNECT')
    const view = JSON.stringify({ State: 'Running', Attached: true, Time: Date.now() })
    assert.equal(writer.publish(view), true)
    assert.equal(ui.read(dir), view)
    const card = widget(Date.now(), io)
    assert.equal(card.cardData(dir).stateText, '已连接')
    let raced = false
    io.renameSync = (from, to) => {
      if (!to.includes('/tun-report.')) return fs.renameSync(from, to)
      if (phase === 'after') fs.renameSync(from, to)
      ui.update(dir, 'STOP')
      raced = true
      if (phase === 'before') fs.renameSync(from, to)
    }
    assert.equal(writer.publish(view), false)
    assert.equal(raced, true)
    assert.equal(ui.read(dir), 'STOP')
    assert.equal(writer.current(), false)
    assert.equal(writer.publish(view), false)
    assert.equal(card.cardData(dir).stateText, '未连接')
    assert.deepEqual(fs.readdirSync(dir), ['tun-state'])
  }
})

test('a new login or reconnect owns its report even when an old client finishes late', t => {
  for (const action of ['CHOOSE_LOGIN', 'CONNECT']) {
    const { dir, io, release: ui, extension } = requestFiles(t)
    ui.update(dir, 'CONNECT')
    const old = new extension.VpnRequest(dir)
    const original = io.readTextSync(path.join(dir, 'tun-state'))
    assert.equal(old.publish('{"State":"Running"}'), true)
    const fresh = '{"State":"Initializing"}'
    io.renameSync = (from, to) => {
      if (!to.includes('/tun-report.')) return fs.renameSync(from, to)
      io.renameSync = fs.renameSync
      ui.update(dir, 'STOP')
      ui.update(dir, action)
      const next = new extension.VpnRequest(dir)
      assert.notEqual(io.readTextSync(path.join(dir, 'tun-state')), original)
      assert.equal(next.read(), action)
      assert.equal(next.publish(fresh), true)
      fs.renameSync(from, to)
    }
    assert.equal(old.publish('{"State":"Stopped"}'), false)
    assert.equal(ui.read(dir), fresh)
    assert.equal(old.publish('{"State":"Failed"}'), false)
    assert.equal(ui.read(dir), fresh)
    assert.equal(fs.readdirSync(dir).length, 2)
    ui.update(dir, 'STOP')
    assert.deepEqual(fs.readdirSync(dir), ['tun-state'])
  }
})

test('cancelled consent, corrupt request paths and legacy snapshots cannot authorize an extension', t => {
  const { dir, ui, extension } = requestFiles(t)
  ui.update(dir, 'CHOOSE_LOGIN')
  const stale = new extension.VpnRequest(dir)
  ui.update(dir, 'STOP')
  assert.equal(stale.publish('{"State":"Running"}'), false)
  for (const bad of ['CONNECT', 'CHOOSE_LOGIN:', 'CONNECT:../network-options',
      'CONNECT:' + 'a'.repeat(33), '{"State":"Running"}', 'STOP']) {
    fs.writeFileSync(path.join(dir, 'tun-state'), bad)
    const attempt = new extension.VpnRequest(dir)
    assert.equal(attempt.current(), false)
    assert.equal(attempt.publish('{}'), false)
    assert.equal(ui.read(dir), bad)
  }
  ui.update(dir, 'RUNNING 等待系统授权')
  const probe = new extension.VpnRequest(dir)
  assert.equal(probe.read(), 'RUNNING 等待系统授权')
  assert.equal(probe.publish('RUNNING test'), true)
  ui.update(dir, 'FAIL timeout')
  assert.equal(probe.publish('PASS'), false)
  assert.equal(ui.read(dir), 'FAIL timeout')
  assert.deepEqual(fs.readdirSync(dir), ['tun-state'])
})

test('the physical browser QA cannot publish general routes or DNS to unrelated applications', () => {
  const suffix = fs.readFileSync(path.join(__dirname, 'USBPlan.ets'), 'utf8')
  const loadUSB = compile('Client', '\n' + suffix + '\nexport { usbPlan }')
  const app = 'dev.tailnet.harmonyprobe', browser = 'com.huawei.hmos.browser'
  const rule = { Mode: 'exclude', Bundles: [browser] }
  const plan = { ...dual, Subnets: ['198.51.100.0/24', '2001:db8:44::/64'], SearchDomains: ['example.test'] }
  for (const debug of [false, true]) {
    const ex = {}
    loadUSB(ex, name => ({ BuildProfile: { DEBUG: debug }, './Session': { APP: app },
      './AppPolicy': policies(), '@kit.NetworkKit': {}, 'librouteprobe.so': {} }[name]))
    const cfg = (changes = {}, policy = rule, lab = true, exit = false) =>
      ex.usbPlan({ ...plan, ...changes }, exit, lab, policy)
    assert.throws(() => cfg({}, rule, false))
    assert.throws(() => cfg({ Exit: true }, rule, true, true))
    assert.throws(() => cfg({}, { Mode: 'exclude', Bundles: ['com.example.unrelated'] }))
    assert.throws(() => cfg({ Nameservers: ['100.100.100.100'] }))
    assert.throws(() => cfg({ Subnets: ['198.51.100.0/24'] }))
    if (!debug) { assert.throws(() => cfg()); continue }
    for (const mode of ['include', 'exclude']) {
      const c = cfg({}, { ...rule, Mode: mode })
      assert.deepEqual(c.trustedApplications, mode === 'include' ? [app, browser] : undefined)
      assert.deepEqual(c.blockedApplications, mode === 'exclude' ? [browser] : undefined)
      assert.deepEqual(c.routes.map(r => [r.destination.address.address, r.destination.prefixLength]),
        [['198.51.100.42', 32], ['2001:db8:44::42', 128]])
      assert.equal(c.dnsAddresses, undefined)
      assert.equal(c.searchDomains, undefined)
    }
    assert.deepEqual(cfg({}, { Mode: 'all', Bundles: [] }).trustedApplications, [app, browser])
  }
})
