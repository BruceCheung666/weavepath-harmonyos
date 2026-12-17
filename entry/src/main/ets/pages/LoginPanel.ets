import { server } from '../vpn/Login'

@Component
export struct LoginPanel {
  @Prop locked: boolean = false
  @Prop active: boolean = false
  @Prop error: string = ''
  @Prop fixedServer: string = ''
  @Prop enrolled: boolean = false
  @Prop @Watch('reset') session: string
  @State custom: boolean = false
  @State origin: string = ''
  @State useKey: boolean = false
  @State secret: string = ''
  @State issue: string = ''
  @State confirm: boolean = false
  cancel: () => void = () => {}
  submit: (control: string, key: string) => void = () => {}

  private reset(): void {
    this.origin = ''
    this.secret = ''
    this.custom = false
    this.useKey = false
    this.issue = ''
    this.confirm = false
  }

  aboutToDisappear(): void {
    this.secret = ''
  }

  private next(): void {
    const control = this.fixedServer || (this.custom ? server(this.origin) : '')
    this.issue = ''
    if (this.custom && !control) {
      this.issue = '请输入 HTTPS 服务器地址，可带端口，请勿包含用户名、路径或参数。'
      return
    }
    if (this.useKey && !/^[!-~]{1,2048}$/.test(this.secret.trim())) {
      this.issue = '请输入有效的设备授权密钥。'
      return
    }
    if (!this.confirm) {
      this.confirm = true
      return
    }
    const key = this.useKey ? this.secret.trim() : ''
    this.secret = ''
    this.confirm = false
    this.submit(control, key)
  }

  @Builder
  choice(label: string, selected: boolean, id: string, change: () => void) {
    Button(label).id(id).height(38).layoutWeight(1).fontSize(14).padding({ left: 4, right: 4 })
      .backgroundColor(selected ? '#63E5C5' : '#28525C').fontColor(selected ? '#102D37' : '#E2FAF5')
      .enabled(!this.locked).onClick(() => { change() })
  }

  build() {
    Column({ space: 12 }) {
      Text('添加账号').id('loginMethods').fontSize(18).fontWeight(FontWeight.Medium).fontColor('#F4FBFA')
      if (!this.confirm) {
        if (this.fixedServer || this.enrolled) {
          Text('组织指定的服务器  ' + (this.fixedServer || 'Tailscale')).fontSize(15).fontColor('#E2FAF5')
        } else {
          Row({ space: 8 }) {
            this.choice('Tailscale', !this.custom, 'officialServer', () => {
              this.custom = false
              this.secret = ''
              this.issue = ''
            })
            this.choice('自定义服务器', this.custom, 'customServer', () => {
              this.custom = true
              this.secret = ''
              this.issue = ''
            })
          }.width('100%')
        }
        if (this.custom) {
          TextInput({ text: this.origin, placeholder: 'https://mesh.example.com' })
            .id('controlAddress').type(InputType.URL).maxLength(301).enableAutoFill(false)
            .enabled(!this.locked).fontSize(15).fontColor('#102D37').backgroundColor('#F4FBFA')
            .onChange((s: string) => {
              this.origin = s
              this.secret = ''
              this.issue = ''
            })
          Text('适用于自建协调服务器。请只使用你信任的地址，登录链接也需来自这个站点。')
            .fontSize(14).lineHeight(21).fontColor('#B7CFD4')
        }
        if (this.enrolled) {
          Text('将使用组织提供的密钥注册本机。').fontSize(14).fontColor('#B7CFD4')
        } else {
          Row({ space: 8 }) {
            this.choice('浏览器或扫码', !this.useKey, 'browserMode', () => {
              this.useKey = false
              this.secret = ''
              this.issue = ''
            })
            this.choice('授权密钥', this.useKey, 'keyMode', () => {
              this.useKey = true
              this.issue = ''
            })
          }.width('100%')
        }
        if (this.useKey) {
          TextInput({ text: this.secret, placeholder: '设备授权密钥' }).id('authKey')
            .type(InputType.Password).enableAutoFill(false).showPasswordIcon(false).copyOption(CopyOptions.None)
            .enabled(!this.locked).fontColor('#102D37').backgroundColor('#F4FBFA')
            .onChange((s: string) => {
              this.secret = s
              this.issue = ''
            })
          Text('请使用设备授权密钥，不要填写账号密码或 API 令牌。')
            .fontSize(14).lineHeight(21).fontColor('#B7CFD4')
        }
      } else {
        Text(this.fixedServer || (this.custom ? server(this.origin) : 'Tailscale · controlplane.tailscale.com'))
          .id('confirmServer').fontSize(16).fontColor('#E2FAF5').wordBreak(WordBreak.BREAK_ALL)
        Text(this.useKey || this.enrolled ? '将把授权密钥提交给上述服务器，用于注册本机。' : '将从上述服务器获取登录链接。')
          .fontSize(15).lineHeight(22).fontColor('#B7CFD4')
        if (this.active) {
          Text('继续将断开当前隧道并暂停本机的出口与子网服务。恢复连接前，流量可能经过普通网络。')
            .fontSize(14).lineHeight(21).fontColor('#FFD5C2')
        }
      }
      if (this.issue || this.error) {
        Text(this.issue || this.error).id('loginIssue').fontSize(14).fontColor('#FFB5A5')
      }
      Row({ space: 10 }) {
        Button(this.confirm ? '返回' : '取消').id('cancelLogin').layoutWeight(1).enabled(!this.locked)
          .backgroundColor('#28525C').onClick(() => {
            if (this.confirm) {
              this.confirm = false
            } else {
              this.reset()
              this.cancel()
            }
          })
        Button(this.confirm ? '确认登录' : '继续').id('nextLogin').layoutWeight(1).enabled(!this.locked)
          .fontColor('#102D37').backgroundColor('#63E5C5').onClick(() => { this.next() })
      }.width('100%')
    }.width('100%').alignItems(HorizontalAlign.Start).padding(18).backgroundColor('#173B45').borderRadius(18)
  }
}
