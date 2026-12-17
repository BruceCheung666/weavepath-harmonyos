#!/usr/bin/env python3
"""Exercise the actual ArkUI on a disposable emulator without starting a VPN.

Run ./build.sh first, then python3 -B tests/emulator_ui.py --target 127.0.0.1:PORT.
Only the QA application can see the synthetic state. The Go integration
tests independently verify the effects of the commands generated here.
"""
import argparse
import base64
import contextlib
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import time
import uuid
import zipfile

ROOT = Path(__file__).resolve().parents[1]
STUDIO = Path(os.environ.get('DEVECO_HOME', '/Applications/DevEco-Studio.app/Contents'))
SDK = Path(os.environ.get('DEVECO_SDK_HOME', STUDIO / 'sdk'))
HDC = SDK / 'default/openharmony/toolchains/hdc'
BUNDLE = 'pub.cld.weavepath.uitest'
SENDER = 'pub.cld.weavepath.shareqa'
OUT = ROOT / 'probe/out'
NATIVE_NONCE = uuid.uuid4().hex[:16]
FIXTURES = {
    'controlAddress': ('LoginPanel', 'origin', 'https://mesh.example.test'),
    'authKey': ('LoginPanel', 'secret', 'fixture-qa-only'),
    'draft': ('FilesPanel', 'draft', 'https://example.test/path'),
    'appBundle': ('AppPolicyPanel', 'input', 'demo.alpha,demo.beta')
}


def check(condition, reason):
    if not condition:
        raise RuntimeError(reason)


def stage(base, native=False, core=None, launcher=False, sender=False, drop_source=False, fixtures=False, alerts=False,
          card=False):
    # Copy sources and debug libraries only. Never copy .sign, keystores
    # or files from the developer's installation.
    for name in ('AppScope', 'hvigor', 'entry/src/main', 'entry/src/default'):
        shutil.copytree(ROOT / name, base / name)
    # A unique launcher name keeps the desktop test separate from a user's
    # regular installation, even when both live on the same emulator.
    for values in (base / 'AppScope/resources').glob('*/element/string.json'):
        strings = json.loads(values.read_text())
        for item in strings['string']:
            if item['name'] in ('app_name', 'lab_name'):
                item['value'] = 'ShareQA' if sender else 'WeaveQA'
        values.write_text(json.dumps(strings))
    if sender:
        main = base / 'entry/src/main'
        cfg = json.loads((main / 'module.json5').read_text())
        module = cfg['module']
        del module['requestPermissions'], module['extensionAbilities']
        ability = module['abilities'][0]
        ability.pop('metadata')
        ability['skills'] = ability['skills'][:1]
        (main / 'module.json5').write_text(json.dumps(cfg))
        shutil.rmtree(main / 'ets')
        (main / 'resources/base/profile/form_config.json').unlink()
        (main / 'ets/pages').mkdir(parents=True)
        (main / 'ets/entryability').mkdir()
        shutil.copy(ROOT / 'tests/ShareSender.ets', main / 'ets/pages/Index.ets')
        (main / 'ets/entryability/EntryAbility.ets').write_text("""import { UIAbility } from '@kit.AbilityKit'
import { window } from '@kit.ArkUI'
export default class EntryAbility extends UIAbility {
  onWindowStageCreate(stage: window.WindowStage): void {
    stage.loadContent('pages/Index').catch(() => {})
  }
}
""")
    if fixtures:
        # On a fresh disposable image never consent to the keyboard's terms.
        # Populate the same state via a QA-only button. Validation, storage,
        # encryption and all subsequent actions are unchanged.
        for key, (panel, prop, sample) in FIXTURES.items():
            path = base / ('entry/src/main/ets/pages/' + panel + '.ets')
            source = path.read_text()
            marker = 'Text' + ('Area' if key in ('draft', 'appBundle') else 'Input') + '({ text: this.' + prop + ','
            check(source.count(marker) == 1, 'check input QA insertion point')
            button = f"Button('QA').id('qa-{key}').onClick(() => {{ this.{prop} = '{sample}' }})\n"
            path.write_text(source.replace(marker, button + marker))
        # Neither read nor replace the system clipboard. Test failed and
        # successful callbacks against the same on-screen message.
        clip = base / 'entry/src/main/ets/vpn/Clipboard.ets'
        feedback = clip.read_text().partition('export function copyFeedback')
        check(bool(feedback[1]), 'missing clipboard feedback')
        clip.write_text("""let qaWrites: number = 0
export async function writeLocal(value: string): Promise<boolean> {
  qaWrites++
  return value === 'https://example.test:8443/preview?q=private' && qaWrites > 1
}
""" + feedback[1] + feedback[2])
    if launcher:
        ability = base / 'entry/src/main/ets/entryability/EntryAbility.ets'
        ability.write_text(ability.read_text().replace(
            'const page = launcherRoute(want, launch)',
            """const page = launcherRoute(want, launch)
      hilog.info(0x0001, 'LauncherQA', 'reason=%{public}d system=%{public}s page=%{public}s type=%{public}s URI=%{public}s',
        launch.launchReason, String(launch.launchReasonMessage === AbilityConstant.REASON_MESSAGE_DESKTOP_SHORTCUT),
        page, typeof want.parameters?.['weavePage'], String(!!want.uri))
      hilog.info(0x0001, 'LauncherQA', 'systemBundle=%{public}s reason=%{public}s extra=%{public}s hasId=%{public}s',
        String(want.parameters?.['ohos.aafwk.param.callerBundleName']),
        String(launch.launchReasonMessage), String(want.parameters?.['ohos.params.launchReasonMessage']),
        String(!!want.parameters?.['ohos.aafwk.param.callerAppId']))"""))
    if drop_source:
        panel = base / 'entry/src/main/ets/pages/AppPolicyPanel.ets'
        source = panel.read_text()
        needle = "          Text('也可从支持拖放的应用拖入图标')"
        check(source.count(needle) == 1, 'check drag QA insertion point')
        panel.write_text("import { unifiedDataChannel, uniformDataStruct } from '@kit.ArkData'\n" +
            source.replace(needle, """          Text('Drag app icon').id('qaSource').height(60).width('90%')
            .backgroundColor('#FFFFFF').draggable(true).onDragStart((event: DragEvent) => {
              const data = new unifiedDataChannel.UnifiedData()
              const app: uniformDataStruct.OpenHarmonyAppItem = {
                uniformDataType: 'openharmony.app-item', appId: 'qa', appName: 'Example',
                appIconId: '1', appLabelId: '2', bundleName: 'example.dragged', abilityName: 'EntryAbility'
              }
              data.addRecord(new unifiedDataChannel.UnifiedRecord(app.uniformDataType, app))
              event.setData(data)
              const result: DragItemInfo = { extraInfo: 'QA' }
              return result
            })
""" + needle))
    if alerts:
        ets = base / 'entry/src/main/ets'
        synthetic = json.dumps(json.loads((ROOT / 'tests/demo-network.json').read_text()))
        checks = (ROOT / 'tests/AlertChecks.ets').read_text()
        (ets / 'AlertChecks.ets').write_text(checks.replace("'QA_SNAPSHOT'", json.dumps(synthetic))
                                             .replace('QA_NONCE', NATIVE_NONCE))
        ability = ets / 'entryability/EntryAbility.ets'
        hook = "stage.loadContent('pages/Index').catch("
        check(ability.read_text().count(hook) == 1, 'check notification QA insertion point')
        ability.write_text("import { runAlertChecks } from '../AlertChecks'\n" +
                           ability.read_text().replace(hook,
                               "stage.loadContent('pages/Index').then(() => { runAlertChecks(this.context) }).catch("))
    if card:
        ets = base / 'entry/src/main/ets'
        synthetic = json.dumps(json.loads((ROOT / 'tests/demo-network.json').read_text()))
        checks = (ROOT / 'tests/CardChecks.ets').read_text()
        (ets / 'CardChecks.ets').write_text(checks.replace("'QA_SNAPSHOT'", json.dumps(synthetic)))
        ability = ets / 'entryability/EntryAbility.ets'
        src = ability.read_text()
        load = "stage.loadContent('pages/Index').catch("
        target = 'onNewWant(want: Want, launch: AbilityConstant.LaunchParam): void {'
        check(src.count(load) == 1 and src.count(target) == 1, 'check card fixture insertion points')
        src = src.replace(load, 'startCardChecks(this.context.filesDir)\n    ' + load)
        src = src.replace(target, target + '\n    cardCheckTarget(want)')
        ability.write_text("import { startCardChecks, cardCheckTarget } from '../CardChecks'\n" + src)
    if native:
        ets = base / 'entry/src/main/ets'
        synthetic = json.dumps(json.loads((ROOT / 'tests/demo-network.json').read_text()))
        checks = (ROOT / 'tests/NativeChecks.ets').read_text()
        (ets / 'NativeChecks.ets').write_text(checks.replace("'QA_SNAPSHOT'", json.dumps(synthetic))
                                             .replace('QA_NONCE', NATIVE_NONCE))
        # Exercise the exact private production builder without requesting
        # notification permission or publishing a notification.
        with (ets / 'vpn/Alerts.ets').open('a') as f:
            f.write('\nexport { destination, STATUS, FILES, OPEN_EXIT, OPEN_DEVICES }\n')
        ability = ets / 'entryability/EntryAbility.ets'
        ability.write_text("import { runNativeChecks } from '../NativeChecks'\n" +
                           ability.read_text().replace("stage.loadContent('pages/Index').catch(",
                               "stage.loadContent('pages/Index').then(() => { setTimeout(() => { runNativeChecks(this.context) }, 900) }).catch("))
    if core:
        ets = base / 'entry/src/main/ets'
        checks = (ROOT / 'tests/CoreChecks.ets').read_text()
        for marker, label in [('QA_HTTPS_PORT', 'control'), ('QA_AUTH_PORT', 'auth')]:
            checks = checks.replace(marker, str(int(core[label])))
        check(re.fullmatch(r'qa-[A-Z2-7]{26}\.txt', core['filename']), 'invalid QA filename')
        checks = checks.replace('QA_TEST_INBOX_NAME', core['filename'])
        (ets / 'CoreChecks.ets').write_text(checks)
        ability = ets / 'entryability/EntryAbility.ets'
        ability.write_text("import { runCoreChecks } from '../CoreChecks'\n" +
                           ability.read_text().replace("stage.loadContent('pages/Index').catch(",
                               "stage.loadContent('pages/Index').then(() => { runCoreChecks(this.context) }).catch("))
    for name in ('hvigorfile.ts', 'oh-package.json5', 'entry/hvigorfile.ts',
                 'entry/oh-package.json5', 'entry/build-profile.json5'):
        shutil.copy(ROOT / name, base / name)
    cfg = json.loads((ROOT / 'build-profile.json5').read_text())
    cfg['app']['signingConfigs'] = []
    product = next(p for p in cfg['app']['products'] if p['name'] == 'default')
    product['bundleName'] = SENDER if sender else BUNDLE
    shortcuts = base / 'entry/src/default/resources/base/profile/shortcuts_config.json'
    source = json.loads(shortcuts.read_text())
    for item in source['shortcuts']:
        check(item['wants'][0]['bundleName'] == 'dev.tailnet.harmonyprobe', 'wrong debug shortcut')
        item['wants'][0]['bundleName'] = BUNDLE
    shortcuts.write_text(json.dumps(source))
    product.pop('signingConfig', None)
    (base / 'build-profile.json5').write_text(json.dumps(cfg))
    libs = base / 'probe/out'
    libs.mkdir(parents=True)
    for name in ('libprobe.so', 'librouteprobe.so'):
        shutil.copy((OUT / 'emulator-core' if core else OUT) / name, libs / name)
    env = dict(os.environ, JAVA_HOME=str(STUDIO / 'jbr/Contents/Home'), DEVECO_SDK_HOME=str(SDK))
    env['PATH'] = ':'.join(str(STUDIO / 'tools' / d / 'bin') for d in ('node', 'ohpm', 'hvigor')) + ':' + env['PATH']
    for cmd in ('ohpm install',
                'hvigorw --mode module -p module=entry@default -p product=default -p buildMode=debug assembleHap --no-daemon'):
        subprocess.run(cmd.split(), cwd=base, env=env, check=True, timeout=240)
    hap = base / 'entry/build/default/outputs/default/entry-default-unsigned.hap'
    with zipfile.ZipFile(hap) as z:
        manifest = json.loads(z.read('module.json'))
        check(manifest['app']['bundleName'] == product['bundleName'], 'unexpected QA bundle')
        if not sender:
            links = [skill for skill in manifest['module']['abilities'][0]['skills']
                     if 'ohos.want.action.viewData' in skill['actions']]
            check(len(links) == 1 and links[0]['uris'] == [{'scheme': 'weavepathlab', 'host': 'navigate'}],
                  'debug navigation competed with release client')
        links = json.loads(z.read('resources/base/profile/shortcuts_config.json'))['shortcuts']
        check(len(links) == 4 and all(x['wants'][0]['bundleName'] == BUNDLE for x in links), 'wrong QA shortcuts')
        go = z.read('libs/arm64-v8a/libprobe.so')
        check(b'harmony_lab' not in go and b'harmony_release' not in go, 'use regular debug libraries')
        check((b'harmony_emulator' in go) == bool(core), 'wrong QA binary')
    return hap


