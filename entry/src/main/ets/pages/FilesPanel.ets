import { common } from '@kit.AbilityKit'
import { BUNDLE_NAME } from 'BuildProfile'
import { copyFeedback, writeLocal } from '../vpn/Clipboard'
import { browserOrigin, Inline, inlineCandidate, previewContent } from '../vpn/Inline'
import { previewDocument, previewMime } from '../vpn/DocumentPreview'
import { Peer } from '../vpn/Client'
import { canAcknowledge, choose, discard, Document, downloadCaption, DropState, enableDownloads, fileSize, inboxItems, incomingLabel, MAX_BATCH, newToken, prepareUpload, recipients,
  openDownloads, saveDocument, Selection, transferPath, inlineItem, sharedText } from '../vpn/FileTransfers'

@Component
export struct FilesPanel {
  @Prop files: DropState
  @Prop peers: Peer[]
  @Prop @Watch('sessionChanged') session: string
  @Prop ack: number
  @Prop locked: boolean
  @Prop blocked: boolean
  @Prop lab: boolean = false
  @Prop inboxFirst: boolean = false
  @Prop @Watch('dismissOpen') visible: boolean = false
  showSend: () => void = () => {}
  @StorageLink('pendingShare') shared: string = ''
  submit: (session: string, action: string, id: string, item: Document, token: string) => number = () => 0
  setAutomatic: (session: string, enabled: boolean) => number = () => 0
  read: (session: string, name: string, revision: string) => void = () => {}
  @State confirmDownloads: boolean = false
  @State folderError: boolean = false
  @State composing: boolean = false
  @State draft: string = ''
  @State preview?: Inline = undefined
  @State previewName: string = ''
  @State opening: string = ''
  @State reviewing: string = ''
  @State selected: Selection[] = []
  @State target: string = ''
  @State message: string = ''
  @State busy: boolean = false
  @State sending: boolean = false
  @State stoppingBatch: boolean = false
  @State deleting: string = ''
  @State unreadOnly: boolean = false
  @State search: string = ''
  private closed: boolean = false
  private aborted: boolean = false

  aboutToAppear(): void {
    this.closed = false
  }

  aboutToDisappear(): void {
    this.closed = true
    this.sessionChanged()
  }

  private sessionChanged(): void {
    this.aborted = true
    this.selected = []
    this.target = ''
    this.deleting = ''
    this.unreadOnly = false
    this.confirmDownloads = false
    this.folderError = false
    this.composing = false
    this.draft = ''
    this.preview = undefined
    this.previewName = ''
    this.dismissOpen()
    this.message = ''
    this.search = ''
  }

  private context(): common.UIAbilityContext {
    return this.getUIContext().getHostContext() as common.UIAbilityContext
  }

  private current(session: string): boolean {
    return !this.closed && !this.aborted && !!session && this.session === session
  }

  private active(): boolean {
    return !!this.files.Job && !this.files.Job.Finished
  }

  private targets(): Peer[] {
    return recipients(this.peers, this.files.Recent || [], this.search)
  }

  private async changeDownloads(enabled: boolean): Promise<void> {
    if (this.locked || this.busy) {
      return
    }
    const session = this.session
    this.busy = true
    this.aborted = false
    this.message = ''
    this.folderError = false
    this.confirmDownloads = false
    try {
      if (enabled && !(await enableDownloads(this.context()))) {
        throw new Error('下载目录不可用')
      }
      if (this.current(session) && !this.setAutomatic(session, enabled)) {
        this.message = '设置未提交，请重试。'
      }
    } catch (e) {
      if (this.current(session)) {
        this.message = '未能打开本应用的下载目录，仍可逐个另存为。'
      }
    } finally {
      this.busy = false
    }
  }

  private destination(): Peer | undefined {
    return this.peers.find((p: Peer) => p.ID === this.target && p.CanSend === true)
  }

  private async selectFiles(shared: string): Promise<void> {
    const session = this.session
    this.busy = true
    this.aborted = false
    this.message = ''
    try {
      const selected = await choose(this.context(), shared)
      if (this.current(session) && selected.length) {
        this.selected = selected
        this.target = ''
        this.search = ''
        this.composing = false
        this.draft = ''
        if (shared && shared === this.shared) {
          this.shared = ''
        }
      }
    } catch (e) {
      if (this.current(session)) {
        this.message = '未读取文件，请检查文件名和临时访问权限，或重新选择。'
      }
    } finally {
      this.busy = false
    }
  }

