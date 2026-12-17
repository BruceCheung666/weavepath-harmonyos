#!/usr/bin/env python3
"""Run the real HarmonyOS shared Go library with local TLS and HUKS only.

Requires an explicit local emulator. No system VPN, no actual accounts, no
real network administration, no debug or release bundle replacement.
"""
import argparse
import fcntl
import json
import os
import re
from pathlib import Path
import shutil
import subprocess
import tempfile
import time

from emulator_ui import BUNDLE, Emulator, OUT, ROOT, check, stage


def read(path):
    try:
        return json.loads(path.read_text())
    except FileNotFoundError:
        return {}


def verify(ui, tmp, server, env, disposable):
    cfg = tmp / 'ready.json'
    deadline = time.monotonic() + 120
    while not cfg.exists():
        check(server.poll() is None and time.monotonic() < deadline, 'local server unavailable')
        time.sleep(.2)
    info = read(cfg)
    subprocess.run(['./build.sh', '--emulator-qa', str(cfg)], cwd=ROOT / 'probe',
                   check=True, env=env, timeout=200)
    hap = stage(tmp / 'project', core=info)
    rules = []
    try:
        for role in ('control', 'derp', 'auth'):
            port = int(info[role])
            check(1024 <= port <= 65535, 'expected a high TCP port')
            rule = 'tcp:' + str(port)
            check('result:OK' in ui.run('rport', rule, rule), 'temporary loopback forward unavailable')
            rules.append(rule)
            listening = ui.shell(f"netstat -an | grep ':{port} '")
            check(f"127.0.0.1:{port} " in listening and f"0.0.0.0:{port} " not in listening,
                  'unexpected emulator listener')
        with ui.installed(hap, synthetic=False):
            for expected in ('login', 'cold'):
                if expected == 'cold':
                    check('stop ability successfully' in ui.shell('aa force-stop ' + BUNDLE) or
                          BUNDLE not in ui.shell('ps -A'), 'QA stop failed')
                    check('start ability successfully' in ui.shell('aa start -a EntryAbility -b ' + BUNDLE), 'restart failed')
                pid = ui.shell('pidof ' + BUNDLE).strip()
                check(pid.isdecimal(), 'QA process not found')
                key = info['filename'][3:17] + ' '
                retained = False
                end = time.monotonic() + 75
                last = ''
                while time.monotonic() < end:
                    check(server.poll() is None, 'server exited during QA')
                    log = ui.shell('hilog -x -T WPTest -P ' + pid)
                    results = [line.partition(key)[2].strip() for line in log.splitlines() if key in line]
                    if 'RETAINED 13900012' in results and not retained:
                        print('WARNING system denied cleanup of QA download. Delete this disposable emulator.', flush=True)
                        check(disposable and expected == 'cold', 'cleanup of public file denied')
                        retained = True
                    status = results[-1] if results else ''
                    if status and status != last:
                        print('device', status[:130], flush=True)
                        last = status
                    check(not status.startswith('FAIL'), 'device QA failed')
                    result = re.fullmatch(r'PASS ' + expected + r' ([1-9][0-9]*)', status)
                    if result:
                        break
                    time.sleep(.35)
                else:
                    raise RuntimeError('waiting for device result')
                proof = read(tmp / 'proof.json')
                ports = range(8081, 8089, 2 if expected == 'login' else 1)
                check(proof.get('packets') == {f'{p}-{i}': True for p in ports for i in (0, 1)},
                      'missing subnet or exit replies')
                print('PASS socketpair TUN, NAPI loss/recovery, MagicDNS, WireGuard IPv4/IPv6 subnets and exit', flush=True)
                print('PASS system trust store, roots', int(result[1]), flush=True)
                check(proof.get('bad') == 0 and proof.get('verified', 0) >= (2 if expected == 'login' else 3)
                      and proof.get('authorized') == 2 and proof.get('received') and proof.get('sent'),
                      'signature or Taildrop proof failed ' + str(proof))
                print('PASS independent control verification', proof, flush=True)
    finally:
        uncleared = []
        for rule in reversed(rules):
            try:
                if 'success' not in ui.run('fport', 'rm', rule, rule):
                    uncleared.append(rule)
            except (OSError, RuntimeError, subprocess.SubprocessError):
                uncleared.append(rule)
        check(not uncleared, 'unable to clear temporary rules ' + str(uncleared))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--target', required=True)
    parser.add_argument('--disposable', action='store_true',
                        help='API 20 only. Use an empty test image you will delete after QA. Downloads may remain.')
    args = parser.parse_args()
    ui = Emulator(args.target)
    check(args.disposable == (ui.shell('param get const.ohos.apiversion').strip() == '20'),
          'API 20 requires --disposable on a throwaway emulator. Omit it on other releases.')
    with (OUT / 'build.lock').open('a') as lock, tempfile.TemporaryDirectory(dir=OUT, prefix='core-qa-') as td:
        fcntl.flock(lock, fcntl.LOCK_EX)
        tmp = Path(td)
        env = dict(os.environ, GOTOOLCHAIN='go1.27.5', WEAVEPATH_EMULATOR_QA=td)
        subprocess.run(['python3', '-B', 'ohos/dns_overlay.py'], cwd=ROOT / 'probe', env=env, check=True)
        server = subprocess.Popen(['go', 'test', '-count=1', '-v', '-timeout=7m', '-tags=harmony_dns',
                                   '-overlay=out/dns-overlay.json', '-run', '^TestEmulatorControl$', './mobile'],
                                  cwd=ROOT / 'probe', env=env)
        try:
            verify(ui, tmp, server, env, args.disposable)
        finally:
            (tmp / 'stop').touch()
            try:
                rc = server.wait(timeout=20)
            except subprocess.TimeoutExpired:
                server.terminate()
                server.wait(timeout=10)
                raise
            finally:
                shutil.rmtree(OUT / 'emulator-core', ignore_errors=True)
        check(rc == 0, 'incomplete control session')


if __name__ == '__main__':
    main()