class Emulator:
    wait_seconds = 9

    def __init__(self, target, fixtures=False):
        self.fixtures = fixtures
        check(re.fullmatch(r'127\.0\.0\.1:\d+', target), 'an explicit local emulator target is required')
        self.target = target
        check(self.shell('param get const.product.model').strip() == 'emulator', 'not a DevEco emulator')
        self.dump = '/data/local/tmp/wp-' + uuid.uuid4().hex + '.json'
        self.state = json.loads((ROOT / 'tests/demo-network.json').read_text())
        self.last = 0
        attempt = uuid.uuid4().hex
        self.request = 'CONNECT:' + attempt
        self.report = 'tun-report.' + attempt
        self.published = False

    def run(self, *args):
        return subprocess.run([HDC, '-t', self.target, *args], capture_output=True, text=True,
                              check=True, timeout=30).stdout

    def shell(self, command):
        return self.run('shell', command)

    def files(self, command):
        return self.run('shell', '-b', BUNDLE, 'cd data/storage/el2/base/haps/entry/files && ' + command).strip()

    @contextlib.contextmanager
    def installed(self, hap, synthetic=True, onboarding=False):
        listing = self.shell('bm dump -a')
        check('com.ohos.' in listing and BUNDLE not in listing, 'use a clean emulator without an existing QA package')
        check('install bundle successfully' in self.run('install', str(hap)), 'QA install failed')
        try:
            check('start ability successfully' in self.shell('aa start -a EntryAbility -b ' + BUNDLE), 'start failed')
            self.wait('connect')
            check('managedBanner' not in self.view(), 'unexpected enterprise policy on unmanaged emulator')
            if onboarding:
                exercise_intro(self)
            if synthetic:
                self.publish()
            yield
        finally:
            self.shell('aa force-stop ' + BUNDLE)
            self.shell('rm -f ' + self.dump)
            check('uninstall bundle successfully' in self.run('uninstall', BUNDLE), 'QA cleanup failed')

    def publish(self):
        self.state['Time'] = int(time.time() * 1000)
        data = json.dumps(self.state, separators=(',', ':')).encode()
        encoded = base64.b64encode(data).decode()
        parts = []
        for start in range(0, len(encoded), 768):
            name = f'ui-{start}'
            parts.append(name)
            out = self.files(f'echo {encoded[start:start+768]} | base64 -d > {name}')
            check(not out, 'unable to set test snapshot ' + out[:100])
        # Match the extension's per-attempt report instead of exercising
        # only the legacy reader. Never replace a STOP with the next frame.
        if self.published:
            check(self.files('cat tun-state') == self.request, 'attempt changed during synthetic session')
        # This emulator permits writes but no rename via the debug shell.
        # CardChecks and the USB suite exercise the actual atomic publisher.
        command = f'cat {" ".join(parts)} > {self.report}'
        if not self.published:
            command += f' && printf {self.request} > tun-state'
        result = self.files(command + ' && echo OK')
        check(result == 'OK', 'cannot publish snapshot ' + result[:120])
        self.published = True
        self.last = time.monotonic()

    def command(self, name):
        raw = self.files(f'cat {name}')
        cmd = json.loads(raw)
        check(cmd.get('Session') == self.state['ExitSession'] and cmd.get('Serial', 0) > 0, 'wrong command session')
        return cmd

    def view(self, bundle=BUNDLE):
        if self.last and time.monotonic() - self.last > 6:
            self.publish()
        raw = self.shell(f'uitest dumpLayout -p {self.dump} >/dev/null && cat {self.dump}; rm -f {self.dump}')
        if not raw.startswith('{'):
            return {}
        root = json.loads(raw)
        self.width, self.height = map(int, re.findall(r'\d+', root['attributes']['bounds'])[-2:])
        result = {}

        def visit(node, parent=''):
            attr = node['attributes']
            owner = attr.get('bundleName') or parent
            if owner == bundle and attr.get('key'):
                result[attr['key']] = attr
            for child in node.get('children', []):
                visit(child, owner)
        visit(root)
        return result

    def scroll(self, up):
        x = self.width // 2
        start, end = int(self.height * .70), int(self.height * .39)
        if up:
            start, end = end, start
        self.shell(f'uitest uiInput swipe {x} {start} {x} {end} 1050')

    def wait(self, key, label=None):
        deadline = time.monotonic() + self.wait_seconds
        while True:
            visible = self.view()
            node = visible.get(key)
            if visible and not node and key != 'connect':
                up = key in ('manageAccounts', 'activeAccount', 'localDetails', 'section0', 'section1',
                             'section2', 'section3', 'switch-b', 'peerCount', 'filter2', 'dnsDetails', 'exitState',
                             'lockOpen', 'loginMethods', 'customServer', 'controlAddress', 'officialServer', 'browserMode',
                             'reauthProgress', 'cancelAccount', 'confirmAccount', 'compose', 'messageType',
                             'previewOutgoing', 'clearSelection', 'sendFiles', 'draft', 'reportGenerate',
                             'stopDiagnostics', 'reviewShare', 'showSend', 'chooseFiles', 'exitPause', 'exitResume',
                             'exitForget', 'pausedDetails', 'viewInbox', 'newFiles', 'readAll', 'unreadCount',
                             'filterUnread', 'inboxMessage', 'deleteHelp',
                             'qa-controlAddress', 'qa-draft', 'qa-appBundle', 'appBundle', 'policyActive',
                             'dnsToggle', 'dnsState', 'routeToggle', 'routeState')
                self.scroll(up)
                if time.monotonic() >= deadline:
                    raise RuntimeError('cannot find ' + key + ' among ' + repr(list(visible)))
                continue
            if node and (label is None or label in node.get('text', '')):
                return node
            if time.monotonic() >= deadline:
                raise RuntimeError('missing UI state for ' + key)
            time.sleep(0.12)

    def click(self, key, long=False):
        for _ in range(6):
            node = self.wait(key)
            a, b, c, d = map(int, re.findall(r'-?\d+', node['bounds']))
            x, y = (a + c) // 2, (b + d) // 2
            if self.height * 0.08 < y < self.height * 0.92 and 0 < x < self.width:
                check(node['enabled'] == 'true', 'disabled ' + key)
                command = 'longClick' if long else 'click'
                check('No Error' in self.shell(f'uitest uiInput {command} {x} {y}'), 'click failed')
                return
            self.scroll(y < self.height / 2)
        raise RuntimeError('cannot scroll to ' + key)

    def enter(self, key, value):
        if self.fixtures:
            check(FIXTURES[key][2] == value, 'unknown QA sample')
            self.click('qa-' + key)
            self.wait(key, None if key == 'authKey' else value)
            return
        check(re.fullmatch(r'[A-Za-z0-9:.,/-]+', value), 'unsupported test input')
        node = self.wait(key)
        a, b, c, d = map(int, re.findall(r'-?\d+', node['bounds']))
        x, y = (a + c) // 2, (b + d) // 2
        check(0 < x < self.width and 0 < y < self.height, 'offscreen text input')
        check('No Error' in self.shell(f'uitest uiInput inputText {x} {y} {value}'), 'text input failed')
        check(key in self.view(), 'input lost focus')
        check('No Error' in self.shell('uitest uiInput keyEvent Back'), 'keyboard dismissal failed')