  private compose(): void {
    try {
      this.selected = [inlineItem(this.draft)]
      this.target = ''
      this.search = ''
      this.composing = false
      this.draft = ''
      this.message = ''
    } catch (e) {
      this.message = '请检查文字长度和格式，最多 64 KiB。'
    }
  }

  private acknowledge(session: string, item: Document, revision: string): void {
    if (this.current(session) && !this.locked && canAcknowledge(this.files, item, revision)) {
      this.read(session, item.Name, revision)
      this.dismissOpen()
    }
  }

  private async copyMessage(item: Document): Promise<void> {
    const p = this.preview
    const session = this.session
    const revision = this.files.InboxRevision || ''
    if (!p || !this.visible || !this.current(session) || this.busy || this.locked || this.active() ||
      this.previewName !== item.Name ||
      !this.files.Inbox?.some((doc: Document) => doc.Name === item.Name && doc.Size === item.Size)) {
      return
    }
    this.busy = true
    try {
      const written = await writeLocal(p.text)
      if (this.current(session)) {
        this.message = copyFeedback(written)
        if (written) {
          this.acknowledge(session, item, revision)
        }
      }
    } finally {
      this.busy = false
    }
  }

  private toggleSource(item: Selection): void {
    if (this.busy || this.active() || this.locked || !item.highlightSource || this.selected.length !== 1 ||
      this.selected[0].Name !== item.Name) {
      return
    }
    try {
      this.selected = [sharedText(item.highlightSource, item.message?.text !== item.highlightSource)]
      this.target = ''
      this.message = ''
    } catch (e) {
      this.message = '无法更新预览，请重新分享。'
    }
  }

  private dismissOpen(): void {
    this.opening = ''
    this.reviewing = ''
  }

  private async openPreview(item: Document): Promise<void> {
    const url = this.opening
    this.dismissOpen()
    const session = this.session
    if (!this.visible || !this.current(session) || this.lab || this.busy || this.locked || this.active() ||
      !this.preview?.link || this.previewName !== item.Name || this.preview.text !== url || !browserOrigin(url) ||
      !this.files.Inbox?.some((file: Document) => file.Name === item.Name && file.Size === item.Size)) {
      return
    }
    const revision = this.files.InboxRevision || ''
    this.busy = true
    try {
      await this.context().openLink(url, { appLinkingOnly: false })
      this.acknowledge(session, item, revision)
    } catch (e) {
      if (this.current(session)) {
        this.message = '系统无法打开该链接，可复制后自行处理。'
      }
    } finally {
      this.busy = false
    }
  }

  private async completion(session: string, serial: number, token: string): Promise<boolean> {
    const start = Date.now()
    while (serial > 0 && this.current(session)) {
      const job = this.files.Job
      if (job && job.Serial === serial && job.Token === token) {
        if (job.Finished) {
          return !job.Error && job.Bytes === job.Size
        }
      } else if (this.ack >= serial || Date.now() - start > 16000) {
        return false
      }
      await new Promise<void>((resolve) => setTimeout(resolve, 400))
    }
    return false
  }

  private async send(): Promise<void> {
    const peer = this.destination()
    if (!peer || !this.selected.length || this.busy || this.locked || this.active()) {
      return
    }
    const session = this.session
    const total = this.selected.length
    this.busy = true
    this.sending = true
    this.stoppingBatch = false
    this.aborted = false
    let sent = 0
    try {
      while (this.selected.length && this.current(session) && !this.stoppingBatch) {
        const item = this.selected[0]
        const token = newToken()
        const path = transferPath(this.context().filesDir, session, token, true, this.lab)
        this.message = '正在准备 ' + (sent + 1) + '/' + total + '  ·  ' + item.Name
        let serial = 0
        try {
          await prepareUpload(item, path)
          if (this.current(session) && !this.stoppingBatch && this.destination()?.ID === peer.ID) {
            serial = this.submit(session, 'send-file', peer.ID, item, token)
          }
          if (!serial || !(await this.completion(session, serial, token))) {
            break
          }
        } finally {
          // Go removes accepted uploads when the network transfer ends.
          if (!serial || (!this.active() && this.ack >= serial)) {
            await discard(path)
          }
        }
        this.selected = this.selected.slice(1)
        sent++
      }
      if (session !== this.session || this.closed) {
        return
      }
      this.message = '已发送 ' + sent + '/' + total + ' 个文件给 ' + peer.Name +
        (sent < total ? '。' + (this.stoppingBatch ? '已停止。' : '') + '其余文件保留在列表中，确认后可重新发送。' : '')
      if (sent === total) {
        this.target = ''
      }
    } catch (e) {
      if (this.current(session)) {
        this.message = '已发送 ' + sent + ' 个文件，后续文件未能读取。请检查可用空间和文件访问权限。'
      }
    } finally {
      this.busy = false
      this.sending = false
      this.stoppingBatch = false
    }
  }

