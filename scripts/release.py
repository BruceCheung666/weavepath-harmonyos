"""Preflight AppTest signing and inspect the actual APP before publishing a local copy."""
import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import time
import zipfile

ROOT = Path(__file__).resolve().parents[1]
SDK = Path(os.environ.get('DEVECO_SDK_HOME', '/Applications/DevEco-Studio.app/Contents/sdk')) / 'default/openharmony'
SIGNER = 'weavepathRelease'
PRODUCT = 'apptest'
APP = json.loads((ROOT / 'AppScope/app.json5').read_text())['app']
LIBRARIES = ('libprobe.so', 'librouteprobe.so')


def require(ok, message):
    if not ok:
        raise ValueError(message)


def validate_profile(data, bundle, now):
    info = data.get('bundle-info', {})
    valid = data.get('validity', {})
    require(data.get('type') == 'release', 'A release Profile is required. Debug signing is forbidden.')
    require(data.get('app-distribution-type') == 'app_gallery', 'Expected an AppGallery distribution Profile.')
    require(info.get('bundle-name') == bundle, 'The Profile belongs to a different bundle.')
    require(valid.get('not-before', now + 1) <= now < valid.get('not-after', 0), 'Profile is not currently valid.')
    require(info.get('distribution-certificate'), 'Profile contains no distribution certificate.')
    return info['distribution-certificate'].encode()


def check_profile(profile, cert):
    # Check the signed CMS payload and its binding to the leaf. AGC performs
    # the final trust / account checks. A .cer can be a root-first PEM chain.
    cms = subprocess.run(['openssl', 'smime', '-verify', '-inform', 'DER', '-noverify', '-in', profile],
                         capture_output=True)
    require(cms.returncode == 0, 'Profile integrity check failed.')
    leaf = validate_profile(json.loads(cms.stdout), APP['bundleName'], time.time())
    certificate = cert.read_bytes()
    chain = re.findall(b'-----BEGIN CERTIFICATE-----.*?-----END CERTIFICATE-----', certificate, re.S)
    if not chain:
        der = subprocess.run(['openssl', 'x509', '-inform', 'DER'], input=certificate, capture_output=True)
        require(der.returncode == 0, 'Invalid certificate.')
        chain = [der.stdout]
    require(any(b''.join(c.split()) == b''.join(leaf.split()) for c in chain), 'Certificate and Profile do not match.')
    check = subprocess.run(['openssl', 'x509', '-noout', '-checkend', '0'], input=leaf, capture_output=True)
    require(check.returncode == 0, 'Release certificate expired or malformed.')


def preflight(required):
    project = json.loads((ROOT / 'build-profile.json5').read_text())['app']
    products = {product['name']: product for product in project['products']}
    require(not project['signingConfigs'], 'Keep signing credentials in the private .sign directory.')
    require(products[PRODUCT].get('signingConfig') == SIGNER, 'Unexpected AppTest signing configuration.')
    require(APP['bundleName'] != products['default'].get('bundleName'), 'Release must not replace the debug app.')
    require(re.fullmatch(r'\d+\.\d+\.\d+', APP['versionName']) and APP['versionCode'] > 0,
            'Use a three-part release version and positive versionCode.')
    config = ROOT / '.sign/sign-config.json5'
    entries = json.loads(config.read_text())['signingConfigs'] if config.exists() else []
    signing = [c for c in entries if c['name'] == SIGNER]
    if not signing:
        require(not required, f'No {SIGNER} signer. Import the AGC release certificate and Profile in DevEco '
                              'or run ./build.sh --release for DevEco cloud signing at upload.')
        return None
    require(len(signing) == 1 and signing[0].get('type') == 'HarmonyOS', 'Invalid release signing configuration.')
    material = signing[0]['material']
    for key in ('storeFile', 'profile', 'certpath'):
        require(material.get(key) and Path(material[key]).is_file(), f'Missing release signing material: {key}.')
    profile = Path(material['profile'])
    check_profile(profile, Path(material['certpath']))
    return profile.read_bytes()


def verify_signature(artifact, expected):
    with tempfile.TemporaryDirectory() as temp:
        profile, cert = Path(temp) / 'profile.p7b', Path(temp) / 'chain.cer'
        result = subprocess.run(['java', '-jar', SDK / 'toolchains/lib/hap-sign-tool.jar', 'verify-app',
                                 '-inFile', artifact, '-outCertChain', cert, '-outProfile', profile],
                                capture_output=True)
        require(result.returncode == 0 and cert.is_file() and profile.is_file(), 'SDK signature check failed.')
        require(profile.read_bytes() == expected, 'Embedded Profile differs from the selected release Profile.')
        check_profile(profile, cert)