def exercise(ui):
    exercise_links(ui)
    exercise_shortcuts(ui)
    exercise_inbox_link(ui)
    exercise_unread(ui)
    ui.wait('activeAccount', 'alice@')
    ui.click('manageAccounts')
    ui.click('switch-b')
    ui.click('cancelAccount')
    ui.click('deleteHelp')
    ui.wait('deleteExplanation', '所有成员')
    ui.wait('deletionSupport')
    check('ownerGeneral' not in ui.view(), 'member saw owner link')
    ui.state['Local']['TailnetOwner'] = True
    ui.publish()
    ui.wait('deleteExplanation', '你是当前网络的所有者')
    ui.wait('ownerGeneral')
    del ui.state['Local']['TailnetOwner']
    ui.publish()
    ui.wait('deleteExplanation', '请联系网络所有者')
    check('ownerGeneral' not in ui.view(), 'stale owner help on downgrade')
    ui.click('deleteHelp')
    ui.click('reauth')
    ui.click('cancelAccount')
    check(ui.files('test ! -f account-request && echo OK') == 'OK', 'cancel sent a switch')
    ui.click('reauth')
    ui.click('confirmAccount')
    cmd = ui.command('account-request')
    check(cmd['Action'] == 'reauth' and cmd['ID'] == cmd['From'] == 'a' and not cmd.get('Control'), 'bad reauth')
    ui.state['Accounts']['Serial'] = cmd['Serial']
    ui.state['Login'] = dict(Reauth=True, Expires=int(time.time() * 1000) + 60000, Control='', WithKey=False)
    ui.publish()
    ui.wait('reauthProgress', '重新认证')
    ui.state['Login']['Reauth'] = False
    ui.publish()
    print('PASS renewal confirmation and local deletion help', flush=True)
    ui.click('manageAccounts')
    exercise_devices(ui)
    ui.click('section1')
    exercise_network(ui)


