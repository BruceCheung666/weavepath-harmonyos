#!/usr/bin/env python3
"""Run the split-tunnel editor on a clean local emulator, without starting a VPN.

A source next to the unmodified drop target emits real UDMF application
records. The production app contains only the receiver.
"""
import argparse
from pathlib import Path
import re
import tempfile
import time

from emulator_ui import BUNDLE, Emulator, OUT, check, stage


def center(node):
    a, b, c, d = map(int, re.findall(r'-?\d+', node['bounds']))
    return (a + c) // 2, (b + d) // 2


def drag(ui):
    for _ in range(7):
        visible = ui.view()
        if {'qaSource', 'appDrop'} <= visible.keys():
            x, y = center(visible['qaSource'])
            u, v = center(visible['appDrop'])
            if 0 < x < ui.width and 0 < u < ui.width and ui.height * .1 < y < v < ui.height * .88:
                result = ui.shell(f'uitest uiInput drag {x} {y} {u} {v} 365')
                check('No Error' in result, 'input drag failed')
                time.sleep(.45)
                return
            ui.scroll(y < ui.height * .1)
        else:
            ui.scroll('appDrop' in visible)
    raise RuntimeError('drag source or target off screen')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--target', required=True)
    parser.add_argument('--fixture-inputs', action='store_true', help='Use QA inputs without opening the system keyboard')
    args = parser.parse_args()
    ui = Emulator(args.target, args.fixture_inputs)
    with tempfile.TemporaryDirectory(dir=OUT, prefix='qa-apps-') as tmp:
        with ui.installed(stage(Path(tmp), drop_source=True, fixtures=ui.fixtures), synthetic=False):
            ui.click('section1')
            ui.wait('appPolicyLabel', '全部应用')
            ui.click('appPolicyEdit')
            ui.click('appMode2')
            drag(ui)
            ui.wait('appPolicyFeedback', '已添加 1')
            ui.wait('appItem0', 'example.dragged')
            print('PASS ArkUI drop event and native app-item record', flush=True)
            drag(ui)
            ui.wait('appPolicyError', '已在名单')
            ui.click('addBrowser')
            ui.wait('appItem1', 'com.huawei.hmos.browser')
            ui.enter('appBundle', 'demo.alpha,demo.beta')
            ui.click('addBundle')
            ui.wait('appPolicyFeedback', '已添加 2')
            ui.wait('appItem2', 'demo.alpha')
            ui.wait('appItem3', 'demo.beta')
            ui.click('appPolicySave')
            ui.wait('appPolicyLabel', '已排除 4')
            ui.shell('aa force-stop ' + BUNDLE)
            for _ in range(25):
                if not ui.shell('pidof ' + BUNDLE).strip():
                    break
                time.sleep(.1)
            else:
                raise RuntimeError('QA process survived force-stop')
            check('start ability successfully' in ui.shell('aa start -a EntryAbility -b ' + BUNDLE), 'restart failed')
            ui.click('section1')
            ui.wait('appPolicyLabel', '已排除 4')
            ui.click('appPolicyEdit')
            ui.click('removeApp0')
            ui.click('appMode1')
            ui.wait('appSwitchTitle', '仅所选')
            ui.click('keepApps')
            ui.wait('appItem0', 'com.huawei.hmos.browser')
            ui.wait('appItem2', 'demo.beta')
            ui.click('appMode1')
            ui.click('switchApps')
            ui.click('appPolicySave')
            ui.wait('appPolicyError', '至少')
            ui.wait('appPolicyLabel', '已排除 4')
            ui.click('addBrowser')
            ui.wait('appItem0', 'com.huawei.hmos.browser')
            ui.click('appPolicySave')
            ui.wait('appPolicyLabel', '仅所选 1')
            ui.click('appPolicyEdit')
            ui.click('appMode0')
            ui.wait('appSwitchTitle', '全部')
            ui.click('switchApps')
            ui.click('appPolicyEdit')
            ui.wait('appPolicyLabel', '仅所选 1')
            ui.click('appPolicyEdit')
            ui.wait('appItem0', 'com.huawei.hmos.browser')
            ui.click('appMode0')
            ui.click('switchApps')
            ui.click('appPolicySave')
            ui.wait('appPolicyLabel', '全部应用')
            check(not ui.shell('pidof ' + BUNDLE + ':vpn').strip(), 'editing triggered a VPN')
            print('PASS duplicates, batch, exclude, cold start, removal, cancel, clear before include, all', flush=True)


if __name__ == '__main__':
    main()
