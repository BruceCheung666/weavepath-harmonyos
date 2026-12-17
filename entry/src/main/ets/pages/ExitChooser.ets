import { Peer } from '../vpn/Client'
import { ExitCountry, countries } from '../vpn/ExitGroups'

@Component
export struct ExitChooser {
  @Prop nodes: Peer[]
  @Prop selected: string
  @Prop automatic: boolean
  @Prop locked: boolean
  choose: (id: string, automatic: boolean) => void = () => {}
  @State opened: string = ''
  @State filter: string = ''

  private matches(p: Peer): boolean {
    return [p.Name, p.IPv4, p.IPv6, p.Location || '', p.CountryCode || ''].join(' ').toLowerCase()
      .includes(this.filter.trim().toLowerCase())
  }

  private tailnet(): Peer[] {
    return this.nodes.filter((p: Peer) => !p.Mullvad && this.matches(p))
      .sort((a: Peer, b: Peer) => a.Name.localeCompare(b.Name))
  }

  private mullvad(): ExitCountry[] {
    return countries(this.nodes.filter((p: Peer) => this.matches(p)), this.selected)
  }

  @Builder
  option(peer: Peer, key: string) {
    Divider().color('#34545D')
    Row({ space: 12 }) {
      Column({ space: 4 }) {
        Text((peer.Mullvad ? peer.City : '') || peer.Name || peer.IPv4 || peer.IPv6)
          .fontSize(16).fontColor('#F4FBFA').maxLines(2).textOverflow({ overflow: TextOverflow.Ellipsis })
        Text((peer.Expired ? '已到期' : peer.Online ? '在线' : '离线') + ' · ' +
          (peer.Mullvad ? peer.Name : (peer.IPv4 || peer.IPv6))).fontSize(13).fontColor('#B7CFD4')
      }.alignItems(HorizontalAlign.Start).layoutWeight(1)
      Button(peer.ExitID === this.selected ? (this.automatic ? '固定使用' : '已选择') : '使用').id(key).height(38)
        .enabled(peer.Online && !peer.Expired && (this.automatic || peer.ExitID !== this.selected) && !this.locked)
        .fontSize(14).backgroundColor('#63E5C5').fontColor('#102D37')
        .onClick(() => this.choose(peer.ExitID!, false))
    }.width('100%')
  }

  build() {
    Column({ space: 12 }) {
      if (this.automatic || this.nodes.some((p: Peer) => p.AutoEligible === true && p.Online)) {
        Text('自动模式由 Tailscale 核心根据网络策略和线路状态选择出口。等待可用出口时，互联网访问可能中断。')
          .fontSize(14).fontColor('#CDE4E8')
        Button(this.automatic ? '已自动选择' : '自动选择出口').id('exitAuto').height(38)
          .fontSize(14).backgroundColor('#28525C').enabled(!this.locked && !this.automatic)
          .onClick(() => this.choose('', true))
      }
      if (this.nodes.length > 4 || this.filter) {
        Search({ value: this.filter, placeholder: '搜索名称、地址或城市' }).id('exitSearch').height(42)
          .backgroundColor('#E4EFED').fontColor('#102D37').placeholderColor('#416069')
          .onChange((value: string) => { this.filter = value })
      }
      ForEach(this.tailnet(), (peer: Peer, i: number) => {
        this.option(peer, 'exitSelect' + i)
      })
      if (this.mullvad().length) {
        Text('Mullvad').fontSize(17).fontWeight(FontWeight.Medium).fontColor('#63E5C5')
        ForEach(this.mullvad(), (country: ExitCountry) => {
          Row({ space: 8 }) {
            Text(country.Name).fontSize(16).fontColor('#F4FBFA').layoutWeight(1)
            Button(this.opened === country.Code ? '收起' : country.Cities.length + ' 个城市')
              .id('country-' + country.Code).height(36).fontSize(14).backgroundColor('#28525C')
              .onClick(() => { this.opened = this.opened === country.Code ? '' : country.Code })
          }.width('100%')
          if (this.opened === country.Code) {
            if (country.Best) {
              Button('使用本国优先级最高的节点').height(38).fontSize(14).backgroundColor('#28525C')
                .enabled(!this.locked && (this.automatic || country.Best !== this.selected))
                .onClick(() => this.choose(country.Best, false))
            }
            ForEach(country.Cities, (peer: Peer, index: number) => {
              this.option(peer, 'city-' + country.Code + '-' + index)
            })
          }
        })
      }
      if (!this.mullvad().length && !this.tailnet().length) {
        Text('暂无匹配的出口节点').fontSize(14).fontColor('#B7CFD4')
      }
    }.width('100%').alignItems(HorizontalAlign.Start)
  }
}