def exercise_devices(ui):
    ui.wait('peerHeading0', '收藏的设备')
    ui.wait('peerHeading1', 'Bob')
    ui.click('filter2')
    ui.wait('peerCount', '1 台')
    ui.click('peerMore0')
    ui.wait('menuPing')
    ui.click('peerMore0')
    ui.wait('peerMore0', '更多')
    ui.click('peer0', long=True)
    for key in ('menuDNS', 'menuIPv4', 'menuIPv6', 'menuFavorite'):
        ui.wait(key)
    ui.click('menuPing')
    time.sleep(.4)
    cmd = ui.command('device-action')
    check(cmd['ID'] == 'testpeer1' and cmd['Action'] == 'ping', 'wrong ping target')
    ui.state['Action']['Serial'] = cmd['Serial']
    paths = [dict(Path='derp', Region='SEA'), {}, dict(Path='direct', Region='')]
    ui.state['Ping'] = dict(ID=cmd['ID'], Serial=cmd['Serial'], Running=True, Times=[3.1, -1, 3.5],
                            Path='direct', Region='', Paths=paths)
    ui.publish()
    ui.wait('pingResult', '3.3 ms')
    ui.wait('pingSelected', '直连')
    ui.wait('stopPing')
    ui.click('pingSample0')
    ui.wait('pingSelected', 'SEA')
    paths.extend([dict(Path='peer-relay')] + [dict(Path='direct')] * 6)
    ui.state['Ping'].update(Running=False, Times=[3.1, -1, 3.5, 9, 3, 2, 4, 4, 4, 0])
    ui.publish()
    ui.wait('pingResult', '应答 9/10')
    ui.wait('pingSelected', 'SEA')
    ui.click('pingSample1')
    ui.wait('pingSelected', '超时')
    ui.click('pingSample3')
    ui.wait('pingSelected', '对等节点中继')
    ui.click('pingSample3')
    ui.wait('pingSelected', '0.0 ms')
    ui.click('ping')
    again = ui.command('device-action')
    check(again['Action'] == 'ping' and again['Serial'] > cmd['Serial'], 'wrong restart ping')
    ui.state['Action']['Serial'] = again['Serial']
    ui.state['Ping'].update(Running=True, Serial=again['Serial'], Times=[17], Paths=paths[:1])
    ui.publish()
    ui.wait('pingSelected', '17.0 ms')
    ui.click('stopPing')
    stop = ui.command('device-action')
    check(stop['ID'] == cmd['ID'] and stop['Action'] == 'stop-ping', 'wrong stop ping')
    ui.state['Action']['Serial'] = stop['Serial']
    del ui.state['Ping']
    ui.publish()
    ui.wait('ping')
    ui.click('favorite')
    cmd = ui.command('device-action')
    check(cmd['Action'] == 'favorite' and not cmd['Enabled'], 'wrong unpin request')
    ui.state['Peers'][0]['Favorite'] = False
    ui.state['Action']['Serial'] = cmd['Serial']
    ui.publish()
    ui.wait('peerCount', '0 台')
    ui.click('localDetails')
    ui.wait('sessionUsage', '1 小时 3 分钟')
    ui.wait('sessionUsage', '1.5 GiB')
    exercise_health(ui)
    ui.click('incoming')
    cmd = ui.command('device-action')
    check(cmd['Action'] == 'shields' and cmd['Enabled'], 'wrong incoming rule')
    ui.state['Action']['Serial'] = cmd['Serial']
    ui.state['Local']['ShieldsUp'] = True
    ui.publish()
    ui.wait('incoming', '已阻止')
    print('PASS account groups, filters, long press, Ping, favorite, counters and incoming control', flush=True)


def exercise_network(ui):
    ui.click('dnsDetails')
    ui.wait('dnsDetails', '收起')
    ui.click('dnsDetails')
    ui.click('dnsToggle')
    ui.click('routeToggle')
    ui.click('appPolicyEdit')
    ui.click('appMode1')
    ui.click('appPolicySave')
    ui.wait('appPolicyError', '至少')
    ui.click('addBrowser')
    ui.click('appPolicySave')
    ui.wait('applyOptions', '应用网络设置')
    policy = dict(Mode='include', Bundles=['com.huawei.hmos.browser'])
    check(json.loads(ui.files('cat app-policy')) == policy, 'wrong app policy')
    for enable in (False, True):
        if enable:
            ui.click('dnsToggle')
            ui.click('routeToggle')
        ui.click('applyOptions')
        cmd = ui.command('device-action')
        check(cmd['Action'] == 'network-options' and cmd['AppPolicy'] == policy and
              cmd['Options'] == dict(AcceptDNS=enable, AcceptRoutes=enable), 'wrong live edit')
        check(ui.files('cat tun-state') == ui.request and
              json.loads(ui.files('cat ' + ui.report))['ExitSession'] == ui.state['ExitSession'],
              'UI restarted the extension for a live edit')
        ui.state.update(AppPolicy=policy, Options=cmd['Options'], DNSActive=enable, MagicDNSEnabled=enable,
                        Subnets=['192.0.2.0/24'] if enable else [])
        ui.state['Action']['Serial'] = cmd['Serial']
        ui.publish()
        ui.wait('dnsState', 'MagicDNS' if enable else '已关闭')
        ui.wait('routeState', '已应用 1' if enable else '已关闭')
    ui.wait('policyActive', '仅所选 1')
    print('PASS apply app list, DNS and routes in-session and restore both switches', flush=True)
    ui.click('exitPanel')
    ui.click('exitAuto')
    cmd = ui.command('exit-request')
    check(cmd['Auto'] and not cmd['ID'] and 'Serve' not in cmd, 'wrong auto exit command')
    ui.state.update(ExitSerial=cmd['Serial'], ExitActive=True,
                    Exit=dict(ID='testpeer1', Name='workstation', Online=True, Offered=True, Auto=True, AllowLAN=False))
    ui.publish()
    ui.wait('exitState', '自动选择')
    exercise_exit_pause(ui)
    print('PASS DNS, split rules, automatic exit, pause, unavailable target and restore', flush=True)
    ui.click('sharePanel')
    ui.click('suggestRoute0')
    ui.click('shareConfirm')
    ui.wait('sharePrompt', '10.9.8.0/24')
    ui.click('shareConfirm')
    cmd = ui.command('device-action')
    check(cmd['Action'] == 'publish-route' and cmd['Value'] == '10.9.8.0/24', 'wrong subnet')
    ui.state['Action']['Serial'] = cmd['Serial']
    ui.state['SubnetHost']['Routes'] = [dict(Prefix=cmd['Value'], Approved=False, Active=False)]
    ui.publish()
    ui.wait('routeApproval0', '等待')
    ui.click('withdrawRoute0')
    ui.click('shareConfirm')
    cmd = ui.command('device-action')
    check(cmd['Action'] == 'withdraw-route' and cmd['Old'] == '10.9.8.0/24', 'wrong withdrawal')
    ui.state['Action']['Serial'] = cmd['Serial']
    ui.publish()
    print('PASS subnet opt-in, approval state and withdrawal', flush=True)
    ui.click('section2')
    ui.click('compose')
    ui.enter('draft', 'https://example.test/path')
    ui.click('prepareMessage')
    ui.wait('messageType', '链接')
    ui.wait('previewOutgoing', 'example.test')
    check(ui.wait('receiver1', '离线')['enabled'] == 'false', 'offline recipient enabled')
    ui.state['Peers'][1].update(Online=True, OfflineTarget=False, CanSend=True)
    ui.publish()
    ui.wait('recipient0', 'Laptop')
    check(ui.wait('receiver0', '选择')['enabled'] == 'true', 'woken peer unavailable')
    ui.state['Peers'][1].update(Online=False, OfflineTarget=True, CanSend=False)
    ui.publish()
    check(ui.wait('receiver1', '离线')['enabled'] == 'false', 'returned offline target selected')
    ui.click('receiver0')
    ui.wait('sendFiles')
    ui.click('clearSelection')
    check(ui.command('device-action')['Serial'] == cmd['Serial'], 'selection alone sent a file')
    print('PASS inline message preview, sender confirmation gate and cancel', flush=True)
    ui.wait('inbox', '1')
    ui.click('downloadOption')
    ui.wait('downloadNotice', '下载目录')
    ui.click('cancelDownloads')
    check(ui.command('device-action')['Action'] != 'downloads', 'implicit download permission')
    ui.click('downloadOption')
    ui.click('allowDownloads')
    end = time.monotonic() + 6
    while time.monotonic() < end:
        cmd = ui.command('device-action')
        if cmd['Action'] == 'downloads':
            break
        time.sleep(.2)
    check(cmd['Action'] == 'downloads' and cmd['Enabled'] and not cmd['Value'], 'wrong download consent')
    ui.state['Action']['Serial'] = cmd['Serial']
    ui.state['Files']['Automatic'] = True
    ui.state['Files']['Saved'] = ['report.txt']
    ui.state['Files']['Renamed'] = [dict(Name='report.txt', Copy='report (1).txt')]
    ui.publish()
    ui.wait('downloadState', 'Download/' + BUNDLE)
    ui.wait('openDownloads')
    ui.wait('savedCopy0', 'report (1).txt')
    ui.click('previewFile0')
    ui.click('cancelPreview')
    check(ui.command('device-action')['Action'] == 'downloads', 'previewed before consent')
    ui.click('downloadOption')
    cmd = ui.command('device-action')
    check(cmd['Action'] == 'downloads' and not cmd['Enabled'], 'missing disable')
    ui.state['Action']['Serial'] = cmd['Serial']
    ui.state['Files']['Automatic'] = False
    ui.publish()
    ui.wait('downloadState', '应用内')
    print('PASS explicit system Downloads opt-in, report and disable', flush=True)
    ui.click('removeFile0')
    ui.click('keepFile')
    check(ui.command('device-action')['Action'] != 'delete-file', 'cancel sent delete')
    ui.click('removeFile0')
    ui.click('confirmDelete')
    cmd = ui.command('device-action')
    check(cmd['Action'] == 'delete-file' and cmd['Value'] == 'report.txt' and cmd['Size'] == 1234,
          'unexpected file delete')
    ui.state['Action']['Serial'] = cmd['Serial']
    ui.state['Files']['Inbox'] = []
    ui.publish()
    ui.wait('inbox', '0')
    print('PASS Taildrop inbox, cancel and explicit deletion', flush=True)
    ui.click('manageAccounts')
    ui.click('switch-b')
    ui.click('confirmAccount')
    cmd = ui.command('account-request')
    check(cmd['From'] == 'a' and cmd['ID'] == 'b' and cmd['Action'] == 'switch', 'wrong profile switch')
    print('PASS account cancel and confirm', flush=True)
    exercise_login(ui, cmd['Serial'])


