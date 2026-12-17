import type { Peer, PublishedRoute, Snapshot } from './Client'
import { healthLabel } from './Devices'

// This report is built from a positive list. Never serialize a Snapshot,
// status line, an OS error message or arbitrary text supplied by control.
function stateName(state: string): string {
  switch (state) {
    case 'Running': return '节点在线'
    case 'Stopped': return '已断开'
    case 'Failed': return '连接失败'
    case 'WaitingForNetwork': return '等待网络'
    case 'NeedsLogin': return '需要登录'
    case 'NeedsMachineAuth': return '等待审批'
    case 'SignedOut': return '已退出'
    case 'Switching': return '切换中'
    case 'ChooseLogin': return '选择登录方式'
    case 'Initializing':
    case 'Storage':
    case 'Network':
    case 'WireGuard':
    case 'Netstack':
    case 'Backend':
    case 'Starting': return '启动中'
    default: return '状态未知'
  }
}

function edition(v: string): string {
  return /^v?(\d{1,3}\.\d{1,3}\.\d{1,5})(?:[-+][a-zA-Z0-9._-]+)?$/.exec(v)?.[1] || '未知'
}

function enabled(on?: boolean): string {
  return on === true ? '开' : '关'
}

function count(n?: number): number {
  return n && Number.isSafeInteger(n) && n > 0 ? n : 0
}

function mode(s: Snapshot): string {
  switch (s.AppPolicy?.Mode) {
    case 'all': return '所有应用'
    case 'exclude': return '排除列表'
    case 'include': return '仅所选应用'
    default: return '未配置'
  }
}

export function safeWarning(code: string): string {
  return healthLabel(code, false)
}

export function reportText(s: Snapshot | undefined, now: number, app: string, api: number, managed: boolean): string {
  const lines: string[] = ['WeavePath ' + edition(app) + ' · HarmonyOS API ' + count(api),
    '本机诊断 · ' + new Date(now).toISOString().slice(0, 16).replace('T', ' ') + ' UTC',
    '组织管理 ' + enabled(managed)]
  if (!s || !s.Time || !Number.isSafeInteger(s.Time) || now - s.Time < 0 || now - s.Time > 15000) {
    lines.push('当前无有效的 VPN 状态')
    return lines.join('\n')
  }
  lines.push(stateName(s.State) + ' · 隧道 ' + enabled(s.Attached) + ' · 物理网络暂停 ' + enabled(s.Offline))
  if (s.Local?.Version) {
    lines.push('Tailscale 核心 ' + edition(s.Local.Version))
  }
  if (s.State !== 'Running') {
    return lines.join('\n')
  }
  const peers = s.Peers || []
  const routes = s.SubnetHost?.Routes || []
  lines.push('本次隧道字节 ↑ ' + count(s.TunSent) + '  ↓ ' + count(s.TunReceived))
  lines.push('在线设备 ' + peers.filter((p: Peer) => p.Online).length + ' / ' + peers.length)
  lines.push('已知路径 · 直连 ' + peers.filter((p: Peer) => p.Path === 'direct').length +
    ' · DERP ' + peers.filter((p: Peer) => p.Path === 'derp').length +
    ' · 节点中继 ' + peers.filter((p: Peer) => p.Path === 'peer-relay').length)
  lines.push('DNS ' + enabled(s.DNSActive) + ' · MagicDNS ' + enabled(s.MagicDNSEnabled))
  lines.push('接收子网 ' + (s.Subnets || []).length + ' · 发布中 ' +
    routes.filter((r: PublishedRoute) => r.Active).length + ' / ' + routes.length)
  lines.push('应用分流 · ' + mode(s) + ' · 阻止入站 ' + enabled(s.Local?.ShieldsUp))
  lines.push('出口路由 ' + enabled(s.ExitActive) + ' · 自动选择 ' + enabled(s.Exit?.Auto) +
    ' · 局域网例外 ' + enabled(s.Exit?.AllowLAN))
  lines.push('提供出口 ' + enabled(s.ExitHost?.Active) + ' · 出口 DNS ' + enabled(s.ExitHost?.DNSReady))
  lines.push('文件共享 ' + enabled(s.Files?.Enabled) + ' · 自动保存 ' + enabled(s.Files?.Automatic))
  const warnings = s.Local?.Health || []
  lines.push('健康告警 ' + warnings.length)
  for (let code of warnings.slice(0, 12)) {
    lines.push('• ' + safeWarning(code))
  }
  return lines.join('\n')
}
