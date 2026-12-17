import { copyLocal } from '../vpn/Clipboard'
import { Peer, LocalDevice, PingState } from '../vpn/Client'
import {
  dateLabel, DeviceRow, deviceRows, filterPeers, healthLabel, pathLabel, PingBar, pingBars, pingLabel, validDeviceName
} from '../vpn/Devices'

@Component
struct PingChart {
  @Prop result: PingState
  @State selected: number = -1
  @State selectedRound: string = ''

  private round(): string {
    return this.result.ID + '/' + (this.result.Serial || 0)
  }

  private current(): number {
    const last = Math.min(10, this.result.Times?.length || 0) - 1
    return this.selectedRound === this.round() && this.selected >= 0 && this.selected <= last ? this.selected : last
  }

  private paint(bar: PingBar): string {
    if (bar.pending) {
      return '#41616A'
    } else if (bar.timeout) {
      return '#FFAF8B'
    } else if (bar.path === 'direct') {
      return '#63E5C5'
    }
    return bar.path ? '#8BBFFF' : '#B7CFD4'
  }

  build() {
    Column({ space: 8 }) {
      Text(pingLabel(this.result)).id('pingResult').fontSize(14).fontColor('#E2FAF5')
      Row({ space: 2 }) {
        ForEach(pingBars(this.result), (bar: PingBar) => {
          Column({ space: 4 }) {
            Row().height(bar.height).width('56%').borderRadius(4).backgroundColor(this.paint(bar))
            Text(bar.timeout ? '×' : String(bar.index + 1)).fontSize(12)
              .fontColor(bar.timeout ? '#FFAF8B' : this.current() === bar.index ? '#E2FAF5' : '#A4BDC3')
          }.layoutWeight(1).height(82).justifyContent(FlexAlign.End).padding({ bottom: 4 })
            .borderRadius(6).backgroundColor(this.current() === bar.index ? '#28525C' : Color.Transparent)
            .id('pingSample' + bar.index).accessibilityText(bar.label).enabled(!bar.pending)
            .onClick(() => {
              this.selected = this.selectedRound === this.round() && this.selected === bar.index ? -1 : bar.index
              this.selectedRound = this.round()
            })
        }, (bar: PingBar) => bar.label + '/' + bar.height)
      }.width('100%')
      if (this.current() >= 0) {
        Text(pingBars(this.result)[this.current()].label).id('pingSelected')
          .fontSize(15).fontWeight(FontWeight.Medium).fontColor('#E2FAF5')
      } else {
        Text(this.result.Running ? '正在等待首次应答…' : '没有收到应答').fontSize(14).fontColor('#B7CFD4')
      }
    }.alignItems(HorizontalAlign.Start).width('100%').padding(12).backgroundColor('#102D37').borderRadius(12)
  }
}

@Component
export struct DevicesPanel {
  @Prop local: LocalDevice
  @Prop usage: string = ''
  @Prop @Watch('resetProfile') session: string = ''
  allowMenu: (session: string, p: Peer) => boolean = () => false
  @Prop peers: Peer[]
  @Prop ping: PingState | undefined
  @Prop locked: boolean
  @Prop managedName: boolean = false
  @Prop managedIncoming: boolean = false
  @Prop testing: boolean
  @Prop @Watch('resetSelection') focusID: string = ''
  closeFocus: () => void = () => {}
  @Prop testDevice: string
  @Prop testResult: string
  submit: (action: string, id: string, enabled: boolean, value: string) => void = () => {}
  testPeer: (peer: Peer) => void = () => {}
  @State query: string = ''
  @State filter: string = '全部'
  @State selected: string = ''
  @State editing: boolean = false
  @State name: string = ''
  @State limit: number = 32
  @State menuTarget: Peer | undefined = undefined
  private menuSession: string = ''

  private items(): Peer[] {
    return filterPeers(this.peers, this.query, this.filter)
  }

  private resetSelection(): void {
    this.menuTarget = undefined
    this.selected = ''
    this.editing = false
    this.name = ''
  }

  private resetProfile(): void {
    this.resetSelection()
    this.query = ''
    this.filter = '全部'
    this.limit = 32
  }

