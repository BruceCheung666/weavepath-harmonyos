import { AppPolicy, BundleEdit, bundleLimit, droppedBundles, pasteBundles, policyIssue, policyLabel } from '../vpn/AppPolicy'
import { copyLocal } from '../vpn/Clipboard'

@Component
export struct AppPolicyPanel {
  @Prop rule: AppPolicy
  @Prop locked: boolean
  save: (policy: AppPolicy) => boolean = () => false
  @State editing: boolean = false
  @State mode: string = 'all'
  @State pendingMode: string = ''
  @State bundles: string[] = []
  @State input: string = ''
  @State filter: string = ''
  @State error: string = ''
  @State feedback: string = ''

  private begin(): void {
    this.pendingMode = ''
    this.mode = this.rule.Mode === 'invalid' ? 'all' : this.rule.Mode
    this.bundles = this.rule.Bundles.slice()
    this.input = ''
    this.filter = ''
    this.error = ''
    this.feedback = ''
    this.editing = true
  }

  private choose(mode: string, confirmed: boolean = false): void {
    if (this.locked || mode === this.mode) {
      return
    }
    // Never invert the meaning of an existing application list. As in
    // Android, the user must select the applications anew in the other mode.
    if (!confirmed && (this.bundles.length > 0 || this.input.trim().length > 0)) {
      this.pendingMode = mode
      return
    }
    this.mode = mode
    this.pendingMode = ''
    this.bundles = []
    this.input = ''
    this.filter = ''
    this.feedback = ''
    this.error = ''
  }

  private applyEdit(edit: BundleEdit): boolean {
    this.feedback = ''
    this.error = edit.error
    if (this.error || this.locked) {
      return false
    }
    this.feedback = '已添加 ' + (edit.list.length - this.bundles.length) + ' 个应用，保存前请核对包名'
    this.bundles = edit.list
    this.filter = ''
    return true
  }

  private add(name: string, clear: boolean): void {
    if (this.applyEdit(pasteBundles({ Mode: this.mode, Bundles: this.bundles }, name)) && clear) {
      this.input = ''
    }
  }

  private drop(event: DragEvent): void {
    let added = false
    try {
      if (this.editing && !this.locked && !this.pendingMode && this.mode !== 'all') {
        const records = event.getData().getRecords()
        added = this.applyEdit(droppedBundles({ Mode: this.mode, Bundles: this.bundles }, records))
      }
    } catch (e) {
      this.error = '无法读取应用图标，请输入鸿蒙包名'
    }
    event.setResult(added ? DragResult.DRAG_SUCCESSFUL : DragResult.DRAG_FAILED)
  }

  private matches(): string[] {
    const term = this.filter.trim().toLowerCase()
    return this.bundles.filter((name: string) => name.toLowerCase().includes(term))
  }

  private commit(): void {
    if (this.locked || this.pendingMode) {
      return
    }
    const next: AppPolicy = { Mode: this.mode, Bundles: this.mode === 'all' ? [] : this.bundles.slice() }
    this.error = policyIssue(next)
    if (!this.error && this.input.trim() && this.mode !== 'all') {
      this.error = '请先添加输入的包名，或清空输入框'
    }
    if (!this.error && this.save(next)) {
      this.editing = false
    }
  }

