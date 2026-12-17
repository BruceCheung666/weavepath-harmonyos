"""USB harness failure cases. These tests do not use a device, credentials or the network."""
from contextlib import redirect_stdout
import importlib.util
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import Mock, call, patch
import zipfile

import usb_build
import usb_live

spec = importlib.util.spec_from_file_location("verify_subnets", usb_build.ROOT / "verify-subnets.py")
usb = importlib.util.module_from_spec(spec)
spec.loader.exec_module(usb)

REQUEST = 'CONNECT:' + 'a' * 32
REPORT = 'tun-report.' + REQUEST[-32:]
SCOPE = b'usb-check-network-options usb-check-app-policy USBAttach'
TIMED = b' usb-check-stop usb-check-duration'
LIVE = b' USB scope mismatch'


def package(path, markers=b'', *, debug=True, lib=b'go', route=b'bridge'):
    with zipfile.ZipFile(path, 'w') as z:
        z.writestr('module.json', json.dumps({'app': {'bundleName': usb.BUNDLE, 'debug': debug}}))
        z.writestr('ets/modules.abc', markers)
        z.writestr('libs/arm64-v8a/libprobe.so', lib)
        z.writestr('libs/arm64-v8a/librouteprobe.so', route)


class IsolatedUSBTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.directory = Path(temp.name)
        self.device = usb.Device('unused')
        self.device.run = Mock(side_effect=AssertionError('must not invoke hdc'))
        self.device.files = Mock()
        self.device.shell = Mock(return_value='')

    def test_build_and_install_check_both_native_libraries_and_scope(self):
        lab, staged = self.directory / 'lab.hap', self.directory / 'qa.hap'
        package(lab)
        with patch.object(usb_build, 'USB', lab):
            for extra, bg, stress in ((LIVE, False, False), (TIMED, True, False), (b'', False, True)):
                package(staged, SCOPE + extra)
                usb_build.verify_fixture(staged, bg, stress)
                with self.assertRaises(RuntimeError):
                    usb_build.verify_fixture(staged, not bg, False)
            for mismatch in ({'debug': False}, {'lib': b'other'}, {'route': b'other'}):
                package(staged, SCOPE + TIMED, **mismatch)
                with self.assertRaises(RuntimeError):
                    usb_build.verify_fixture(staged, True, False)
            for marker in (SCOPE + TIMED).split():
                package(staged, (SCOPE + TIMED).replace(marker, b''))
                with self.assertRaises(RuntimeError):
                    usb_build.verify_fixture(staged, True, False)
            package(staged, SCOPE)
            package(lab, SCOPE)
            with self.assertRaises(RuntimeError):
                usb_build.verify_fixture(staged, False, True)

    def test_failed_listing_cannot_turn_existing_dirs_into_new_ones(self):
        for value in ('', 'Permission denied', 'usb-lab-123\nDisconnected'):
            self.device.files.return_value = value
            with self.assertRaises(RuntimeError):
                self.device.lab_dirs()
        self.device.files.return_value = 'node\nusb-lab-42\nusb-lab-0.old\n__USB_LIST_COMPLETE__'
        self.assertEqual(self.device.lab_dirs(), {'usb-lab-42'})

    def test_retire_only_one_lab_request_and_new_fixture_directory(self):
        d = self.device
        d.lab_pid = '1'
        raw = json.dumps({'DeviceLab': True, 'State': 'Running'})
        d.files.side_effect = [REQUEST, raw, REQUEST]
        self.assertEqual(d.read_state(), raw)
        d.lab_pid = ''
        d.files.reset_mock()
        d.files.side_effect = [REQUEST, 'STOP', 'OK', 'node\nusb-lab-1\nusb-lab-2\n__USB_LIST_COMPLETE__', 'OK']
        d.clean_lab({'usb-lab-1'}, True)
        self.assertIn('test "$(cat tun-state)" = "' + REQUEST + '"', d.files.call_args_list[1].args[0])
        self.assertIn(call(f'rm -f {REPORT} {REPORT}.tmp && echo OK'), d.files.call_args_list)
        self.assertEqual(d.files.call_args_list[-1], call('rm -rf usb-lab-2 && echo OK'))

    def test_stop_overtaking_a_read_does_not_adopt_the_old_report(self):
        self.device.lab_pid = '1'
        self.device.files.side_effect = [REQUEST, '{"DeviceLab":true}', 'STOP']
        self.assertEqual(self.device.read_state(), 'CONNECT')
        self.assertFalse(self.device.lab_reports)

    def test_do_not_overwrite_an_unrelated_session(self):
        self.device.files.side_effect = [REQUEST, REQUEST, '{"State":"Running"}', REQUEST]
        with self.assertRaisesRegex(RuntimeError, 'unrecognized'):
            self.device.clean_lab(set(), True)
        self.assertFalse(any('rm ' in c.args[0] or 'printf ' in c.args[0] for c in self.device.files.call_args_list))
        self.device.shell.return_value = '7'
        with self.assertRaisesRegex(RuntimeError, 'process survived'):
            self.device.clean_lab(set(), True)

    def test_expiry_is_single_use_and_bounded(self):
        self.device.files.return_value = 'OK'
        for args, duration in (({'expiry': True}, 25), ({'seconds': 5400, 'outage': 60}, 6060),
                               ({'seconds': 43200, 'outage': 180}, 43980)):
            usb_live.Fixture(None, **args).arm(self.device)
            self.device.files.assert_called_with(f'printf {duration} > usb-check-duration && echo OK')
        self.device.files.return_value = ''
        with self.assertRaises(RuntimeError):
            usb_live.Fixture(None, expiry=True).arm(self.device)

    def test_negative_route_check_needs_an_actual_vpn_route(self):
        f = usb_live.Fixture(None)
        f.device = self.device
        for bad in ('', 'Permission denied', '20010db8004400000000000000000000 40 x wlan0'):
            self.device.shell.return_value = bad
            with self.assertRaises(RuntimeError):
                f.kernel_route('')
        another = 'fd000000000000000000000000000010 80 0 vpn-tun0'
        self.device.shell.return_value = another
        self.assertTrue(f.kernel_route(''))
        self.device.shell.return_value += '\n20010db8004400000000000000000000 40 0 vpn-tun0'
        self.assertFalse(f.kernel_route(''))
        self.assertTrue(f.kernel_route('20010db8004400000000000000000000/40'))

    def test_restore_regular_app_and_all_forwards_even_if_probe_aborts(self):
        directory = self.directory / 'exchange'
        directory.mkdir()
        (directory / 'ready').write_text(json.dumps({'token': 'qa', 'control': 18000, 'derp': 18001,
                                                   'exitDNS': 'via-' + 'a' * 20 + '.example.test'}))
        lab, normal = self.directory / 'lab.hap', self.directory / 'normal.hap'
        lab.write_bytes(b'qa')
        normal.write_bytes(b'original')
        d, fixture = Mock(), Mock()
        fixture.hap = lab
        fixture.outage = 0
        fixture.background = True
        fixture.run.side_effect = RuntimeError('probe interrupted')
        fixture.stop_in_background.side_effect = RuntimeError('UI unavailable')
        d.front.return_value = {'dnsToggle': {'checked': 'true'}, 'routeToggle': {'checked': 'true'},
                                'connect': {'text': '连接 Tailscale'}}
        d.lab_dirs.return_value = {'usb-lab-1'}
        d.files.return_value = 'STOP'
        d.run.side_effect = ['result:OK', 'result:OK', 'success', 'success']
        d.shell.side_effect = ['127.0.0.1:18002 ', '127.0.0.1:18001 ', '1']
        with patch.object(usb, 'LAB', lab), patch.object(usb, 'NORMAL', normal), \
                patch.object(usb, 'check_binaries'), redirect_stdout(io.StringIO()), \
                self.assertRaisesRegex(RuntimeError, 'probe interrupted'):
            usb.exercise(d, directory, 18002, fixture=fixture)
        d.install.assert_called_with(directory / normal.name, launch=False)
        self.assertEqual((directory / normal.name).read_bytes(), b'original')
        d.clean_lab.assert_called_once_with({'usb-lab-1'}, True)
        fixture.cleanup.assert_called_once_with(d)
        self.assertEqual(d.node_hash.call_count, 2)
        self.assertEqual(d.run.call_args_list[-2:], [call('fport', 'rm', 'tcp:18001', 'tcp:18001'),
                                                     call('fport', 'rm', 'tcp:18002', 'tcp:18000')])

    def test_background_deadline_does_not_stop_another_session(self):
        f = usb_live.Fixture(None, seconds=120)
        f.start = {'ExitSession': 'original'}
        d = Mock()
        d.snapshot.return_value = {'DeviceLab': True, 'ExitSession': 'different'}
        with self.assertRaisesRegex(RuntimeError, 'confirm'):
            f.stop_in_background(d)
        d.files.assert_not_called()

    def test_unreadable_process_listing_is_not_proof_of_background_execution(self):
        f = usb_live.Fixture(None)
        f.device = self.device
        self.device.shell.return_value = 'connection unavailable'
        self.assertEqual(f.application_state(), 'unknown')
        self.device.shell.return_value = 'process name [' + usb.BUNDLE + ':vpn] state #FOREGROUND'
        self.assertEqual(f.application_state(), 'absent')

    def test_only_fresh_peer_replies_can_precede_background_status_checks(self):
        d = Mock()
        state = {'DeviceLab': True, 'Attached': True, 'ExitSession': 'a', 'Accounts': {'Current': 'user'},
                 'IPs': ['192.0.2.10'], 'State': 'Running', 'MagicDNSEnabled': True, 'ExitHost': {'Active': True},
                 'USBAttach': 1, 'Subnets': sorted(usb.ROUTES), 'SessionSeconds': 9, 'Time': 100597}
        d.snapshot.return_value = state
        d.view.return_value = {'ready': True}
        request, reply = self.directory / 'host-check', self.directory / 'host-check-sent'
        reply.touch()  # A stale success left by a previous probe.
        events = []

        def check(condition, desc, timeout):
            if request.exists():
                self.assertFalse(reply.exists())
                request.unlink()
                reply.touch()
                events.append('proof')
            self.assertTrue(condition(), desc)

        def status(command):
            if command == 'aa dump -r':
                return 'process name [' + usb.BUNDLE + '] state #' + ('BACKGROUND' if d.home else 'FOREGROUND')
            if 'keyEvent Home' in command:
                d.home = True
            if command.startswith('pidof'):
                return '22'
            if 'PowerManager' in command:
                return 'Current State: SLEEP'
            if 'ipv6_route' in command:
                return '20010db8004400000000000000000000 40 0 vpn-tun0'
            if 'date' in command:
                return '100'
            return ''

        def measured(command):
            if events and events[-1] == 'idle':
                self.fail('a device command preceded the peer challenge')
            return status(command)

        f = usb_live.Fixture(check, seconds=5400)
        f.device, f.start = d, state
        d.home = False
        d.shell.side_effect = measured
        output = io.StringIO()
        with patch.object(usb_live.time, 'sleep', side_effect=lambda _: events.append('idle')), \
                redirect_stdout(output):
            f.observe(self.directory)
        self.assertEqual(events, ['idle', 'proof'] * 8)
        self.assertIn('heartbeat<=402ms', output.getvalue())
        self.assertIn('8 during display inactivity', output.getvalue())
