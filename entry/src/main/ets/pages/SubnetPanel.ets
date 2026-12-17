import { PublishedRoute, SubnetHostState } from '../vpn/Client'

@Component
export struct SubnetPanel {
  @Prop host: SubnetHostState
  @Prop locked: boolean
  @Prop blocked: boolean
  @Prop traffic: string
  submit: (old: string, value: string) => void = () => {}
  @State opened: boolean = false
  @State editing: boolean = false
  @State original: string = ''
  @State draft: string = ''
  @State confirming: boolean = false

  private prepare(prefix: string, operation: string): void {
    this.original = operation === 'add' ? '' : prefix
    this.draft = operation === 'remove' ? '' : prefix
    this.editing = true
    this.confirming = operation === 'remove'
  }

  private available(): string[] {
    return (this.host.Suggestions || []).filter((s: string) =>
      !(this.host.Routes || []).some((p: PublishedRoute) => p.Prefix === s))
  }

  private change(): string {
    if (!this.draft) {
      return '停止发布 ' + this.original + '？通过此网段建立的连接会中断。'
    }
    return (this.original ? '将 ' + this.original + ' 改为 ' : '发布 ') + this.draft.trim() +
      '？获批后，网络策略允许的设备可通过本机访问该网段的 TCP 和 UDP 服务。重启或换网后仍会发布，' +
      '包括其他网络中同一地址范围的设备。请只共享你有权管理的网段。'
  }

  build() {
    Column({ space: 12 }) {
      Row({ space: 10 }) {
        Column({ space: 4 }) {
          Text('本机发布子网').fontSize(17).fontWeight(FontWeight.Medium).fontColor('#F4FBFA')
          Text(this.host.Routes?.length ? '转发中 ' +
            (this.host.Routes || []).filter((r: PublishedRoute) => r.Active).length + ' / ' +
            (this.host.Routes || []).length + ' 条' : '允许其他节点通过本机访问指定网段')
            .id('shareState').fontSize(14).fontColor('#B7CFD4')
        }.alignItems(HorizontalAlign.Start).layoutWeight(1)
        Button(this.opened ? '收起' : '管理').id('sharePanel').fontSize(14).height(36)
          .backgroundColor('#28525C').fontColor('#E2FAF5')
          .onClick(() => {
            this.opened = !this.opened
            this.editing = false
          })
      }.width('100%')
      if (this.opened) {
        if (this.blocked) {
          Text('已阻止入站连接，转发暂停。可在本机详情中允许入站连接。').fontSize(14).fontColor('#FFD5C2')
        }
        if (this.traffic) {
          Text(this.traffic).id('sharedBytes').fontSize(14).fontColor('#CDE4E8')
        }
        if (this.editing) {
          Divider().color('#34545D')
          if (this.confirming) {
            Text(this.change()).id('sharePrompt').fontSize(14).lineHeight(22).fontColor('#FFD5C2')
          } else {
            Text('IPv4 或 IPv6 网段，使用网络地址和前缀长度。').fontSize(14).fontColor('#CDE4E8')
            TextInput({ text: this.draft, placeholder: '例如 192.168.1.0/24' }).id('sharePrefix').maxLength(64)
              .onChange((text: string) => { this.draft = text })
          }
          Row({ space: 10 }) {
            Button('取消').id('shareCancel').layoutWeight(1).height(38).fontSize(14).backgroundColor('#28525C')
              .onClick(() => { this.editing = false })
            Button(this.confirming ? (this.draft ? '确认发布' : '确认停止') : '下一步').id('shareConfirm')
              .layoutWeight(1).height(38).fontSize(14).backgroundColor('#63E5C5').fontColor('#102D37')
              .enabled(!this.locked && (this.confirming ||
                (!!this.draft.trim() && this.draft.trim() !== this.original && this.draft.includes('/'))))
              .onClick(() => {
                if (!this.confirming) {
                  this.confirming = true
                } else {
                  this.submit(this.original, this.draft.trim())
                  this.editing = false
                }
              })
          }.width('100%')
        } else {
          ForEach(this.host.Routes || [], (route: PublishedRoute, index: number) => {
            Divider().color('#34545D')
            Text(route.Prefix).fontSize(16).fontColor('#F4FBFA').copyOption(CopyOptions.LocalDevice)
            Text(route.Active ? '转发中' : (route.Approved ? '已批准 · 暂停转发' : '等待管理端批准这条网段'))
              .id('routeApproval' + index).fontSize(14).fontColor(route.Active ? '#63E5C5' : '#FFD5C2')
            Row({ space: 10 }) {
              Button('编辑').id('editRoute' + index).height(35).fontSize(14).backgroundColor('#28525C')
                .enabled(!this.locked).onClick(() => this.prepare(route.Prefix, 'edit'))
              Button('停止发布').id('withdrawRoute' + index).height(35).fontSize(14).backgroundColor('#28525C')
                .fontColor('#FFD5C2').enabled(!this.locked).onClick(() => this.prepare(route.Prefix, 'remove'))
            }
          })
          if (this.available().length) {
            Text('当前网络中的网段').fontSize(14).fontColor('#B7CFD4')
            ForEach(this.available(), (prefix: string, index: number) => {
              Button(prefix).id('suggestRoute' + index).height(36).fontSize(14).backgroundColor('#28525C')
                .enabled(!this.locked).onClick(() => this.prepare(prefix, 'add'))
            })
          }
          Button('添加网段').id('addRoute').height(40).fontSize(15).width('100%')
            .backgroundColor('#28525C').enabled(!this.locked).onClick(() => this.prepare('', 'add'))
        }
      }
    }.width('100%').alignItems(HorizontalAlign.Start).padding(18).backgroundColor('#173B45').borderRadius(18)
  }
}
