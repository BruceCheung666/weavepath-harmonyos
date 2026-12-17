#!/usr/bin/env python3
"""Smoke-test the actual AppTest module on an empty phone emulator.

Never reinstall or remove a preexisting WeavePath app. No synthesized
profile, debug bridge, system permission, VPN or sign-in is needed.
"""
import argparse
import hashlib
from pathlib import Path
import secrets
import sys
import tempfile
import time
import zipfile

from emulator_ui import Emulator, OUT, ROOT, check

sys.path.insert(0, str(ROOT / 'scripts'))
from release import APP, verify_app

BUNDLE = 'pub.cld.weavepath'
# Pin the exact locally reviewed HAP for each prior version.
BASELINES = {
    '0.1.0': (1, '879cdef12687cfafc818c1a61c94af53a38b08a22ab13a3756f6989d304f663e'),
    '0.2.0': (2, '4656490f9e17f15c4d2e2821709d303769155f93943a5ba898384e6081e0ac26'),
}


class ReleasePhone(Emulator):
    # The full, unstaged settings page can require several OS scroll and
    # accessibility dumps to reach the notices on the smallest phones.
    wait_seconds = 25

    def view(self, bundle=BUNDLE):
        return super().view(bundle)

    def open(self, path=''):
        command = 'aa start -a EntryAbility -b ' + BUNDLE
        if path:
            command += ' -A ohos.want.action.viewData -U weavepath://navigate/' + path
        check('start ability successfully' in self.shell(command), 'release launch failed')

    def upgrade(self, hap, version):
        self.open()
        self.wait('connect', '连接 Tailscale')
        if version == '0.2.0':
            self.wait('introTitle', '第一次连接')
            self.click('section1')
        self.wait('dnsState', 'MagicDNS')
        self.click('dnsToggle')
        self.wait('dnsState', '沿用系统 DNS')
        self.wait('routeState', '获批的网段')
        self.shell('aa force-stop ' + BUNDLE)
        check('install bundle successfully' in self.run('install', '-r', str(hap)), 'release upgrade failed')
        self.open()
        self.wait('introTitle', '第一次连接')
        self.click('section1')
        self.wait('dnsState', '沿用系统 DNS')
        self.wait('routeState', '获批的网段')
        check(self.wait('dnsToggle')['checked'] == 'false' and self.wait('routeToggle')['checked'] == 'true',
              'release upgrade lost the individual network preferences')
        self.shell('aa force-stop ' + BUNDLE)
        print(f'PASS upgrade from {version} preserves DNS off and accept routes on')

    def capture_initial(self, folder, api):
        time.sleep(1)
        view = self.view()
        check('introTitle' in view and view.get('connect', {}).get('text') == '连接 Tailscale',
              'capture only a new, disconnected release install')
        name = f'WeavePath-{APP["versionName"]}-API{api}-first-launch.jpeg'
        path = '/data/local/tmp/weave-' + secrets.token_hex(10) + '.jpeg'
        tmp = folder / name
        try:
            self.shell('snapshot_display -f ' + path)
            self.run('file', 'recv', path, str(tmp))
            check(tmp.read_bytes().startswith(b'\xff\xd8\xff'), 'unexpected screenshot format')
            evidence = ROOT / 'build/verification'
            evidence.mkdir(exist_ok=True, parents=True)
            tmp.replace(evidence / name)
        finally:
            self.shell('rm -f ' + path)
        print('PASS captured fresh install', name)

    def smoke(self, hap, baseline=None, version=None, capture_api=None):
        listing = self.shell('bm dump -a')
        check('com.ohos.' in listing and BUNDLE not in listing.split(), 'use an empty phone emulator')
        check('install bundle successfully' in self.run('install', str(baseline or hap)), 'release install failed')
        try:
            if baseline:
                self.upgrade(hap, version)
            self.open()
            self.wait('connect', '连接 Tailscale')
            self.wait('introTitle', '第一次连接')
            if capture_api:
                self.capture_initial(hap.parent, capture_api)
            self.open('settings')
            self.wait('shortcutToggle')
            self.wait('notices', '开源许可')
            self.click('notices')
            self.wait('notices', '收起许可')
            self.click('notices')
            self.open('main/devices')
            self.wait('introTitle')
            self.open('main/exit-nodes')
            self.wait('exitState', '连接后')
            self.open('main/devices')
            self.wait('connect', '连接 Tailscale')
            check(not self.shell('pidof ' + BUNDLE + ':vpn').strip(), 'a navigation link started the VPN')
            self.shell('aa force-stop ' + BUNDLE)
            self.open('settings')
            self.wait('shortcutToggle')
            check('managedBanner' not in self.view(), 'unexpected managed state')
            print('PASS release launch, initial state, bundled notices, links and cold launch')
        finally:
            self.shell('aa force-stop ' + BUNDLE)
            self.shell('rm -f ' + self.dump)
            check('uninstall bundle successfully' in self.run('uninstall', BUNDLE), 'release QA cleanup failed')


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--target', required=True)
    group = p.add_mutually_exclusive_group()
    group.add_argument('--capture', action='store_true', help='save the blank release launch on this QA emulator')
    for version in BASELINES:
        group.add_argument('--upgrade-from-' + version[:-2].replace('.', '-'), action='store_const',
                           const=version, dest='previous', help=f'seed preferences in WeavePath {version}')
    args = p.parse_args()
    phone = ReleasePhone(args.target)
    api = int(phone.shell('param get const.ohos.apiversion').strip())
    check(api >= 20 and APP['bundleName'] == BUNDLE, 'unsupported release or API level')
    name = f'WeavePath-{APP["versionName"]}-{APP["versionCode"]}-unsigned.app'
    app = ROOT / 'build' / 'apptest' / name
    digest = hashlib.sha256(app.read_bytes()).hexdigest()
    check((app.parent / (name + '.sha256')).read_text().split() == [digest, name], 'APP checksum mismatch')
    expected = verify_app(app)
    with tempfile.TemporaryDirectory(dir=OUT, prefix='apptest-smoke-') as folder, zipfile.ZipFile(app) as z:
        hap = Path(folder) / 'entry-apptest.hap'
        hap.write_bytes(z.read(hap.name))
        check(hashlib.sha256(hap.read_bytes()).hexdigest() == expected, 'unexpected HAP bytes')
        print(f'API {api}, {name}, SHA-256 {digest}', flush=True)
        baseline = None
        if args.previous:
            code, previous_hash = BASELINES[args.previous]
            check(code < APP['versionCode'], 'baseline must be an earlier version')
            with zipfile.ZipFile(app.parent / f'WeavePath-{args.previous}-{code}-unsigned.app') as old:
                baseline = Path(folder) / 'previous.hap'
                entry = old.getinfo(hap.name)
                check(entry.file_size < 32 * 1024 * 1024, 'oversized baseline HAP')
                baseline.write_bytes(old.read(entry))
                check(hashlib.sha256(baseline.read_bytes()).hexdigest() == previous_hash,
                      'unrecognized WeavePath release baseline')
        phone.smoke(hap, baseline, args.previous, api if args.capture else None)


if __name__ == '__main__':
    main()
