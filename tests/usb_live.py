"""Extra scenarios for verify-subnets.py, always using a scoped USB build."""
import hashlib
import http.server
import json
import re
import secrets
import threading
import time

from usb_build import OUT, SETTINGS, verify_fixture

APP = 'dev.tailnet.harmonyprobe'
BROWSER = 'com.huawei.hmos.browser'
ROUTES = {'198.51.100.0/24', '2001:db8:44::/64'}


def browser_probe(device, directory, info, step):
    """Require a live browser, its fetch result, and an independent observation at the router."""
    if (step not in ('allow', 'deny', 'again') or
            not re.fullmatch(r'/[A-Za-z0-9]{20,40}/', info['splitPath']) or
            not re.fullmatch(r'[A-Za-z0-9]{20,40}', info['splitReply'])):
        raise RuntimeError('Invalid browser fixture')
    # The excluded request contains no session credential. It is sent to a
    # reserved IPv6 documentation address, without DNS, cookies or redirects.
    target = 'http://[2001:db8:44::42]:8080' + info['splitPath'] + step
    root = '/' + secrets.token_hex(16) + '/'
    events = []
    done = threading.Event()
    page = """<!doctype html><meta charset=utf-8><title>WeavePath USB</title>
<p>正在核对测试浏览器的 VPN 路由…</p><script>
async function report(s) {
  const r = await fetch(location.pathname+s, {cache:'no-store',credentials:'omit'});
  if (!r.ok) throw Error('local');
}
(async () => {
  await report("started");
  const ctrl = new AbortController();
  const timer = setTimeout(()=>ctrl.abort(), 6500);
  let state = "failed";
  try {
    const r = await fetch(%s, {cache:"no-store", credentials:"omit", redirect:"error",
      referrerPolicy:"no-referrer", signal:ctrl.signal});
    state = (r.ok && (await r.text())===%s) ? "received" : "other";
  } catch(e) { state = e.name==="AbortError" ? "timeout" : "failed"; }
  clearTimeout(timer);
  await report(state);
  document.querySelector("p").textContent="本轮测试已结束";
})();
</script>""" % (json.dumps(target), json.dumps(info['splitReply']))

    class Page(http.server.BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def do_GET(self):
            if self.headers.get('Host') != f'127.0.0.1:{port}' or not self.path.startswith(root):
                self.send_error(404)
                return
            event = self.path[len(root):]
            if event not in ('', 'started', 'received', 'other', 'timeout', 'failed'):
                self.send_error(404)
                return
            content = b'OK' if event else page.encode()
            self.send_response(200)
            self.send_header('Content-Type', 'text/html; charset=utf-8')
            self.send_header('Content-Length', str(len(content)))
            self.send_header('Cache-Control', 'no-store')
            self.send_header('Referrer-Policy', 'no-referrer')
            self.end_headers()
            self.wfile.write(content)
            if event:
                events.append(event)
                if event != 'started':
                    done.set()

    with http.server.ThreadingHTTPServer(('127.0.0.1', 0), Page) as server:
        port = server.server_port
        endpoint = f'tcp:{port}'
        if 'result:OK' not in device.run('rport', endpoint, endpoint):
            raise RuntimeError('Failed to connect a temporary browser test page')
        thread = threading.Thread(target=server.serve_forever, args=(.1,), daemon=True)
        thread.start()
        try:
            listeners = device.shell(f"netstat -an | grep ':{port} '")
            if f'127.0.0.1:{port} ' not in listeners or f'0.0.0.0:{port} ' in listeners:
                raise RuntimeError('Test page must only listen on the device loopback')
            url = f'http://127.0.0.1:{port}{root}'
            if 'start ability successfully' not in device.shell(
                    f"aa start -a MainAbility -b {BROWSER} -A ohos.want.action.viewData -U '{url}'"):
                raise RuntimeError('Unable to start the test browser')
            if not done.wait(18) or events[:1] != ['started']:
                raise RuntimeError(f'No independent browser confirmation for {step}, events={events}')
            time.sleep(1.0)
            seen = (directory / f'split-{step}-hit').exists()
            allowed = step != 'deny'
            if seen != allowed or events[1:] not in ([['received']] if allowed else [['timeout'], ['failed']]):
                raise RuntimeError(f'Browser policy failure: {step} server={seen}, events={events}')
            print(f'PASS {step} browser fetch={events[-1]}, subnet listener received={seen}', flush=True)
        finally:
            server.shutdown()
            thread.join(timeout=2)
            if 'success' not in device.run('fport', 'rm', endpoint, endpoint):
                raise RuntimeError('Could not remove temporary browser test forwarding rule')


def original_settings(device):
    result = []
    for name in ('network-options', 'app-policy'):
        raw = device.files(f'if test -f {name}; then sha256sum {name}; else echo absent; fi')
        if raw != 'absent' and not re.fullmatch(r'[a-f0-9]{64}\s+' + name, raw):
            raise RuntimeError('Cannot verify original settings')
        result.append(raw)
    return result


class Fixture:
    def __init__(self, wait_for, seconds=0, stress=0, outage=0, expiry=False):
        self.wait = wait_for
        self.seconds = seconds
        self.stress = stress
        self.outage = outage
        self.expiry = expiry
        self.timed = bool(seconds or outage or expiry)
        self.hap = OUT / ('usb-background.hap' if self.timed else 'usb-stress.hap' if stress else 'usb-live.hap')
        self.background = False

    def preflight(self, device, test_hap):
        if hashlib.sha256(test_hap.read_bytes()).hexdigest() != self.hap.with_suffix('.sha256').read_text().strip():
            raise RuntimeError('Build the matching signed fixture with tests/usb_build.py first')
        verify_fixture(test_hap, self.timed, bool(self.stress))
        if 'vpn-tun' in device.shell('ifconfig') or device.shell('pidof ' + APP + ':vpn').strip():
            raise RuntimeError('An existing VPN is active')
        for name in SETTINGS:
            if device.files(f'test ! -e {name} && echo OK') != 'OK':
                raise RuntimeError('Found previous temporary USB preferences')
        self.original = original_settings(device)

    def arm(self, device):
        # The test extension consumes this once. If USB is unplugged, stop
        # even if the host cannot send its usual end-of-test marker.
        if self.timed:
            seconds = 25 if self.expiry else self.seconds + self.outage + 600
            if device.files(f'printf {seconds} > usb-check-duration && echo OK') != 'OK':
                raise RuntimeError('Could not arm the automatic end of the background test')

    def cleanup(self, device):
        if device.files('rm -f ' + ' '.join(SETTINGS) + ' && echo OK') != 'OK':
            raise RuntimeError('Could not clear the temporary USB settings')
        if self.original != original_settings(device):
            raise RuntimeError('Original network settings changed')
        if 'vpn-tun' in device.shell('ifconfig'):
            raise RuntimeError('Unexpected VPN interface after USB test')
        print('PASS original network and application settings unchanged, no remaining TUN', flush=True)

    def run(self, device, directory, info):
        self.device = device
        self.start = device.snapshot()
        if (not self.start.get('USBAttach') or not (self.start.get('Accounts') or {}).get('Current') or
                not self.start.get('IPs') or not self.start.get('ExitSession')):
            raise RuntimeError('Missing initial USB test identity')
        if self.stress:
            device.check_cycles(self.stress)
        elif self.expiry:
            if not device.shell('pidof ' + APP + ':vpn').strip() or 'vpn-tun' not in device.shell('ifconfig'):
                raise RuntimeError('Expected an active test interface before timed shutdown')
            if device.files('test ! -e usb-check-duration && echo OK') != 'OK':
                raise RuntimeError('Did not consume the one-time deadline')
            self.background = True
            device.shell('uitest uiInput keyEvent Home')
            self.wait(lambda: self.application_state() == 'BACKGROUND', 'background before local expiry', 8)
            time.sleep(15)
            self.wait(lambda: not device.shell('pidof ' + APP + ':vpn').strip(), 'automatic expiry', 20)
            self.wait(lambda: 'vpn-tun' not in device.shell('ifconfig'), 'interface release on expiry', 8)
            print('PASS test extension and TUN exited without a host stop request', flush=True)
        elif self.seconds or self.outage:
            self.device.check_host(directory, lambda: self.check_recovery(directory))
        else:
            self.live(directory, info)

    def identity(self, s):
        if (not s.get('DeviceLab') or s.get('ExitSession') != self.start['ExitSession'] or
                (s.get('Accounts') or {}).get('Current') != self.start['Accounts'].get('Current') or
                s.get('IPs') != self.start['IPs'] or s.get('Offline')):
            raise RuntimeError('The connected USB identity or network changed')

    def kernel_route(self, expected):
        raw = self.device.shell('cat /proc/net/ipv6_route | grep vpn-tun')
        # A command error must not pass a negative assertion. IPv6 prefixes
        # in procfs are 32 hex digits, followed by the prefix length in hex.
        seen = False
        found = set()
        for line in raw.splitlines():
            fields = line.split()
            if (len(fields) < 3 or not fields[-1].startswith('vpn-tun') or
                    not re.fullmatch('[0-9a-f]{32}', fields[0]) or not re.fullmatch('[0-9a-f]{2}', fields[1])):
                continue
            seen = True
            if fields[0].startswith('20010db800440000'):
                found.add(fields[0] + '/' + fields[1])
        if not seen:
            raise RuntimeError('Missing kernel IPv6 routes')
        wanted = set() if not expected else {expected}
        return found == wanted

    def update(self, dns, routes, mode='all'):
        d = self.device
        before = d.snapshot()
        self.identity(before)
        prior_serial = (before.get('Action') or {}).get('Serial', 0)
        prev = before['USBAttach']
        expected = {'Mode': mode, 'Bundles': [] if mode == 'all' else [BROWSER]}
        for key, flag in [('dnsToggle', dns), ('routeToggle', routes)]:
            if d.view().get(key, {}).get('checked') != str(flag).lower():
                d.center(key, None)
                if d.view()[key]['checked'] != str(flag).lower():
                    d.click(None, key)
                    self.wait(lambda: d.view().get(key, {}).get('checked') == str(flag).lower(), key, 6)
        if before['AppPolicy'] != expected:
            d.click('编辑', 'appPolicyEdit')
            key, label = {'all': ('0', '全部'), 'include': ('1', '仅所选'), 'exclude': ('2', '排除所选')}[mode]
            d.click(label, 'appMode' + key)
            if 'switchApps' in d.view():
                d.click('清空并切换', 'switchApps')
            if mode != 'all':
                d.click('添加华为浏览器', 'addBrowser')
                self.wait(lambda: d.view().get('appItem0', {}).get('text') == BROWSER, 'selected browser', 5)
            d.click('保存分流设置', 'appPolicySave')
            if 'appPolicyError' in d.view():
                raise RuntimeError('Policy editor validation failed')
        d.click('应用网络设置', 'applyOptions')

        def applied():
            s = d.snapshot()
            self.identity(s)
            if ((s.get('Action') or {}).get('Serial', 0) > prior_serial and
                    s.get('Options') == {'AcceptDNS': dns, 'AcceptRoutes': routes} and
                    s.get('AppPolicy') == expected and s.get('Attached') and s.get('State') == 'Running' and
                    s.get('USBAttach', 0) > prev and bool(s.get('DNSActive')) == dns and
                    bool(s.get('MagicDNSEnabled')) == dns and
                    set(s.get('Subnets') or []) == (ROUTES if routes else set())):
                return s

        s = self.wait(applied, f'live changes dns={dns} routes={routes} mode={mode}', 18)
        route = '20010db8004400000000000000000000/40' if routes else ''
        if mode != 'all':
            route = '20010db8004400000000000000000042/80'
        self.wait(lambda: self.kernel_route(route), 'kernel route replacement', 8)
        self.wait(lambda: 'applyOptions' not in d.view() and d.view().get('ready'), 'UI ready after change', 10)
        print(f"PASS same session, VPN create #{s['USBAttach']} DNS={dns} routes={routes} mode={mode} kernel IPv6 OK",
              flush=True)

    def live(self, directory, info):
        d = self.device
        d.front('network')
        self.update(False, True)
        self.update(False, False)
        self.update(False, True)
        for step, mode in [('allow', 'include'), ('deny', 'exclude'), ('again', 'include')]:
            self.update(False, True, mode)
            browser_probe(d, directory, info, step)
            d.front('network')
            if step == 'deny':
                d.service_check(require_dns=False)
        if (directory / 'split-deny-hit').exists():
            raise RuntimeError('An excluded browser request reached the isolated subnet')
        self.update(True, True)
        if not d.browse(directory, info, 'dns', 'web.harmony.test'):
            raise RuntimeError('MagicDNS did not resume after policy and routing changes')
        d.front('network')
        self.identity(d.snapshot())
        print('PASS MagicDNS after live application policy changes, same account and addresses', flush=True)

    def application_state(self):
        # Parse only this UI process. No package list enters the report.
        processes = self.device.shell('aa dump -r').split('process name [')[1:]
        if not processes:
            return 'unknown'
        for part in processes:
            if part.startswith(APP + ']'):
                match = re.search(r'\bstate #(\w+)', part)
                return match[1] if match else 'unknown'
        return 'absent'

    def power(self):
        report = self.device.shell('hidumper -s PowerManagerService -a "-s"')
        match = re.search(r'Current State:\s+([A-Z_]+)', report)
        return match[1] if match else 'unknown'

    def stop_in_background(self, device):
        if self.expiry and not device.shell('pidof ' + APP + ':vpn').strip():
            return
        current = device.snapshot()
        if not current.get('DeviceLab') or current.get('ExitSession') != self.start['ExitSession']:
            raise RuntimeError('Cannot confirm the session to close')
        if device.files('touch usb-check-stop && echo OK') != 'OK':
            raise RuntimeError('Cannot ask the disposable VPN to stop')
        self.wait(lambda: not device.shell('pidof ' + APP + ':vpn').strip(), 'background VPN exit', 15)
        self.wait(lambda: 'vpn-tun' not in device.shell('ifconfig'), 'background interface cleanup', 8)
        print('PASS extension and TUN stopped without bringing the UI forward', flush=True)

    def check_recovery(self, directory):
        if self.seconds:
            self.observe(directory)
        if not self.outage:
            return
        d = self.device
        original = d.snapshot()
        self.identity(original)
        pid = d.shell('pidof ' + APP + ':vpn').strip()
        if not pid.isdecimal() or not (original.get('ExitHost') or {}).get('Active'):
            raise RuntimeError('No active VPN exit at start of outage check')

        def action(name, timeout):
            reply = directory / (name + '-sent')
            reply.unlink(missing_ok=True)
            (directory / name).touch()
            self.wait(reply.exists, name, timeout)

        start = time.monotonic()
        action('outage', 15)
        print('PASS interrupted both live loopback channels, new exit UDP probe timed out', flush=True)
        time.sleep(max(0, self.outage - (time.monotonic() - start)))
        if not d.lab_ready(True):
            raise RuntimeError('Cached routes were lost before the coordination server could reach the device')
        action('outage-end', 85)
        self.wait(lambda: d.lab_ready(False), 'pending subnet withdrawal over a new control connection', 65)
        self.wait(lambda: self.kernel_route(''), 'withdrawn kernel route', 12)
        resumed = time.monotonic() - start
        print(f'PASS two failed UDP checks during interruption, UDP and control change observed by t={resumed:.1f}s',
              flush=True)
        action('outage-routes', 15)
        self.wait(lambda: d.lab_ready(True), 'restored subnets', 35)
        self.wait(lambda: self.kernel_route('20010db8004400000000000000000000/40'), 'restored kernel route', 12)
        action('host-check', 50)
        current = d.snapshot()
        self.identity(current)
        if (not (current.get('ExitHost') or {}).get('Active') or current['USBAttach'] < original['USBAttach'] + 2 or
                pid != d.shell('pidof ' + APP + ':vpn').strip()):
            raise RuntimeError('Background VPN did not recover in the original process')
        if self.background and self.application_state() == 'FOREGROUND':
            raise RuntimeError('Recovery brought the app to the foreground')
        print('PASS same VPN process and session, subnets returned, TCP4+6 UDP4+6 DNS A+AAAA verified', flush=True)

    def observe(self, directory):
        d = self.device
        initial = d.snapshot()
        self.identity(initial)
        extension = d.shell('pidof ' + APP + ':vpn').strip()
        if not extension.isdecimal() or not d.view().get('ready') or self.application_state() != 'FOREGROUND':
            raise RuntimeError('Test session is no longer in the foreground')
        self.background = True
        d.shell('uitest uiInput keyEvent Home')
        self.wait(lambda: self.application_state() == 'BACKGROUND', 'background UI', 12)
        started = time.monotonic()
        # Include a long gap with no host commands and no synthetic user data.
        # Only the normal client/DERP keepalives run in that interval.
        times = {0, self.seconds}
        if self.seconds >= 180:
            times.update([60, 150])
        if self.seconds >= 540:
            times.update([330, 510])
        if self.seconds >= 1500:
            times.update([self.seconds // 2, self.seconds - 120])
        previous = initial
        off = 0
        for deadline in sorted(times):
            time.sleep(max(0, started + deadline - time.monotonic()))
            # Start traffic on the independent peer BEFORE polling hdc. A
            # command sent to the tablet must not wake it to enable the probe.
            reply = directory / 'host-check-sent'
            reply.unlink(missing_ok=True)
            begin = time.monotonic()
            (directory / 'host-check').touch()
            self.wait(reply.exists, 'fresh background TCP/UDP + PeerAPI DNS replies', 50)
            latency = time.monotonic() - begin
            state = self.application_state()
            screen = self.power()
            off += screen in ('INACTIVE', 'SLEEP', 'DOZE', 'STAND_BY', 'HIBERNATE', 'FREEZE')
            if state not in ('BACKGROUND', 'CACHED', 'absent'):
                raise RuntimeError('The application did not stay in the background')
            if d.shell('pidof ' + APP + ':vpn').strip() != extension:
                raise RuntimeError('The VPN extension was restarted')
            s = d.snapshot()
            self.identity(s)
            # The shell clock is truncated to whole seconds. Compare an
            # interval to the millisecond heartbeat and report its upper bound.
            earliest = int(d.shell('date +%s').strip()) * 1000 - s['Time']
            latest = earliest + 999
            if (not s.get('Attached') or s.get('State') != 'Running' or not s.get('MagicDNSEnabled') or
                    not (s.get('ExitHost') or {}).get('Active') or s['USBAttach'] != initial['USBAttach'] or
                    set(s.get('Subnets') or []) != ROUTES or s['SessionSeconds'] < previous['SessionSeconds'] or
                    latest < 0 or earliest >= 15000):
                raise RuntimeError(f'Stale or changed background VPN, heartbeat age in [{earliest},{latest}]ms')
            if not self.kernel_route('20010db8004400000000000000000000/40'):
                raise RuntimeError('IPv6 route lost while in background')
            previous = s
            elapsed = round(time.monotonic() - started)
            print(f'PASS background t={elapsed}s UI={state} power={screen} heartbeat<={latest}ms'
                  f' TCP4+6 UDP4+6 DNS A+AAAA verified in {latency:.1f}s', flush=True)
        print(f'PASS {self.seconds}s in one VPN process and session, {len(times)} peer checks, '
              f'{off} during display inactivity', flush=True)
