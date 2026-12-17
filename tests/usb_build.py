"""Build the isolated, signed USB QA shell over a checked device-lab binary.

No release source, real profile or signing material is copied to the product.
Only the default debug signature is used. The transient project is destroyed
before any remote device is touched.
"""
import fcntl
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / 'probe/out'
STUDIO = Path(os.environ.get('DEVECO_HOME', '/Applications/DevEco-Studio.app/Contents'))
USB = OUT / 'device-lab-signed.hap'
SETTINGS = ['usb-check-app-policy', 'usb-check-network-options', 'usb-check-stop', 'usb-check-duration']


def verify_fixture(hap, background, stress):
    """Check the copy to be installed, as well as the build output, against the USB pair."""
    if background and stress:
        raise RuntimeError('Conflicting USB scenarios')
    required = {b'usb-check-network-options', b'usb-check-app-policy', b'USBAttach'}
    timed = {b'usb-check-stop', b'usb-check-duration'}
    live = {b'USB scope mismatch'}
    known = required | timed | live
    expected = required | (timed if background else set() if stress else live)
    with zipfile.ZipFile(hap) as z, zipfile.ZipFile(USB) as prepared:
        manifest = json.loads(z.read('module.json'))['app']
        if manifest.get('debug') is not True or manifest.get('bundleName') != 'dev.tailnet.harmonyprobe':
            raise RuntimeError('Unexpected QA bundle')
        for name in ('libprobe.so', 'librouteprobe.so'):
            path = 'libs/arm64-v8a/' + name
            if z.read(path) != prepared.read(path):
                raise RuntimeError('Different native library in staged build')
        abc = z.read('ets/modules.abc')
        original = prepared.read('ets/modules.abc')
        if {marker for marker in known if marker in abc} != expected or any(k in original for k in known):
            raise RuntimeError('Wrong USB test scope')


def checked_replace(file, pairs):
    text = file.read_text()
    for before, after, count in pairs:
        if text.count(before) != count:
            raise RuntimeError(f'Please review the isolated QA insertion point in {file.name}')
        text = text.replace(before, after)
    file.write_text(text)


