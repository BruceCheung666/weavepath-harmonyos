"""Offline policy tests. Never access the developer's signing credentials."""
import io
import json
from contextlib import redirect_stdout
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
import zipfile

from scripts import release


class DistributionTests(unittest.TestCase):
    def test_signing_checks_the_exact_module_and_understands_sdk_metadata(self):
        def module(files):
            data = io.BytesIO()
            with zipfile.ZipFile(data, 'w') as hap:
                for name, value in files.items():
                    hap.writestr(name, value)
            data.seek(0)
            return data

        original = {'ets/modules.abc': b'compiled', 'pack.info': '{"version":3}',
                    'libs/arm64-v8a/libprobe.so': b'core', 'resources.index': b'resources'}
        signed = {**original, 'pack.info': '{\n  "version": 3\n}', '.pages.info': b'pages'}
        with zipfile.ZipFile(module(original)) as hap:
            release.verify_module_pair(hap, module(signed))
            for key in original:
                mismatch = '{"version":2}' if key == 'pack.info' else b'stale'
                with self.subTest(key=key), self.assertRaisesRegex(ValueError, 'differs'):
                    release.verify_module_pair(hap, module({**signed, key: mismatch}))
            with self.assertRaisesRegex(ValueError, 'Different HAP entries'):
                release.verify_module_pair(hap, module({**signed, 'ets/extra.abc': b'extra'}))

    def test_outer_and_embedded_package_info_must_agree(self):
        outer = {'summary': {'app': {'bundleName': release.APP['bundleName'], 'version': {
            'code': release.APP['versionCode'], 'name': release.APP['versionName']}},
            'modules': [{'apiVersion': {'compatible': 20, 'target': 22, 'releaseType': 'Release'},
                         'mainAbility': 'EntryAbility', 'deviceType': ['phone', 'tablet']}]}}
        inner, product = io.BytesIO(), io.BytesIO()
        with zipfile.ZipFile(inner, 'w') as hap:
            hap.writestr('pack.info', '{"summary": {}}')
        with zipfile.ZipFile(product, 'w') as app:
            app.writestr('pack.info', json.dumps(outer))
            app.writestr('entry-apptest.hap', inner.getvalue())
        product.seek(0)
        with self.assertRaisesRegex(ValueError, 'metadata disagree'):
            release.verify_app(product)

    def test_verify_upload_preserves_evidence_and_rejects_rebuild(self):
        with tempfile.TemporaryDirectory() as temp, patch.object(release, 'ROOT', Path(temp)), \
                patch.object(release, 'verify_app', return_value='1' * 64):
            out = Path(temp) / 'build/outputs/apptest'
            out.mkdir(parents=True)
            product = out / 'example-apptest-unsigned.app'
            product.write_bytes(b'build one')
            with redirect_stdout(io.StringIO()):
                release.package(None)
            source, details = release.verify_release(None)
            self.assertEqual(source, product)
            self.assertFalse(details['signed'])
            digest = details['sha256']
            self.assertEqual(release.verify_release(None, digest.upper())[1], details)
            evidence = Path(temp) / 'build/apptest'
            before = {p.name: p.read_bytes() for p in evidence.iterdir()}
            product.write_bytes(b'build two')
            with self.assertRaisesRegex(ValueError, 'DevEco upload APP'):
                release.verify_release(None)
            self.assertEqual(before, {p.name: p.read_bytes() for p in evidence.iterdir()})
            with redirect_stdout(io.StringIO()):
                release.package(None)
            with self.assertRaisesRegex(ValueError, 'expected SHA-256'):
                release.verify_release(None, digest)
            with self.assertRaisesRegex(ValueError, 'expected SHA-256'):
                release.verify_release(None, '')

    def test_verify_release_rechecks_signature_and_metadata(self):
        with tempfile.TemporaryDirectory() as temp, patch.object(release, 'ROOT', Path(temp)), \
                patch.object(release, 'verify_app', return_value='2' * 64), \
                patch.object(release, 'verify_signature') as signature:
            out = Path(temp) / 'build/outputs/apptest'
            out.mkdir(parents=True)
            product = out / 'example-apptest-signed.app'
            product.write_bytes(b'fixture')
            profile = b'test profile'
            with redirect_stdout(io.StringIO()):
                release.package(profile)
            signature.reset_mock()
            archive = release.release_paths(profile)[1]
            release.verify_release(profile)
            self.assertEqual(signature.call_count, 2)
            signature.assert_any_call(archive, profile)
            signature.assert_any_call(Path(temp) / 'entry/build/apptest/outputs/apptest/entry-apptest-signed.hap', profile)
            document = Path(str(archive) + '.json')
            original = document.read_bytes()
            for key, value in [('signed', False), ('hapSha256', '3' * 64), ('versionCode', -1)]:
                with self.subTest(key=key), self.assertRaisesRegex(ValueError, 'report mismatch'):
                    document.write_text(json.dumps({**json.loads(original), key: value}))
                    release.verify_release(profile)
            document.write_bytes(original)
            Path(str(archive) + '.sha256').write_text('changed')
            with self.assertRaisesRegex(ValueError, 'checksum file'):
                release.verify_release(profile)

    def test_no_fixture_controls_in_compiled_ui_or_cards(self):
        release.verify_ark(b'pub.cld.weavepath\x00file://docs/storage/Users/currentUser/Download')
        for value in (b'qa-authKey', b'qa-draft', b'qaSource', b'runCoreChecks', b'WPNotice',
                      b'usb-check-network-options', b'usb-check-app-policy', b'USB scope mismatch', b'USBAttach',
                      b'usb-check-stop', b'usb-check-duration', b'startCardChecks', b'cardCheckTarget',
                      b'example.test:8443/preview?q=private',
                      b'WPNative', b'pub.cld.weavepath.shareqa', b'dev.tailnet.harmonyprobe'):
            with self.subTest(value=value), self.assertRaisesRegex(ValueError, 'Test or host data'):
                release.verify_ark(b'pub.cld.weavepath\x00' + value)

    def test_share_receiver_requires_export_and_bounded_file_types(self):
        main = json.loads((release.ROOT / 'entry/src/main/module.json5').read_text())['module']['abilities'][0]
        release.verify_sharing(main)
        with self.assertRaisesRegex(ValueError, 'entry point'):
            release.verify_sharing(dict(main, exported=False))
        share = next(skill for skill in main['skills'] if 'ohos.want.action.sendData' in skill['actions'])
        for change in (dict(scheme='https'), dict(maxFileSupported=21), dict(utd='unknown')):
            uris = [dict(share['uris'][0], **change)] + share['uris'][1:]
            with self.subTest(change=change), self.assertRaisesRegex(ValueError, 'file types'):
                release.verify_sharing(dict(main, skills=[dict(share, uris=uris)]))

    def test_picker_path_is_not_a_host_path(self):
        device = b'/storage/Users/currentUser/Download'
        self.assertFalse(release.host_path(device + b'/pub.cld.weavepath'))
        self.assertTrue(release.host_path(b'/Users/test/source'))
        self.assertTrue(release.host_path(device + b'\0/Users/test/source'))
        self.assertTrue(release.host_path(b'/storage/Users/somebody/Download'))

    def setUp(self):
        self.bundle = release.APP['bundleName']
        self.profile = {
            'type': 'release',
            'app-distribution-type': 'app_gallery',
            'bundle-info': {'bundle-name': self.bundle, 'distribution-certificate': 'fixture'},
            'validity': {'not-before': 100, 'not-after': 200},
        }

    def test_binding_and_distribution(self):
        check = release.validate_profile
        self.assertEqual(check(self.profile, self.bundle, 100), b'fixture')
        for field, value in [('type', 'debug'), ('app-distribution-type', 'enterprise'),
                             ('bundle-info', {'bundle-name': self.bundle}), ('validity', {})]:
            with self.subTest(field=field), self.assertRaises(ValueError):
                check({**self.profile, field: value}, self.bundle, 150)
        with self.assertRaises(ValueError):
            check(self.profile, 'dev.tailnet.harmonyprobe', 150)

    def test_validity(self):
        for now in (99, 200, 201):
            with self.subTest(now=now), self.assertRaises(ValueError):
                release.validate_profile(self.profile, self.bundle, now)

    def test_no_debug_fallback(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            project = (release.ROOT / 'build-profile.json5').read_text()
            (root / 'build-profile.json5').write_text(project)
            (root / '.sign').mkdir()
            local = root / '.sign/sign-config.json5'
            local.write_text(json.dumps({'signingConfigs': [{'name': 'default'}]}))
            with patch.object(release, 'ROOT', root):
                self.assertIsNone(release.preflight(False))
                with self.assertRaisesRegex(ValueError, 'No weavepathRelease'):
                    release.preflight(True)
                local.write_text(json.dumps({'signingConfigs': [
                    {'name': release.SIGNER, 'type': 'HarmonyOS', 'material': {}}]}))
                with self.assertRaisesRegex(ValueError, 'Missing release'):
                    release.preflight(False)

    def test_private_files(self):
        for name in ('rawfile/distribution.p12', '.sign/sign-config.json5', 'ets/sourceMaps.map'):
            archive = io.BytesIO()
            with zipfile.ZipFile(archive, 'w') as package:
                package.writestr(name, b'fixture')
            with zipfile.ZipFile(archive) as package, self.assertRaises(ValueError):
                release.check_zip(package)


if __name__ == '__main__':
    unittest.main()
