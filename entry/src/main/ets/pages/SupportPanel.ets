import { common } from '@kit.AbilityKit'
import { util } from '@kit.ArkTS'
import { deviceInfo } from '@kit.BasicServicesKit'
import { VERSION_NAME } from 'BuildProfile'
import type { Snapshot, SupportStatus } from '../vpn/Client'
import { copyLocal } from '../vpn/Clipboard'
import { reportText } from '../vpn/Diagnostics'
import { discard, newToken, saveDocument } from '../vpn/FileTransfers'
import { writeContent } from '../vpn/Inline'
import { read } from '../vpn/Session'

@Component
export struct SupportPanel {
  @Prop @Watch('clear') session: string
  @Prop managed: boolean
  @Prop remote: SupportStatus | undefined = undefined
  @Prop locked: boolean = true
  submit: (session: string, command: string, enabled: boolean) => void = () => {}
  @State consent: string = ''
  @State report: string = ''
  @State about: boolean = false
  @State message: string = ''
  @State busy: boolean = false
  private revision: number = 0

  private context(): common.UIAbilityContext {
    return this.getUIContext().getHostContext() as common.UIAbilityContext
  }

  private clear(): void {
    this.revision++
    this.consent = ''
    this.report = ''
    this.message = ''
  }

  aboutToDisappear(): void {
    this.clear()
  }

  private generate(): void {
    this.clear()
    let status: Snapshot | undefined = undefined
    try {
      const raw = read(this.context().filesDir)
      const snap = JSON.parse(raw) as Snapshot
      if ((snap.ExitSession || '') === this.session) {
        status = snap
      }
    } catch (e) {}
    this.report = reportText(status, Date.now(), VERSION_NAME, deviceInfo.sdkApiVersion, this.managed)
  }

  private async copy(): Promise<void> {
    const revision = this.revision
    const outcome = await copyLocal(this.report)
    if (revision === this.revision) {
      this.message = outcome
    }
  }

  private async save(): Promise<void> {
    if (this.busy || !this.report) {
      return
    }
    this.busy = true
    const revision = this.revision
    const text = this.report
    let path = ''
    let result = '报告未保存'
    try {
      const ctx = this.context()
      path = ctx.cacheDir + '/diagnostic-' + newToken()
      await writeContent(path, text)
      if (revision !== this.revision) {
        return
      }
      const saved = await saveDocument(ctx, { Name: 'WeavePath-report.txt',
        Size: new util.TextEncoder().encodeInto(text).length }, path, () => revision === this.revision)
      result = saved ? '报告已保存' : '已取消保存'
    } catch (e) {
      result = '无法保存报告，请检查文件权限和可用空间。'
    } finally {
      if (path) {
        await discard(path)
      }
      if (revision === this.revision) {
        this.message = result
      }
      this.busy = false
    }
  }

  private async web(url: string): Promise<void> {
    try {
      await this.context().openLink(url, { appLinkingOnly: false })
    } catch (e) {
      this.message = '浏览器打开失败'
    }
  }

  @Builder
  link(title: string, address: string) {
    Text(title + ' ↗').fontColor('#63E5C5').fontSize(15).padding({ top: 7, bottom: 7 })
      .onClick(() => { this.web(address) })
  }

  @Builder
  diagnosticSession() {
    Row({ space: 8 }) {
      Column({ space: 4 }) {
        Text('临时远程诊断').fontSize(17).fontColor('#F4FBFA')
        Text(!this.remote!.Until ? '默认关闭，仅限本次连接。' :
          '已上传 ' + this.remote!.Uploaded + ' 次 · ' + new Date(this.remote!.Until).toLocaleTimeString() + ' 自动停止')
          .id('diagnosticState').fontSize(14).lineHeight(21).fontColor('#B7CFD4')
      }.layoutWeight(1).alignItems(HorizontalAlign.Start)
      if (this.remote!.Until) {
        Button('停止').id('endDiagnostics').height(36).fontSize(14).enabled(!this.locked)
          .backgroundColor('#28525C').onClick(() => this.submit(this.session, 'diagnostics', false))
      } else if (!this.consent) {
        Button('了解并开启').id('startDiagnostics').height(36).fontSize(14).enabled(!this.locked)
          .backgroundColor('#28525C').onClick(() => { this.consent = this.session })
      }
    }.width('100%')
    if (this.remote!.Until) {
      Button(this.remote!.Sending ? '正在上传…' : '上传诊断并生成问题编号').id('bugReport').height(40)
        .width('100%').backgroundColor('#00715F').enabled(!this.locked && !this.remote!.Sending)
        .onClick(() => this.submit(this.session, 'bug-report', false))
      if (this.remote!.Error) {
        Text(this.remote!.Error).id('diagnosticError').fontSize(14).fontColor('#FFD5C2')
      }
      if (this.remote!.Report) {
        Text(this.remote!.Report).id('bugId').fontSize(14).lineHeight(22).fontColor('#E2FAF5')
          .wordBreak(WordBreak.BREAK_ALL).copyOption(CopyOptions.LocalDevice)
        Text('可长按复制编号给支持人员。停止诊断前请记下编号。').fontSize(14).fontColor('#B7CFD4')
      }
    } else if (this.consent === this.session && this.consent) {
      Text('确认后立即向 Tailscale 的 log.tailscale.com 上传一次，此后每分钟一次，最长 15 分钟。断开、切换账号或离线时停止。')
        .id('diagnosticNotice').fontSize(14).lineHeight(22).fontColor('#FFD5C2')
      Text('上传时间、应用平台、告警数量、MagicDNS、出口和文件共享的开关状态。服务端可见来源 IP 和临时日志标识。另点生成编号才发送问题标记。')
        .fontSize(14).lineHeight(22).fontColor('#E2FAF5')
      Text('不上传原始日志、本机报告、账号、设备名、文件内容或密钥。停止后已发送的记录仍可能保留在服务端。')
        .fontSize(14).lineHeight(22).fontColor('#E2FAF5')
      this.link('查看 Tailscale 日志说明', 'https://tailscale.com/docs/features/logging')
      Row({ space: 12 }) {
        Button('取消').id('cancelDiagnostics').layoutWeight(1).height(40).backgroundColor('#28525C')
          .onClick(() => { this.consent = '' })
        Button('开启 15 分钟').id('allowDiagnostics').layoutWeight(1).height(40).enabled(!this.locked)
          .backgroundColor('#00715F').onClick(() => {
            const session = this.consent
            this.consent = ''
            this.submit(session, 'diagnostics', true)
          })
      }.width('100%')
    }
  }

