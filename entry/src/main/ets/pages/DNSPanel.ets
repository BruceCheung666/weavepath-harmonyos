import { DNSDetails, DNSRoute } from '../vpn/Client'

@Component
export struct DNSPanel {
  @Prop dns: DNSDetails
  @Prop suffix: string
  @Prop addresses: string[]
  @Prop search: string[]
  @Prop active: boolean
  @State open: boolean = false

  @Builder
  values(label: string, items: string[]) {
    if (items.length > 0) {
      Column({ space: 4 }) {
        Text(label).fontSize(13).fontColor('#A6BFC5')
        Text(items.join('  ·  ')).fontSize(15).lineHeight(21).fontColor('#E2FAF5')
          .copyOption(CopyOptions.LocalDevice)
      }.alignItems(HorizontalAlign.Start).width('100%')
    }
  }

  build() {
    Column({ space: 10 }) {
      Button(this.open ? '收起 DNS 详情' : 'DNS 详情').id('dnsDetails').height(34).fontSize(14)
        .backgroundColor('#28525C').fontColor('#E2FAF5').onClick(() => { this.open = !this.open })
      if (this.open) {
        if (this.active) {
          this.values('VPN 解析器', this.addresses)
          this.values('VPN 搜索域', this.search)
        } else {
          Text('以下是网络配置，当前未通过本机 VPN 接管 DNS。').fontSize(14).fontColor('#FFD5C2')
        }
        if (this.suffix) {
          this.values('MagicDNS 后缀', [this.suffix])
        }
        this.values('网络搜索域', this.dns.Search || [])
        this.values('网络默认解析器', this.dns.Defaults || [])
        this.values('备用解析器', this.dns.Fallback || [])
        ForEach(this.dns.Routes || [], (route: DNSRoute) => {
          this.values('按域名分流  ·  ' + route.Domain, route.Builtin ? ['Tailscale 内置解析器'] :
            (route.Resolvers?.length ? route.Resolvers : ['未显示的解析器']))
        })
        Text('使用出口时解析路径由网络和出口策略共同决定。加密解析地址隐藏了路径和参数。')
          .fontSize(13).lineHeight(20).fontColor('#B7CFD4')
      }
    }.width('100%').alignItems(HorizontalAlign.Start)
  }
}