def host_path(data):
    # The system's picker grants this exact public Downloads location.
    # Require every other /Users/ occurrence to fail the host-path check.
    return b'/Users/' in data.replace(b'/storage/Users/currentUser/Download', b'')


def verify_ark(data):
    # UI staging is isolated from the release build. Check the compiled
    # modules as well as the manifest in case a staged source was copied.
    test_only = (b'pub.cld.weavepath.uitest', b'pub.cld.weavepath.shareqa', b'qa-controlAddress',
                 b'usb-check-network-options', b'usb-check-app-policy', b'USB scope mismatch', b'USBAttach',
                 b'usb-check-stop', b'usb-check-duration', b'startCardChecks', b'cardCheckTarget',
                 b'qa-authKey', b'qa-appBundle', b'qa-draft', b'qaSource', b'fixture-qa-only',
                 b'example.test:8443/preview?q=private',
                 b'runCoreChecks', b'runAlertChecks', b'runNativeChecks', b'WPNotice', b'WPNative',
                 b'QA_NONCE', b'QA_SNAPSHOT', b'qa-receiver.harmony.test', b'dev.tailnet.harmonyprobe')
    require(not host_path(data) and not any(value in data for value in test_only), 'Test or host data in ArkTS.')


def verify_sharing(main):
    actions = [skill for skill in main['skills'] if 'ohos.want.action.sendData' in skill['actions']]
    require(main.get('exported') is True and len(actions) == 1 and
            actions[0]['actions'] == ['ohos.want.action.sendData'], 'Missing or ambiguous share entry point.')
    uris = actions[0]['uris']
    limits = {kind: 20 for kind in ('general.text', 'general.plain-text', 'general.object', 'general.file',
                                   'general.image', 'general.video', 'general.audio', 'com.adobe.pdf')}
    limits['general.hyperlink'] = 1
    require(len(uris) == len(limits) and all({'scheme': 'file', 'utd': kind, 'maxFileSupported': limit}
                                            in uris for kind, limit in limits.items()), 'Wrong share file types or limits.')


def verify_native(hap):
    names = {name for name in hap.namelist() if name.endswith('.so')}
    require(names == {'libs/arm64-v8a/' + name for name in LIBRARIES}, 'Unexpected native library or ABI.')
    with tempfile.TemporaryDirectory() as temp:
        for name in LIBRARIES:
            binary = hap.read('libs/arm64-v8a/' + name)
            require(binary.startswith(b'\x7fELF\x02\x01') and binary[18:20] == b'\xb7\0', 'Expected ARM64 ELF.')
            require(not host_path(binary) and all(bad not in binary for bad in
                    (b'HarmonyRoutes', b'HarmonyStart', b'RunDeviceLab', b'HarmonyHardwareCheck',
                     b'EmulatorQA', b'EmulatorAttach', b'internal/labpacket',
                     b'usb-lab-', b'pub.cld.weavepath.shareqa')), 'Test or host data in ' + name)
            require(b'ClientStart' in binary and b'RouteIndex' in binary, 'Client bridge is missing.')
            if name == 'libprobe.so':
                require(b'harmony_release' in binary and b'ts_omit_netlog' in binary and b'harmony_lab' not in binary
                        and b'harmony_emulator' not in binary and b'pub.cld.weavepath.uitest' not in binary,
                        'Wrong Go build tags.')
            # Hvigor runs llvm-strip once more, even for pre-stripped inputs.
            source = ROOT / 'probe/out/release' / name
            target = Path(temp) / name
            strip = Path(os.environ.get('OHOS_NATIVE_HOME', SDK / 'native')) / 'llvm/bin/llvm-strip'
            subprocess.run([strip, '-s', source, '-o', target], check=True)
            require(binary == target.read_bytes(), 'Stale or mismatched Release library: ' + name)


def check_zip(archive):
    names = archive.namelist()
    require(len(set(names)) == len(names) and archive.testzip() is None, 'Duplicate or corrupt package entry.')
    require(not any(n.lower().endswith(('.p12', '.pfx', '.p7b', '.key', '.jks', '.pem', '.csr', '.cer', '.map'))
                    or '.sign/' in n or 'sign-config' in n for n in names), 'Unexpected signing or debug file.')


def verify_module_pair(embedded, standalone):
    # Hvigor reformats pack.info during assembleApp. The signer can add
    # .pages.info. Neither should hide a stale standalone module's payload.
    with zipfile.ZipFile(standalone) as other:
        check_zip(other)
        names = set(embedded.namelist()) - {'.pages.info'}
        require(names == set(other.namelist()) - {'.pages.info'}, 'Different HAP entries in standalone build.')
        for name in sorted(names):
            left, right = embedded.read(name), other.read(name)
            if name == 'pack.info':
                left, right = json.loads(left), json.loads(right)
            require(left == right, 'Standalone HAP differs from the APP payload: ' + name)


