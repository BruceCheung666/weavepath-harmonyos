// Copied only into a temporary emulator test app by emulator_ui.stage.
import { common, wantAgent } from '@kit.AbilityKit'
import { reminderAgentManager as reminders } from '@kit.BackgroundTasksKit'
import { notificationManager as notifications } from '@kit.NotificationKit'
import { hilog } from '@kit.PerformanceAnalysisKit'
import { BUNDLE_NAME } from 'BuildProfile'
import { AlertCenter, disableAlert } from './vpn/Alerts'
import type { Snapshot } from './vpn/Client'
import { loadAlerts, loadExpiry, update } from './vpn/Session'

function report(message: string): void {
  hilog.info(0x0001, 'WPNotice', 'QA_NONCE %{public}s', message)
}

async function pause(ms: number): Promise<void> {
  await new Promise<void>((resolve) => setTimeout(resolve, ms))
}

async function until(id: number, title: string, body: string): Promise<notifications.NotificationRequest> {
  for (let i = 0; i < 30; i++) {
    const active = await notifications.getActiveNotifications()
    const entry = active.find((item: notifications.NotificationRequest) => item.id === id)
    if (entry && entry.content?.normal?.title === title && entry.content.normal.text === body) {
      if (entry.distributedOption?.isDistributed === true) {
        throw new Error('distributed')
      }
      if (entry.wantAgent && (await wantAgent.getBundleName(entry.wantAgent)) !== BUNDLE_NAME) {
        throw new Error('wrong bundle')
      }
      return entry
    }
    await pause(150)
  }
  throw new Error('missing notification')
}

async function scheduled(): Promise<number> {
  const items = await reminders.getAllValidReminders()
  return items.filter((item: reminders.ReminderInfo) => item.reminderReq.notificationId === 403).length
}

export async function runAlertChecks(context: common.UIAbilityContext): Promise<void> {
  if (BUNDLE_NAME !== 'pub.cld.weavepath.uitest') {
    return
  }
  const dir = context.filesDir
  const center = new AlertCenter(dir)
  let step = 'consent'
  let job: number = -1
  try {
    let previous = ''
    for (let i = 0; i < 300; i++) {
      const prefs = loadAlerts(dir)
      const bits = [prefs.status, prefs.health, prefs.files, prefs.expiry].map((x: boolean) => x ? '1' : '0').join('')
      if (bits !== previous) {
        report('preferences ' + bits)
        previous = bits
      }
      if (prefs.status && prefs.health && prefs.expiry && prefs.files) {
        break
      }
      await pause(200)
    }
    if (!loadAlerts(dir).expiry || !await notifications.isNotificationEnabled()) {
      throw new Error('no permission')
    }
    const view = JSON.parse('QA_SNAPSHOT') as Snapshot
    const local = view.Local
    const files = view.Files
    if (!local || !files) {
      throw new Error('no frame')
    }
    const publish = (): void => {
      view.Time = Date.now()
      update(dir, JSON.stringify(view))
      center.observe(view)
    }
    step = '401'
    files.Inbox = []
    files.Unread = []
    local.Node.KeyExpiry = Date.now() + 2 * 86400000
    publish()
    job = setInterval(publish, 1000)
    const status = await until(401, 'VPN 状态', '已连接到专用网络')
    if (status.actionButtons?.length !== 2 || status.actionButtons[0].title !== '断开…' ||
      status.actionButtons[1].title !== '出口节点') {
      throw new Error('wrong actions')
    }
    step = 'delegate'
    for (let i = 0; i < 20 && !loadExpiry(dir).time; i++) {
      await pause(200)
    }
    const mode = loadExpiry(dir).mode
    if (mode !== 'connected' && (mode !== 'scheduled' || await scheduled() !== 1)) {
      throw new Error('invalid schedule')
    }
    report('reminder ' + mode + (loadExpiry(dir).quota ? ' quota' : ''))
    // Leave time to inspect both the permission UI and the single, ungrouped
    // notification before testing grouped notifications.
    report('STATUS')
    await pause(16000)
    step = '401 offline'
    view.Offline = true
    publish()
    await until(401, 'VPN 状态', '连接已暂停，正在等待网络')
    view.Offline = false
    local.HealthHigh = ['network-status']
    local.Node.KeyExpiry = Date.now() + 3600000
    publish()
    step = '403'
    await until(403, '设备密钥即将到期', '本机的设备密钥将在 24 小时内到期，请打开应用检查登录状态。')
    if (mode === 'scheduled' && await scheduled() !== 0) {
      throw new Error('old reminder survived')
    }
    step = '404'
    await until(404, '专用网络需要检查', '请打开设备页查看持续出现的严重异常。')
    step = '402'
    // Make the file the newest notification, to exercise actual SceneBoard navigation.
    files.Inbox = [{ Name: 'private-qa.txt', Size: 234 }]
    files.Unread = ['private-qa.txt']
    publish()
    await until(402, '收到新文件', '请打开收件箱查看或保存文件。')
    report('READY')
    step = 'dismissal'
    // The test driver opens the system notification shade during this interval.
    await pause(13000)
    files.Unread = []
    local.HealthHigh = []
    publish()
    await pause(1000)
    const active = await notifications.getActiveNotifications()
    if (active.some((item: notifications.NotificationRequest) => item.id === 402 || item.id === 404)) {
      throw new Error('stale')
    }
    clearInterval(job)
    job = -1
    step = '408 login'
    const login: Snapshot = { State: 'NeedsLogin', URL: 'private-login-qa' }
    center.observe(login)
    await pause(8750)
    center.observe(login)
    const attention = await until(408, 'VPN 需要登录', '请打开应用完成登录。')
    if (attention.actionButtons?.length) {
      throw new Error('unexpected actions')
    }
    step = '408 fail'
    center.observe({ State: 'Failed', Error: 'private-test-failure-qa' })
    await center.stop()
    await until(408, 'VPN 未能连接', '请打开应用检查连接状态并重试。')
    step = '408 clear'
    const next = new AlertCenter(dir)
    next.observe({ State: 'Initializing' })
    await next.stop()
    await disableAlert(dir, 'expiry')
    await pause(650)
    if ((await notifications.getActiveNotifications()).length !== 0) {
      throw new Error('unclean')
    }
    report('PASS ' + mode)
  } catch (e) {
    if (job !== -1) {
      clearInterval(job)
    }
    report('FAIL ' + step)
  }
}