def stage(base, background=False, stress=False):
    for name in ('AppScope', 'hvigor', 'entry/src/main', 'entry/src/default'):
        shutil.copytree(ROOT / name, base / name)
    for name in ('hvigorfile.ts', 'oh-package.json5', 'entry/hvigorfile.ts',
                 'entry/oh-package.json5', 'entry/build-profile.json5', 'build-profile.json5'):
        shutil.copy(ROOT / name, base / name)
    # DevEco reads the same private debug signing configuration. Never
    # export its contents to a fixture, the console, or the APP.
    (base / '.sign').symlink_to(ROOT / '.sign', target_is_directory=True)
    libs = base / 'probe/out/device-lab'
    libs.mkdir(parents=True)
    for name in ('libprobe.so', 'librouteprobe.so'):
        shutil.copy(OUT / 'device-lab' / name, libs / name)
    ets = base / 'entry/src/main/ets'
    checked_replace(ets / 'vpn/Session.ets', [
        ("'/network-options'", "'/usb-check-network-options'", 2),
        ("'/app-policy'", "'/usb-check-app-policy'", 2)])
    client = ets / 'vpn/Client.ets'
    if background or stress:
        checked_replace(client, [("cfg.trustedApplications = [APP, 'com.huawei.hmos.browser']",
                                  "cfg.trustedApplications = [APP]", 1)])
    if stress:
        # Increase the chance that a snapshot is already in flight when a
        # user disconnects. Keep the actual publication and stop paths intact.
        checked_replace(client, [
            ('now - this.lastWrite < 6000', 'now - this.lastWrite < 35', 1),
            ('setTimeout(resolve, 500)', 'setTimeout(resolve, 40)', 1)])
    elif background:
        # Stop a disposable session while the screen stays locked. The private
        # marker is never shipped with the regular debug or release product.
        checked_replace(client, [
            ("import { DEBUG } from 'BuildProfile'",
             "import { DEBUG } from 'BuildProfile'\nimport { fileIo as usbIO } from '@kit.CoreFileKit'", 1),
            ("this.publish({ State: 'Initializing' })",
             "const usbPath = this.dir + '/usb-check-duration'\n"
             "      const usbSeconds = Number(usbIO.readTextSync(usbPath))\n"
             "      usbIO.unlinkSync(usbPath)\n"
             "      if (!DEBUG || !Number.isInteger(usbSeconds) || usbSeconds < 1 || usbSeconds > 44000) {\n"
             "        throw new Error('Invalid background test duration')\n      }\n"
             "      const usbExpires = Date.now() + usbSeconds * 1000\n"
             "      this.publish({ State: 'Initializing' })", 1),
            ("while (!this.stopped) {",
             "while (!this.stopped) {\n"
             "        if (Date.now() >= usbExpires || usbIO.accessSync(this.dir + '/usb-check-stop')) {\n"
             "          break\n        }", 1)])
    else:
        checked_replace(ets / 'pages/Index.ets', [
            ("if (!this.deviceLab) {\n        Divider().color('#34545D')\n        if (fixedApps(this.admin))",
             "if (this.deviceLab) {\n        Divider().color('#34545D')\n        if (fixedApps(this.admin))", 1),
            ('(this.deviceLab ? this.appliedPolicy : this.policy)', 'this.policy', 1),
            ('(!this.deviceLab && !samePolicy(this.policy, this.appliedPolicy))',
             '(!samePolicy(this.policy, this.appliedPolicy))', 1)])
        checked_replace(client, [
            ('(this.policyFixed || data.DeviceLab)', '(this.policyFixed || !data.DeviceLab)', 1),
            ('? config(s.Config,', '? usbPlan(s.Config,', 1)])
        with client.open('a') as f:
            f.write('\n' + (ROOT / 'tests/USBPlan.ets').read_text())
    checked_replace(client, [
        ('export interface Snapshot {', 'export interface Snapshot {\n  USBAttach?: number', 1),
        ('export class Client {', 'export class Client {\n  private usbAttach: number = 0', 1),
        ('const view: Snapshot = { Support:', 'const view: Snapshot = { USBAttach: this.usbAttach, Support:', 1),
        ('const fd = await this.conn.create(next)', 'const fd = await this.conn.create(next)\n            this.usbAttach++', 1)])
    env = dict(os.environ, JAVA_HOME=str(STUDIO / 'jbr/Contents/Home'),
               DEVECO_SDK_HOME=str(STUDIO / 'sdk'))
    env['PATH'] = ':'.join(str(STUDIO / 'tools' / x / 'bin') for x in ('ohpm', 'hvigor', 'node')) + ':' + env['PATH']
    for cmd in ('ohpm install', 'hvigorw --mode module -p module=entry@default -p product=default '
                '-p buildMode=debug -p deviceLab=true assembleHap --no-daemon'):
        subprocess.run(cmd.split(), cwd=base, env=env, timeout=240, check=True)
    return base / 'entry/build/default/outputs/default/entry-default-signed.hap'


def build(background=False, stress=False):
    with (OUT / 'build.lock').open('a') as lock, tempfile.TemporaryDirectory(dir=OUT, prefix='usb-stage-') as temp:
        fcntl.flock(lock, fcntl.LOCK_EX)
        info = json.loads((OUT / 'device-lab-build.json').read_text())
        if hashlib.sha256(USB.read_bytes()).hexdigest() != info['lab']:
            raise RuntimeError('Prepare the signed USB test pair first')
        hap = stage(Path(temp), background, stress)
        verify_fixture(hap, background, stress)
        output = OUT / ('usb-background.hap' if background else 'usb-stress.hap' if stress else 'usb-live.hap')
        hap.replace(output)
        output.with_suffix('.sha256').write_text(hashlib.sha256(output.read_bytes()).hexdigest() + '\n')
        print('PASS signed QA bundle with matching native binaries:', output.name)


if __name__ == '__main__':
    import argparse
    parser = argparse.ArgumentParser(description=__doc__)
    scope = parser.add_mutually_exclusive_group()
    scope.add_argument('--background', action='store_true')
    scope.add_argument('--stress', action='store_true')
    build(**vars(parser.parse_args()))
