#!/usr/bin/env python3
"""Exercise the regular, installed development HAP's local Go and test TUN, without a login."""
import argparse
from pathlib import Path
import re
import runpy

lab = runpy.run_path(str(Path(__file__).resolve().parents[1] / 'verify-subnets.py'))
APP = lab['BUNDLE']
wait_for = lab['wait_for']
CHECKS = ('✓  路由计算通过', '✓  Tailscale 核心加载与节点密钥自检通过', '✓  本地文件描述符收发通过')
ECHO = re.compile(r'PASS tun_read=([1-9]\d*) tun_write=([1-9]\d*) udp_echo=16 protect=ok released')


def exercise(device):
    def idle():
        return not device.shell('pidof ' + APP + ':vpn').strip() and 'vpn-tun' not in device.shell('ifconfig')

    if not idle() or device.files('cat tun-state') != 'STOP':
        raise RuntimeError('Only run the local self-test after a manual disconnect')
    before = device.node_hash()
    page = device.front('settings')
    if ('managedBanner' in page or page.get('connect', {}).get('text') != '连接 Tailscale' or
            not idle() or device.files('cat tun-state') != 'STOP'):
        raise RuntimeError('Expected the regular idle development application')
    device.lab_pid = device.shell('pidof ' + APP).strip()
    if not device.lab_pid.isdecimal():
        raise RuntimeError('Expected one development app process')
    if page.get('localDiagnostic', {}).get('text') != '收起诊断':
        device.click('网络诊断', 'localDiagnostic')
    device.center('localRepeat', '再次验证 100 次')

    def count():
        view = device.view()
        matches = re.fullmatch(r'本次启动已通过 (\d+) 次', view.get('localRuns', {}).get('text', ''))
        return int(matches[1]) if matches and all(k in view for k in CHECKS) else 0

    first = count()
    if first < 100:
        raise RuntimeError('Expected successful Go, route and descriptor self-tests')
    device.click('再次验证 100 次', 'localRepeat')
    wait_for(lambda: count() == first + 100, '100 additional Go route calculations', 10)
    print('PASS production bridge in the debug app, WG engine, node encryption, fd exchange, 100 additional calls',
          flush=True)
    if not idle() or device.files('cat tun-state') != 'STOP':
        raise RuntimeError('Another VPN has started')
    device.click('启动 VPN 自测', 'vpnTest')
    request = device.files('cat tun-state')
    if not re.fullmatch('PROBE:[0-9a-f]{32}', request):
        raise RuntimeError('The regular application did not start the scoped self-test')
    name = 'tun-report.' + request[-32:]

    def result():
        if device.files('cat tun-state') != request:
            raise RuntimeError('The user changed the VPN request')
        value = device.files(f'if test -f {name}; then cat {name}; fi')
        if value.startswith('FAIL'):
            raise RuntimeError('Debug TUN test failed')
        return ECHO.fullmatch(value)

    try:
        reply = wait_for(result, 'VPN loopback', 45)
        wait_for(idle, 'test interface closure', 15)
        wait_for(lambda: 'localEcho' in device.view(), 'local UI confirmation', 10)
        print(f'PASS TUN read={reply[1]} write={reply[2]} udp_echo=16 protect=ok released', flush=True)
    finally:
        # Reset only this completed diagnostic. Never disconnect an active
        # tunnel, dismiss a system dialog or clear a newer request.
        if idle() and device.files('cat tun-state') == request:
            cmd = f'test "$(cat tun-state)" = "{request}" && printf STOP > tun-state && rm -f {name} {name}.tmp && echo OK'
            if device.files(cmd) != 'OK':
                raise RuntimeError('Failed to retire the test report')
    if device.node_hash() != before or device.files('cat tun-state') != 'STOP':
        raise RuntimeError('Regular node state changed during TUN self-test')
    print('PASS node unchanged, diagnostic report retired and application disconnected', flush=True)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('target')
    exercise(lab['Device'](parser.parse_args().target))
