import { reminderAgentManager as reminders } from '@kit.BackgroundTasksKit'
import { notificationManager as notifications } from '@kit.NotificationKit'
import { wantAgent, Want, WantAgent } from '@kit.AbilityKit'
import type { BusinessError } from '@kit.BasicServicesKit'
import { Alerts, APP, loadAlerts, loadExpiry, saveExpiry } from './Session'
import type { Snapshot } from './Client'
import type { Document } from './FileTransfers'

const STATUS = 401
const FILES = 402
const EXPIRY = 403
const HEALTH = 404
const OPEN_DEVICES = 405
const OPEN_EXIT = 406
const REVIEW_DISCONNECT = 407
const ATTENTION = 408
const DAY = 24 * 60 * 60 * 1000
const KEY_MESSAGE = '本机的设备密钥将在 24 小时内到期，请打开应用检查登录状态。'

export function statusText(s: Snapshot): string {
  if (s.Offline || s.State === 'WaitingForNetwork') {
    return '连接已暂停，正在等待网络'
  }
  if (s.State === 'NeedsMachineAuth') {
    return '此设备正在等待管理员批准'
  }
  if (s.State !== 'Running' || !s.Attached) {
    return ''
  }
  if (s.Exit?.ID && (!s.ExitActive || !s.Exit.Offered || !s.Exit.Online)) {
    return '出口节点不可用，外部流量可能受阻'
  }
  if (s.ExitActive) {
    return s.Exit?.Online ? '已连接，正在使用出口节点' : '出口节点离线，外部流量可能受阻'
  }
  if (s.ExitHost?.Active) {
    return '已连接，正在提供出口服务'
  }
  return '已连接到专用网络'
}

async function dismiss(id: number): Promise<void> {
  try {
    await notifications.cancel(id)
  } catch (e) {}
}

async function destination(id: number, section: string): Promise<WantAgent> {
  const want: Want = { bundleName: APP, abilityName: 'EntryAbility', parameters: { weavePage: section } }
  try {
    return await wantAgent.getWantAgent({
      wants: [want], actionType: wantAgent.OperationType.START_ABILITY, requestCode: id,
      actionFlags: [wantAgent.WantAgentFlags.UPDATE_PRESENT_FLAG, wantAgent.WantAgentFlags.CONSTANT_FLAG]
    })
  } catch (e) {
    throw new Error('暂时无法创建通知入口')
  }
}

// All notification text is static. No address, device, account, file name,
// server or auth link is sent to NotificationKit or to another device.
async function post(id: number, title: string, body: string, section: string, canStop: boolean = false): Promise<boolean> {
  try {
    const item: notifications.NotificationRequest = {
      id: id, wantAgent: await destination(id, section), notificationSlotType: notifications.SlotType.SERVICE_INFORMATION,
      content: { notificationContentType: notifications.ContentType.NOTIFICATION_CONTENT_BASIC_TEXT,
        normal: { title: title, text: body } },
      distributedOption: { isDistributed: false }, isAlertOnce: id === STATUS, tapDismissed: id !== STATUS
    }
    if (id === STATUS) {
      // Buttons only navigate. Never let a lock screen action change routes.
      try {
        // Phones allow two buttons. The body itself opens the device list
        // when the first button is reserved for reviewing disconnection.
        item.actionButtons = [
          { title: canStop ? '断开…' : '设备', wantAgent: canStop ?
            await destination(REVIEW_DISCONNECT, 'reviewDisconnect') : await destination(OPEN_DEVICES, 'devices') },
          { title: '出口节点', wantAgent: await destination(OPEN_EXIT, 'exit') }
        ]
        await notifications.publish(item)
        return true
      } catch (e) {
        item.actionButtons = undefined
      }
    }
    await notifications.publish(item)
    return true
  } catch (e) {
    return false
  }
}

async function removeExpiry(dir: string): Promise<void> {
  await dismiss(EXPIRY)
  // Do not cancel unrelated reminders, even when several features use
  // ReminderAgent. This also finds jobs left by an interrupted app update.
  try {
    const pending = await reminders.getAllValidReminders()
    for (const item of pending) {
      if (item.reminderReq.notificationId === EXPIRY) {
        await reminders.cancelReminder(item.reminderId)
      }
    }
  } catch (e) {
    if (loadExpiry(dir).mode === 'scheduled') {
      throw new Error('无法更新系统到期提醒')
    }
  }
  if (loadExpiry(dir).time) {
    saveExpiry(dir, { time: 0, mode: '' })
  }
}

// A failed start may happen before the extension even has a Client.
// Unlike the connection status item this one survives extension shutdown.
export async function startFailure(dir: string): Promise<boolean> {
  if (!loadAlerts(dir).status) {
    return false
  }
  return post(ATTENTION, 'VPN 未能连接', '请打开应用检查连接状态并重试。', 'devices')
}