  private toggle(id: string): void {
    this.menuTarget = undefined
    if (this.focusID) {
      this.closeFocus()
      return
    }
    if (this.ping?.Running && this.ping.ID === this.selected && !this.locked) {
      this.submit('stop-ping', this.ping.ID, false, '')
    }
    this.editing = false
    this.selected = this.selected === id ? '' : id
  }

  private async copy(value: string): Promise<void> {
    const tip = await copyLocal(value)
    try {
      this.getUIContext().getPromptAction().showToast({ message: tip })
    } catch (e) {}
  }

  @Builder
  address(label: string, value: string) {
    if (value) {
      Row({ space: 10 }) {
        Column({ space: 3 }) {
          Text(label).fontSize(12).fontColor('#A6BFC5')
          Text(value).fontSize(15).fontColor('#F4FBFA').copyOption(CopyOptions.LocalDevice)
        }.layoutWeight(1).alignItems(HorizontalAlign.Start)
        Button('复制').height(34).fontSize(13).backgroundColor('#28525C').fontColor('#E2FAF5')
          .accessibilityText('复制' + label).onClick(() => { this.copy(value) })
      }.width('100%')
    }
  }

  @Builder
  details(p: Peer) {
    Divider().color('#34545D')
    this.address('MagicDNS 名称', p.DNSName)
    this.address('IPv4', p.IPv4)
    this.address('IPv6', p.IPv6)
    if (p.Owner || p.Tags?.length) {
      Text(p.Owner || (p.Tags || []).join('  ·  ')).fontSize(14).fontColor('#DEECEF')
    }
    if (p.Routes?.length) {
      Text('子网  ' + (p.Routes || []).join('  ·  ')).fontSize(14).fontColor('#DEECEF')
        .copyOption(CopyOptions.LocalDevice)
    }
    if (p.ExitID || p.Location) {
      Text((p.ExitID ? '出口节点  ' : '') + (p.Location || '')).fontSize(14).fontColor('#DEECEF')
    }
    if (p.LastSeen && !p.Online) {
      Text('最后在线  ' + dateLabel(p.LastSeen)).fontSize(14).fontColor('#B7CFD4')
    }
    if (p.Expired || p.KeyExpiry) {
      Text(p.Expired ? '节点密钥已到期' : '密钥到期  ' + dateLabel(p.KeyExpiry || 0))
        .fontSize(14).fontColor(p.Expired || (p.KeyExpiry || 0) - Date.now() < 604800000 ? '#FFD5C2' : '#B7CFD4')
    }
  }

