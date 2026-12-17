// A second, disposable application. No user files or network permissions.
// Only synthetic values below can be submitted to the system share sheet.
import { common } from '@kit.AbilityKit'
import { fileIo as fs, fileUri } from '@kit.CoreFileKit'
import { systemShare } from '@kit.ShareKit'
import { BusinessError } from '@kit.BasicServicesKit'

@Entry
@Component
struct Index {
  @State status: string = 'Ready'
  private controller?: systemShare.ShareController

  private context(): common.UIAbilityContext {
    return this.getUIContext().getHostContext() as common.UIAbilityContext
  }

  private async file(name: string, value: string): Promise<systemShare.SharedRecord> {
    const path = this.context().filesDir + '/' + name
    try {
      const f = await fs.open(path, fs.OpenMode.CREATE | fs.OpenMode.TRUNC | fs.OpenMode.WRITE_ONLY | fs.OpenMode.NOFOLLOW)
      try {
        await fs.write(f.fd, value)
      } finally {
        await fs.close(f)
      }
      return { utd: 'general.plain-text', uri: fileUri.getUriFromPath(path) }
    } catch (e) {
      throw new Error('QA file unavailable')
    }
  }

  private async submit(kind: string): Promise<void> {
    this.status = 'Preparing'
    try {
      if (kind === 'external') {
        await this.context().startAbility({
          bundleName: 'pub.cld.weavepath.uitest', abilityName: 'EntryAbility',
          action: 'pub.cld.weavepath.action.USE_EXIT_NODE',
          parameters: { exitNode: 'workstation', allowLanAccess: true }
        })
        this.status = 'Proposed'
        return
      }
      let data: systemShare.SharedData
      if (kind === 'files') {
        data = new systemShare.SharedData(await this.file('from-share.txt', 'QA-Share-123'))
        data.addRecord(await this.file('另一份.txt', 'second'))
      } else if (kind === 'link') {
        data = new systemShare.SharedData({ utd: 'general.hyperlink', content: 'https://share.example.test/only' })
      } else if (kind === 'highlight') {
        data = new systemShare.SharedData({ utd: 'general.plain-text',
          content: '"分享选段"\n https://share.example.test/a#:~:text=selection' })
      } else {
        data = new systemShare.SharedData({ utd: 'general.plain-text', content: 'ShareKit 中文消息' })
      }
      this.controller = new systemShare.ShareController(data)
      this.status = 'Opening'
      await this.controller.show(this.context(), { selectionMode: systemShare.SelectionMode.BATCH })
      this.status = 'Presented'
    } catch (err) {
      this.status = 'Error ' + String((err as BusinessError).code)
    }
  }

  build() {
    Column({ space: 16 }) {
      Text('QA source').fontSize(24)
      Text(this.status).id('qaStatus').fontSize(18)
      ForEach(['external', 'text', 'link', 'highlight', 'files'], (kind: string) => {
        Button(kind).id('qa-' + kind).width('70%').onClick(() => this.submit(kind))
      })
    }.width('100%').height('100%').justifyContent(FlexAlign.Center)
  }
}
