import type { Peer, PingState } from './Client'

export function traffic(bytes: number): string {
  if (!Number.isSafeInteger(bytes) || bytes < 0) {
    return '—'
  }
  if (bytes < 1024) {
    return bytes + ' B'
  }
  const units = ['KiB', 'MiB', 'GiB', 'TiB', 'PiB']
  let i = 0
  let amount = bytes / 1024
  while (amount >= 1024 && i < units.length - 1) {
    amount /= 1024
    i++
  }
  return amount.toFixed(1) + ' ' + units[i]
}

export function sessionUsage(seconds: number, sent: number, received: number): string {
  if (!Number.isSafeInteger(seconds) || seconds < 0) {
    return ''
  }
  const minutes = Math.floor(seconds / 60)
  const duration = minutes < 1 ? '不到 1 分钟' : (minutes < 60 ? minutes + ' 分钟' :
    Math.floor(minutes / 60) + ' 小时 ' + minutes % 60 + ' 分钟')
  return '本次连接  ' + duration + '\n本机流量  ↑ ' + traffic(sent) + '   ↓ ' + traffic(received)
}

// Resolve only the already filtered snapshot. Ambiguous names are not
// silently mapped to the first peer. Do not carry a lookup across logins.
export function findDevice(term: string, self: Peer, peers: Peer[]): string {
  const name = term.toLowerCase()
  const matches = [self].concat(peers).filter((p: Peer) => p.Name.toLowerCase() === name || p.ID === term)
  if (!term || matches.length !== 1) {
    return ''
  }
  return matches[0] === self ? 'self' : matches[0].ID
}

export function filterPeers(peers: Peer[], query: string, filter: string): Peer[] {
  const term = query.trim().toLowerCase()
  return peers.filter((p: Peer) => {
    if ((filter === '在线' && !p.Online) || (filter === '收藏' && !p.Favorite)) {
      return false
    }
    if (!term) {
      return true
    }
    const fields = [p.Name, p.DNSName, p.IPv4, p.IPv6, p.Owner || '', p.OwnerName || '', p.OS || '', p.Location || '',
      (p.Tags || []).join(' '), (p.Routes || []).join(' ')]
    return fields.join(' ').toLowerCase().includes(term)
  })
}

interface PeerSection {
  title: string
  key: string
  rank: number
  members: Peer[]
}

export interface DeviceRow {
  peer: Peer
  heading: string
}

// A system menu can outlive the rendered row. Recheck the captured
// identity and addresses against the parent page at the moment of use.
export function currentMenuPeer(opened: string, active: string, p: Peer, peers: Peer[]): boolean {
  if (!opened || opened !== active || !p.ID) {
    return false
  }
  const same = peers.filter((peer: Peer) => peer.ID === p.ID)
  if (same.length !== 1) {
    return false
  }
  const live = same[0]
  return p.IPv4 === live.IPv4 && p.IPv6 === live.IPv6 && p.DNSName === live.DNSName &&
    p.Favorite === live.Favorite && p.Online === live.Online && p.Expired === live.Expired
}

function sectionFor(p: Peer): PeerSection {
  if (p.Favorite) {
    return { rank: 0, key: 'pins', title: '收藏的设备', members: [] }
  }
  if (p.Tags?.length) {
    return { rank: 3, key: 'tags', title: '带标签的设备', members: [] }
  }
  if (p.Mine) {
    return { rank: 1, key: 'own', title: '我的其他设备', members: [] }
  }
  if (p.Owner || p.OwnerName) {
    return { rank: 2, key: 'user/' + (p.Owner || p.OwnerName),
      title: p.OwnerName || p.Owner || '', members: [] }
  }
  return { rank: 4, key: 'other', title: '其他设备', members: [] }
}

// Keep the original pin and online order within each section. Use the
// account login for grouping so two identical display names stay separate.
export function deviceRows(peers: Peer[], limit: number): DeviceRow[] {
  const sections = new Map<string, PeerSection>()
  const ordered: PeerSection[] = []
  for (let p of peers) {
    const item = sectionFor(p)
    let section = sections.get(item.key)
    if (!section) {
      section = item
      sections.set(item.key, item)
      ordered.push(item)
    }
    section.members.push(p)
  }
  ordered.sort((a: PeerSection, b: PeerSection) =>
    a.rank - b.rank || a.title.localeCompare(b.title) || a.key.localeCompare(b.key))
  const out: DeviceRow[] = []
  for (let group of ordered) {
    for (let peer of group.members) {
      if (out.length >= limit) {
        return out
      }
      out.push({ peer: peer, heading: peer === group.members[0] ? group.title + '  ·  ' + group.members.length : '' })
    }
  }
  return out
}