  private cancel(): void {
    // A completion can race the cancellation. Await the current token's
    // result so a confirmed file isn't offered for a second send. Never
    // enqueue the next item after the user has stopped this batch.
    if (this.sending) {
      this.stoppingBatch = true
      this.message = '正在停止发送…'
    } else {
      this.aborted = true
      this.message = '已取消本次操作'
    }
    const job = this.files.Job
    if (job && !job.Finished) {
      if (!this.submit(this.session, 'cancel-file', '', job, job.Token)) {
        this.message = '未能提交取消请求，请检查传输状态。'
      }
    }
  }

  private async save(item: Document, purpose: string = 'save'): Promise<void> {
    if (this.busy || this.locked || this.active()) {
      return
    }
    if (purpose === 'preview' && (this.lab || this.reviewing !== item.Name || !this.visible ||
      !previewMime(item) || !this.files.Inbox?.some((doc: Document) => doc.Name === item.Name && doc.Size === item.Size))) {
      return
    }
    this.dismissOpen()
    this.busy = true
    this.aborted = false
    const session = this.session
    this.message = '正在准备副本…'
    let path = ''
    try {
      const token = newToken()
      path = transferPath(this.context().filesDir, session, token, false, this.lab)
      const serial = this.submit(session, 'save-file', '', item, token)
      if (!await this.completion(session, serial, token)) {
        if (this.current(session)) {
          this.message = '未能准备副本，原文件仍在收件箱。'
        }
      } else if (purpose === 'preview') {
        const shown = await previewDocument(this.context(), item, path, () => this.current(session) && this.visible)
        if (this.current(session)) {
          this.message = shown ? '' : '系统暂时无法预览此文件，可用“保存到…”导出副本。'
        }
      } else if (purpose === 'inline') {
        const received = await previewContent(path, item.Name, item.Size)
        if (this.current(session)) {
          this.preview = received
          this.previewName = received ? item.Name : ''
          this.message = received ? '' : '不是可预览的消息，可用“保存到…”导出文件。'
        }
      } else {
        const saved = await saveDocument(this.context(), item, path, () => this.current(session))
        if (this.current(session)) {
          this.message = saved ? '已保存副本 · ' + item.Name : '已取消保存'
        }
      }
    } catch (e) {
      if (this.current(session)) {
        this.message = '未完成操作，请检查目录权限和可用空间。原文件仍在收件箱。'
      }
    } finally {
      if (path) {
        await discard(path)
      }
      this.busy = false
    }
  }

  @Builder
  progress() {
    Column({ space: 6 }) {
      Text((this.files.Job!.Action === 'send-file' ? '发送  ·  ' : '准备副本  ·  ') + this.files.Job!.Name).fontSize(15).fontColor('#F4FBFA')
      if (this.files.Job!.Error) {
        Text(this.files.Job!.Error).id('transferError').fontSize(14).fontColor('#FFD5C2')
      } else if (this.files.Job!.Finished) {
        Text(this.files.Job!.Action === 'send-file' ? '对端已接收' : '副本已准备').id('transferDone').fontSize(14).fontColor('#63E5C5')
      } else {
        Progress({ value: this.files.Job!.Bytes, total: Math.max(1, this.files.Job!.Size), type: ProgressType.Linear })
          .width('100%').color('#63E5C5')
        Text(fileSize(this.files.Job!.Bytes) + ' / ' + fileSize(this.files.Job!.Size)).id('transferBytes').fontSize(14).fontColor('#CDE4E8')
        Button('取消传输').id('cancelTransfer').fontSize(14).height(36).backgroundColor('#28525C')
          .enabled(!this.locked).onClick(() => this.cancel())
      }
    }.width('100%').alignItems(HorizontalAlign.Start).padding(12).backgroundColor('#102D37').borderRadius(12)
  }

