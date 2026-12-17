import { common } from '@kit.AbilityKit'
import { notificationManager as notifications } from '@kit.NotificationKit'
import { Alerts, loadAlerts, loadExpiry, saveAlerts } from '../vpn/Session'
import { disableAlert } from '../vpn/Alerts'

@Component
export struct AlertsPanel {
  @Prop lead: number = 86400000
  @State opened: boolean = false
  @State busy: boolean = false
  @State authorized: boolean = false
  @State private reminderInfo: string = ''
  @State issue: string = ''
  @State pref: Alerts = { status: false, health: false, files: false, expiry: false }
  private checkTimer: number = -1

  private context(): common.UIAbilityContext {
    return this.getUIContext().getHostContext() as common.UIAbilityContext
  }

  private readReminder(): void {
    const dir = this.context().filesDir
    const saved = loadExpiry(dir)
    this.reminderInfo = this.pref.expiry && this.lead > 0 && saved.mode === 'connected' ?
      (saved.quota ? '系统暂无可用的后台提醒名额。' : '系统未接受后台到期提醒。') +
      '连接期间仍会检查到期时间，并尝试恢复后台提醒。' : ''
  }

  private async refresh(): Promise<void> {
    const dir = this.context().filesDir
    this.pref = loadAlerts(dir)
    this.readReminder()
    try {
      this.authorized = await notifications.isNotificationEnabled()
    } catch (e) {
      this.authorized = false
    }
  }

  private togglePanel(): void {
    this.cancelCheck()
    this.opened = !this.opened
    if (this.opened) {
      this.refresh()
      // Only poll the small private receipt while the panel is visible.
      // ReminderAgent is contacted by the VPN process, never this page.
      this.checkTimer = setInterval(() => {
        if (!this.busy && this.pref.expiry) {
          this.readReminder()
        }
      }, 3000)
    }
  }

  private cancelCheck(): void {
    if (this.checkTimer >= 0) {
      clearInterval(this.checkTimer)
      this.checkTimer = -1
    }
  }

  aboutToDisappear(): void {
    this.cancelCheck()
  }

  private enabledFor(kind: string): boolean {
    return kind === 'status' ? this.pref.status : kind === 'health' ? this.pref.health :
      kind === 'files' ? this.pref.files : this.pref.expiry
  }

  private async update(kind: string, value: boolean): Promise<void> {
    if (this.busy || this.enabledFor(kind) === value) {
      return
    }
    const ctx = this.context()
    const dir = ctx.filesDir
    this.busy = true
    this.issue = ''
    const next: Alerts = { status: kind === 'status' ? value : this.pref.status,
      health: kind === 'health' ? value : this.pref.health,
      files: kind === 'files' ? value : this.pref.files, expiry: kind === 'expiry' ? value : this.pref.expiry }
    this.pref = next
    try {
      if (value && !await notifications.isNotificationEnabled()) {
        await notifications.requestEnableNotification(ctx)
        if (!await notifications.isNotificationEnabled()) {
          throw new Error('未授权通知')
        }
      }
      saveAlerts(dir, next)
      if (!value) {
        await disableAlert(dir, kind)
      }
    } catch (e) {
      this.issue = value ? '通知未开启，请检查系统通知权限。' : '未能清理全部通知，请核对系统设置。'
    } finally {
      await this.refresh()
      this.busy = false
    }
  }

  private async settings(): Promise<void> {
    try {
      this.issue = ''
      await notifications.openNotificationSettings(this.context())
      await this.refresh()
    } catch (e) {
      this.issue = '请从系统设置中的通知管理打开本应用权限。'
    }
  }

  @Builder
  setting(kind: string, name: string, detail: string) {
    Row({ space: 12 }) {
      Column({ space: 4 }) {
        Text(name).fontSize(16).fontColor('#F4FBFA')
        Text(detail).fontSize(14).lineHeight(20).fontColor('#B7CFD4')
      }.layoutWeight(1).alignItems(HorizontalAlign.Start)
      // A primitive @Builder argument keeps the value from the first render.
      // Bind the switch to the live preference also during a permission prompt.
      Toggle({ type: ToggleType.Switch, isOn: this.enabledFor(kind) }).id('alert-' + kind).selectedColor('#007F6E')
        .enabled(!this.busy).onChange((value: boolean) => { this.update(kind, value) })
    }.width('100%')
  }

  build() {
    Column({ space: 12 }) {
      Row({ space: 8 }) {
        Column({ space: 4 }) {
          Text('通知与提醒').fontSize(17).fontColor('#F4FBFA')
          Text('通知中不显示账号、地址或文件名').fontSize(14).fontColor('#B7CFD4')
        }.layoutWeight(1).alignItems(HorizontalAlign.Start)
        Button(this.opened ? '收起' : '管理').id('alertSettings').fontSize(14).height(36)
          .enabled(!this.busy).backgroundColor('#28525C').fontColor('#E2FAF5')
          .onClick(() => { this.togglePanel() })
      }.width('100%')
      if (this.opened) {
        this.setting('status', '连接状态', '连接失败、需要登录、等待网络及出口状态')
        this.setting('health', '网络健康提醒', '严重异常持续出现时提醒，恢复后自动撤回')
        this.setting('files', '收到文件', '连接期间，收件箱新增文件时提醒')
        if (this.lead > 0) {
          this.setting('expiry', '设备密钥到期', this.lead === 86400000 ? '连接后设置，预计到期前 24 小时提醒' :
            '按组织指定的提前时间提醒')
        }
        if (this.reminderInfo) {
          Text(this.reminderInfo).id('expiryFallback').fontSize(14).fontColor('#FFD5C2')
        }
        if (this.issue || (!this.authorized && (this.pref.status || this.pref.health || this.pref.files || this.pref.expiry))) {
          Text(this.issue || '系统通知权限未开启。').id('alertIssue').fontSize(14).fontColor('#FFD5C2')
        }
        Button('系统通知设置').id('systemAlerts').height(36).fontSize(14).backgroundColor('#28525C')
          .onClick(() => { this.settings() })
      }
    }.width('100%').alignItems(HorizontalAlign.Start)
  }
}
