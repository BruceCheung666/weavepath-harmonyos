import { deviceInfo } from '@kit.BasicServicesKit'
import type { unifiedDataChannel, uniformDataStruct } from '@kit.ArkData'
import { BUNDLE_NAME } from 'BuildProfile'

export interface AppPolicy {
  Mode: string
  Bundles: string[]
}

export function allApps(): AppPolicy {
  return { Mode: 'all', Bundles: [] }
}

export interface BundleEdit {
  list: string[]
  error: string
}

// Paste and drop only edit the visible draft. Never install a partial list:
// a missing entry in either mode changes which traffic bypasses the VPN.
export function appendBundles(draft: AppPolicy, names: string[]): BundleEdit {
  const next: AppPolicy = { Mode: draft.Mode, Bundles: draft.Bundles.concat(names) }
  const error = !names.length ? '请添加应用包名' : policyIssue(next)
  return { list: error ? draft.Bundles : next.Bundles, error: error }
}

export function pasteBundles(draft: AppPolicy, input: string): BundleEdit {
  return appendBundles(draft, input.trim().split(/[\s,，、;；]+/).filter((s: string) => s.length > 0))
}

export function droppedBundles(draft: AppPolicy, records: unifiedDataChannel.UnifiedRecord[]): BundleEdit {
  const bad: BundleEdit = { list: draft.Bundles, error: '无法读取应用图标，请输入鸿蒙包名' }
  if (!records.length || records.length > bundleLimit(draft.Mode)) {
    return bad
  }
  const names: string[] = []
  try {
    for (let record of records) {
      if (record.getType() !== 'openharmony.app-item') {
        return bad
      }
      // UDMF offers both the typed record and UnifiedRecord(type,value).
      let name = (record as unifiedDataChannel.SystemDefinedAppItem).bundleName
      if (!name) {
        const item = record.getValue() as uniformDataStruct.OpenHarmonyAppItem
        if (item?.uniformDataType !== 'openharmony.app-item') {
          return bad
        }
        name = item.bundleName
      }
      names.push(name)
    }
  } catch (e) {
    return bad
  }
  return appendBundles(draft, names)
}

export function bundleLimit(mode: string): number {
  // Keep this client in the allowlist so its own DNS and connectivity
  // checks continue to exercise the tunnel, even when no other app matches.
  return (deviceInfo.sdkApiVersion >= 23 ? 256 : 64) - (mode === 'include' ? 1 : 0)
}

export function policyIssue(rule: AppPolicy): string {
  if (!rule || !Array.isArray(rule.Bundles) ||
    !['all', 'exclude', 'include'].includes(rule.Mode)) {
    return '应用分流配置无法读取，请在网络页重新设置'
  }
  if (rule.Mode === 'all') {
    return rule.Bundles.length ? '全部应用模式下不能指定应用' : ''
  }
  if (!rule.Bundles.length) {
    return '至少添加一个应用，或选择全部应用'
  }
  if (rule.Bundles.length > bundleLimit(rule.Mode)) {
    return '当前系统最多可选 ' + bundleLimit(rule.Mode) + ' 个应用'
  }
  const seen = new Set<string>()
  for (let name of rule.Bundles) {
    if (typeof name !== 'string' || name.length > 128 ||
      !/^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+$/.test(name)) {
      return '请填写有效的鸿蒙应用包名'
    }
    if (name === BUNDLE_NAME) {
      return '本应用始终保留在 VPN 中'
    }
    if (seen.has(name)) {
      return '该应用已在名单里'
    }
    seen.add(name)
  }
  return ''
}

export function policyLabel(rule: AppPolicy): string {
  if (rule.Mode === 'include') {
    return '仅所选 ' + rule.Bundles.length + ' 个应用与本应用'
  }
  if (rule.Mode === 'exclude') {
    return '已排除 ' + rule.Bundles.length + ' 个应用'
  }
  if (rule.Mode === 'all') {
    return '全部应用'
  }
  return '需重新设置'
}

export function samePolicy(a: AppPolicy, b: AppPolicy): boolean {
  return a.Mode === b.Mode && a.Bundles.slice().sort().join(',') === b.Bundles.slice().sort().join(',')
}
