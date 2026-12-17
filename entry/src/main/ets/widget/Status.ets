import { formBindingData, formInfo, formProvider } from '@kit.FormKit'
import { fileIo as fs } from '@kit.CoreFileKit'
import { BUNDLE_NAME } from 'BuildProfile'
import type { Snapshot } from '../vpn/Client'
import { read } from '../vpn/Session'

// Only these five display fields may cross into the system launcher. A cached
// widget is a snapshot, never authority to toggle the current connection.
interface Card {
  stateText: string
  stamp: string
  actionText: string
  destination: string
  accent: string
}

function two(n: number): string {
  return String(n).padStart(2, '0')
}

function display(state: string, time: number, action: string = '查看', route: string = 'devices',
  color: string = '#D2E8EE'): Card {
  const date = new Date(time)
  return { stateText: state, stamp: '更新于 ' + two(date.getHours()) + ':' + two(date.getMinutes()),
    actionText: action, destination: route, accent: color }
}

export function cardState(view: Snapshot, now: number): Card {
  if (view.DeviceLab) {
    return display('测试模式', now)
  }
  if (view.State === 'Stopped') {
    return display('未连接', now, '连接', 'reviewConnect')
  }
  if (view.State === 'Failed') {
    return display('连接失败', now, '重试', 'reviewConnect', '#FFD5B0')
  }
  const t = view.Time
  if (!t || !Number.isSafeInteger(t) || t > now || now - t > 15000) {
    return display('状态待刷新', now)
  }
  if (view.State === 'WaitingForNetwork' || view.Offline) {
    return display('等待网络', t)
  }
  if (view.State === 'ChooseLogin' || view.State === 'SignedOut' || view.State === 'NeedsLogin') {
    return display('等待登录', t, '登录')
  }
  if (view.State === 'NeedsMachineAuth') {
    return display('等待批准', t)
  }
  if (view.State !== 'Running' || !view.Attached) {
    return display('连接中', t)
  }
  const action = view.ForceEnabled ? '查看' : '断开'
  const target = view.ForceEnabled ? 'devices' : 'reviewDisconnect'
  if (view.Exit?.ID && (!view.ExitActive || !view.Exit.Online || !view.Exit.Offered)) {
    return display('出口不可用', t, action, target, '#FFD5B0')
  }
  return display(view.ExitActive ? '使用出口' : (view.ExitHost?.Active ? '提供出口' : '已连接'),
    t, action, target, '#6CE5C9')
}

function readState(dir: string): Snapshot {
  try {
    const raw = read(dir)
    if (raw.startsWith('{')) {
      return JSON.parse(raw) as Snapshot
    }
    if (raw === 'CONNECT' || raw === 'CHOOSE_LOGIN') {
      return { State: 'Starting' }
    }
    return { State: raw === 'STOP' ? 'Stopped' : 'Unknown' }
  } catch (e) {
    // A missing snapshot is expected before the first connection.
    try {
      if (!fs.accessSync(dir + '/tun-state')) {
        return { State: 'Stopped' }
      }
    } catch (ignored) {}
    return { State: 'Unknown' }
  }
}

export function cardData(dir: string): formBindingData.FormBindingData {
  return formBindingData.createFormBindingData(cardState(readState(dir), Date.now()))
}

export function openCardManager(): boolean {
  try {
    formProvider.openFormManager({
      bundleName: BUNDLE_NAME, abilityName: 'ConnectionForm',
      parameters: {
        'ohos.extra.param.key.form_dimension': formInfo.FormDimension.Dimension_2_2,
        'ohos.extra.param.key.form_name': 'connection',
        'ohos.extra.param.key.module_name': 'entry'
      }
    })
    return true
  } catch (e) {
    return false
  }
}

// Serialize changes and coalesce intermediate states. Re-read after enumerating
// forms so a slow request cannot re-publish a previous account's status.
export class CardReporter {
  private previous: string = ''
  private changed: boolean = false
  private running?: Promise<void>

  observe(dir: string, view?: Snapshot): void {
    const data = cardState(view || readState(dir), Date.now())
    const state = data.stateText + '/' + data.destination
    if (state === this.previous) {
      return
    }
    this.previous = state
    this.changed = true
    if (!this.running) {
      this.running = this.send(dir).finally(() => {
        this.running = undefined
        if (this.changed) {
          this.previous = ''
          this.observe(dir)
        }
      })
    }
  }

  private async send(dir: string): Promise<void> {
    while (this.changed) {
      this.changed = false
      try {
        const forms = await formProvider.getPublishedRunningFormInfos()
        if (this.changed) {
          continue
        }
        const ours = forms.filter((form: formInfo.RunningFormInfo) => form.bundleName === BUNDLE_NAME &&
          form.abilityName === 'ConnectionForm' && form.moduleName === 'entry' && form.formName === 'connection')
        if (ours.length > 0) {
          const data = cardData(dir)
          await Promise.all(ours.map((form: formInfo.RunningFormInfo) =>
            formProvider.updateForm(form.formId, data).catch(() => {})))
        }
      } catch (e) {
        // Some launchers lack FormKit. Never block or fail a VPN for a card.
      }
    }
  }
}