def verify_app(artifact, standalone=None):
    bundle = APP['bundleName']
    version = {'name': APP['versionName'], 'code': APP['versionCode']}
    with zipfile.ZipFile(artifact) as app:
        check_zip(app)
        packaging = json.loads(app.read('pack.info'))
        summary = packaging['summary']
        require(summary['app']['bundleName'] == bundle and summary['app']['version'] == version, 'APP identity mismatch.')
        modules = summary['modules']
        require(len(modules) == 1 and modules[0]['apiVersion'] == {
            'compatible': 20, 'target': 22, 'releaseType': 'Release'}, 'Wrong HarmonyOS API range or SDK.')
        require(modules[0]['mainAbility'] == 'EntryAbility' and set(modules[0]['deviceType']) == {'phone', 'tablet'},
                'Unexpected application entry point or devices.')
        haps = [n for n in app.namelist() if n.endswith(('.hap', '.hsp'))]
        require(haps == ['entry-apptest.hap'], 'Unexpected entry modules.')
        content = app.read(haps[0])
    with zipfile.ZipFile(io.BytesIO(content)) as hap:
        check_zip(hap)
        require(json.loads(hap.read('pack.info')) == packaging, 'APP and HAP packaging metadata disagree.')
        if standalone is not None:
            verify_module_pair(hap, standalone)
        manifest = json.loads(hap.read('module.json'))
        info, module = manifest['app'], manifest['module']
        require(all(info[k] == APP[k] for k in ('bundleName', 'versionName', 'versionCode', 'vendor', 'label', 'icon')),
                'Nested HAP identity mismatch.')
        require(info['debug'] is False and info['buildMode'] == 'release', 'Debug package rejected.')
        require(set(module['deviceTypes']) == {'phone', 'tablet'}, 'Unexpected device type.')
        require(module['name'] == 'entry' and module['type'] == 'entry' and len(module['abilities']) == 1 and
                module['abilities'][0]['name'] == 'EntryAbility', 'Unexpected launcher or extra ability.')
        main = module['abilities'][0]
        verify_sharing(main)
        navigation = [skill for skill in main['skills'] if 'ohos.want.action.viewData' in skill['actions']]
        require(len(navigation) == 1 and navigation[0]['entities'] == ['entity.system.browsable']
                and navigation[0]['uris'] == [{'scheme': 'weavepath', 'host': 'navigate'}],
                'Wrong navigation scheme or scope.')
        require(main['name'] == 'EntryAbility' and main['label'] == APP['label'] and main['icon'] == APP['icon'],
                'Wrong launcher identity.')
        require(any(meta['name'] == 'ohos.ability.shortcuts' and meta['resource'] == '$profile:shortcuts_config'
                    for meta in main.get('metadata', [])), 'Launcher shortcut configuration missing.')
        shortcuts = json.loads(hap.read('resources/base/profile/shortcuts_config.json'))['shortcuts']
        require(len(shortcuts) == 4 and {s['shortcutId'] for s in shortcuts} == {'connect', 'disconnect', 'files', 'exit'},
                'Missing launcher shortcuts.')
        for shortcut in shortcuts:
            require(shortcut['wants'] == [dict(bundleName=bundle, moduleName='entry', abilityName='EntryAbility',
                                                parameters={'weavePage': shortcut['shortcutId']})],
                    'Shortcut points to a different product or action.')
        require({p['name'] for p in module['requestPermissions']} == {
            'ohos.permission.INTERNET', 'ohos.permission.GET_NETWORK_INFO',
            'ohos.permission.PRIVACY_WINDOW', 'ohos.permission.PUBLISH_AGENT_REMINDER',
            'ohos.permission.GET_ENTERPRISE_CONFIG',
        }, 'Unexpected application permissions.')
        extensions = module['extensionAbilities']
        require(len(extensions) == 2 and {ext['type']: ext['name'] for ext in extensions} ==
                {'vpn': 'ProbeVpn', 'form': 'ConnectionForm'} and all(ext['exported'] is False for ext in extensions),
                'Expected private VPN and form extensions.')
        widget = next(ext for ext in extensions if ext['type'] == 'form')
        require(any(meta['name'] == 'ohos.extension.form' and meta['resource'] == '$profile:form_config'
                    for meta in widget.get('metadata', [])), 'Missing form metadata.')
        forms = json.loads(hap.read('resources/base/profile/form_config.json'))['forms']
        require(len(forms) == 1 and forms[0]['name'] == 'connection' and forms[0]['isDynamic'] is False
                and forms[0]['defaultDimension'] == '2*2' and forms[0]['supportDimensions'] == ['2*2']
                and forms[0]['src'] == './ets/widget/pages/ConnectionCard.ets', 'Incorrect VPN widget.')
        for name in hap.namelist():
            if name.endswith('.abc'):
                verify_ark(hap.read(name))
        require(bundle.encode() in hap.read('ets/modules.abc'), 'Wrong VPN bundle in ArkTS.')
        notices = hap.read('resources/rawfile/open_source.json')
        require(notices == (ROOT / 'entry/src/apptest/resources/rawfile/open_source.json').read_bytes(),
                'Stale open-source notices.')
        licenses = {item['name']: item['body'] for item in json.loads(notices)}
        for name, path in {
            'WeavePath': ROOT / 'LICENSE',
            'tailscale.com': ROOT / 'third_party/tailscale/LICENSE',
            'github.com/tailscale/tailscale-android': ROOT / 'third_party/tailscale-android/LICENSE',
        }.items():
            require(licenses.get(name) == path.read_text().strip(), f'Missing or stale license for {name}.')
        require(licenses.get('Go'), 'Missing Go license.')
        verify_native(hap)
    return hashlib.sha256(content).hexdigest()


