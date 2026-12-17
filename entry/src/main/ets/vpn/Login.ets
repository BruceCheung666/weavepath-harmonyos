import type { AccountRequest } from './Session'

export interface Login {
  Public: string
  Control: string
  WithKey: boolean
  Reauth?: boolean
  Expires?: number
}

export function firstParty(control: string): boolean {
  return !control || control === 'https://login.tailscale.com' || control === 'https://controlplane.tailscale.com'
}

// Only navigate to first-party pages. Ownership is a hint for the help
// text. The browser session and permissions are checked by the console.
export function accountPage(control: string, target: string, owner: boolean): string {
  if (!firstParty(control)) {
    return ''
  }
  if (target === 'admin') {
    return 'https://login.tailscale.com/admin'
  }
  if (target === 'general' && owner) {
    return 'https://login.tailscale.com/admin/settings/general'
  }
  return target === 'support' ? 'https://tailscale.com/contact/support?type=accountdeletion' : ''
}

export function browserReady(state: string, login: Login | undefined, now: number): boolean {
  const expiry = login?.Expires || 0
  return (state === 'NeedsLogin' || (state === 'Running' && login?.Reauth === true)) &&
    Number.isSafeInteger(expiry) && expiry > now && expiry <= now + 600000
}

interface LoginMetadata extends AccountRequest {
  Public: string
}

interface BrowserLogin {
  Session: string
  Control: string
  URL: string
}

// Go validates the hostname/IP and origin again when consuming the request.
export function server(input: string): string {
  const origin = input.trim().toLowerCase().replace(/\/$/, '')
  if (origin.length > 300 || !origin.startsWith('https://')) {
    return ''
  }
  const parts = /^https:\/\/(\[[0-9a-f:.]+\]|[a-z0-9.-]+)(?::([1-9][0-9]{0,4}))?$/.exec(origin)
  if (!parts || (parts[2] && Number(parts[2]) > 65535)) {
    return ''
  }
  const host = parts[1]
  if (host.startsWith('[')) {
    return host.includes(':') && host !== '[::]' ? origin : ''
  }
  if (host.length > 253 || host.split('.').some((s: string) => !s || s.length > 63 ||
    s.startsWith('-') || s.endsWith('-'))) {
    return ''
  }
  const labels = host.split('.')
  const last = labels[labels.length - 1]
  if (/^[0-9]+$/.test(last) && (labels.length !== 4 || labels.some((p: string) =>
    !/^(0|[1-9][0-9]{0,2})$/.test(p) || Number(p) > 255) || host === '0.0.0.0')) {
    return ''
  }
  return origin
}

export function loginRequest(req: AccountRequest, control: string, publicKey: string, secret: string,
  seal: (metadata: string, key: string) => string): AccountRequest {
  if (req.Action !== 'add' || req.ID || (control && server(control) !== control)) {
    throw new Error('无效的登录请求')
  }
  const result: AccountRequest = { Session: req.Session, Serial: req.Serial, From: req.From,
    Action: 'add', ID: '', Control: control }
  if (secret) {
    if (!publicKey || !/^[!-~]{1,2048}$/.test(secret)) {
      throw new Error('请检查密钥格式')
    }
    const meta: LoginMetadata = { Public: publicKey, Session: req.Session, Serial: req.Serial,
      From: req.From, Action: 'add', ID: '', Control: control }
    result.Sealed = seal(JSON.stringify(meta), secret)
    if (!result.Sealed || !/^[a-zA-Z0-9_-]{64,4096}$/.test(result.Sealed)) {
      throw new Error('密钥加密失败')
    }
  }
  return result
}

export function allowedLink(link: string, control: string): boolean {
  if (link.length > 4096 || /[\u0000-\u0020\\]/.test(link)) {
    return false
  }
  if (!firstParty(control)) {
    return server(control) === control && link.startsWith(control + '/')
  }
  return link.startsWith('https://login.tailscale.com/') || link.startsWith('https://controlplane.tailscale.com/')
}

export function browserLink(encrypted: string, session: string, control: string, open: (data: string) => string): string {
  if (!session || !/^[a-zA-Z0-9_-]{32,6000}$/.test(encrypted)) {
    return ''
  }
  try {
    const envelope: BrowserLogin = { Session: session, Control: control, URL: encrypted }
    const link = open(JSON.stringify(envelope))
    return allowedLink(link, control) ? link : ''
  } catch (e) {
    return ''
  }
}

// ArkUI QRCode truncates long input. Never display a partial login URL.
export function fitsQR(link: string): boolean {
  return /^[!-~]{1,512}$/.test(link)
}

// Like Android, take the code from the canonical first-party login URL.
// Never display a query, fragment or path issued by a different provider.
export function deviceCode(link: string, control: string): string {
  if (!firstParty(control)) {
    return ''
  }
  const result = /^https:\/\/login\.tailscale\.com\/a\/([a-zA-Z0-9]{5,64})$/.exec(link)
  return result ? result[1] : ''
}
