import { abilityAccessCtrl, bundleManager, Permissions } from '@kit.AbilityKit'
import { notificationManager } from '@kit.NotificationKit'

interface AccessItem {
  name: string
  detail: string
  status: string
}

@Component
export struct PermissionsPanel {
  @Prop attached: boolean
  @Prop automatic: boolean
  @State opened: boolean = false
  @State rows: AccessItem[] = []
  @State busy: boolean = false

  private grant(id: number, permission: Permissions): string {
    try {
      if (id) {
        const status = abilityAccessCtrl.createAtManager().checkAccessTokenSync(id, permission)
        return status === abilityAccessCtrl.GrantStatus.PERMISSION_GRANTED ? '已允许' : '未允许'
      }
    } catch (e) {}
    return '无法确认'
  }

  private async refresh(): Promise<void> {
    this.busy = true
    let id = 0
    let notify = '无法确认'
    try {
      const own = await bundleManager.getBundleInfoForSelf(bundleManager.BundleFlag.GET_BUNDLE_INFO_WITH_APPLICATION)
      id = own.appInfo.accessTokenId
    } catch (e) {}
    try {
      notify = await notificationManager.isNotificationEnabled() ? '已允许' : '未开启'
    } catch (e) {}
    this.rows = [
      { name: '访问网络', detail: '与协调服务器、中继和其他设备通信。',
        status: this.grant(id, 'ohos.permission.INTERNET') },
      { name: '读取网络信息', detail: '监听网络切换，避开 VPN 自身的路由。',
        status: this.grant(id, 'ohos.permission.GET_NETWORK_INFO') },
      { name: '系统通知', detail: '可在下方选择需要的提醒。', status: notify },
      { name: '后台提醒', detail: '按需提醒设备密钥到期，系统也可能限制定时任务。',
        status: this.grant(id, 'ohos.permission.PUBLISH_AGENT_REMINDER') },
      { name: '隐私窗口', detail: '登录表单和二维码显示时，限制截屏和录屏。',
        status: this.grant(id, 'ohos.permission.PRIVACY_WINDOW') },
      { name: '企业配置', detail: '只读取系统为本应用下发的配置。',
        status: this.grant(id, 'ohos.permission.GET_ENTERPRISE_CONFIG') }
    ]
    this.busy = false
  }

  @Builder
  row(label: string, status: string, detail: string) {
    Column({ space: 4 }) {
      Row({ space: 10 }) {
        Text(label).layoutWeight(1).fontSize(16).fontColor('#F4FBFA')
        Text(status).fontSize(14).fontColor('#9BEFD9')
      }.width('100%')
      Text(detail).fontSize(14).lineHeight(20).fontColor('#B7CFD4')
    }.alignItems(HorizontalAlign.Start).width('100%')
  }

  build() {
    Column({ space: 14 }) {
      Row({ space: 10 }) {
        Text('权限与文件访问').layoutWeight(1).fontSize(17).fontColor('#F4FBFA')
        Button(this.opened ? '收起' : '查看').id('permissions').height(36).backgroundColor('#28525C').fontSize(14)
          .onClick(() => {
            this.opened = !this.opened
            if (this.opened && !this.busy) {
              this.refresh()
            }
          })
      }.width('100%')
      if (this.opened) {
        this.row('VPN', this.attached ? '隧道已建立' : '隧道未建立', '由系统在连接时检查授权。首次使用需要你确认。')
        this.row('Taildrop', this.automatic ? '自动保存已开启' : '按需选择',
          this.automatic ? '当前账号可写入应用专属下载目录，可在文件页关闭。' :
            '仅使用你选择或分享的文档。其他文件留在应用内。')
        ForEach(this.rows, (item: AccessItem) => {
          this.row(item.name, item.status, item.detail)
        }, (item: AccessItem) => item.name + item.status)
        Button(this.busy ? '正在检查…' : '重新检查权限').id('checkPermissions').height(38)
          .fontSize(14).backgroundColor('#28525C').enabled(!this.busy).onClick(() => { this.refresh() })
      }
    }.width('100%').alignItems(HorizontalAlign.Start)
  }
}
