#!/usr/bin/env python3
"""Share between two disposable apps via the HarmonyOS system sheet.

The receiver is the production UI with a synthetic, offline-to-the-world
snapshot. Confirmed files stop at the real private staging directory, where
their bytes are verified. emulator_core.py covers actual peer transfers.
"""
import argparse
import contextlib
import json
import re
import tempfile
import time
from pathlib import Path

from emulator_ui import BUNDLE, SENDER, Emulator, OUT, check, stage


@contextlib.contextmanager
def sender(ui, hap):
    listing = ui.shell('bm dump -a')
    check(BUNDLE in listing and SENDER not in listing, 'use a clean emulator')
    check('install bundle successfully' in ui.run('install', str(hap)), 'install sender')
    try:
        yield
    finally:
        ui.shell('aa force-stop ' + SENDER)
        check('uninstall bundle successfully' in ui.run('uninstall', SENDER), 'cleanup sender')


def wait_for(get, description, timeout=12):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        value = get()
        if value:
            return value
        time.sleep(.2)
    raise RuntimeError('Timed out waiting for ' + description)


def tap(ui, a):
    left, top, right, bottom = map(int, re.findall(r'-?\d+', a['bounds']))
    x, y = (left + right) // 2, (top + bottom) // 2
    check(0 < x < ui.width and 0 < y < ui.height, 'unexpected control position')
    ui.shell(f'uitest uiInput click {x} {y}')


def share_target(ui):
    raw = ui.shell(f'uitest dumpLayout -p {ui.dump} >/dev/null && cat {ui.dump}; rm -f {ui.dump}')
    targets = []
    def visit(node, parent=''):
        a = node['attributes']
        owner = a.get('bundleName') or parent
        if owner == SENDER and a.get('key') == 'slot_label' and a.get('text') == 'WeaveQA':
            targets.append(a)
        for child in node.get('children', []):
            visit(child, owner)
    if raw.startswith('{'):
        visit(json.loads(raw))
    check(len(targets) <= 1, 'ambiguous target')
    return targets[0] if targets else None


def start(ui, kind):
    check('start ability successfully' in ui.shell('aa start -a EntryAbility -b ' + SENDER), 'start sender')
    button = wait_for(lambda: ui.view(SENDER).get('qa-' + kind), 'sender')
    tap(ui, button)
    tile = wait_for(lambda: share_target(ui), 'WeaveQA in share sheet for ' + kind)
    tap(ui, tile)
    wait_for(lambda: ui.view().get('section2'), 'receiver')
    ui.wait('reviewShare')
    check('sendFiles' not in ui.view() and ui.files('test ! -f device-action && echo OK') == 'OK',
          'unexpected transmission before review')


def next_action(ui):
    previous = ui.state['Action']['Serial']
    def current():
        raw = ui.files('if test -f device-action; then cat device-action; fi')
        if raw.startswith('{'):
            value = json.loads(raw)
            if value.get('Serial', 0) > previous:
                return value
    return wait_for(current, 'private staging')


def acknowledge(ui, expected, cancel='', old_token=None):
    req = next_action(ui)
    token = req.get('Token')
    check(req.get('Action') == 'send-file' and req.get('Session') == 'qa-only' and
          req.get('ID') == 'testpeer1' and re.fullmatch(r'[0-9a-f]{32}', token), 'wrong send command')
    name = req.get('Value')
    data = expected[name]
    check(req['Size'] == len(data) and ui.files('cat node/file-transfer/qa-only/send-' + token) == data, 'bytes')
    check(token != old_token, 'retry reused a staging token')
    ui.state['Action']['Serial'] = req['Serial']
    job = dict(Action='send-file', Name=name, ID=req['ID'], Serial=req['Serial'],
               Token=token, Bytes=1, Size=len(data), Finished=False, Error='')
    ui.state['Files']['Job'] = job
    if cancel:
        ui.publish()
        ui.wait('transferBytes', '1 B /')
        job.update(Bytes=3)
        ui.publish()
        ui.wait('transferBytes', '3 B /')
        ui.click('cancelTransfer')
        stop = next_action(ui)
        check(stop['Action'] == 'cancel-file' and stop['Session'] == req['Session'] and
              stop['Token'] == token, 'cancel did not identify the live transfer')
        ui.state['Action']['Serial'] = stop['Serial']
    # The real sender removes the stage file after a completed or aborted PUT.
    ui.files('rm -f node/file-transfer/qa-only/send-' + token)
    if cancel == 'abort':
        job.update(Finished=True, Error='传输已取消')
    else:
        job.update(Finished=True, Bytes=len(data))
        del expected[name]
    ui.publish()
    return token