  @Builder
  outgoing() {
    Column({ space: 12 }) {
      Text('Taildrop').fontSize(20).fontWeight(FontWeight.Medium).fontColor('#F4FBFA')
      if (this.files.Error) {
        Text(this.files.Error).fontSize(14).fontColor('#FFD5C2')
      }
      if (!this.files.Enabled) {
        Text('当前网络未启用 Taildrop，请检查管理端的文件共享设置。').fontSize(14).fontColor('#FFD5C2')
      }
      if (this.shared) {
        if (this.shared === '[]') {
          Text('未收到可读取的内容。请分享一段文字、链接或一组文件。').id('shareError').fontSize(14).fontColor('#FFD5C2')
        } else {
          Button('查看分享内容').id('reviewShare').fontSize(15).height(40).backgroundColor('#28525C')
            .enabled(!this.busy && !this.active()).onClick(() => { this.selectFiles(this.shared) })
        }
        Button('忽略本次分享').id('ignoreShare').fontSize(14).height(36).backgroundColor('#28525C')
          .onClick(() => { this.shared = '' })
      }
      if (this.files.Job && (this.files.Job.Action === 'send-file' || !this.files.Job.Finished || this.files.Job.Error)) {
        this.progress()
      }
      if (this.sending && !this.active() && !this.stoppingBatch && !this.locked) {
        Button('停止发送').id('stopBatch').fontSize(14).height(36).backgroundColor('#28525C')
          .onClick(() => this.cancel())
      }
      if (this.message) {
        Text(this.message).id('fileMessage').fontSize(14).lineHeight(21).fontColor('#CDE4E8')
      }
      if (this.files.Enabled) {
        Row({ space: 8 }) {
          Button(this.selected.length ? '重新选择文件' : '选择文件').id('chooseFiles').height(42).layoutWeight(1)
            .fontSize(15).backgroundColor('#28525C').enabled(!this.busy && !this.active() && !this.locked)
            .onClick(() => { this.selectFiles('') })
          Button(this.composing ? '取消编辑' : '文字或链接').id('compose').height(42).layoutWeight(1)
            .fontSize(15).backgroundColor('#28525C').enabled(!this.busy && !this.active() && !this.locked)
            .onClick(() => {
              this.composing = !this.composing
              this.draft = ''
              this.target = ''
            })
        }.width('100%')
        if (this.composing) {
          TextArea({ text: this.draft, placeholder: '输入要发送给自己其他设备的内容' }).id('draft')
            .height(100).maxLength(65536).fontSize(15).backgroundColor('#E4EFED').fontColor('#102D37')
            .onChange((s: string) => { this.draft = s })
          Button('预览并选择设备').id('prepareMessage').height(38).fontSize(15).backgroundColor('#00715F')
            .enabled(!!this.draft.trim()).onClick(() => this.compose())
        }
        if (this.selected.length) {
          ForEach(this.selected, (item: Selection, index: number) => {
            if (item.message) {
              Text((item.message.link ? '链接' : '文字') + '  ·  ' + fileSize(item.Size)).id('messageType')
                .fontSize(14).fontColor('#63E5C5')
              Scroll() {
                Text(item.message.text).id('previewOutgoing').fontSize(15).fontColor('#F4FBFA').width('100%')
              }.width('100%').constraintSize({ maxHeight: 184 }).scrollBar(BarState.Auto)
              if (item.highlightSource) {
                Button(item.message.text === item.highlightSource ? '仅发送选中文字' : '附上原文链接')
                  .id('includeSource').height(36).fontSize(14).backgroundColor('#28525C')
                  .enabled(!this.busy && !this.locked && !this.active()).onClick(() => this.toggleSource(item))
              }
            } else {
              Text(item.Name + '  ·  ' + fileSize(item.Size)).id('selectedFile' + index).fontSize(14).fontColor('#F4FBFA')
            }
          })
          Button('清空选择').id('clearSelection').fontSize(13).height(34).backgroundColor('#28525C').enabled(!this.busy)
            .onClick(() => {
              this.selected = []
              this.target = ''
            })
          if (!this.composing && this.destination()) {
            Button('发送给 ' + this.destination()!.Name).id('sendFiles').fontSize(15).height(44).width('100%')
              .backgroundColor('#63E5C5').fontColor('#102D37').enabled(!this.busy && !this.active() && !this.locked)
              .onClick(() => { this.send() })
          }
        } else {
          Text('一次最多选择 ' + MAX_BATCH + ' 个文件。接收设备需要在线，离线时不会排队发送。')
            .fontSize(14).lineHeight(21).fontColor('#B7CFD4')
        }
        if (this.peers.length > 6) {
          Search({ value: this.search, placeholder: '搜索接收设备' }).height(40).backgroundColor('#E4EFED')
            .fontColor('#102D37').placeholderColor('#416069').onChange((text: string) => { this.search = text })
        }
        ForEach(this.targets(), (peer: Peer, i: number) => {
          Row({ space: 10 }) {
            Column({ space: 4 }) {
              Text(peer.Name).id('recipient' + i).fontSize(16).fontColor('#F4FBFA')
              if (this.files.Recent?.includes(peer.ID)) {
                Text('最近接收').fontSize(12).fontColor('#63E5C5')
              }
              Text(peer.IPv4 || peer.IPv6).fontSize(13).fontColor('#B7CFD4')
            }.layoutWeight(1).alignItems(HorizontalAlign.Start)
            Button(!peer.CanSend ? '离线' : this.target === peer.ID ? '已选' : '选择').id('receiver' + i)
              .height(36).fontSize(14).backgroundColor(peer.CanSend && this.target === peer.ID ? '#00715F' : '#28525C')
              .enabled(!!peer.CanSend && !this.locked && !this.busy && !!this.selected.length && !this.composing)
              .onClick(() => { this.target = peer.ID })
          }.width('100%')
        })
        if (!this.targets().length) {
          Text('没有可用的接收设备').fontSize(14).fontColor('#B7CFD4')
        }
      }
    }.width('100%').alignItems(HorizontalAlign.Start).padding(18).backgroundColor('#173B45').borderRadius(18)
  }