def release_paths(profile):
    kind = 'signed' if profile else 'unsigned'
    folder = ROOT / 'build/outputs/apptest'
    candidates = list(folder.glob(f'*-apptest-{kind}.app'))
    require(len(candidates) == 1, f'Expected exactly one {kind} APP from Hvigor.')
    destination = ROOT / 'build/apptest'
    filename = f'WeavePath-{APP["versionName"]}-{APP["versionCode"]}-{kind}.app'
    return candidates[0], destination / filename


def inspect_release(artifact, profile):
    standalone = ROOT / 'entry/build/apptest/outputs/apptest/entry-apptest-signed.hap' if profile else None
    hap_hash = verify_app(artifact, standalone)
    if profile:
        # Distribution signs the outer APP. Its embedded HAP is a packaging input.
        verify_signature(artifact, profile)
        verify_signature(standalone, profile)
    digest = hashlib.sha256(artifact.read_bytes()).hexdigest()
    return dict(APP, file=artifact.name, sha256=digest, hapSha256=hap_hash, product=PRODUCT,
                buildMode='release', signed=bool(profile), abi='arm64-v8a', compatibleAPI=20, targetAPI=22)


def verify_release(profile, expected=None):
    """Verify the actual upload source without refreshing the archived evidence."""
    source, archive = release_paths(profile)
    report = inspect_release(archive, profile)
    digest = report['sha256']
    if expected is not None:
        require(re.fullmatch('[a-fA-F0-9]{64}', expected) and digest == expected.lower(),
                'APP differs from the expected SHA-256. Recheck the candidate before upload.')
    require(hashlib.sha256(source.read_bytes()).hexdigest() == digest,
            'DevEco upload APP differs from the verified archive.')
    checksum = archive.with_name(archive.name + '.sha256').read_text().split()
    require(checksum == [digest, archive.name], 'Archive checksum file mismatch.')
    saved = json.loads(archive.with_name(archive.name + '.json').read_text())
    require(saved == report and saved['signed'] is report['signed'], 'Archive inspection report mismatch.')
    return source, report


def package(profile):
    source, archive = release_paths(profile)
    destination, filename = archive.parent, archive.name
    destination.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=destination) as temp:
        artifact = Path(temp) / filename
        shutil.copyfile(source, artifact)
        report = inspect_release(artifact, profile)
        digest = report['sha256']
        artifact.replace(archive)
        (destination / (filename + '.sha256')).write_text(f'{digest}  {filename}\n')
        (destination / (filename + '.json')).write_text(json.dumps(report, ensure_ascii=False, indent=2) + '\n')
    print('Verified:', destination / filename)
    print('SHA-256:', digest)
    if not profile:
        print('UNSIGNED. In DevEco Studio 26+, use cloud signing when uploading for testing only.')


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('action', choices=('check', 'package', 'verify'))
    parser.add_argument('--signed', action='store_true', help='require local distribution signing')
    parser.add_argument('--expected-sha256', help='pin the APP to an independently recorded digest when verifying')
    args = parser.parse_args()
    if args.expected_sha256 is not None and args.action != 'verify':
        parser.error('--expected-sha256 requires verify')
    try:
        material = preflight(args.signed)
        if args.action == 'package':
            package(material)
        elif args.action == 'verify':
            source, report = verify_release(material, args.expected_sha256)
            print('Verified DevEco upload file:', source)
            print('SHA-256:', report['sha256'])
            print('Local distribution signature verified.' if material else 'UNSIGNED. Sign in DevEco during upload.')
        else:
            print('Signing:', SIGNER if material else 'unsigned, for DevEco cloud signing at upload')
    except (ValueError, OSError, KeyError, zipfile.BadZipFile, subprocess.CalledProcessError) as error:
        raise SystemExit(f'Release check failed: {error}')