  @Builder
  localCard() {
    Column({ space: 12 }) {
      Row({ space: 10 }) {
        Column({ space: 4 }) {
          Text('本机  ·  HarmonyOS').fontSize(13).fontColor('#63E5C5')
          Text(this.local.Node.Name || this.local.Hostname).fontSize(18).fontWeight(FontWeight.Medium)
            .fontColor('#F4FBFA')
        }.layoutWeight(1).alignItems(HorizontalAlign.Start)
        Button(this.selected === 'self' || this.focusID === 'self' ? '收起' : '本机详情').id('localDetails').height(36).fontSize(14)
          .backgroundColor('#28525C').fontColor('#E2FAF5').onClick(() => this.toggle('self'))
      }.width('100%')
      if (this.local.Node.KeyExpiry && this.local.Node.KeyExpiry - Date.now() < 604800000) {
        Text(this.local.Node.KeyExpiry <= Date.now() ? '密钥已到期，请重新登录' :
          '密钥将在 ' + dateLabel(this.local.Node.KeyExpiry) + ' 到期').fontSize(14).fontColor('#FFD5C2')
      }
      if (this.local.Health?.length) {
        Column({ space: 8 }) {
          Text('网络健康  ·  ' + this.local.Health!.length + ' 项提示').id('healthCount')
            .fontColor('#F4FBFA').fontSize(15).fontWeight(FontWeight.Medium)
          ForEach(this.local.Health || [], (code: string) => {
            Row({ space: 8 }) {
              Column({ space: 3 }) {
                if (this.local.HealthHigh?.includes(code)) {
                  Text('严重异常').id('high-' + code).fontSize(13).fontColor('#FFBB98')
                } else if (this.local.HealthImpacts?.includes(code)) {
                  Text('影响连接').id('impact-' + code).fontSize(13).fontColor('#FFD5C2')
                }
                Text(healthLabel(code)).id('health-' + code).fontSize(14).lineHeight(21)
                  .fontColor('#DEECEF').copyOption(CopyOptions.LocalDevice)
              }.layoutWeight(1).alignItems(HorizontalAlign.Start)
              Button('复制').id('copyHealth-' + code).height(32).fontSize(13)
                .backgroundColor('#28525C').accessibilityText('复制网络健康提示')
                .onClick(() => { this.copy(healthLabel(code)) })
            }.width('100%')
          }, (code: string) => code)
        }.alignItems(HorizontalAlign.Start).width('100%').padding(12).backgroundColor('#102D37').borderRadius(12)
      } else if (this.selected === 'self' || this.focusID === 'self') {
        Text('网络健康  ·  未检测到异常').id('healthy').fontSize(14).fontColor('#63E5C5')
      }
      if (this.selected === 'self' || this.focusID === 'self') {
        if (this.usage) {
          Text(this.usage).id('sessionUsage').fontSize(14).lineHeight(22).fontColor('#DEECEF')
        }
        this.details(this.local.Node)
        if (this.local.Tailnet) {
          Text('网络  ' + this.local.Tailnet).fontSize(14).fontColor('#B7CFD4')
        }
        Text('Go 核心  ' + this.local.Version).fontSize(13).fontColor('#B7CFD4')
          .copyOption(CopyOptions.LocalDevice)
        Divider().color('#34545D')
        Row({ space: 10 }) {
          Column({ space: 3 }) {
            Text('允许入站连接').fontSize(16).fontColor('#F4FBFA')
            Text('关闭后，其他节点无法主动连接本机，文件接收也会受限。').fontSize(13).fontColor('#B7CFD4')
          }.layoutWeight(1).alignItems(HorizontalAlign.Start)
          Button(this.local.ShieldsUp ? '已阻止' : '已允许').id('incoming').enabled(!this.locked && !this.managedIncoming).height(36)
            .fontSize(14).backgroundColor(this.local.ShieldsUp ? '#28525C' : '#00715F')
            .onClick(() => this.submit('shields', '', !this.local.ShieldsUp, ''))
        }.width('100%')
        if (this.managedName) {
          Text('本机名称由组织设置').fontSize(14).fontColor('#B7CFD4')
        } else if (this.editing) {
          TextInput({ text: this.name, placeholder: '设备名称' }).id('deviceName').maxLength(63)
            .onChange((name: string) => { this.name = name })
          Text('使用英文字母、数字和中间的连字符。管理端可能覆盖本机名称。').fontSize(13).fontColor('#B7CFD4')
          Row({ space: 10 }) {
            Button('保存名称').id('saveName').height(38).fontSize(14).backgroundColor('#63E5C5')
              .fontColor('#102D37').enabled(!this.locked && validDeviceName(this.name))
              .onClick(() => {
                this.submit('rename', '', false, this.name)
                this.editing = false
              })
            Button('取消').height(38).fontSize(14).backgroundColor('#28525C').onClick(() => { this.editing = false })
          }
        } else {
          Button('修改本机名称').id('rename').height(38).fontSize(14).backgroundColor('#28525C')
            .enabled(!this.locked).onClick(() => {
              this.name = this.local.Hostname
              this.editing = true
            })
        }
      }
    }.alignItems(HorizontalAlign.Start).width('100%').padding(16).backgroundColor('#173B45').borderRadius(16)
  }

  private showMenu(p: Peer): void {
    this.menuSession = this.session
    this.menuTarget = this.menuTarget?.ID === p.ID ? undefined : p
  }

