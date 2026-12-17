import { fileIo as fs, fileUri, picker } from '@kit.CoreFileKit'
import { common } from '@kit.AbilityKit'
import { util } from '@kit.ArkTS'
import { BUNDLE_NAME, DEBUG } from 'BuildProfile'
import type { Peer } from './Client'
import { encoded, Inline, inlineName, plainContent, webLink, writeContent } from './Inline'

export const MAX_BATCH = 20

export interface Document {
  Name: string
  Size: number
}

export interface Selection extends Document {
  uri: string
  message?: Inline
  highlightSource?: string
}

export interface SharedItem {
  uri?: string
  content?: string
  utd: string
}

// AppStorage is process memory, not PersistentStorage. The only accepted
// payloads are a batch of files or a single explicitly displayed message.
export function sharePayload(records: SharedItem[]): string {
  if (records.length === 1 && !records[0].uri && records[0].content &&
    ['general.plain-text', 'general.text', 'general.hyperlink'].includes(records[0].utd)) {
    const value = records[0].content || ''
    return plainContent(value) ? JSON.stringify(value) : '[]'
  }
  if (!records.length || records.length > MAX_BATCH || records.some((r: SharedItem) => !r.uri || !documentUri(r.uri))) {
    return '[]'
  }
  return JSON.stringify(records.map((r: SharedItem) => r.uri))
}

export function inlineItem(text: string): Selection {
  if (!plainContent(text)) {
    throw new Error('文字为空、过长或包含控制字符')
  }
  const message: Inline = { text: text, link: webLink(text) }
  return { Name: inlineName(message), Size: new util.TextEncoder().encodeInto(encoded(message)).length,
    uri: '', message: message }
}

// A browser can append a text-fragment URL to a quoted selection. Only
// interpret the final line of incoming shares. Do not edit user-composed
// messages. Retain the exact original in memory for an explicit opt-in.
export function sharedText(value: string, includeSource: boolean = false): Selection {
  if (!plainContent(value)) {
    throw new Error('无效的分享内容')
  }
  const split = value.trimEnd().lastIndexOf('\n')
  if (split <= 0) {
    return inlineItem(value)
  }
  const source = value.substring(split + 1).trim()
  const fragment = '#:~:text='
  const marker = source.indexOf(fragment)
  const quote = value.substring(0, split).trimEnd()
  if (marker < 0 || source.indexOf('#') !== marker || marker + fragment.length === source.length ||
    !webLink(source) || quote.length <= 2 ||
    !quote.startsWith('"') || !quote.endsWith('"')) {
    return inlineItem(value)
  }
  const snippet = quote.substring(1, quote.length - 1)
  if (!plainContent(snippet)) {
    return inlineItem(value)
  }
  const item = inlineItem(includeSource ? value : snippet)
  item.highlightSource = value
  return item
}

export interface Progress extends Document {
  Action: string
  Serial: number
  Token: string
  ID: string
  Bytes: number
  Finished: boolean
  Error: string
}

interface DownloadName {
  Name: string
  Copy: string
}

export interface DropState {
  Recent?: string[]
  Automatic?: boolean
  Saving?: boolean
  SaveError?: string
  Saved?: string[]
  Renamed?: DownloadName[]
  Enabled: boolean
  Inbox?: Document[]
  Unread?: string[]
  InboxRevision?: string
  Job?: Progress
  Error: string
  Receiving: number
  ReceivedBytes?: number
  ReceivingSize?: number
}

export function inboxItems(files: DropState, unreadOnly: boolean): Document[] {
  const items = files.Inbox || []
  if (!unreadOnly) {
    return items
  }
  const unread = new Set<string>(files.Unread || [])
  return items.filter((item: Document) => unread.has(item.Name))
}

// A successful copy / browser handoff may return after a new delivery.
// Never acknowledge a changed list, a replacement or another profile.
export function canAcknowledge(files: DropState, item: Document, revision: string): boolean {
  return !!revision && files.InboxRevision === revision && files.Unread?.includes(item.Name) === true &&
    files.Inbox?.some((f: Document) => f.Name === item.Name && f.Size === item.Size) === true
}

export function downloadCaption(files: DropState, name: string): string {
  const copy = files.Renamed?.find((item: DownloadName) => item.Name === name)?.Copy
  return copy && allowedName(copy) ? '副本已保存为 ' + copy : '副本已保存到下载目录'
}