def exercise_exit_pause(ui):
    active = ui.state['Exit']
    ui.click('exitPause')
    cmd = ui.command('exit-request')
    check(cmd.get('Use') is False and cmd['Auto'] and not cmd['ID'] and not cmd['AllowLAN'], 'wrong pause')
    prior = dict(ID='', Name='', Auto=True, AllowLAN=False, Available=False)
    ui.state.update(ExitSerial=cmd['Serial'], ExitActive=False, Exit=dict(ID='', AllowLAN=False, Paused=prior))
    ui.publish()
    ui.wait('exitState', '已暂停')
    ui.wait('pausedDetails', '暂不可用')
    check(ui.wait('exitResume')['enabled'] == 'false', 'offline selection enabled')
    prior['Available'] = True
    ui.publish()
    ui.wait('pausedDetails', '恢复后')
    ui.click('exitResume')
    cmd = ui.command('exit-request')
    check(cmd.get('Use') is True and cmd['Auto'] and not cmd['ID'] and not cmd['AllowLAN'], 'wrong resume')
    ui.state.update(ExitSerial=cmd['Serial'], ExitActive=True, Exit=active)
    ui.publish()
    ui.wait('exitState', '自动选择')


def exercise_unread(ui):
    files = ui.state['Files']
    original = files['Inbox']
    files['Inbox'] = [dict(Name=f'example-{i}.txt', Size=i) for i in range(3)]
    files['Unread'] = [item['Name'] for item in files['Inbox']]
    files['InboxRevision'] = 'c' * 32
    ui.publish()
    ui.click('section0')
    ui.wait('newFiles', '3 项')
    ui.click('viewInbox')
    ui.wait('showSend')
    files.update(Receiving=2, ReceivedBytes=1024, ReceivingSize=4096)
    ui.publish()
    ui.wait('receivingFiles', '1.0 KiB / 4.0 KiB')
    ui.wait('receiveProgress')
    files.update(Receiving=1, ReceivedBytes=2048, ReceivingSize=0)
    ui.publish()
    ui.wait('receivingFiles', '已接收 2.0 KiB')
    check('receiveProgress' not in ui.view(), 'unknown size should not show a percentage')
    files.update(Receiving=0, ReceivedBytes=0)
    ui.publish()
    ui.wait('readFile0')
    print('PASS aggregate incoming progress, unknown size and cleanup', flush=True)
    ui.click('readFile0')
    cmd = ui.command('device-action')
    check(cmd['Action'] == 'read-inbox' and cmd['Value'] == 'example-0.txt'
          and cmd['Token'] == 'c' * 32, 'wrong individual read')
    ui.state['Action']['Serial'] = cmd['Serial']
    files['Unread'].pop(0)
    files['InboxRevision'] = 'b' * 32
    ui.publish()
    ui.wait('readAll')
    end = time.monotonic() + 6
    while time.monotonic() < end:
        screen = ui.view()
        if 'readFile0' not in screen and screen.get('readAll', {}).get('enabled') == 'true':
            break
        time.sleep(.2)
    ui.wait('unreadCount', '2 项未读')
    ui.click('filterUnread')
    ui.wait('filterUnread', '查看全部')
    ui.wait('inboxName0', 'example-1.txt')
    ui.wait('inboxName1', 'example-2.txt')
    ui.click('readAll')
    cmd = ui.command('device-action')
    check(cmd['Action'] == 'read-inbox' and not cmd['Value'] and cmd['Token'] == 'b' * 32, 'wrong bulk read')
    ui.state['Action']['Serial'] = cmd['Serial']
    files['Unread'] = []
    files.pop('InboxRevision')
    ui.publish()
    ui.wait('unreadCount', '没有未读收件')
    ui.click('filterUnread')
    ui.wait('inboxName0', 'example-0.txt')
    ui.wait('inbox', '3')
    ui.click('section0')
    ui.wait('localDetails')
    check('newFiles' not in ui.view(), 'stale inbox banner')
    files['Inbox'] = original
    ui.publish()
    print('PASS inbox banner, filter unread, mark one/all and preserve files', flush=True)


