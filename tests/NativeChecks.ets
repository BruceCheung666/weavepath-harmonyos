// Loaded only in emulator_ui.py's disposable application.
import { common, wantAgent, WantAgent } from '@kit.AbilityKit'
import { destination, STATUS, FILES, OPEN_EXIT, OPEN_DEVICES } from './vpn/Alerts'
import { update, userCADirs } from './vpn/Session'
import type { Snapshot } from './vpn/Client'
import { hilog } from '@kit.PerformanceAnalysisKit'
import { fileIo as fs, fileUri, picker } from '@kit.CoreFileKit'
import { BUNDLE_NAME } from 'BuildProfile'
import probe from 'librouteprobe.so'
import { inlineItem, prepareUpload, discard, newToken, transferPath } from './vpn/FileTransfers'
import { previewDocument } from './vpn/DocumentPreview'
import { previewContent, writeContent } from './vpn/Inline'

export async function runNativeChecks(context: common.UIAbilityContext): Promise<void> {
  let step: string = 'bundle'
  let retained = false
  try {
    if (BUNDLE_NAME !== 'pub.cld.weavepath.uitest') {
      return
    }
    const view = JSON.parse('QA_SNAPSHOT') as Snapshot
    const publish = (): void => {
      view.Time = Date.now()
      update(context.filesDir, JSON.stringify(view))
    }
    publish()
    setInterval(publish, 4000)
    step = 'picker'
    const options = new picker.DocumentSaveOptions()
    options.pickerMode = picker.DocumentPickerMode.DOWNLOAD
    const saved = await new picker.DocumentViewPicker(context).save(options)
    const dir = new fileUri.FileUri(saved[0]).path.replace(/\/$/, '')
    step = 'folder'
    if (!dir.endsWith('/Download/' + BUNDLE_NAME)) {
      throw new Error('unexpected directory')
    }
    step = 'source'
    const name = 'weave-' + newToken() + '.txt'
    const uri = saved[0].replace(/\/$/, '') + '/' + name
    const test = dir + '/' + name
    const staging = context.filesDir + '/' + name
    if (fs.accessSync(test)) {
      throw new Error('unexpected file')
    }
    const f = await fs.open(test, fs.OpenMode.CREATE | fs.OpenMode.WRITE_ONLY | fs.OpenMode.NOFOLLOW)
    try {
      try {
        await fs.write(f.fd, 'Test-123')
      } finally {
        await fs.close(f)
      }
      step = 'copy'
      await prepareUpload({ Name: name, uri: uri, Size: 8 }, staging)
      if (fs.readTextSync(staging) !== 'Test-123') {
        throw new Error('copy mismatch')
      }
      step = 'inline'
      const text = inlineItem('来自鸿蒙\n第二行 😀')
      const link = inlineItem('https://example.test/path')
      if (text.Name !== '091916c2cb89352e3846e085fe57abec.txt' ||
        link.Name !== '8a0d074c3884429b3e3c7938f754816d.url') {
        throw new Error('filename')
      }
      for (let item of [text, link]) {
        await prepareUpload(item, staging)
        const parsed = await previewContent(staging, item.Name, item.Size)
        if (!parsed || parsed.text !== item.message?.text || parsed.link !== item.message?.link) {
          throw new Error('inline roundtrip')
        }
      }
    } finally {
      await discard(staging)
      await discard(test)
      retained = fs.accessSync(test)
    }
    step = 'HUKS'
    const check = probe.hardwareCheck()
    if (check !== 'PASS HUKS') {
      throw new Error(check)
    }
    step = 'certs'
    if (userCADirs().length !== 2) {
      throw new Error('user store scopes')
    }
    step = 'Preview Kit'
    const path = transferPath(context.filesDir, 'test-only', newToken(), false)
    const folder = path.substring(0, path.lastIndexOf('/'))
    fs.mkdirSync(folder, true)
    try {
      await writeContent(path, 'Preview 123')
      const until = Date.now() + 3500
      const shown = await previewDocument(context, { Name: '测试.txt', Size: 11 }, path, () => Date.now() < until)
      if (!shown || fs.accessSync(path) || fs.accessSync(path + '.txt')) {
        throw new Error('window or cleanup ' + String(shown))
      }
    } finally {
      fs.rmdirSync(folder)
    }
    // Preview Kit uses a separate window. Wait for the foreground ability
    // to be interactive before exercising the unrelated notification Want.
    await new Promise<void>((resolve) => setTimeout(resolve, 1200))
    step = 'notification routes'
    const choices: WantAgent[] = [
      await destination(STATUS, 'network'), await destination(OPEN_EXIT, 'exit'),
      await destination(OPEN_DEVICES, 'devices'), await destination(FILES, 'inbox')
    ]
    for (let i = 0; i < choices.length; i++) {
      step = 'destination verification ' + i
      if (await wantAgent.getBundleName(choices[i]) !== BUNDLE_NAME ||
        await wantAgent.getOperationType(choices[i]) !== wantAgent.OperationType.START_ABILITY) {
        throw new Error('wrong destination')
      }
      for (let j = 0; j < i; j++) {
        step = 'destination comparison ' + i + '/' + j
        if (await wantAgent.equal(choices[i], choices[j])) {
          throw new Error('duplicate destination')
        }
      }
    }
    // The QA application is already foreground. Only open its own inbox.
    step = 'inbox trigger'
    wantAgent.trigger(choices[3], { code: 0 }, () => {})
    step = 'PASS HUKS + certificate manager + inline + Preview Kit + WantAgent'
  } catch (e) {
    step = 'FAIL ' + step
  }
  hilog.info(0x0001, 'WPNative', 'QA_NONCE %{public}s', step + (retained ? ' RETAINED' : ''))
}