  @Builder
  delivery() {
    Row({ space: 8 }) {
      Column({ space: 3 }) {
        Text('自动保存到下载目录').fontSize(16).fontColor('#F4FBFA')
        Text(this.files.Saving ? '正在保存…' : this.files.Automatic ? 'Download/' + BUNDLE_NAME : '只保留在应用内')
          .id('downloadState').fontSize(13).fontColor('#B7CFD4')
      }.layoutWeight(1).alignItems(HorizontalAlign.Start)
      Button(this.files.Automatic ? '关闭' : '开启').id('downloadOption')
        .height(36).fontSize(14).backgroundColor('#28525C').enabled(!this.busy && !this.locked)
        .onClick(() => {
          if (this.files.Automatic) {
            this.changeDownloads(false)
          } else {
            this.confirmDownloads = true
          }
        })
    }.width('100%')
    if (this.files.Automatic) {
      Button('打开下载目录 ↗').id('openDownloads').height(36).fontSize(14).backgroundColor('#28525C')
        .enabled(!this.busy).onClick(async () => {
          const session = this.session
          const opened = await openDownloads(this.context())
          if (!this.closed && this.session === session && this.files.Automatic) {
            this.folderError = !opened
          }
        })
      if (this.folderError) {
        Text('请在系统文件管理中打开「下载」下的 ' + BUNDLE_NAME + ' 文件夹。')
          .fontSize(14).fontColor('#FFD5C2').copyOption(CopyOptions.LocalDevice)
      }
    }
    if (this.confirmDownloads && !this.files.Automatic) {
      Text('本账号收件箱里的普通文件和以后收到的新文件会复制到系统下载目录。其他应用可能访问副本，退出账号不会删除副本。隐藏文件、快捷方式和内联消息仍留在应用内。')
        .id('downloadNotice').fontSize(14).lineHeight(22).fontColor('#FFD5C2')
      Row({ space: 10 }) {
        Button('取消').id('cancelDownloads').height(36).fontSize(14).backgroundColor('#28525C')
          .onClick(() => { this.confirmDownloads = false })
        Button('确认开启').id('allowDownloads').height(36).fontSize(14).backgroundColor('#00715F')
          .enabled(!this.busy && !this.locked).onClick(() => { this.changeDownloads(true) })
      }
    }
    if (this.files.SaveError) {
      Text(this.files.SaveError).fontSize(14).fontColor('#FFD5C2')
      if (this.files.Automatic) {
        Button('重试保存').height(36).fontSize(14).backgroundColor('#28525C')
          .enabled(!this.busy && !this.locked).onClick(() => { this.changeDownloads(true) })
      }
    }
  }