export async function disableAlert(dir: string, kind: string): Promise<void> {
  if (kind === 'status') {
    await dismiss(ATTENTION)
    await dismiss(STATUS)
  } else if (kind === 'health') {
    await dismiss(HEALTH)
  } else if (kind === 'files') {
    await dismiss(FILES)
  } else if (kind === 'expiry') {
    await removeExpiry(dir)
  }
}

async function syncExpiry(dir: string, expiry: number, now: number, lead: number): Promise<void> {
  const saved = loadExpiry(dir)
  if (!lead || !expiry || expiry <= now || !Number.isSafeInteger(expiry)) {
    if (saved.time) {
      await removeExpiry(dir)
    }
    return
  }
  const current = saved.time === expiry && (saved.window ?? DAY) === lead
  if (!current) {
    await removeExpiry(dir)
  } else if (saved.mode === 'sent') {
    return
  } else if (saved.mode === 'scheduled') {
    // After its trigger time a missing timer may have already fired.
    // Before then, repair a removed job after a reboot or OS cleanup.
    if (expiry - now <= lead) {
      return
    }
    try {
      const pending = await reminders.getAllValidReminders()
      if (pending.some((item: reminders.ReminderInfo) => item.reminderReq.notificationId === EXPIRY)) {
        return
      }
    } catch (e) {
      // Query failure does not establish the old job is gone.
      return
    }
  }
  if (!loadAlerts(dir).expiry) {
    return
  }
  const message = lead === DAY ? KEY_MESSAGE : '本机的设备密钥即将到期，请打开应用检查登录状态。'
  if (expiry - now <= lead) {
    const delivered = await post(EXPIRY, '设备密钥即将到期', message, 'devices')
    saveExpiry(dir, { time: expiry, window: lead, mode: delivered ? 'sent' : 'connected' })
    return
  }
  const timer: reminders.ReminderRequestTimer = {
    reminderType: reminders.ReminderType.REMINDER_TYPE_TIMER,
    triggerTimeInSeconds: Math.ceil((expiry - now - lead) / 1000), notificationId: EXPIRY,
    title: '设备密钥即将到期', content: message, ringDuration: 0, snoozeTimes: 0,
    tapDismissed: true, wantAgent: { pkgName: APP, abilityName: 'EntryAbility' }
  }
  try {
    await reminders.publishReminder(timer)
  } catch (e) {
    // Some devices restrict delegated reminders. In that case notify only
    // when the VPN is running within the configured window.
    saveExpiry(dir, { time: expiry, window: lead, mode: 'connected', quota: (e as BusinessError).code === 1700002 })
    return
  }
  saveExpiry(dir, { time: expiry, window: lead, mode: 'scheduled' })
  if (!loadAlerts(dir).expiry) {
    await removeExpiry(dir)
  }
}

// Serialize slow system operations outside the TUN loop, coalescing updates.
// On profile transitions invalidate old inbox/expiry even if a newer frame
// arrives while NotificationKit is still processing an earlier one.
export class AlertCenter {
  private dir: string
  private lead: number
  private pending?: Snapshot
  private worker?: Promise<void>
  private clearProfile: boolean = false
  private session: string = ''
  private status: string = ''
  private terminal: boolean = false
  private lab: boolean = false
  private loginAfter: number = 0
  private attention: boolean = false
  private inbox?: Set<string>
  private checkedExpiry: number = -1
  private expiryCheck: number = 0
  private settings?: Alerts
  private checkSettings: number = 0
  private retryStatus: number = 0
  private healthKey: string = ''
  private healthAfter: number = 0
  private healthVisible: boolean = false

  constructor(dir: string, lead: number = DAY) {
    this.dir = dir
    this.lead = lead
  }

  observe(s: Snapshot): void {
    this.terminal = s.State === 'Failed'
    this.lab = this.lab || !!s.DeviceLab
    if (s.State === 'Switching' || s.State === 'SignedOut' || s.State === 'NeedsLogin') {
      this.clearProfile = true
    }
    this.pending = s
    if (!this.worker) {
      this.worker = this.drain()
    }
  }

  private async drain(): Promise<void> {
    while (this.pending) {
      const s = this.pending
      this.pending = undefined
      try {
        await this.process(s)
      } catch (e) {
        // Notification errors must never unwind the VPN event loop.
        this.checkSettings = 0
      }
    }
    this.worker = undefined
  }

  async stop(): Promise<void> {
    // Do not coalesce a pending failure into an ordinary manual stop.
    if (!this.terminal) {
      this.observe({ State: 'Stopped' })
    }
    await this.worker
  }

  private async checkAttention(s: Snapshot, enabled: boolean, now: number): Promise<void> {
    if (enabled && !this.lab && s.State === 'Failed') {
      this.attention = await startFailure(this.dir)
      return
    }
    // Let the control client finish any automatic login first. No links,
    // server text, profile IDs or raw errors are ever included in this Want.
    if (enabled && !this.lab && !s.Offline && s.State === 'NeedsLogin' &&
      (!!s.Error || (!!s.URL && !s.Login?.WithKey))) {
      if (!this.loginAfter) {
        this.loginAfter = now + 8000
      } else if (now >= this.loginAfter && !this.attention) {
        this.attention = await post(ATTENTION, 'VPN 需要登录', '请打开应用完成登录。', 'devices')
        this.loginAfter = now + 30000
      }
      return
    }
    this.loginAfter = 0
    if (this.attention) {
      this.attention = false
      await dismiss(ATTENTION)
    }
  }