  private quickAction(action: string, value: string = ''): void {
    const p = this.menuTarget
    const session = this.menuSession
    this.menuTarget = undefined
    if (!p) {
      return
    }
    if (!this.allowMenu(session, p)) {
      try {
        this.getUIContext().getPromptAction().showToast({ message: '设备状态已变化，请重新选择' })
      } catch (e) {}
      return
    }
    if (action === 'copy') {
      this.copy(value)
    } else if (!this.locked && action === 'favorite') {
      this.submit('favorite', p.ID, !p.Favorite, '')
    } else if (!this.locked && action === 'ping' && p.Online && !p.Expired && !this.ping?.Running) {
      this.selected = p.ID
      this.editing = false
      this.submit('ping', p.ID, false, '')
    }
  }

  @Builder
  copyAction(label: string, key: string, address: string) {
    if (address) {
      Button(label).id(key).fontSize(13).height(36).layoutWeight(1).padding(4)
        .fontColor('#E2FAF5').backgroundColor('#28525C').accessibilityText('复制' + label)
        .onClick(() => this.quickAction('copy', address))
    }
  }

  @Builder
  quickMenu(p: Peer) {
    Column({ space: 10 }) {
      Row({ space: 8 }) {
        if (p.Online && !p.Expired) {
          Button('Ping').id('menuPing').layoutWeight(1).fontSize(14).height(36)
            .fontColor('#102D37').backgroundColor('#63E5C5').enabled(!this.locked && !this.ping?.Running)
            .onClick(() => this.quickAction('ping'))
        }
        Button(p.Favorite ? '取消收藏' : '收藏设备').id('menuFavorite').layoutWeight(1).fontSize(14)
          .height(36).fontColor('#E2FAF5').backgroundColor('#28525C').enabled(!this.locked)
          .onClick(() => this.quickAction('favorite'))
      }.width('100%')
      Row({ space: 6 }) {
        Text('复制').fontSize(13).fontColor('#B7CFD4')
        this.copyAction('域名', 'menuDNS', p.DNSName)
        this.copyAction('IPv4', 'menuIPv4', p.IPv4)
        this.copyAction('IPv6', 'menuIPv6', p.IPv6)
      }.width('100%')
    }.width('100%')
  }

  @Builder
  peerCard(p: Peer, i: number) {
    Column({ space: 12 }) {
      Row({ space: 8 }) {
        Row({ space: 8 }) {
          Row().width(9).height(9).borderRadius(5).backgroundColor(p.Online ? '#63E5C5' : '#78979E')
          Column({ space: 4 }) {
            Text((p.Favorite ? '★  ' : '') + (p.Name || p.IPv4 || p.IPv6))
              .fontSize(17).fontWeight(FontWeight.Medium).fontColor('#F4FBFA').maxLines(2)
              .textOverflow({ overflow: TextOverflow.Ellipsis })
            Text((p.Online ? '在线' : '离线') + (p.OS ? '  ·  ' + p.OS : '') + '  ·  ' + (p.IPv4 || p.IPv6))
              .fontSize(13).fontColor('#B7CFD4')
          }.alignItems(HorizontalAlign.Start).layoutWeight(1)
          Text(this.selected === p.ID || this.focusID === p.ID ? '收起' : '详情').fontSize(14).fontColor('#9BEFD9')
        }.layoutWeight(1).id('peer' + i).onClick(() => this.toggle(p.ID))
          .gesture(LongPressGesture({ duration: 420 }).onAction(() => { this.showMenu(p) }))
        Button(this.menuTarget?.ID === p.ID ? '关闭' : '更多').id('peerMore' + i).width(52).height(38)
          .fontSize(14).padding(4).fontColor('#E2FAF5').backgroundColor('#28525C')
          .accessibilityText((this.menuTarget?.ID === p.ID ? '关闭' : '打开') + p.Name + ' 的更多操作')
          .onClick(() => this.showMenu(p))
      }.width('100%')
      if (this.menuTarget?.ID === p.ID) {
        this.quickMenu(this.menuTarget!)
      }
      if (this.selected === p.ID || this.focusID === p.ID) {
        this.details(p)
        if (p.Path && this.ping?.ID !== p.ID) {
          Text(pathLabel(p.Path, p.Region || '')).fontSize(14).fontColor('#63E5C5')
        }
        Row({ space: 8 }) {
          Button(p.Favorite ? '取消收藏' : '收藏').id('favorite').height(36).fontSize(14)
            .backgroundColor('#28525C').enabled(!this.locked)
            .onClick(() => this.submit('favorite', p.ID, !p.Favorite, ''))
          if (this.ping?.Running && this.ping.ID === p.ID) {
            Button('停止 Ping').id('stopPing').height(36).fontSize(14).backgroundColor('#28525C')
              .enabled(!this.locked).onClick(() => this.submit('stop-ping', p.ID, false, ''))
          } else if (p.Online && !p.Expired) {
            Button('Ping').id('ping').height(36).fontSize(14).backgroundColor('#63E5C5')
              .fontColor('#102D37').enabled(!this.locked)
              .onClick(() => this.submit('ping', p.ID, false, ''))
          }
        }
        if (this.ping && this.ping.ID === p.ID) {
          PingChart({ result: this.ping })
        }
        if (p.Online && !p.Expired && (p.Port4 || p.Port6)) {
          Button('测试 TCP 和 DNS').id('testPeer').height(36).fontSize(14).backgroundColor('#28525C')
            .fontColor('#E2FAF5').enabled(!this.locked && !this.testing).onClick(() => this.testPeer(p))
        }
        if (this.testDevice === (p.IPv4 || p.IPv6)) {
          Text(this.testResult).id('peerResult').fontSize(14).fontColor('#63E5C5')
        }
      }
    }.width('100%').alignItems(HorizontalAlign.Start).padding(16).backgroundColor('#173B45').borderRadius(16)
  }

