#!/usr/bin/env python3
"""Test a temporary app's notifications on a disposable, clean Chinese DevEco emulator.

Only the ordinary system notification prompt for WeaveQA is allowed. No OS
settings, user bundles, permissions of other apps or developer certificates
are used. A fresh disposable emulator is required.
"""
import argparse
import json
from pathlib import Path
import re
import tempfile
import time

from emulator_ui import BUNDLE, Emulator, NATIVE_NONCE, OUT, check, stage


def screen(ui, bundle):
    raw = ui.shell(f'uitest dumpLayout -p {ui.dump} >/dev/null && cat {ui.dump}; rm -f {ui.dump}')
    nodes = []
    if not raw.startswith('{'):
        return nodes

    def visit(node, owner=''):
        attr = node['attributes']
        owner = attr.get('bundleName') or owner
        if owner == bundle and attr.get('text'):
            nodes.append(attr)
        for child in node.get('children', []):
            visit(child, owner)
    visit(json.loads(raw))
    return nodes


def tap(ui, node, long=False):
    a, b, c, d = map(int, re.findall(r'-?\d+', node['bounds']))
    check(0 < a < c < ui.width and 0 < b < d < ui.height, 'unexpected bounds')
    check(node.get('enabled') == 'true', 'disabled')
    gesture = 'longClick' if long else 'click'
    check('No Error' in ui.shell(f'uitest uiInput {gesture} {(a+c)//2} {(b+d)//2}'), 'tap failed')


def consent(ui, allow):
    ui.click('section3')
    ui.click('alertSettings')
    ui.click('alert-status')
    for _ in range(12):
        nodes = screen(ui, 'com.ohos.notificationdialog')
        texts = {n['text'] for n in nodes}
        if '允许“WeaveQA”向你发送通知？' in texts:
            buttons = {n['text']: n for n in nodes if n['type'] == 'Button'}
            check(set(buttons) == {'不允许', '允许'}, 'unexpected notification permission choices')
            tap(ui, buttons['允许' if allow else '不允许'])
            return
        time.sleep(.15)
    raise RuntimeError('expected the WeaveQA notification consent dialog on a clean emulator')


def receipt(ui, pid, prefix, seen):
    end = time.monotonic() + 43
    while time.monotonic() < end:
        output = ui.shell('hilog -x -T WPNotice -P ' + pid)
        for line in output.splitlines():
            if NATIVE_NONCE in line:
                result = line.partition(NATIVE_NONCE + ' ')[2].strip()
                check(not result.startswith('FAIL '), result)
                if result.startswith(prefix):
                    return result
                if result not in seen:
                    print('notification:', result, flush=True)
                    seen.add(result)
        time.sleep(.35)
    raise RuntimeError('missing local notification receipt ' + prefix)


def shade(ui):
    x = ui.width // 4
    check('No Error' in ui.shell(f'uitest uiInput swipe {x} 5 {x} {ui.height * 3 // 4} 1800'),
          'notification shade failed')
    time.sleep(1)


def review_status(ui):
    shade(ui)
    expanded = False
    for _ in range(6):
        nodes = screen(ui, 'com.ohos.sceneboard')
        labels = {node['text'].strip() for node in nodes}
        matches = [node for node in nodes if node['text'].strip() == '断开…']
        if len(matches) == 1 and {'VPN 状态', '已连接到专用网络', '出口节点'} <= labels:
            tap(ui, matches[0])
            return
        status = [node for node in nodes if node['text'] == 'VPN 状态' and BUNDLE in node.get('key', '')]
        if not expanded and len(status) == 1 and '已连接到专用网络' in labels:
            tap(ui, status[0], long=True)
            expanded = True
            time.sleep(.65)
            continue
        time.sleep(.35)
    raise RuntimeError('no WeaveQA disconnect action')


def open_inbox(ui):
    shade(ui)
    expanded = False
    for _ in range(7):
        nodes = screen(ui, 'com.ohos.sceneboard')
        labels = {node['text'].strip() for node in nodes}
        candidates = [node for node in nodes if node['text'].strip() == '收到新文件']
        if len(candidates) == 1 and '请打开收件箱查看或保存文件。' in labels:
            if 'WeaveQA' in labels:
                tap(ui, candidates[0])
                return
            # A collapsed system group shows titles instead of an app label.
            if not expanded and {'专用网络需要检查', '设备密钥即将到期'} <= labels and any(
                    'NotificationNormalGroup' in n.get('key', '') and '收到新文件' in n['text'] for n in nodes):
                tap(ui, candidates[0])
                expanded = True
                time.sleep(.55)
                continue
        time.sleep(.35)
    raise RuntimeError('no unambiguous WeaveQA file notification')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--target', required=True)
    parser.add_argument('--disposable', action='store_true', required=True,
                        help='confirm this is an isolated QA image with no user data')
    parser.add_argument('--deny', action='store_true')
    args = parser.parse_args()
    ui = Emulator(args.target)
    with tempfile.TemporaryDirectory(dir=OUT, prefix='qa-alerts-') as tmp:
        with ui.installed(stage(Path(tmp), alerts=True), synthetic=False):
            pid = ui.shell('pidof ' + BUNDLE).strip()
            check(pid.isdecimal(), 'QA process not found')
            consent(ui, not args.deny)
            if args.deny:
                ui.wait('alertIssue', '未开启')
                check(ui.wait('alert-status')['checked'] == 'false', 'status opted in after rejection')
                print('PASS notification denial resets selection', flush=True)
                return
            for key in ('health', 'files', 'expiry'):
                ui.click('alert-' + key)
            seen = set()
            receipt(ui, pid, 'STATUS', seen)
            if 'reminder connected quota' in seen:
                ui.wait('expiryFallback', '暂无可用')
                print('PASS system reminder quota shown to user', flush=True)
            review_status(ui)
            ui.wait('connect', '确认断开')
            ui.click('cancelShortcut')
            ui.wait('connect', '断开连接')
            print('PASS status action prompts for confirmation, cancellation keeps session', flush=True)
            receipt(ui, pid, 'READY', seen)
            open_inbox(ui)
            ui.wait('showSend', '返回收发文件')
            ui.wait('inbox', '1')
            print('PASS actual system notification tap opened the QA inbox', flush=True)
            result = receipt(ui, pid, 'PASS', seen)
            check(not ui.shell('pidof ' + BUNDLE + ':vpn').strip(), 'unexpected VPN')
            print('PASS status, offline, file, reminder, health, login, failure, cleanup', result, flush=True)


if __name__ == '__main__':
    main()
