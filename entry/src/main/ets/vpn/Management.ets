import type { Options } from './Session'
import { AppPolicy, policyIssue } from './AppPolicy'

export interface Management {
  Active?: boolean
  Invalid?: boolean
  Revision?: string
  Organization?: string
  Caption?: string
  Support?: string
  Control?: string
  Hostname?: string
  Tailnet?: string
  ExitNode?: string
  ForceEnabled?: boolean
  HasKey?: boolean
  Hardware?: boolean
  Posture?: boolean
  HideIntro?: boolean
  AutoLogin?: boolean
  DNS?: boolean
  Routes?: boolean
  Incoming?: boolean
  LAN?: boolean
  HidePicker?: boolean
  HideHosting?: boolean
  HideLock?: boolean
  HideTests?: boolean
  Include?: string[]
  Exclude?: string[]
  NoticeMS?: number
}

// Both processes obtain the same allowlisted public view from the native
// reader. No file path or private enrollment key crosses the ArkTS bridge.
export function management(read: () => string): Management {
  try {
    const value = JSON.parse(read()) as Management
    if (value.Invalid || (value.Active && (!value.Revision || !/^[0-9a-f]{64}$/.test(value.Revision)))) {
      return { Invalid: true }
    }
    if (!value.Active) {
      return {}
    }
    const rule = fixedApps(value)
    if ((value.Include?.length && value.Exclude?.length) || (rule && policyIssue(rule))) {
      return { Invalid: true }
    }
    return value
  } catch (e) {
    return { Invalid: true }
  }
}

export function fixedApps(m: Management): AppPolicy | undefined {
  if (m.Include?.length) {
    return { Mode: 'include', Bundles: m.Include.slice() }
  }
  if (m.Exclude?.length) {
    return { Mode: 'exclude', Bundles: m.Exclude.slice() }
  }
  return undefined
}

export function effectiveOptions(m: Management, user: Options): Options {
  return { AcceptDNS: m.DNS ?? user.AcceptDNS, AcceptRoutes: m.Routes ?? user.AcceptRoutes }
}

export function changedOptions(m: Management, user: Options, dns: boolean, routes: boolean): Options {
  return { AcceptDNS: typeof m.DNS === 'boolean' ? user.AcceptDNS : dns,
    AcceptRoutes: typeof m.Routes === 'boolean' ? user.AcceptRoutes : routes }
}

export function managedControls(m: Management): string {
  const labels: string[] = []
  if (m.Control || m.HasKey || m.Tailnet) { labels.push('登录') }
  if (m.Hardware) { labels.push('设备认证') }
  if (typeof m.Posture === 'boolean') { labels.push('设备状态检查') }
  if (m.Hostname) { labels.push('设备名称') }
  if (typeof m.DNS === 'boolean') { labels.push('DNS') }
  if (typeof m.Routes === 'boolean') { labels.push('子网路由') }
  if (typeof m.Incoming === 'boolean') { labels.push('入站连接') }
  if (m.ExitNode || m.HideHosting || m.HidePicker || typeof m.LAN === 'boolean') { labels.push('出口节点') }
  if (m.Include?.length || m.Exclude?.length) { labels.push('应用分流') }
  if (m.ForceEnabled || m.AutoLogin) { labels.push('启动与连接') }
  if (m.HideLock) { labels.push('Tailnet Lock') }
  return labels.join('、')
}
