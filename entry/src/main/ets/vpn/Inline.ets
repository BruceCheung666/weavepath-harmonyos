import probe from 'librouteprobe.so'
import { fileIo as fs } from '@kit.CoreFileKit'
import { util } from '@kit.ArkTS'
import { server } from './Login'

export interface Inline {
  text: string
  link: boolean
}

export const MAX_MESSAGE_BYTES = 64 * 1024

export function plainContent(value: string): boolean {
  return !!value.trim() && value.length <= MAX_MESSAGE_BYTES &&
    !/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f\u202a-\u202e\u2066-\u2069]/.test(value) &&
    new util.TextEncoder().encodeInto(value).length <= MAX_MESSAGE_BYTES
}

export function webLink(value: string): boolean {
  // Other schemes and mixed text are always handled as text. Never run a
  // received InternetShortcut, interpret extra INI fields or follow links.
  return value.length <= 4096 && !/[\s\u0000-\u001f\\\u007f]/.test(value) &&
    /^https?:\/\/(?:[a-z0-9][a-z0-9.-]*|\[[0-9a-f:]+\])(?::[0-9]{1,5})?(?:[/?#].*)?$/i.test(value)
}

// A compatible .url can still use a host that different browsers interpret
// differently. Only offer external navigation for an unambiguous authority.
export function browserOrigin(value: string): string {
  if (!plainContent(value) || !webLink(value) ||
    /%(?![a-f0-9]{2})|%(?:0[0-9a-f]|1[0-9a-f]|7f)|[\u0080-\u009f\u061c\u200b-\u200f\u2060-\u206f\ufeff]/i.test(value)) {
    return ''
  }
  const parts = /^(https?):\/\/([^/?#]+)/i.exec(value)
  if (!parts) {
    return ''
  }
  const authority = parts[2].toLowerCase()
  if (!server('https://' + authority)) {
    return ''
  }
  if (authority.startsWith('[')) {
    const ip = authority.substring(1, authority.indexOf(']'))
    const sides = ip.split('::')
    if (sides.length > 2 || !/[1-9a-f]/.test(ip)) {
      return ''
    }
    let count = 0
    for (const side of sides) {
      if (!side) {
        continue
      }
      const words = side.split(':')
      if (words.some((word: string) => !/^[a-f0-9]{1,4}$/.test(word))) {
        return ''
      }
      count += words.length
    }
    if (sides.length === 1 ? count !== 8 : count >= 8) {
      return ''
    }
  } else if (/(^|\.)0x[0-9a-f]*(?=:|$)/.test(authority)) {
    return ''
  }
  return parts[1].toLowerCase() + '://' + authority
}

export function inlineCandidate(name: string, size: number): boolean {
  return size > 0 && size <= MAX_MESSAGE_BYTES && /^[a-f0-9]{32}\.(txt|url)$/i.test(name)
}

// Tailscale Android InlineShare.kt uses MD5 of the unwrapped UTF-8 content
// *only* as the filename convention. Never use it for authentication.
export function inlineName(message: Inline): string {
  try {
    const hex = probe.inlineFileID(new util.TextEncoder().encodeInto(message.text))
    if (/^[0-9a-f]{32}$/.test(hex)) {
      return hex + (message.link ? '.url' : '.txt')
    }
  } catch (e) {}
  throw new Error('此设备不支持消息文件名，请改用普通文件')
}

export function encoded(message: Inline): string {
  return message.link ? '[InternetShortcut]\r\nURL=' + message.text + '\r\n' : message.text
}

export function decodeInline(name: string, size: number, raw: string): Inline | undefined {
  if (!inlineCandidate(name, size) || new util.TextEncoder().encodeInto(raw).length !== size) {
    return undefined
  }
  const link = name.toLowerCase().endsWith('.url')
  const parsed = link ? /^\[InternetShortcut\]\r?\nURL=([^\r\n]+)(?:\r?\n)?$/i.exec(raw) : null
  const text = link ? parsed?.[1] || '' : raw
  if (!plainContent(text) || (link && !webLink(text))) {
    return undefined
  }
  const message: Inline = { text: text, link: link }
  return inlineName(message) === name.toLowerCase() ? message : undefined
}

// Only the private, randomly named staging file is passed here.
export async function writeContent(path: string, content: string): Promise<void> {
  const data = new util.TextEncoder().encodeInto(content)
  try {
    const f = await fs.open(path, fs.OpenMode.CREATE | fs.OpenMode.WRITE_ONLY | fs.OpenMode.TRUNC | fs.OpenMode.NOFOLLOW)
    try {
      const n = await fs.write(f.fd, data.buffer, { length: data.length })
      if (n !== data.length || (await fs.stat(f.fd)).size !== data.length) {
        throw new Error('写入未完成')
      }
    } finally {
      await fs.close(f)
    }
  } catch (e) {
    throw new Error('无法写入临时文件')
  }
}

export async function previewContent(path: string, name: string, size: number): Promise<Inline | undefined> {
  if (!inlineCandidate(name, size)) {
    return undefined
  }
  try {
    return decodeInline(name, size, await fs.readText(path, { length: size }))
  } catch (e) {
    return undefined
  }
}
