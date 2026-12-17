import { vpnExtension, VpnExtensionAbility } from '@kit.NetworkKit'
import { hilog } from '@kit.PerformanceAnalysisKit'
import { BusinessError } from '@kit.BasicServicesKit'
import { DEBUG } from 'BuildProfile'
import { APP, LOG_TAG, VPN, VpnRequest, loadOptions, loadPolicy } from './Session'
import { Client, Snapshot } from './Client'
import { effectiveOptions, fixedApps, management } from './Management'
import { AlertCenter, startFailure } from './Alerts'
import { CardReporter } from '../widget/Status'
import probe from 'librouteprobe.so'

const CONFIG: vpnExtension.VpnConfig = {
  addresses: [{ address: { address: '192.0.2.1', family: 1 }, prefixLength: 32 }],
  routes: [{
    interface: '', // Let the VPN service supply its actual interface name.
    destination: { address: { address: '192.0.2.2', family: 1 }, prefixLength: 32 },
    gateway: { address: '0.0.0.0', family: 1 },
    hasGateway: false,
    isDefaultRoute: false
  }],
  trustedApplications: [APP],
  mtu: 1280,
  isBlocking: false,
  isIPv4Accepted: true,
  isIPv6Accepted: true
}

export default class ProbeVpn extends VpnExtensionAbility {
  private client?: Client
  private diagnostic?: VpnRequest
  private conn?: vpnExtension.VpnConnection
  private stopped: boolean = false
  private created: boolean = false

  onCreate(): void {
    try {
      const session = new VpnRequest(this.context.filesDir)
      const request = session.read()
      if ((request === 'CONNECT' || request === 'CHOOSE_LOGIN') && session.current()) {
        const dir = this.context.filesDir
        const policy = management(probe.managed)
        if (policy.Invalid) {
          const failed: Snapshot = { State: 'Failed', Time: Date.now(), Error: '企业配置无效，请联系管理员' }
          if (!session.publish(JSON.stringify(failed))) {
            vpnExtension.stopVpnExtensionAbility(VPN).catch(() => {})
            return
          }
          new CardReporter().observe(dir, failed)
          startFailure(dir).finally(() => vpnExtension.stopVpnExtensionAbility(VPN)).catch(() => {})
          return
        }
        this.client = new Client(vpnExtension.createVpnConnection(this.context), dir, session, effectiveOptions(policy, loadOptions(dir)),
          fixedApps(policy) || loadPolicy(dir), request === 'CHOOSE_LOGIN',
          new AlertCenter(dir, policy.NoticeMS), policy, new CardReporter())
        this.client.run().catch(() => {
          hilog.error(0x0001, LOG_TAG, 'Client cleanup or state publication failed')
        }).finally(() => {
          if (!this.stopped) {
            vpnExtension.stopVpnExtensionAbility(VPN).catch(() => {})
          }
        })
        return
      }
      if (DEBUG && request === 'RUNNING 等待系统授权' && session.current()) {
        this.diagnostic = session
        this.run().catch((err: BusinessError) => {
          this.report('FAIL extension ' + err.code + ' ' + err.message)
        })
        return
      }
    } catch (e) {
      hilog.warn(0x0001, LOG_TAG, 'VPN request unavailable')
    }
    vpnExtension.stopVpnExtensionAbility(VPN).catch(() => {})
  }

  private report(value: string): void {
    hilog.info(0x0001, LOG_TAG, 'VPN_PROBE %{public}s', value)
    try {
      this.diagnostic?.publish(value)
    } catch (e) {
      hilog.error(0x0001, LOG_TAG, 'Cannot publish VPN state')
    }
  }

  private async cleanup(): Promise<void> {
    probe.cancelTun()
    if (this.created && this.conn) {
      try {
        await this.conn.destroy()
        this.created = false
      } catch (e) {
        throw new Error('destroy ' + (e as BusinessError).code)
      }
    }
  }

  private async run(): Promise<void> {
    let result = 'FAIL interrupted'
    let stage = 'initialize'
    try {
      if (!this.diagnostic?.current() || this.diagnostic.read() !== 'RUNNING 等待系统授权') {
        result = 'FAIL expired request'
        return
      }
      this.report('RUNNING 创建虚拟网卡')
      const conn = vpnExtension.createVpnConnection(this.context)
      this.conn = conn
      stage = 'create'
      const fd = await conn.create(CONFIG)
      this.created = true
      if (this.stopped) {
        return
      }
      this.report('RUNNING 虚拟网卡已创建')
      let protect = 'ok'
      const socket = probe.openSocket()
      if (socket < 0) {
        protect = 'socket_error'
      } else {
        try {
          await conn.protect(socket)
        } catch (err) {
          protect = 'error_' + (err as BusinessError).code
        } finally {
          probe.closeSocket()
        }
      }
      if (this.stopped) {
        return
      }
      this.report('RUNNING Go 正在测试收发 · protect=' + protect)
      stage = 'startTun'
      const rc = probe.startTun(fd)
      if (rc !== 0) {
        throw new Error('startTun ' + rc)
      }
      result = 'FAIL worker timeout'
      for (let i = 0; i < 65 && !this.stopped; i++) {
        await new Promise<void>((resolve) => setTimeout(resolve, 100))
        const status = probe.tunStatus()
        if (status !== 'RUNNING') {
          result = status
          break
        }
      }
      result += ' protect=' + protect
    } catch (e) {
      const err = e as BusinessError
      result = 'FAIL ' + stage + ' ' + err.code + ' ' + err.message
    } finally {
      try {
        await this.cleanup()
        result += ' released'
      } catch (e) {
        result = 'FAIL ' + (e as Error).message + ' ' + result
      }
      if (!this.stopped) {
        this.report(result)
        await vpnExtension.stopVpnExtensionAbility(VPN).catch((err: BusinessError) => {
          hilog.warn(0x0001, LOG_TAG, 'Extension stop: %{public}d', err.code)
        })
      }
    }
  }

  onDestroy(): void {
    this.stopped = true
    if (this.client) {
      this.client.stop().catch(() => {})
      return
    }
    if (!DEBUG) {
      return
    }
    this.cleanup().catch((err: BusinessError) => {
      hilog.error(0x0001, LOG_TAG, 'Cleanup: %{public}d', err.code)
    })
  }
}
