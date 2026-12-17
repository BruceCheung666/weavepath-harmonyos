import { AbilityConstant, UIAbility, Want } from '@kit.AbilityKit'
import { window } from '@kit.ArkUI'
import { systemShare } from '@kit.ShareKit'
import { sharePayload } from '../vpn/FileTransfers'
import { LOG_TAG } from '../vpn/Session'
import { launcherRoute, launcherStart } from '../vpn/Launcher'
import { externalRequest } from '../vpn/External'
import { hilog } from '@kit.PerformanceAnalysisKit'

export default class EntryAbility extends UIAbility {
  private shareGeneration: number = 0

  onCreate(want: Want, launch: AbilityConstant.LaunchParam): void {
    // Decide synchronously, before loading a share's asynchronous URI grants.
    AppStorage.setOrCreate('launcherStart', launcherStart(want, launch))
    this.receive(want, launch)
  }

  onNewWant(want: Want, launch: AbilityConstant.LaunchParam): void {
    this.receive(want, launch)
  }

  private receive(want: Want, launch: AbilityConstant.LaunchParam): void {
    if (want.action !== 'ohos.want.action.sendData') {
      const request = externalRequest(want, Date.now())
      if (request) {
        AppStorage.setOrCreate('pendingExternal', request)
        return
      }
      const page = launcherRoute(want, launch)
      if (page) {
        AppStorage.setOrCreate('openSection', page)
      }
      return
    }
    const generation = ++this.shareGeneration
    // The launch intent never selects a target or triggers transmission.
    // Keep grants in memory only. Read files after an explicit review tap.
    systemShare.getSharedData(want).then((data: systemShare.SharedData) => {
      if (generation !== this.shareGeneration) {
        return
      }
      AppStorage.setOrCreate('pendingShare', sharePayload(data.getRecords()))
    }).catch(() => {
      if (generation === this.shareGeneration) {
        AppStorage.setOrCreate('pendingShare', '[]')
      }
    })
  }

  onWindowStageCreate(stage: window.WindowStage): void {
    stage.getMainWindow().then((win: window.Window) => win.setWindowSystemBarProperties({
      statusBarColor: '#102D37', statusBarContentColor: '#F4FBFA',
      navigationBarColor: '#102D37', navigationBarContentColor: '#F4FBFA'
    })).catch(() => {})
    stage.loadContent('pages/Index').catch((e: Error) => {
      hilog.error(0x0001, LOG_TAG, 'Page load failed: %{public}s', e.message)
    })
  }
}