def exercise_inbox_link(ui):
    address = 'https://example.test:8443/preview?q=private'
    name = hashlib.md5(address.encode()).hexdigest() + '.url'
    content = f'[InternetShortcut]\r\nURL={address}\r\n'.encode()
    files = ui.state['Files']
    original = files['Inbox']
    files['Inbox'] = [dict(Name=name, Size=len(content))]
    files['Unread'] = [name]
    files['InboxRevision'] = 'd' * 32
    ui.publish()
    check('start ability successfully' in ui.shell('aa start -a EntryAbility -b ' + BUNDLE +
          ' --ps weavePage inbox'), 'cannot open inbox destination')
    ui.wait('showSend')
    ui.click('showMessage0')
    cmd = ui.command('device-action')
    check(cmd['Action'] == 'save-file' and cmd['Value'] == name and cmd['Size'] == len(content)
          and re.fullmatch('[a-f0-9]{32}', cmd['Token']) and cmd['Session'] == 'qa-only', 'invalid preview request')
    folder = 'node/file-transfer/qa-only'
    path = folder + '/save-' + cmd['Token']
    check(ui.files('mkdir -p ' + folder + ' && echo ' + base64.b64encode(content).decode() +
                   ' | base64 -d > ' + path + ' && echo OK') == 'OK', 'cannot stage test shortcut')
    ui.state['Action']['Serial'] = cmd['Serial']
    files['Job'] = dict(Action='save-file', Serial=cmd['Serial'], Token=cmd['Token'], Name=name,
                        Finished=True, Size=len(content), Bytes=len(content), Error='')
    ui.publish()
    ui.wait('inlineText', address)
    ui.click('openMessage')
    check(ui.wait('linkOrigin', 'example.test')['text'] == 'https://example.test:8443', 'untrusted authority')
    ui.click('cancelOpen')
    ui.wait('openMessage')
    check(ui.command('device-action') == cmd, 'cancel acknowledged a message')
    if ui.fixtures:
        ui.click('copyMessage')
        ui.wait('inboxMessage', '无法复制')
        check(ui.command('device-action') == cmd, 'failed copy acknowledged a message')
        ui.click('copyMessage')
        ui.wait('inboxMessage', '已复制到本机')
        read = ui.command('device-action')
        check(read['Action'] == 'read-inbox' and read['Value'] == name and read['Token'] == 'd' * 32,
              'wrong message acknowledged after copy')
        ui.state['Action']['Serial'] = read['Serial']
        print('PASS copy failure preserves unread, simulated success acknowledges original only', flush=True)
    files.pop('Unread')
    files.pop('InboxRevision')
    ui.publish()
    check(ui.files('test ! -f ' + path + ' && echo OK') == 'OK', 'preview left a private copy')
    ui.click('showSend')
    ui.wait('chooseFiles')
    files.pop('Job')
    files['Inbox'] = original
    ui.publish()
    ui.click('section0')
    print('PASS inbox notification target, .url preview, exact origin, cancel and staging cleanup', flush=True)


def exercise_health(ui):
    ui.wait('healthy', '未检测到异常')
    local = ui.state['Local']
    local.update(Health=['network-status', 'login-state'], HealthHigh=['login-state'],
                 HealthImpacts=['network-status'])
    ui.publish()
    ui.wait('healthCount', '2 项')
    ui.wait('high-login-state', '严重异常')
    ui.wait('health-login-state', '重新登录')
    ui.wait('impact-network-status', '影响连接')
    ui.wait('copyHealth-network-status')
    local.update(Health=[], HealthHigh=[], HealthImpacts=[])
    ui.publish()
    ui.wait('healthy', '未检测到异常')
    print('PASS live health severity, connectivity indicator, recovery and copy affordance', flush=True)


def exercise_links(ui):
    def launch(path):
        cmd = f'aa start -a EntryAbility -b {BUNDLE} -A ohos.want.action.viewData -U weavepathlab://navigate/{path}'
        check('start ability successfully' in ui.shell(cmd), 'navigation link failed')
    ui.wait('activeAccount', 'alice@')
    launch('main/devices/Workstation')
    ui.wait('closeDeviceLink')
    ui.wait('ping')
    ui.click('closeDeviceLink')
    ui.wait('localDetails')
    launch('main/devices/mydevice')
    ui.wait('incoming')
    launch('main/devices/unknown')
    ui.wait('linkError', '唯一')
    launch('main/exit-nodes/location/us')
    ui.wait('exitAuto')
    launch('settings')
    ui.wait('shortcutToggle')
    launch('main/files')
    ui.wait('inbox')
    launch('main/devices')
    ui.wait('peerCount', '2 台')
    for name in ('exit-request', 'device-action', 'account-request'):
        check(ui.files(f'test ! -f {name} && echo OK') == 'OK', 'link caused a VPN operation')
    print('PASS device, self, unknown, location, settings and files navigation links with no commands', flush=True)


def exercise_external(ui):
    def submit(action, args=''):
        cmd = f'aa start -a EntryAbility -b {BUNDLE} -A pub.cld.weavepath.action.{action} {args}'
        check('start ability successfully' in ui.shell(cmd), 'external action launch failed')

    ui.wait('activeAccount', 'alice@')
    submit('DISCONNECT_VPN')
    ui.wait('externalTitle', '断开 VPN')
    ui.click('externalCancel')
    ui.wait('connect', '断开连接')
    submit('CONNECT_VPN')
    ui.wait('externalError', '已启动')
    ui.click('externalCancel')
    submit('USE_EXIT_NODE', '--ps exitNode workstation --ps allowLanAccess true')
    ui.wait('externalError', '参数无效')
    ui.click('externalCancel')
    submit('USE_EXIT_NODE', '--ps exitNode workstation --pb allowLanAccess true')
    ui.wait('externalDetail', '允许直接')
    check(ui.files('test ! -f exit-request && echo OK') == 'OK', 'external request executed without review')
    ui.state['ExitSession'] = 'changed'
    ui.publish()
    ui.click('externalApprove')
    ui.wait('externalError', '变化')
    check(ui.files('test ! -f exit-request && echo OK') == 'OK', 'action crossed profiles')
    ui.click('externalCancel')
    ui.state['ExitSession'] = 'qa-only'
    ui.publish()
    submit('USE_EXIT_NODE', '--ps exitNode workstation --pb allowLanAccess true')
    ui.wait('externalDetail', 'workstation')
    ui.click('externalApprove')
    cmd = ui.command('exit-request')
    check(cmd['ID'] == 'testpeer1' and cmd['AllowLAN'] and not cmd.get('Auto') and
          'Serve' not in cmd, 'external exit command changed')
    ui.state.update(ExitSerial=cmd['Serial'], ExitActive=True,
                    Exit=dict(ID='testpeer1', Name='workstation', Online=True, Offered=True, AllowLAN=True))
    ui.publish()
    ui.wait('exitState', 'workstation')
    submit('USE_EXIT_NODE')
    ui.wait('externalTitle', '停止使用')
    ui.click('externalApprove')
    cmd = ui.command('exit-request')
    check(not cmd['ID'] and not cmd['AllowLAN'] and 'Serve' not in cmd, 'external exit clear changed')
    ui.state.update(ExitSerial=cmd['Serial'], ExitActive=False, Exit=dict(ID='', AllowLAN=False))
    ui.publish()
    ui.wait('connect', '断开连接')
    ui.click('section0')
    print('PASS external actions, cancellation, stale session, exit selection, LAN and removal', flush=True)


