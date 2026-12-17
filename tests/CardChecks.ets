// Packaged only into the blank-emulator card test. Use the production
// request/report contract, without starting an actual VPN or granting access
// to the app's private files. The only states come from demo-network.json.
import { Want } from '@kit.AbilityKit'
import { BUNDLE_NAME, DEBUG } from 'BuildProfile'
import type { Snapshot } from './vpn/Client'
import { update, VpnRequest } from './vpn/Session'
import { CardReporter } from './widget/Status'

let feed: ((managed: boolean) => void) | undefined = undefined

export function startCardChecks(dir: string): void {
  if (!DEBUG || BUNDLE_NAME !== 'pub.cld.weavepath.uitest' || feed) {
    return
  }
  const state = JSON.parse('QA_SNAPSHOT') as Snapshot
  update(dir, 'CONNECT')
  const request = new VpnRequest(dir)
  const reporter = new CardReporter()
  let timer = -1
  const publish = (): void => {
    state.Time = Date.now()
    if (request.publish(JSON.stringify(state))) {
      reporter.observe(dir, state)
    } else {
      clearInterval(timer)
    }
  }
  feed = (managed: boolean): void => {
    state.ForceEnabled = managed
    publish()
  }
  timer = setInterval(publish, 1500)
  publish()
}

// On returning from the exit link, show the simulated managed state.
// Returning from the title restores the ordinary, disconnectable profile.
export function cardCheckTarget(want: Want): void {
  const page = want.parameters?.['weavePage']
  if (page === 'devices' || page === 'exit') {
    feed?.(page === 'exit')
  }
}
