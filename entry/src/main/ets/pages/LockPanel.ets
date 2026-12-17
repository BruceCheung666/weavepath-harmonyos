import { LockStatus } from '../vpn/Client'
import { copyLocal } from '../vpn/Clipboard'

@Component
export struct LockPanel {
  @Prop status: LockStatus | undefined = undefined
  @Prop locked: boolean
  @Prop ready: boolean
  @State opened: boolean = false
  refresh: () => void = () => {}

  private async copy(value: string): Promise<void> {
    const message = await copyLocal(value)
    try {
      this.getUIContext().getPromptAction().showToast({ message: message })
    } catch (e) {}
  }

  @Builder
  publicKey(name: string, label: string, detail: string, value: string) {
    Column({ space: 7 }) {
      Row({ space: 6 }) {
        Text(label).fontColor('#F4FBFA').fontSize(16).layoutWeight(1)
        if (value) {
          Button('复制').id('copy-' + name).height(32).fontSize(14).backgroundColor('#28525C')
            .accessibilityText('复制' + label).enabled(!this.locked).onClick(() => { this.copy(value) })
        }
      }.width('100%')
      Text(detail).fontColor('#B7CFD4').fontSize(14).lineHeight(21)
      Text(value || '暂无公钥').id(name).fontFamily('monospace').fontColor('#E2FAF5').fontSize(14)
        .wordBreak(WordBreak.BREAK_ALL).copyOption(CopyOptions.LocalDevice)
    }.width('100%').alignItems(HorizontalAlign.Start).padding(12).backgroundColor('#173B45').borderRadius(12)
  }

  build() {
    Column({ space: 12 }) {
      Row({ space: 10 }) {
        Column({ space: 4 }) {
          Text('Tailnet Lock').fontColor('#F4FBFA').fontSize(17)
          Text(this.status ? (this.status.Enabled ? '已启用' : '未启用') :
            this.ready ? '检查本机签名与信任状态' : '连接后可查看签名状态')
            .id('lockLabel').fontSize(14).fontColor('#B7CFD4')
        }.layoutWeight(1).alignItems(HorizontalAlign.Start)
        Button(this.opened ? '收起' : '查看').id('lockOpen').fontSize(14).height(36)
          .backgroundColor('#28525C').fontColor('#E2FAF5').enabled(this.ready && !this.locked)
          .onClick(() => {
            this.opened = !this.opened
            if (this.opened) {
              this.refresh()
            }
          })
      }.width('100%')
      if (this.ready && this.opened) {
        Text('开启后，设备会核验网络中其他节点的签名。此处只读，不会改变信任设置。')
          .fontSize(14).fontColor('#B7CFD4').lineHeight(21)
        if (this.status) {
          Text((this.status.Signed ? '本机节点已签名' : '本机节点未签名') + '  ·  ' +
            (this.status.Trusted ? '受信任的签名设备' : '未获签名权限')).id('lockVerdict')
            .fontColor(this.status.Enabled && !this.status.Signed ? '#FFD5C2' : '#E2FAF5').fontSize(15)
          if (this.status.Filtered) {
            Text('已过滤 ' + this.status.Filtered + ' 个未通过验证的节点').fontSize(14).fontColor('#FFD5C2')
          }
          this.publicKey('publicNodeKey', '节点公钥', '用于让受信任的设备为本机签名。', this.status.Node)
          this.publicKey('publicLockKey', 'Tailnet Lock 公钥', '用于在网络中授权本机成为签名设备。', this.status.Public)
        }
        Button(this.locked ? '正在读取…' : '刷新状态').id('lockRefresh').height(36).fontSize(14)
          .enabled(!this.locked).backgroundColor('#28525C').onClick(() => { this.refresh() })
      }
    }.width('100%').alignItems(HorizontalAlign.Start)
  }
}