def exercise_shortcuts(ui):
    exercise_external(ui)
    def launch(page):
        cmd = f'aa start -a EntryAbility -b {BUNDLE} --ps weavePage {page}'
        check('start ability successfully' in ui.shell(cmd), 'shortcut failed ' + page)

    ui.wait('activeAccount', 'alice@')
    launch('settings')
    ui.click('shortcutToggle')
    wait_for_pref = lambda: ui.files('cat launcher-shortcuts')
    end = time.monotonic() + 4
    while wait_for_pref() != 'direct' and time.monotonic() < end:
        time.sleep(.2)
    check(wait_for_pref() == 'direct', 'shortcut opt-in failed')
    # A public launch never gains desktop authority from its Want parameters.
    check('start ability successfully' in ui.shell(f'aa start -a EntryAbility -b {BUNDLE} ' +
          '--ps weavePage disconnect --ps launchReasonMessage ReasonMessage_DesktopShortcut ' +
          '--ps ohos.aafwk.param.callerBundleName com.ohos.sceneboard'), 'intent test failed')
    ui.wait('connect', '确认断开')
    ui.click('cancelShortcut')
    ui.wait('connect', '断开连接')
    launch('settings')
    ui.click('shortcutToggle')
    ui.wait('shortcutToggle')
    check(wait_for_pref() == 'confirm', 'shortcut opt-out failed')
    launch('disconnect')
    ui.wait('connect', '确认断开')
    ui.click('cancelShortcut')
    ui.wait('connect', '断开连接')
    launch('connect')
    ui.wait('connect', '已启动')
    ui.click('connect')
    ui.wait('connect', '断开连接')
    launch('files')
    ui.wait('inbox', '1')
    launch('exit')
    ui.wait('exitAuto')
    launch('settings')
    ui.click('lockOpen')
    cmd = ui.command('device-action')
    check(cmd['Action'] == 'lock-status' and not cmd['ID'], 'unexpected lock command')
    ui.state['Local']['Lock'] = dict(Enabled=True, Signed=True, Trusted=False, Filtered=2,
                                    Node='nodekey:' + 'a' * 64, Public='tlpub:' + 'b' * 64)
    ui.state['Action']['Serial'] = cmd['Serial']
    ui.publish()
    ui.wait('lockVerdict', '已签名')
    ui.wait('publicNodeKey', 'nodekey:')
    ui.wait('publicLockKey', 'tlpub:')
    ui.click('lockOpen')
    ui.click('permissions')
    ui.wait('checkPermissions', '重新检查权限')
    ui.click('checkPermissions')
    ui.wait('checkPermissions', '重新检查权限')
    ui.click('permissions')
    print('PASS permissions and system access status (read-only)', flush=True)
    ui.click('alertSettings')
    for pref in ('status', 'health', 'files', 'expiry'):
        node = ui.wait('alert-' + pref)
        check(node['checked'] == 'false', 'notification not opt-in')
    check(ui.files('test ! -f alerts && echo OK') == 'OK', 'passive navigation changed preferences')
    ui.click('alertSettings')
    ui.click('reportGenerate')
    content = ui.wait('reportBody', 'WeavePath')['text']
    check('MagicDNS' in content and all(value not in content for value in
          ('100.76', 'alice', 'nodekey:', 'tlpub:', 'report.txt', '192.0.2', 'qa-only')), 'report leaked data')
    ui.click('reportRefresh')
    ui.click('reportGenerate')
    exercise_diagnostics(ui)
    ui.click('aboutToggle')
    ui.wait('privacySummary', '非官方')
    print('PASS local diagnostics, sanitized preview and privacy information', flush=True)
    launch('devices')
    ui.wait('activeAccount', 'alice@')
    ui.wait('peerCount')
    print('PASS launcher confirmations, navigation, Tailnet Lock and notification opt-in', flush=True)


def exercise_diagnostics(ui):
    # No extension is running. These commands are consumed only by this
    # test, never submitted to the diagnostic service or a real VPN.
    ui.state['Support'] = dict(Until=0, Sending=False, Uploaded=0)
    ui.publish()
    ui.click('startDiagnostics')
    ui.wait('diagnosticNotice', 'log.tailscale.com')
    ui.click('cancelDiagnostics')
    check(not ui.files('if test -f device-action; then cat device-action; fi') or
          ui.command('device-action')['Action'] == 'lock-status', 'cancel enabled diagnostics')
    ui.click('startDiagnostics')
    ui.click('allowDiagnostics')
    command = ui.command('device-action')
    check(command['Action'] == 'diagnostics' and command['Enabled'] and not command['Value'], 'missing consent')
    ui.state['Action']['Serial'] = command['Serial']
    ui.state['Support'] = dict(Until=int(time.time() * 1000) + 900000, Sending=False, Uploaded=1)
    ui.publish()
    ui.wait('diagnosticState', '已上传 1 次')
    ui.click('bugReport')
    command = ui.command('device-action')
    check(command['Action'] == 'bug-report' and not command['Value'], 'arbitrary report data')
    ui.state['Action']['Serial'] = command['Serial']
    ui.state['Support'].update(Uploaded=2, Report='BUG-QA-ONLY')
    ui.publish()
    ui.wait('bugId', 'BUG-QA-ONLY')
    ui.click('stopDiagnostics')
    command = ui.command('device-action')
    check(command['Action'] == 'diagnostics' and not command['Enabled'], 'diagnostics stop failed')
    ui.state['Action']['Serial'] = command['Serial']
    del ui.state['Support']
    ui.publish()
    print('PASS diagnostic consent, cancel, simulated receipt and global stop with no network request', flush=True)


def exercise_login(ui, last_serial=0):
    ui.state = dict(State='ChooseLogin', Attached=False, ExitSession='qa-new',
                    Accounts=dict(Current='', Serial=last_serial, Profiles=[]),
                    Login=dict(Control='', WithKey=False, Public=base64.urlsafe_b64encode(os.urandom(32)).decode().rstrip('=')))
    ui.publish()
    ui.wait('loginMethods')
    ui.click('customServer')
    ui.click('nextLogin')
    ui.wait('loginIssue', 'HTTPS')
    ui.enter('controlAddress', 'https://mesh.example.test')
    ui.click('keyMode')
    ui.click('nextLogin')
    ui.wait('loginIssue', '密钥')
    ui.enter('authKey', 'fixture-qa-only')
    ui.click('nextLogin')
    ui.wait('confirmServer', 'mesh.example.test')
    ui.click('nextLogin')
    cmd = ui.command('account-request')
    check(cmd['Action'] == 'add' and cmd['Control'] == 'https://mesh.example.test'
          and len(cmd.get('Sealed', '')) > 64 and 'fixture-qa-only' not in json.dumps(cmd), 'invalid login envelope')
    print('PASS custom origin, validation and native sealed key request', flush=True)


def launcher_nodes(ui, labels):
    raw = ui.shell(f'uitest dumpLayout -p {ui.dump} >/dev/null && cat {ui.dump}; rm -f {ui.dump}')
    found = {}

    def visit(node, owner='', parent=None):
        a = node['attributes']
        owner = a.get('bundleName') or owner
        if owner == 'com.ohos.sceneboard' and a.get('text') in labels:
            found[a['text']] = (a.get('bounds'), parent.get('bounds'))
        for ch in node.get('children', []):
            visit(ch, owner, a)

    visit(json.loads(raw))
    return found


def exercise_card(ui):
    """Pin only our QA card. Uninstalling the QA bundle removes it again."""
    # API 20 does not give hdc shell -b permission to inspect the private
    # folder. The on-device test sender runs the real production protocol.
    inspect_files = ui.shell('param get const.ohos.apiversion').strip() != '20'
    ui.wait('activeAccount', 'alice@')
    ui.click('section3')
    # Desktop shortcut consent must not silently apply to the widget.
    ui.click('shortcutToggle')
    check(ui.wait('shortcutToggle').get('checked') == 'true', 'shortcut consent missing')
    if inspect_files:
        check(ui.files('cat launcher-shortcuts') == 'direct', 'shortcut consent not saved')
    ui.click('addCard')
    labels = ['WeaveQA', '已连接', '断开', '查看', '未连接', '连接', '出口', '添加至桌面', 'Add to home screen']

    def tap(node):
        a, b, c, d = map(int, re.findall(r'-?\d+', node[0]))
        check(0 < a < c < ui.width and 0 < b < d < ui.height, 'invalid card bounds')
        ui.shell(f'uitest uiInput click {(a+c)//2} {(b+d)//2}')
        time.sleep(.9)

    def card(state, button, preview=False):
        end = time.monotonic() + (8 if preview else 16)
        # A clean launcher may put the icon and card on different pages.
        # Only page through SceneBoard, never through the system pin dialog.
        movement = iter([1, 1, 1, -1, -1, -1, -1])
        scans = 0
        while time.monotonic() < end:
            nodes = launcher_nodes(ui, labels)
            if {'WeaveQA', state, button, '出口'} <= nodes.keys():
                add = nodes.get('添加至桌面') or nodes.get('Add to home screen')
                if preview == bool(add):
                    return nodes
            scans += 1
            if not preview and scans >= 3 and '出口' not in nodes and '添加至桌面' not in nodes:
                direction = next(movement, 0)
                if direction:
                    y = ui.height // 2
                    x = int(ui.width * (.2 if direction > 0 else .8))
                    ui.shell(f'uitest uiInput swipe {x} {y} {ui.width - x} {y} 1650')
                    time.sleep(.4)
            time.sleep(.35)
        raise RuntimeError('WeaveQA card did not show ' + state)

    time.sleep(1)
    nodes = card('已连接', '断开', True)
    tap(nodes.get('添加至桌面') or nodes['Add to home screen'])
    ui.shell('uitest uiInput keyEvent Home')
    time.sleep(.85)
    exit_link = card('已连接', '断开')['出口']
    tap(exit_link)
    ui.wait('exitAuto')
    ui.shell('uitest uiInput keyEvent Home')
    time.sleep(.85)
    managed = card('已连接', '查看')
    check('断开' not in managed, 'forced connection offered disconnection')
    tap(managed['已连接'])
    ui.wait('activeAccount', 'alice@')
    ui.shell('uitest uiInput keyEvent Home')
    time.sleep(.85)
    tap(card('已连接', '断开')['断开'])
    ui.wait('connect', '确认断开')
    ui.click('connect')
    ui.wait('connect', '连接 Tailscale')
    if inspect_files:
        check(ui.files('cat tun-state') == 'STOP', 'simulated connection did not stop')
    ui.shell('uitest uiInput keyEvent Home')
    time.sleep(.85)
    tap(card('未连接', '连接')['连接'])
    ui.wait('connect', '确认连接')
    ui.click('cancelShortcut')
    ui.wait('connect', '连接 Tailscale')
    check(not ui.shell('pidof ' + BUNDLE + ':vpn').strip(), 'VPN unexpectedly started')
    if inspect_files:
        check(ui.files('cat tun-state') == 'STOP', 'card bypassed confirmation')
    print('PASS SceneBoard card, managed status, explicit confirmation, disconnect, refresh and cancelled connect', flush=True)