  build() {
    Column({ space: 12 }) {
      Row({ space: 8 }) {
        Column({ space: 4 }) {
          Text('问题报告').fontSize(17).fontColor('#F4FBFA')
          Text('仅在本机生成，核对后可复制或保存。').fontSize(14).lineHeight(21).fontColor('#B7CFD4')
        }.layoutWeight(1).alignItems(HorizontalAlign.Start)
        Button(this.report ? '收起' : '生成报告').id('reportGenerate').fontSize(14).height(36)
          .backgroundColor('#28525C').enabled(!this.busy).onClick(() => {
            if (this.report) {
              this.clear()
            } else {
              this.generate()
            }
          })
      }.width('100%')
      if (this.report) {
        Text(this.report).id('reportBody').fontSize(14).lineHeight(22).fontColor('#E2FAF5')
          .width('100%').padding(14).borderRadius(12).backgroundColor('#173B45')
        Text('请核对内容。仅在你主动复制或保存时导出。').fontSize(14).fontColor('#B7CFD4')
        Row({ space: 8 }) {
          Button('复制').id('reportCopy').fontSize(14).height(38).layoutWeight(1)
            .backgroundColor('#28525C').onClick(() => { this.copy() })
          Button('保存到…').id('reportSave').fontSize(14).height(38).layoutWeight(1)
            .backgroundColor('#00715F').enabled(!this.busy).onClick(() => { this.save() })
          Button('刷新').id('reportRefresh').fontSize(14).height(38).layoutWeight(1)
            .backgroundColor('#28525C').enabled(!this.busy).onClick(() => { this.generate() })
        }.width('100%')
      }
      if (this.remote && !this.managed && this.session) {
        this.diagnosticSession()
      }
      if (this.message) {
        Text(this.message).fontSize(14).fontColor('#CDE4E8')
      }
      Divider().color('#34545D')
      Row({ space: 8 }) {
        Column({ space: 4 }) {
          Text('关于织径').fontSize(17).fontColor('#F4FBFA')
          Text('WeavePath  ' + VERSION_NAME + '  ·  cld.pub').fontSize(14).fontColor('#B7CFD4')
        }.layoutWeight(1).alignItems(HorizontalAlign.Start)
        Button(this.about ? '收起' : '隐私与帮助').id('aboutToggle').fontSize(14).height(36)
          .backgroundColor('#28525C').onClick(() => { this.about = !this.about })
      }.width('100%')
      if (this.about) {
        Text('织径是独立开发的非官方客户端。连接时会与所选协调服务器交换登录、设备和网络信息，按需使用中继。出口节点可接触经它转发的流量。')
          .id('privacySummary').fontSize(14).lineHeight(22).fontColor('#CDE4E8')
        Text('本机加密保存节点凭据。收件箱保存在应用沙箱，退出或移除账号前请另存文件。下载目录中的副本和已导出的报告由你管理。')
          .fontSize(14).lineHeight(22).fontColor('#CDE4E8')
        Text('以下为 Tailscale 官方服务的外部链接。').fontSize(14).fontColor('#B7CFD4')
        this.link('使用指南', 'https://tailscale.com/kb/')
        this.link('故障排查', 'https://tailscale.com/kb/1023/troubleshooting')
        this.link('Tailscale 隐私政策', 'https://tailscale.com/privacy-policy/')
        this.link('Tailscale 服务条款', 'https://tailscale.com/terms')
      }
    }.width('100%').alignItems(HorizontalAlign.Start)
  }
}