export function recipients(peers: Peer[], recent: string[], search: string): Peer[] {
  const term = search.trim().toLowerCase()
  const usable = peers.filter((p: Peer) => (p.CanSend === true || p.OfflineTarget === true) &&
    (p.Name + ' ' + p.IPv4 + ' ' + p.IPv6 + ' ' + (p.DNSName || '')).toLowerCase().includes(term))
  return usable.sort((a: Peer, b: Peer) => {
    const x = recent.indexOf(a.ID)
    const y = recent.indexOf(b.ID)
    return (x < 0 ? recent.length : x) - (y < 0 ? recent.length : y) ||
      (a.CanSend === true ? 0 : 1) - (b.CanSend === true ? 0 : 1) || a.Name.localeCompare(b.Name)
  })
}

const DOWNLOAD_DIR = '/storage/Users/currentUser/Download/' + BUNDLE_NAME

// This is the application-owned Downloads subdirectory granted by the
// system picker. Only a yes/no setting crosses the process boundary.
export async function enableDownloads(context: common.UIAbilityContext): Promise<boolean> {
  const options = new picker.DocumentSaveOptions()
  options.pickerMode = picker.DocumentPickerMode.DOWNLOAD
  const saved = await new picker.DocumentViewPicker(context).save(options)
  return saved.length === 1 && new fileUri.FileUri(saved[0]).path.replace(/\/$/, '') === DOWNLOAD_DIR
}

// Only open the public folder. Never send a sandbox URI, a received file
// name, or data from an inbound Want to another application.
export async function openDownloads(context: common.UIAbilityContext): Promise<boolean> {
  try {
    await context.openLink('filemanager://openDirectory', { parameters: { fileUri: 'file://docs' + DOWNLOAD_DIR } })
    return true
  } catch (e) {
    return false
  }
}