  build() {
    Column({ space: 12 }) {
      Row({ space: 12 }) {
        Column({ space: 4 }) {
          Text('应用分流').fontSize(17).fontWeight(FontWeight.Medium).fontColor('#F4FBFA')
          Text(policyLabel(this.rule)).id('appPolicyLabel').fontSize(14).fontColor('#B7CFD4')
        }.alignItems(HorizontalAlign.Start).layoutWeight(1)
        Button(this.editing ? '取消' : '编辑').id('appPolicyEdit').height(36)
          .backgroundColor('#28525C').fontSize(14).fontColor('#E2FAF5').enabled(!this.locked)
          .onClick(() => {
            if (this.editing) {
              this.editing = false
            } else {
              this.begin()
            }
          })
      }.width('100%')
      if (this.rule.Mode === 'invalid') {
        Text(policyIssue(this.rule)).fontSize(14).fontColor('#FFD5C2')
      }
      if (this.editing && this.pendingMode) {
        Text('切换到「' + (this.pendingMode === 'include' ? '仅所选' :
          this.pendingMode === 'exclude' ? '排除所选' : '全部') + '」？').id('appSwitchTitle')
          .fontSize(16).fontWeight(FontWeight.Medium).fontColor('#F4FBFA')
        Text('将清空正在编辑的名单和未添加的包名。' + (this.pendingMode === 'include' ?
          '请重新选择使用 VPN 的应用，其他应用会绕过 VPN。' : this.pendingMode === 'exclude' ?
          '请重新选择绕过 VPN 的应用，其他应用将使用 VPN。' : '所有应用都可使用 VPN 路由。') +
          '保存前不会改变原设置。').fontSize(14).lineHeight(21).fontColor('#FFD5C2')
        Row({ space: 8 }) {
          Button('保留名单').id('keepApps').height(38).layoutWeight(1).fontSize(14)
            .backgroundColor('#28525C').onClick(() => { this.pendingMode = '' })
          Button('清空并切换').id('switchApps').height(38).layoutWeight(1).fontSize(14)
            .fontColor('#102D37').backgroundColor('#FFB5A5').enabled(!this.locked)
            .onClick(() => this.choose(this.pendingMode, true))
        }.width('100%')
      } else if (this.editing) {
        Row({ space: 6 }) {
          ForEach(['all', 'include', 'exclude'], (mode: string, i: number) => {
            Button(i === 0 ? '全部' : (i === 1 ? '仅所选' : '排除所选'))
              .id('appMode' + i).height(36).layoutWeight(1).fontSize(13)
              .backgroundColor(this.mode === mode ? '#63E5C5' : '#28525C')
              .fontColor(this.mode === mode ? '#102D37' : '#E2FAF5')
              .enabled(!this.locked).onClick(() => this.choose(mode))
          })
        }.width('100%')
        if (this.mode === 'all') {
          Text('所有应用都可使用 VPN 路由。保存会清空分流名单。').fontSize(14).lineHeight(21).fontColor('#CDE4E8')
        } else {
          Text(this.mode === 'include' ? '仅名单内的应用和本应用使用 VPN。其他应用将绕过 VPN，包括出口节点。' :
            '名单中的应用将绕过 VPN 和出口节点。其余应用继续使用 VPN 路由。')
            .fontSize(14).lineHeight(21).fontColor('#FFD5C2')
          Text('对本机所有账号生效。可批量粘贴鸿蒙包名，用换行、逗号或空格分隔。请核对安装状态。')
            .fontSize(13).lineHeight(20).fontColor('#B7CFD4')
          Row({ space: 8 }) {
            TextArea({ text: this.input, placeholder: '例如 com.example.app' }).id('appBundle').maxLength(65536)
              .layoutWeight(1).height(60).fontSize(14).backgroundColor('#F4FBFA').fontColor('#102D37')
              .onChange((text: string) => { this.input = text })
            Button('添加').height(38).fontSize(14).backgroundColor('#28525C').id('addBundle')
              .enabled(!!this.input.trim() && !this.locked).onClick(() => this.add(this.input, true))
          }.width('100%')
          Text('也可从支持拖放的应用拖入图标').id('appDrop')
            .width('100%').padding(12).fontSize(14).textAlign(TextAlign.Center).fontColor('#B4F5E6')
            .border({ color: '#528684', width: 1, radius: 12, style: BorderStyle.Dashed })
            .allowDrop(['openharmony.app-item']).onDrop((event: DragEvent) => this.drop(event))
          Row({ space: 8 }) {
            Button('添加华为浏览器').id('addBrowser').height(34).fontSize(13).backgroundColor('#28525C')
              .enabled(!this.locked && !this.bundles.includes('com.huawei.hmos.browser'))
              .onClick(() => this.add('com.huawei.hmos.browser', false))
            if (this.bundles.length) {
              Button('复制名单').id('copyApps').height(34).fontSize(13).backgroundColor('#28525C')
                .onClick(async () => { this.feedback = await copyLocal(this.bundles.join('\n')) })
            }
            Blank()
            Text(this.bundles.length + ' / ' + bundleLimit(this.mode)).fontSize(14).fontColor('#B7CFD4')
          }.width('100%')
        }
        if (this.error) {
          Text(this.error).id('appPolicyError').fontSize(14).fontColor('#FFD5C2')
        } else if (this.feedback) {
          Text(this.feedback).id('appPolicyFeedback').fontSize(14).fontColor('#B4F5E6')
        }
        Button('保存分流设置').id('appPolicySave').height(42).width('100%').fontSize(15).enabled(!this.locked)
          .backgroundColor('#63E5C5').fontColor('#102D37').onClick(() => this.commit())
        if (this.mode !== 'all') {
          if (this.bundles.length > 5 || this.filter) {
            TextInput({ text: this.filter, placeholder: '搜索已添加的应用' }).id('appSearch').maxLength(128)
              .height(42).fontSize(14).backgroundColor('#F4FBFA').fontColor('#102D37')
              .onChange((text: string) => { this.filter = text })
            if (!this.matches().length) {
              Text('没有匹配的包名').fontSize(14).fontColor('#B7CFD4')
            }
          }
          ForEach(this.matches(), (item: string, i: number) => {
            Row({ space: 8 }) {
              Text(item).id('appItem' + i).fontSize(14).fontColor('#F4FBFA').layoutWeight(1).copyOption(CopyOptions.LocalDevice)
              Button('移除').id('removeApp' + i).fontSize(13).height(32).backgroundColor('#28525C')
                .fontColor('#FFD5C2').enabled(!this.locked).onClick(() => {
                  this.bundles = this.bundles.filter((name: string) => name !== item)
                  this.error = ''
                  this.feedback = ''
                })
            }.width('100%')
          }, (name: string, i: number) => name + i)
        }
      }
    }.width('100%').alignItems(HorizontalAlign.Start)
  }
}
