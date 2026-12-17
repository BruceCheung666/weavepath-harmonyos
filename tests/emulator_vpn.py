#!/usr/bin/env python3
"""Test the real VPN extension on a new, disposable local phone emulator.

Run verify-subnets.py --prepare first. Start with an empty emulator with
no VPN and no WeavePath. Respond to the system dialog on that emulator.
Images without a consent service can use --missing-dialog to exercise only
cancellation and the startup timeout. That mode does NOT test a working VPN.
The app and the temporary forwarding rules are removed after the test.
"""
import argparse
import contextlib
import fcntl
import json
import os
from pathlib import Path
import runpy
import subprocess
import tempfile
import time
import zipfile

from emulator_ui import Emulator, OUT, ROOT, check

lab = runpy.run_path(str(ROOT / 'verify-subnets.py'))
BUNDLE = lab['BUNDLE']
wait_for = lab['wait_for']


def check_module():
    hap = OUT / 'device-lab-unsigned.hap'
    port = json.loads(lab['RECEIPT'].read_text())['port']
    check(isinstance(port, int) and 1024 <= port <= 65535, 'unexpected lab port')
    lab['check_binaries'](hap, lab['NORMAL'])
    with zipfile.ZipFile(hap) as archive:
        lib = archive.read('libs/arm64-v8a/libprobe.so')
        check(f'http://127.0.0.1:{port}'.encode() in lib and b'harmony_lab' in lib, 'wrong loopback backend')
    return hap, port


@contextlib.contextmanager
def local_peer(ui, port, drop=False):
    with tempfile.TemporaryDirectory(dir=OUT, prefix='vpn-peer-') as folder:
        directory = Path(folder)
        env = dict(os.environ, WEAVEPATH_TEST_DIR=folder, GOTOOLCHAIN='go1.27.5')
        case = 'TestUSBDeviceDrop' if drop else 'TestUSBDeviceLab'
        server = subprocess.Popen(['go', 'test', '-count=1', '-timeout=16m', '-tags=harmony_dns,ts_omit_netlog',
                                   '-overlay=out/dns-overlay.json', '-run', '^' + case + '$', './mobile'],
                                  cwd=ROOT / 'probe', env=env)
        rules = []
        try:
            ready = directory / 'ready'
            wait_for(lambda: ready.exists() or server.poll() is not None, 'local peer', 100)
            check(server.poll() is None, 'peer stopped')
            info = json.loads(ready.read_text())
            for key in ('control', 'derp'):
                remote = int(info[key])
                local = port if key == 'control' else remote
                check(1024 <= remote <= 65535, 'expected an ephemeral port')
                rule = (f'tcp:{local}', f'tcp:{remote}')
                check('result:OK' in ui.run('rport', *rule), 'loopback forwarding failed')
                rules.append(rule)
                listeners = ui.shell(f"netstat -an | grep ':{local} '")
                check(f'127.0.0.1:{local} ' in listeners and f'0.0.0.0:{local} ' not in listeners,
                      'unexpected emulator listener')
            yield directory, info
        finally:
            (directory / 'stop').touch()
            errors = []
            for rule in reversed(rules):
                try:
                    if 'success' not in ui.run('fport', 'rm', *rule):
                        errors.append(rule)
                except (OSError, RuntimeError, subprocess.SubprocessError):
                    errors.append(rule)
            try:
                rc = server.wait(timeout=20)
            except subprocess.TimeoutExpired:
                server.terminate()
                server.wait(timeout=10)
                raise
            check(not errors and rc == 0, 'temporary rules or peer did not shut down cleanly')


def check_unavailable(ui, device):
    def label(key):
        return device.view().get(key, {}).get('text', '')

    def idle():
        return label('connect') == '连接 Tailscale'

    wait_for(lambda: label('connectingPhase') == '等待系统授权…', 'permission request', 5)
    device.click('取消连接')
    wait_for(idle, 'cancelled request', 6)
    check(label('connectingPhase') == '未连接', 'unexpected cancellation result')
    device.click('连接 Tailscale')
    wait_for(lambda: label('connectingPhase') == '等待系统授权…', 'retry', 5)
    started = time.monotonic()
    wait_for(idle, 'startup timeout', 55)
    check(time.monotonic() - started >= 38, 'request aborted before expected timeout')
    check(label('connectingPhase') == '系统未确认 VPN 启动，请检查授权后重试', 'startup error was lost')
    check(not ui.shell('pidof ' + BUNDLE + ':vpn').strip(), 'unexpected VPN process')
    print('PASS unavailable consent UI: cancel, retry, timeout, no VPN established', flush=True)


def run(ui, target, drop, missing):
    hap, port = check_module()
    device = lab['Device'](target)
    api = ui.shell('param get const.ohos.apiversion').strip()
    apps = ui.shell('bm dump -a').split()
    check(api in ('20', '21', '22', '23', '24', '26') and 'com.ohos.sceneboard' in apps and BUNDLE not in apps,
          'use a clean test emulator')
    check('vpn-tun' not in ui.shell('ifconfig'), 'emulator has an active VPN')
    if missing:
        check('com.huawei.hmos.vpndialog' not in apps, 'consent service present, run without --missing-dialog')
    peer = contextlib.nullcontext((None, None)) if missing else local_peer(ui, port, drop)
    with peer as (directory, info):
        check('install bundle successfully' in ui.run('install', str(hap)), 'lab install failed')
        try:
            device.front()
            device.lab_pid = ui.shell('pidof ' + BUNDLE).strip()
            check(device.lab_pid.isdecimal(), 'multiple foreground processes')
            device.click('连接 Tailscale')
            print(f'API {api} waiting for VPN consent on the disposable emulator', flush=True)
            if missing:
                check_unavailable(ui, device)
            else:
                def attached():
                    check(device.files('cat tun-state') != 'STOP', 'VPN start cancelled or timed out')
                    return device.lab_ready(True)
                wait_for(attached, 'isolated VPN attachment', 75)
                print('PASS VPN extension, Go backend, both subnet prefixes and MagicDNS', flush=True)
                if drop:
                    device.check_drop(directory, info)
                else:
                    device.front('network')
                    device.service_check()
                    device.front('exit')
                    device.click('自动选择出口', 'exitAuto')
                    wait_for(lambda: device.exit_ready('自动选择 · lab-router', False), 'automatic selection')
                    device.check_pause('自动选择', '自动选择 · lab-router', True, False)
                    device.click('停止使用出口节点', 'exitStop')
                    wait_for(lambda: device.exit_ready('未使用 · 保留默认网络'), 'exit cleared')
                    device.check_cycles()
                device.front('devices')
                device.click('断开连接')
                wait_for(lambda: not ui.shell('pidof ' + BUNDLE + ':vpn').strip(), 'extension shutdown')
        finally:
            ui.shell('aa force-stop ' + BUNDLE)
            ui.shell('rm -f ' + device.path)
            check('uninstall bundle successfully' in ui.run('uninstall', BUNDLE), 'QA cleanup failed')
    check('vpn-tun' not in ui.shell('ifconfig'), 'VPN still active')
    print('PASS no test VPN, no retained test application', flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--target', required=True)
    modes = parser.add_mutually_exclusive_group()
    modes.add_argument('--drop', action='store_true')
    modes.add_argument('--missing-dialog', action='store_true')
    args = parser.parse_args()
    ui = Emulator(args.target)
    with (OUT / 'build.lock').open('a') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        run(ui, args.target, args.drop, args.missing_dialog)


if __name__ == '__main__':
    main()