// Accept document URIs only. Reject this application's sandbox, absolute
// paths, opaque schemes and unusual authorities on the exported ability.
export function documentUri(uri: string): boolean {
  if (!uri || uri.length > 8192 || !/^file:\/\/[A-Za-z][A-Za-z0-9_.-]*\/.+/.test(uri)) {
    return false
  }
  const slash = uri.indexOf('/', 7)
  const authority = uri.substring(7, slash).toLowerCase()
  if (authority === BUNDLE_NAME.toLowerCase() || authority === 'localhost' || authority.endsWith('.') ||
    authority.includes('..') || /[\u0000-\u001f\\\u007f]/.test(uri)) {
    return false
  }
  // A URI grant is for a single document. Do not let parsing or a second
  // decoding pass turn its path into a different file or a directory.
  const path = uri.substring(slash + 1).split(/[?#]/)[0]
  if (!path || path.endsWith('/') || /%(?:2f|5c)/i.test(path)) {
    return false
  }
  try {
    const decoded = decodeURIComponent(path)
    return !/[\u0000-\u001f\\\u007f-\u009f\u202a-\u202e\u2066-\u2069]/.test(decoded) &&
      !/(^|\/)\.{1,2}(\/|$)/.test(decoded) && !/%(?:2e|2f|5c|00|25)/i.test(decoded)
  } catch (e) {
    return false
  }
}

export function allowedName(name: string): boolean {
  return !!name && name.trim() === name && name !== '.' && name !== '..' &&
    !/[\u0000-\u001f\u007f\u202a-\u202e\u2066-\u2069/\\:*"<>|]/.test(name) &&
    !name.endsWith('.partial') && !name.endsWith('.deleted') &&
    new util.TextEncoder().encodeInto(name).length <= 255
}

export function fileSize(size: number): string {
  if (size >= 1073741824) {
    return (size / 1073741824).toFixed(2) + ' GiB'
  }
  if (size >= 1048576) {
    return (size / 1048576).toFixed(1) + ' MiB'
  }
  if (size >= 1024) {
    return (size / 1024).toFixed(1) + ' KiB'
  }
  return size + ' B'
}

export function incomingLabel(state: DropState): string {
  const received = state.ReceivedBytes || 0
  const total = state.ReceivingSize || 0
  const progress = total > 0 && total >= received ? fileSize(received) + ' / ' + fileSize(total) :
    (received > 0 ? '已接收 ' + fileSize(received) : '')
  return '正在接收 ' + state.Receiving + ' 个文件' + (progress ? '  ·  ' + progress : '…')
}

export function newToken(): string {
  return util.generateRandomUUID(true).replace(/-/g, '').toLowerCase()
}

export function transferPath(dir: string, session: string, token: string, send: boolean, lab: boolean = false): string {
  if (!/^[a-zA-Z0-9_-]{1,80}$/.test(session) || !/^[0-9a-f]{32}$/.test(token)) {
    throw new Error('无效的传输任务')
  }
  const relative = '/file-transfer/' + session
  const leaf = (send ? '/send-' : '/save-') + token
  if (lab) {
    // A disposable network must never fall back to the user's node. Only
    // accept the one temporary directory containing this random session.
    if (DEBUG) {
      try {
        const matches = fs.listFileSync(dir).filter((name: string) =>
          /^usb-lab-[0-9]{1,10}$/.test(name) && fs.accessSync(dir + '/' + name + relative))
        if (matches.length === 1) {
          return dir + '/' + matches[0] + relative + leaf
        }
      } catch (e) {}
    }
    throw new Error('找不到独立测试目录')
  }
  return dir + '/node' + relative + leaf
}

export async function discard(path: string): Promise<void> {
  try {
    await fs.unlink(path)
  } catch (e) {}
}

async function inspect(uri: string): Promise<Selection> {
  try {
    if (!documentUri(uri)) {
      throw new Error('请使用系统文件选择器')
    }
    const name = new fileUri.FileUri(uri).name
    if (!allowedName(name)) {
      throw new Error('请改用可传输的文件名')
    }
    const file = await fs.open(uri, fs.OpenMode.READ_ONLY)
    try {
      const meta = await fs.stat(file.fd)
      if (!meta.isFile() || !Number.isSafeInteger(meta.size) || meta.size < 0) {
        throw new Error('无法读取文件大小')
      }
      return { Name: name, Size: meta.size, uri: uri }
    } finally {
      await fs.close(file)
    }
  } catch (e) {
    throw new Error('无法读取所选文件，请检查访问权限')
  }
}

export async function choose(ctx: common.UIAbilityContext, shared: string): Promise<Selection[]> {
  let uris: string[]
  if (shared) {
    if (shared.startsWith('"')) {
      return [sharedText(JSON.parse(shared) as string)]
    }
    uris = JSON.parse(shared) as string[]
  } else {
    const options = new picker.DocumentSelectOptions()
    options.maxSelectNumber = MAX_BATCH
    uris = await new picker.DocumentViewPicker(ctx).select(options)
  }
  if (!Array.isArray(uris) || uris.length > MAX_BATCH) {
    throw new Error('文件数量超出限制')
  }
  const result: Selection[] = []
  for (let uri of uris) {
    result.push(await inspect(uri))
  }
  return result
}

// Do not stream a picked URI into the VPN process. Copy a single file at
// a time via platform FDs, checking sizes and closing both on every exit.
async function copyExact(src: string, dest: string, size: number): Promise<void> {
  try {
    const input = await fs.open(src, fs.OpenMode.READ_ONLY)
    try {
      const meta = await fs.stat(input.fd)
      if (!meta.isFile() || meta.size !== size) {
        throw new Error('文件内容已变化')
      }
      const out = await fs.open(dest, fs.OpenMode.WRITE_ONLY | fs.OpenMode.CREATE | fs.OpenMode.TRUNC)
      try {
        if (size > 0) {
          await fs.copyFile(input.fd, out.fd)
        }
        if ((await fs.stat(out.fd)).size !== size) {
          throw new Error('复制未完成')
        }
      } finally {
        await fs.close(out)
      }
    } finally {
      await fs.close(input)
    }
  } catch (e) {
    throw new Error('复制失败，请检查可用空间与文件权限')
  }
}

export async function prepareUpload(item: Selection, path: string): Promise<void> {
  if (item.message && !item.uri) {
    const checked = inlineItem(item.message.text)
    if (item.Name !== checked.Name || item.Size !== checked.Size || item.message.link !== checked.message?.link) {
      throw new Error('文字内容已变化')
    }
    await writeContent(path, encoded(item.message))
    return
  }
  if (!documentUri(item.uri) || !allowedName(item.Name)) {
    throw new Error('无法访问文件')
  }
  await copyExact(item.uri, path, item.Size)
}

export async function saveDocument(ctx: common.UIAbilityContext, item: Document, path: string,
  current: () => boolean): Promise<boolean> {
  if (!allowedName(item.Name)) {
    throw new Error('文件名不可用')
  }
  const options = new picker.DocumentSaveOptions()
  options.newFileNames = [item.Name]
  const locations = await new picker.DocumentViewPicker(ctx).save(options)
  if (!locations.length || !current()) {
    return false
  }
  const dest = locations[0]
  if (!documentUri(dest)) {
    throw new Error('请选择文档目录')
  }
  await copyExact(path, dest, item.Size)
  return true
}