  @Builder
  deviceList() {
    Column({ space: 12 }) {
      this.localCard()
      Search({ value: this.query, placeholder: '搜索名称、地址、用户或标签' }).id('deviceSearch').height(44)
        .backgroundColor('#E4EFED').fontColor('#102D37').placeholderColor('#416069')
        .onChange((value: string) => {
          this.menuTarget = undefined
          this.query = value
          this.limit = 32
        })
      Row({ space: 8 }) {
        ForEach(['全部', '在线', '收藏'], (mode: string, index: number) => {
          Button(mode).id('filter' + index).height(34).fontSize(14)
            .backgroundColor(mode === this.filter ? '#63E5C5' : '#214652')
            .fontColor(mode === this.filter ? '#102D37' : '#E2FAF5')
            .onClick(() => {
              this.menuTarget = undefined
              this.filter = mode
              this.limit = 32
            })
        })
        Blank()
        Text(this.items().length + ' 台').id('peerCount').fontSize(14).fontColor('#B7CFD4')
      }.width('100%')
      if (!this.items().length) {
        Text(this.peers.length ? '没有符合条件的设备' : '当前网络暂无其他可见设备')
          .fontSize(15).fontColor('#B7CFD4').padding(10)
      }
      ForEach(deviceRows(this.items(), this.limit), (row: DeviceRow, i: number) => {
        Column({ space: 8 }) {
          if (row.heading) {
            Text(row.heading).id('peerHeading' + i).fontSize(14).fontWeight(FontWeight.Medium)
              .fontColor('#A7DAD5').maxLines(2).textOverflow({ overflow: TextOverflow.Ellipsis })
          }
          this.peerCard(row.peer, i)
        }.width('100%').alignItems(HorizontalAlign.Start)
      }, (row: DeviceRow, i: number) => i + ':' + JSON.stringify(row))
      if (this.items().length > this.limit) {
        Button('显示更多设备').height(38).backgroundColor('#28525C').onClick(() => { this.limit += 32 })
      }
    }.width('100%').alignItems(HorizontalAlign.Start)
  }

  build() {
    Column({ space: 12 }) {
      if (this.focusID) {
        Button('返回设备列表').id('closeDeviceLink').fontSize(14).height(36)
          .backgroundColor('#28525C').onClick(() => { this.closeFocus() })
        if (this.focusID === 'self') {
          this.localCard()
        } else {
          ForEach(this.peers.filter((p: Peer) => p.ID === this.focusID), (p: Peer) => {
            this.peerCard(p, 0)
          }, (p: Peer) => JSON.stringify(p))
        }
      } else {
        this.deviceList()
      }
    }.width('100%').alignItems(HorizontalAlign.Start)
  }
}