  @Builder
  inboxItem(item: Document, i: number) {
    Divider().color('#34545D')
    Row({ space: 8 }) {
      Text(item.Name).id('inboxName' + i).layoutWeight(1).fontSize(16).fontColor('#F4FBFA').copyOption(CopyOptions.LocalDevice)
      if (this.files.InboxRevision && this.files.Unread?.includes(item.Name)) {
        Button('标为已读').id('readFile' + i).height(34).fontSize(13).backgroundColor('#28525C').fontColor('#63E5C5')
          .enabled(!this.busy && !this.locked && !this.active())
          .onClick(() => { this.read(this.session, item.Name, this.files.InboxRevision || '') })
      }
    }.width('100%')
    if (inlineCandidate(item.Name, item.Size)) {
      if (this.previewName === item.Name && this.preview) {
        Text(this.preview.link ? '外部链接，请先核对地址' : '文字消息').fontSize(14).fontColor('#63E5C5')
        Scroll() {
          Text(this.preview.text).id('inlineText').fontSize(16).lineHeight(24).fontColor('#F4FBFA')
        }.constraintSize({ maxHeight: 240 })
          .nestedScroll({ scrollForward: NestedScrollMode.SELF_FIRST, scrollBackward: NestedScrollMode.SELF_FIRST })
        Row({ space: 10 }) {
          Button('复制到本机').id('copyMessage').height(36).fontSize(14).backgroundColor('#00715F')
            .enabled(!this.busy && !this.active() && !this.locked).onClick(() => { this.copyMessage(item) })
          Button('收起').id('hideMessage').height(36).fontSize(14).backgroundColor('#28525C')
            .onClick(() => {
              this.dismissOpen()
              this.preview = undefined
            })
        }
        if (this.preview.link && !this.lab && browserOrigin(this.preview.text)) {
          if (this.opening === this.preview.text) {
            Text(browserOrigin(this.opening)).id('linkOrigin').fontSize(16).fontColor('#63E5C5')
            Text('系统将把完整链接交给浏览器或关联应用。请确认你信任此地址。')
              .fontSize(14).lineHeight(21).fontColor('#FFD5C2')
            Row({ space: 8 }) {
              Button('取消').id('cancelOpen').height(36).fontSize(14).backgroundColor('#28525C')
                .onClick(() => { this.dismissOpen() })
              Button('确认打开').id('confirmOpen').height(36).fontSize(14).backgroundColor('#00715F')
                .enabled(!this.busy && !this.active() && !this.locked).onClick(() => { this.openPreview(item) })
            }
          } else {
            Button('打开外部链接').id('openMessage').height(36).fontSize(14).backgroundColor('#28525C')
              .enabled(!this.busy && !this.active() && !this.locked)
              .onClick(() => { this.opening = this.preview?.text || '' })
          }
        }
      } else {
        Button('预览文字或链接').id('showMessage' + i).height(36).fontSize(14).backgroundColor('#28525C')
          .enabled(!this.busy && !this.active() && !this.locked).onClick(() => { this.save(item, 'inline') })
      }
    } else if (!this.lab && previewMime(item)) {
      if (this.reviewing === item.Name) {
        Text('系统预览会读取这份临时副本。预览窗口可能提供分享、截屏或用其他应用打开的选项。')
          .fontSize(14).lineHeight(21).fontColor('#FFD5C2')
        Row({ space: 8 }) {
          Button('取消').id('cancelPreview').height(36).fontSize(14).backgroundColor('#28525C')
            .onClick(() => { this.dismissOpen() })
          Button('确认预览').id('confirmPreview').height(36).fontSize(14).backgroundColor('#00715F')
            .enabled(!this.busy && !this.active() && !this.locked).onClick(() => { this.save(item, 'preview') })
        }
      } else {
        Button('系统预览').id('previewFile' + i).height(36).fontSize(14).backgroundColor('#28525C')
          .enabled(!this.busy && !this.active() && !this.locked)
          .onClick(() => {
            this.dismissOpen()
            this.deleting = ''
            this.reviewing = item.Name
          })
      }
    }
    if (this.files.Saved?.includes(item.Name)) {
      Text(downloadCaption(this.files, item.Name)).id('savedCopy' + i).fontSize(13).fontColor('#63E5C5')
    }
    if (this.deleting === item.Name) {
      Text('删除收件箱中的原件？此操作无法撤销。').fontSize(14).fontColor('#FFD5C2')
      Row({ space: 10 }) {
        Button('取消').id('keepFile').fontSize(14).height(36).backgroundColor('#28525C')
          .onClick(() => { this.deleting = '' })
        Button('确认删除').id('confirmDelete').fontSize(14).height(36).backgroundColor('#AD3422')
          .enabled(!this.busy && !this.active() && !this.locked)
          .onClick(() => {
            this.submit(this.session, 'delete-file', '', item, '')
            this.dismissOpen()
            this.preview = undefined
            this.deleting = ''
            this.message = ''
          })
      }
    } else {
      Row({ space: 8 }) {
        Text(fileSize(item.Size)).layoutWeight(1).fontSize(14).fontColor('#B7CFD4')
        Button('保存到…').id('saveFile' + i).height(36).fontSize(14).backgroundColor('#00715F')
          .enabled(!this.busy && !this.active() && !this.locked).onClick(() => { this.save(item) })
        Button('删除').id('removeFile' + i).height(36).fontSize(14).backgroundColor('#28525C')
          .fontColor('#FFD5C2').enabled(!this.busy && !this.active() && !this.locked)
          .onClick(() => {
            this.dismissOpen()
            this.deleting = item.Name
          })
      }.width('100%')
    }
  }