  // Observe for at least three seconds, including one more snapshot.
  // The Go projection suppresses dependent warnings and warm-up noise.
  // Keep codes in this process, never in NotificationKit or a Want.
  private async health(s: Snapshot, enabled: boolean, now: number): Promise<void> {
    const codes = enabled && !s.DeviceLab && s.ExitSession && s.State === 'Running' && s.Attached &&
      !s.Offline ? s.Local?.HealthHigh || [] : []
    const key = codes.length > 0 ? s.ExitSession + '/' + codes.join(',') : ''
    if (this.healthKey !== key || this.clearProfile) {
      if (this.healthVisible) {
        await dismiss(HEALTH)
      }
      this.healthKey = key
      this.healthAfter = now + 3000
      this.healthVisible = false
    }
    if (!key || this.healthVisible || now < this.healthAfter || !loadAlerts(this.dir).health) {
      return
    }
    this.healthVisible = await post(HEALTH, '专用网络需要检查', '请打开设备页查看持续出现的严重异常。', 'devices')
    this.healthAfter = now + 30000
  }

  private async process(s: Snapshot): Promise<void> {
    const now = Date.now()
    const stopped = s.State === 'Stopped' || s.State === 'Failed'
    if (!this.settings || now >= this.checkSettings || stopped) {
      const pref = loadAlerts(this.dir)
      if (!this.settings && pref.status) {
        // A new extension supersedes the previous failed start.
        await dismiss(ATTENTION)
      }
      if (!this.settings && pref.health) {
        // Remove a stale notification after an unclean shutdown.
        await dismiss(HEALTH)
      }
      if (this.settings?.files && !pref.files) {
        this.inbox = undefined
        await dismiss(FILES)
      }
      if (this.settings?.expiry && !pref.expiry) {
        this.checkedExpiry = -1
        await removeExpiry(this.dir)
      }
      this.settings = pref
      this.checkSettings = now + 2000
    }
    const options = this.settings
    await this.checkAttention(s, options.status, now)
    await this.health(s, options.health, now)
    if (this.clearProfile) {
      this.clearProfile = false
      this.session = ''
      this.checkedExpiry = -1
      if (this.inbox || options.files) {
        await dismiss(FILES)
        this.inbox = undefined
      }
      if (loadExpiry(this.dir).time) {
        await removeExpiry(this.dir)
      }
    }
    const label = options.status && !stopped && !s.DeviceLab ? statusText(s) : ''
    const canStop = !s.ForceEnabled && s.State === 'Running' && s.Attached === true
    const statusKey = label + (canStop ? '/disconnect' : '/devices')
    if (!label && (this.status || (stopped && options.status))) {
      await dismiss(STATUS)
      this.status = ''
    } else if (label && this.status !== statusKey && now >= this.retryStatus) {
      if (await post(STATUS, 'VPN 状态', label, canStop ? 'devices' : 'network', canStop)) {
        this.status = statusKey
      } else {
        this.retryStatus = now + 30000
      }
    }
    if (stopped || s.DeviceLab || s.State !== 'Running' || !s.ExitSession) {
      return
    }
    if (this.session !== s.ExitSession) {
      this.inbox = undefined
      this.session = s.ExitSession
    }
    if (options.files && s.Files && !s.Files.Error) {
      const unread = s.Files.Unread ? new Set<string>(s.Files.Unread) : undefined
      const docs = (s.Files.Inbox || []).filter((item: Document) => !unread || unread.has(item.Name))
      const next = new Set<string>(docs.map((item: Document) => item.Name + '\n' + item.Size))
      const previous = this.inbox
      if (previous && docs.some((item: Document) => !previous.has(item.Name + '\n' + item.Size))) {
        await post(FILES, '收到新文件', '请打开收件箱查看或保存文件。', 'inbox')
      } else if (previous?.size && !next.size) {
        await dismiss(FILES)
      }
      this.inbox = next
    }
    if (options.expiry && s.Local?.Node) {
      const expiry = s.Local.Node.KeyExpiry || 0
      if (expiry !== this.checkedExpiry || now >= this.expiryCheck) {
        await syncExpiry(this.dir, expiry, now, this.lead)
        this.checkedExpiry = expiry
        // Bound platform queries and retries. With a rejected background
        // timer also wake up at the actual start of the reminder window.
        const untilNotice = expiry - now - this.lead
        this.expiryCheck = now + (untilNotice > 0 ? Math.min(untilNotice, 15 * 60000) : 60000)
      }
    }
  }
}