def exercise_launcher(ui):
    # The synthetic profile never started a VPN. Only exercise disconnect.
    ui.click('section3')
    ui.click('shortcutToggle')
    time.sleep(.4)
    check(ui.files('cat launcher-shortcuts') == 'direct', 'opt-in missing')
    ui.shell('uitest uiInput keyEvent Home')
    time.sleep(.8)
    for i in range(4):
        label = launcher_nodes(ui, ['WeaveQA']).get('WeaveQA')
        if label:
            break
        y = ui.height // 2
        ui.shell(f'uitest uiInput swipe {int(ui.width * .8)} {y} {int(ui.width * .2)} {y} 1650')
        time.sleep(.8)
    check(label, 'QA icon is not visible')
    print('QA icon and container', label, flush=True)
    a, b, c, d = map(int, re.findall(r'-?\d+', label[1]))
    check(0 < c-a < ui.width / 2 and 0 < d-b < ui.height / 3, 'unexpected launcher layout')
    ui.shell(f'uitest uiInput longClick {(a+c)//2} {(b+d)//2}')
    time.sleep(.7)
    buttons = launcher_nodes(ui, ['连接 VPN', '断开 VPN', '出口节点', '收发文件', 'Connect VPN', 'Disconnect VPN'])
    check(buttons.get('断开 VPN') or buttons.get('Disconnect VPN'), 'no disconnect shortcut')
    btn = buttons.get('断开 VPN') or buttons.get('Disconnect VPN')
    a, b, c, d = map(int, re.findall(r'-?\d+', btn[0]))
    ui.publish()
    ui.last = 0
    ui.shell(f'uitest uiInput click {(a+c)//2} {(b+d)//2}')
    end = time.monotonic() + 8
    while time.monotonic() < end:
        if ui.files('cat tun-state') == 'STOP':
            check(ui.files(f'test ! -e {ui.report} && test ! -e {ui.report}.tmp && echo OK') == 'OK',
                  'shortcut left a stale report')
            print('PASS trusted desktop shortcut received, real system reason, synthetic session stopped', flush=True)
            return
        time.sleep(.25)
    pid = ui.shell('pidof ' + BUNDLE).strip()
    if pid.isdecimal():
        print(ui.shell('hilog -x -T LauncherQA -P ' + pid)[-800:], flush=True)
    print('UI', ui.view().get('connect', {}).get('text', 'missing'), flush=True)
    raise RuntimeError('no trusted desktop command')


def exercise_intro(ui):
    ui.wait('introTitle')
    ui.click('dismissIntro')
    ui.click('section3')
    ui.click('caToggle')
    ui.wait('caWarning', '所有账号')
    ui.click('cancelCA')
    check(ui.files('if test -f user-ca; then cat user-ca; fi') == '', 'unexpected CA opt-in')
    ui.click('caToggle')
    ui.click('confirmCA')
    ui.wait('caToggle', '关闭')
    check(ui.files('cat user-ca') == 'enabled', 'failed to store CA opt-in')
    ui.click('caToggle')
    ui.wait('caToggle', '启用')
    check(ui.files('cat user-ca') == 'disabled', 'failed to revoke CA opt-in')
    ui.click('section0')
    check('introTitle' not in ui.view() and ui.files('cat intro-complete'), 'intro not dismissed')
    print('PASS user CA warning, cancel, opt-in, revoke and first-run intro', flush=True)


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--target', required=True)
    parser.add_argument('--login-only', action='store_true')
    parser.add_argument('--fixture-inputs', action='store_true', help='Use QA inputs without opening the system keyboard')
    parser.add_argument('--devices-only', action='store_true')
    parser.add_argument('--shortcuts-only', action='store_true')
    parser.add_argument('--native-only', action='store_true')
    parser.add_argument('--disposable', action='store_true',
                        help='For --native-only on API 20 use a throwaway image. A QA download may remain.')
    parser.add_argument('--launcher-only', action='store_true')
    parser.add_argument('--card-only', action='store_true')
    parser.add_argument('--links-only', action='store_true')
    args = parser.parse_args()
    ui = Emulator(args.target, args.fixture_inputs)
    check(args.disposable == (args.native_only and ui.shell('param get const.ohos.apiversion').strip() == '20'),
          'use --disposable only for --native-only on an API 20 temporary image')
    with tempfile.TemporaryDirectory(dir=OUT, prefix='test-ui-') as tmp:
        onboarding = not (args.login_only or args.devices_only or args.shortcuts_only or args.native_only or args.launcher_only or
                          args.card_only or args.links_only)
        with ui.installed(stage(Path(tmp), args.native_only, launcher=args.launcher_only, fixtures=ui.fixtures,
                                card=args.card_only), synthetic=not (args.native_only or args.card_only),
                          onboarding=onboarding):
            if args.native_only:
                pid = ui.shell('pidof ' + BUNDLE).strip()
                check(pid.isdecimal(), 'QA process not found')
                end = time.monotonic() + 18
                while time.monotonic() < end:
                    log = ui.shell('hilog -x -T WPNative -P ' + pid)
                    results = [line.partition(NATIVE_NONCE + ' ')[2].strip() for line in log.splitlines()
                               if NATIVE_NONCE in line]
                    receipt = results[-1] if results else ''
                    if receipt.startswith(('PASS ', 'FAIL ')):
                        break
                    time.sleep(.2)
                check(receipt.startswith('PASS '), 'native self-check ' + receipt[:180])
                if receipt.endswith(' RETAINED'):
                    check(args.disposable, 'could not clean up test download')
                    print('WARNING QA download retained. Delete this disposable emulator.', flush=True)
                ui.wait('showSend', '返回收发文件')
                ui.wait('inbox', '1')
                print('PASS system Downloads and native FD copy', receipt[5:], flush=True)
            elif args.devices_only:
                exercise_devices(ui)
            elif args.launcher_only:
                exercise_launcher(ui)
            elif args.card_only:
                exercise_card(ui)
            elif args.links_only:
                exercise_links(ui)
            elif args.login_only:
                exercise_login(ui)
            elif args.shortcuts_only:
                exercise_shortcuts(ui)
            else:
                exercise(ui)