export function pathLabel(path: string, region: string): string {
  if (path === 'direct') {
    return '直连'
  } else if (path === 'peer-relay') {
    return '对等节点中继'
  } else if (path === 'derp') {
    return 'DERP 中继' + (region ? ' · ' + region : '')
  }
  return '暂无路径信息'
}

export interface PingBar {
  index: number
  height: number
  label: string
  path: string
  pending: boolean
  timeout: boolean
}

// A zero-millisecond response is possible on a local network. Reserve a
// separate, shorter baseline for probes that have not run yet.
export function pingBars(ping: PingState): PingBar[] {
  const times = (ping.Times || []).slice(0, 10)
  const max = times.reduce((m: number, t: number) => Number.isFinite(t) ? Math.max(m, t) : m, 1)
  const out: PingBar[] = []
  for (let i = 0; i < 10; i++) {
    const pending = i >= times.length
    const timeout = !pending && (!Number.isFinite(times[i]) || times[i] < 0)
    const hop = ping.Paths?.[i]
    const path = pending || timeout ? '' : hop?.Path || ''
    const value = pending ? (ping.Running ? '等待中' : '未测试') : timeout ? '超时' :
      times[i].toFixed(1) + ' ms' + (path ? '  ·  ' + pathLabel(path, hop?.Region || '') : '')
    out.push({ index: i, pending: pending, timeout: timeout, path: path, label: '第 ' + (i + 1) + ' 次  ·  ' + value,
      height: pending ? 3 : timeout ? 8 : 6 + Math.round(46 * times[i] / max) })
  }
  return out
}

export function pingLabel(ping: PingState): string {
  const times = (ping.Times || []).slice(0, 10)
  const good = times.filter((t: number) => Number.isFinite(t) && t >= 0)
  const mean = good.length ? (good.reduce((sum: number, t: number) => sum + t, 0) / good.length).toFixed(1) : ''
  return (ping.Running ? '测试中  ' + times.length + '/10' : '已结束') + '  ·  应答 ' + good.length + '/' +
    times.length + (mean ? '  ·  平均 ' + mean + ' ms' : '')
}

export function dateLabel(ms: number): string {
  const d = new Date(ms)
  return d.getFullYear() + '/' + (d.getMonth() + 1) + '/' + d.getDate() + ' ' +
    d.getHours().toString().padStart(2, '0') + ':' + d.getMinutes().toString().padStart(2, '0')
}

export function healthLabel(code: string, includeCode: boolean = true): string {
  switch (code) {
    case 'network-status': return '底层网络不可用，请检查 Wi-Fi 或移动数据'
    case 'login-state':
    case 'node-removed': return '当前节点需要重新登录'
    case 'no-derp-home':
    case 'no-derp-connection':
    case 'derp-timed-out':
    case 'derp-region-error': return '中继服务不可用，部分设备可能无法连接'
    case 'mapresponse-timeout':
    case 'not-in-map-poll': return '与协调服务器的连接中断，设备列表可能已过期'
    case 'tls-connection-failed': return '无法建立 TLS 连接，请检查系统时间与当前网络'
    case 'no-udp4-bind': return '无法使用 IPv4 UDP，直连可能受限'
    case 'exit-node-unavailable':
    case 'exit-node-unresponsive': return '所选出口节点不可用，请切换出口或关闭出口路由'
    case 'warming-up': return '网络正在初始化'
    case 'dns-forward-failing':
    case 'dns-os-config': return 'DNS 配置或查询异常，请检查网络设置'
    case 'update-available':
    case 'security-update-available': return 'Tailscale 核心有可用更新'
    default: return includeCode ? '核心报告异常 · ' + code : '其他核心警告'
  }
}

export function validDeviceName(value: string): boolean {
  return /^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$/.test(value)
}
