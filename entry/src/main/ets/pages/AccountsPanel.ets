import { Account, Accounts } from '../vpn/Session'

@Component
export struct AccountsPanel {
  @Prop accounts: Accounts
  @Prop stage: string
  @Prop locked: boolean
  @Prop error: string
  @Prop allowReauth: boolean = false
  @Prop official: boolean = false
  @Prop tailnetOwner: boolean = false
  openWeb: (target: string) => void = () => {}
  submit: (action: string, id: string) => void = () => {}
  add: () => void = () => {}
  @State opened: boolean = false
  @State action: string = ''
  @State target: string = ''
  @State help: boolean = false

  private current(): Account | undefined {
    return this.accounts.Profiles?.find((p: Account) => p.ID === this.accounts.Current)
  }

  private label(id: string): string {
    const account = this.accounts.Profiles?.find((p: Account) => p.ID === id)
    return account?.Login || account?.Tailnet || id
  }

  private confirm(action: string, target: string): void {
    this.target = target
    this.action = action
  }

  private prompt(): string {
    if (this.action === 'reauth') {
      return '为 ' + this.label(this.target) + ' 重新认证？请在浏览器中使用同一个账号。原密钥有效时会保持连接。'
    }
    if (this.action === 'logout') {
      return '退出 ' + this.label(this.target) + '？本机将断开连接并清除此账号的收藏和收件箱。未导出的文件将被删除。'
    }
    if (this.action === 'remove') {
      return '从本机移除 ' + this.label(this.target) + ' 的登录信息、收藏和收件箱？未导出的文件将被删除。当前连接会保留。'
    }
    return '切换到 ' + this.label(this.target) +
      ' 会断开当前隧道，并暂停本机的出口服务。连接恢复前，流量可能通过普通网络发送。'
  }

  build() {
    Column({ space: 12 }) {
      Row({ space: 10 }) {
        Column({ space: 3 }) {
          Text(this.current()?.Login || (this.stage === 'SignedOut' ? '选择账号' : '账号与网络'))
            .id('activeAccount').fontSize(17).fontColor('#F4FBFA').maxLines(2)
          Text(this.current()?.Tailnet || '一次使用一个 Tailscale 账号')
            .fontSize(14).fontColor('#B7CFD4').maxLines(2)
          if (this.current()?.Control) {
            Text(this.current()?.Control).fontSize(13).fontColor('#B7CFD4').maxLines(2)
          }
        }.alignItems(HorizontalAlign.Start).layoutWeight(1)
        if (this.stage !== 'SignedOut') {
          Button(this.opened ? '收起' : '管理账号').id('manageAccounts').height(36)
            .fontSize(14).backgroundColor('#28525C').fontColor('#E2FAF5')
            .onClick(() => {
              this.opened = !this.opened
              this.action = ''
              this.help = false
            })
        }
      }.width('100%')
      if (this.opened || this.stage === 'SignedOut') {
        Divider().color('#34545D')
        if (this.action) {
          Text(this.prompt()).fontSize(15).lineHeight(23).fontColor('#E2FAF5')
          Row({ space: 10 }) {
            Button('取消').id('cancelAccount').backgroundColor('#28525C').layoutWeight(1)
              .onClick(() => { this.action = '' })
            Button(this.action === 'remove' ? '确认移除' : this.action === 'logout' ? '确认退出' : '继续')
              .id('confirmAccount').enabled(!this.locked).layoutWeight(1).fontColor('#102D37')
              .backgroundColor(this.action === 'remove' || this.action === 'logout' ? '#FFB5A5' : '#63E5C5')
              .onClick(() => {
                this.submit(this.action, this.target)
                this.action = ''
              })
          }.width('100%')
        } else {
          ForEach(this.accounts.Profiles || [], (p: Account) => {
            if (p.ID !== this.accounts.Current) {
              Column({ space: 6 }) {
                Text(p.Login || p.ID).fontSize(16).fontColor('#F4FBFA')
                if (p.Tailnet) {
                  Text(p.Tailnet).fontSize(14).fontColor('#B7CFD4')
                }
                if (p.Control) {
                  Text(p.Control).fontSize(13).fontColor('#B7CFD4')
                }
                Row({ space: 10 }) {
                  Button('切换').id('switch-' + p.ID).height(36).fontSize(14).enabled(!this.locked)
                    .backgroundColor('#63E5C5').fontColor('#102D37')
                    .onClick(() => {
                      if (this.stage === 'Running') {
                        this.confirm('switch', p.ID)
                      } else {
                        this.submit('switch', p.ID)
                      }
                    })
                  Button('移除').height(36).fontSize(14).enabled(!this.locked)
                    .fontColor('#FFB5A5').backgroundColor('#214652')
                    .onClick(() => this.confirm('remove', p.ID))
                }
              }.width('100%').alignItems(HorizontalAlign.Start)
            }
          }, (p: Account) => JSON.stringify(p))
          Row({ space: 10 }) {
            if (this.stage === 'Running' || this.stage === 'SignedOut') {
              Button('添加账号').id('addAccount').fontSize(15).enabled(!this.locked).fontColor('#102D37')
                .backgroundColor('#63E5C5').onClick(() => { this.add() })
            }
            if (this.stage === 'Running' && this.accounts.Current) {
              Button('退出当前账号').id('logout').fontSize(15).enabled(!this.locked)
                .backgroundColor('#214652').fontColor('#FFB5A5')
                .onClick(() => this.confirm('logout', this.accounts.Current))
            }
          }.width('100%')
          if (this.allowReauth && this.stage === 'Running' && this.accounts.Current) {
            Button('重新认证').id('reauth').height(38).fontSize(15).width('100%').enabled(!this.locked)
              .backgroundColor('#28525C').fontColor('#E2FAF5').onClick(() => this.confirm('reauth', this.accounts.Current))
          }
          if (this.official && this.accounts.Current && (this.stage === 'Running' || this.stage === 'NeedsMachineAuth')) {
            Row({ space: 8 }) {
              Button('管理控制台 ↗').id('openAdmin').fontSize(14).layoutWeight(1)
                .backgroundColor('#28525C').onClick(() => this.openWeb('admin'))
              Button('如何删除网络').id('deleteHelp').fontSize(14).layoutWeight(1)
                .backgroundColor('#28525C').onClick(() => { this.help = !this.help })
            }.width('100%')
            if (this.help) {
              Text('退出账号只会清除本机数据。删除整个 Tailnet 会影响所有成员和设备。' +
                (this.tailnetOwner ? '你是当前网络的所有者。可到管理控制台的 Settings → General 查看相关选项。请先核对浏览器中的账号和网络。' :
                  '如需删除，请联系网络所有者或 Tailscale 支持。'))
                .id('deleteExplanation').fontSize(14).lineHeight(22).fontColor('#E2FAF5')
              if (this.tailnetOwner) {
                Button('查看网络常规设置 ↗').id('ownerGeneral').fontSize(14).backgroundColor('#28525C')
                  .enabled(!this.locked).onClick(() => this.openWeb('general'))
              }
              Button('联系 Tailscale 支持 ↗').id('deletionSupport').fontSize(14).backgroundColor('#28525C')
                .onClick(() => this.openWeb('support'))
            }
          }
        }
      }
      if (this.error) {
        Text(this.error).fontColor('#FFB5A5').fontSize(14)
      }
    }.width('100%').alignItems(HorizontalAlign.Start).padding(18).backgroundColor('#173B45').borderRadius(18)
  }
}