  build() {
    Column({ space: 14 }) {
      if (this.inboxFirst) {
        Button('返回收发文件').id('showSend').height(36).fontSize(14).backgroundColor('#28525C')
          .onClick(() => {
            this.dismissOpen()
            this.showSend()
          })
        if (this.message) {
          Text(this.message).id('inboxMessage').fontSize(14).lineHeight(21).fontColor('#CDE4E8')
        }
        if (this.files.Job && (!this.files.Job.Finished || this.files.Job.Error)) {
          this.progress()
        }
      } else {
        this.outgoing()
      }
      Column({ space: 12 }) {
        Row({ space: 8 }) {
          Text('收件箱  ·  ' + (this.files.Inbox || []).length).id('inbox').fontSize(18).layoutWeight(1)
            .fontWeight(FontWeight.Medium).fontColor('#F4FBFA')
          if (this.files.InboxRevision && this.files.Unread && this.files.Unread.length > 1) {
            Button('全部标为已读').id('readAll').height(34).fontSize(13).backgroundColor('#28525C')
              .enabled(!this.busy && !this.locked && !this.active())
              .onClick(() => { this.read(this.session, '', this.files.InboxRevision || '') })
          }
        }.width('100%')
        if (this.unreadOnly || this.files.Unread?.length) {
          Row({ space: 10 }) {
            Text(this.files.Unread?.length ? this.files.Unread.length + ' 项未读' : '没有未读收件')
              .id('unreadCount').fontSize(14).fontColor('#B7CFD4').layoutWeight(1)
            Button(this.unreadOnly ? '查看全部' : '只看未读').id('filterUnread').height(34).fontSize(13)
              .backgroundColor(this.unreadOnly ? '#63E5C5' : '#28525C').fontColor(this.unreadOnly ? '#102D37' : '#E2FAF5')
              .enabled(!this.busy && !this.locked).onClick(() => {
                this.dismissOpen()
                this.deleting = ''
                this.unreadOnly = !this.unreadOnly
              })
          }.width('100%')
        }
        if (this.files.Receiving) {
          Text(incomingLabel(this.files)).id('receivingFiles').fontSize(14).fontColor('#63E5C5')
          if (this.files.ReceivingSize && this.files.ReceivingSize > 0) {
            Progress({ value: this.files.ReceivedBytes || 0, total: this.files.ReceivingSize, type: ProgressType.Linear })
              .id('receiveProgress').width('100%').color('#63E5C5')
          }
        }
        if (this.blocked) {
          Text('已阻止入站连接，无法接收新文件。').fontSize(14).fontColor('#FFD5C2')
        }
        Text('文件暂存在本机，退出或移除账号时会清除。请先保存需要的文件。').fontSize(14)
          .lineHeight(21).fontColor('#B7CFD4')
        if (!this.lab) {
          this.delivery()
        }
        ForEach(inboxItems(this.files, this.unreadOnly), (item: Document, i: number) => { this.inboxItem(item, i) })
      }.width('100%').alignItems(HorizontalAlign.Start).padding(18).backgroundColor('#173B45').borderRadius(18)
    }.width('100%').alignItems(HorizontalAlign.Start)
  }
}