def exercise(ui):
    ui.wait('activeAccount', 'alice@')
    start(ui, 'text')
    ui.click('ignoreShare')
    check('reviewShare' not in ui.view(), 'discard failed')
    for kind, label, message in [('text', '文字', 'ShareKit 中文消息'),
                                 ('link', '链接', 'https://share.example.test/only')]:
        start(ui, kind)
        ui.click('reviewShare')
        ui.wait('messageType', label)
        ui.wait('previewOutgoing', message)
        ui.click('clearSelection')
        print('PASS system share preview', kind, flush=True)
    start(ui, 'highlight')
    ui.click('reviewShare')
    check(ui.wait('previewOutgoing')['text'] == '分享选段', 'source was appended without opt-in')
    ui.click('receiver0')
    ui.wait('sendFiles')
    ui.click('includeSource')
    ui.wait('previewOutgoing', 'https://share.example.test/a#:~:text=selection')
    check('sendFiles' not in ui.view(), 'changing content retained old recipient')
    ui.click('includeSource')
    ui.wait('includeSource', '附上')
    check(ui.wait('previewOutgoing')['text'] == '分享选段', 'could not omit source')
    ui.click('clearSelection')
    print('PASS browser text selection, optional source and recipient reset', flush=True)
    start(ui, 'files')
    ui.click('reviewShare')
    items = [ui.wait('selectedFile' + str(i))['text'] for i in range(2)]
    expected = {'from-share.txt': 'QA-Share-123', '另一份.txt': 'second'}
    check(all(any(name in t for t in items) for name in expected), 'filenames changed')
    ui.click('receiver0')
    check(ui.files('test ! -f device-action && echo OK') == 'OK', 'selection sent files')
    ui.files('mkdir -p node/file-transfer/qa-only')
    ui.click('sendFiles')
    old = acknowledge(ui, expected, 'abort')
    ui.wait('transferError', '已取消')
    ui.wait('fileMessage', '0/2 个文件')
    ui.wait('selectedFile1')
    ui.click('sendFiles')
    old = acknowledge(ui, expected, 'late', old)
    ui.wait('transferDone')
    ui.wait('fileMessage', '1/2 个文件')
    ui.wait('selectedFile0', next(iter(expected)))
    check('selectedFile1' not in ui.view(), 'late success still queued to resend')
    check(ui.command('device-action')['Action'] == 'cancel-file', 'automatically sent next item after stop')
    print('PASS live byte counts, cancel, retry and late completion without duplicate or implicit send', flush=True)
    ui.click('sendFiles')
    acknowledge(ui, expected, old_token=old)
    ui.wait('fileMessage', '1/1 个文件')
    check(not expected, 'missing batch content')
    ui.files('rm -f device-action')
    start(ui, 'files')
    ui.click('reviewShare')
    ui.wait('selectedFile1')
    ui.click('receiver0')
    ui.click('sendFiles')
    expected = {'from-share.txt': 'QA-Share-123', '另一份.txt': 'second'}
    for _ in range(2):
        acknowledge(ui, expected)
    ui.wait('fileMessage', '2/2 个文件')
    check(not expected, 'uninterrupted batch lost content')
    print('PASS shared file URI grants, recipient selection, confirmation, exact bytes and batch progress', flush=True)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--target', required=True)
    args = parser.parse_args()
    ui = Emulator(args.target)
    with tempfile.TemporaryDirectory(dir=OUT, prefix='test-share-') as tmp:
        receiver = stage(Path(tmp) / 'receiver')
        other = stage(Path(tmp) / 'sender', sender=True)
        with ui.installed(receiver), sender(ui, other):
            exercise(ui)
