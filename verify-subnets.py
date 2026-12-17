#!/usr/bin/env python3
"""Run a disposable, dual-stack subnet, DNS and exit test on one authorized device."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import sys
import tempfile
import time
import zipfile

ROOT = Path(__file__).resolve().parent
BUNDLE = "dev.tailnet.harmonyprobe"
LAB = ROOT / "probe/out/device-lab-signed.hap"
NORMAL = ROOT / "entry/build/default/outputs/default/entry-default-signed.hap"
RECEIPT = ROOT / "probe/out/device-lab-build.json"
ROUTES = {"198.51.100.0/24", "2001:db8:44::/64"}


def wait_for(check, description, timeout=35):
    end = time.monotonic() + timeout
    while True:
        result = check()
        if result:
            return result
        if time.monotonic() > end:
            raise RuntimeError(f"Timed out waiting for {description}")
        time.sleep(0.3)


def check_binaries(test_hap, regular_hap):
    for hap, lab in [(test_hap, True), (regular_hap, False)]:
        with zipfile.ZipFile(hap) as archive:
            app = json.loads(archive.read("module.json"))["app"]
            if app.get("bundleName") != BUNDLE or not app.get("debug"):
                raise RuntimeError("The USB lab only accepts the development bundle")
            data = archive.read("libs/arm64-v8a/libprobe.so")
            markers = (b"RunDeviceLab", b".exitFixture", b".fixtureDNS", b"203.0.113.79", b"2001:db8:55::79")
            if any((marker in data) != lab for marker in markers):
                raise RuntimeError(f"Unexpected lab mode in {hap.name}")


def build_receipt(port):
    check_binaries(LAB, NORMAL)
    with zipfile.ZipFile(LAB) as z:
        if f"http://127.0.0.1:{port}".encode() not in z.read("libs/arm64-v8a/libprobe.so"):
            raise RuntimeError("Loopback port does not match the test package")
    return dict(port=port, lab=hashlib.sha256(LAB.read_bytes()).hexdigest(),
                normal=hashlib.sha256(NORMAL.read_bytes()).hexdigest())


def prepare(port):
    try:
        subprocess.run(["./build.sh", "--device-lab", str(port)], cwd=ROOT, check=True)
    finally:
        subprocess.run(["./build.sh"], cwd=ROOT, check=True)
    RECEIPT.write_text(json.dumps(build_receipt(port)))
    print("PASS isolated and regular signed packages ready", flush=True)


class Device:
    def __init__(self, target):
        sdk = Path(os.environ.get("DEVECO_SDK_HOME", "/Applications/DevEco-Studio.app/Contents/sdk"))
        self.cmd = [str(sdk / "default/openharmony/toolchains/hdc"), "-t", target]
        self.path = "/data/local/tmp/tn-" + secrets.token_hex(10) + ".json"
        self.width = self.height = 0
        self.lab_pid = ''
        self.lab_reports = set()

    def run(self, *args):
        p = subprocess.run(self.cmd + list(args), stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                           text=True, timeout=45)
        if p.returncode != 0:
            raise RuntimeError("hdc command failed")
        return p.stdout

    def shell(self, cmd):
        return self.run("shell", cmd)

    def files(self, cmd):
        return self.run("shell", "-b", BUNDLE, "cd data/storage/el2/base/haps/entry/files && " + cmd).strip()

    def lab_dirs(self):
        # hdc can return a zero exit status for a failed remote command.
        # Never treat a failed initial listing as an empty baseline.
        names = self.files("ls -1 && echo __USB_LIST_COMPLETE__").splitlines()
        if not names or names[-1] != "__USB_LIST_COMPLETE__":
            raise RuntimeError("Cannot establish the temporary USB directory list")
        return {name for name in names[:-1] if re.fullmatch(r"usb-lab-[0-9]{1,10}", name)}

    def read_state(self):
        request = self.files('cat tun-state')
        tagged = re.fullmatch(r'(CONNECT|CHOOSE_LOGIN):([0-9a-f]{32})', request)
        if not tagged:
            return request
        path = 'tun-report.' + tagged[2]
        raw = self.files('if test -f ' + path + '; then cat ' + path + '; fi')
        if not raw.startswith('{') or self.files('cat tun-state') != request:
            return tagged[1]
        if self.lab_pid and json.loads(raw).get('DeviceLab') is True:
            self.lab_reports.add(path)
        return raw

    def clean_lab(self, before, idle):
        # An interrupted extension may have been killed before its deferred
        # cleanup ran. Never touch older runs or any ordinary profile path.
        if self.shell("pidof " + BUNDLE + ":vpn").strip():
            raise RuntimeError("VPN process survived regular package restore")
        if idle:
            current = self.files('cat tun-state')
            tagged = re.fullmatch(r'(CONNECT|CHOOSE_LOGIN):([0-9a-f]{32})', current)
            if tagged:
                report = 'tun-report.' + tagged[2]
                if report not in self.lab_reports:
                    state = self.read_state()
                    if not state.startswith('{') or json.loads(state).get('DeviceLab') is not True:
                        raise RuntimeError("Will not overwrite an unrecognized VPN request")
                    self.lab_reports.add(report)
                if self.files(f'test "$(cat tun-state)" = "{current}" && printf STOP > tun-state && cat tun-state') != 'STOP':
                    raise RuntimeError("Could not clear isolated status")
            elif current != 'STOP':
                raise RuntimeError("VPN state changed during the USB test")
            for name in self.lab_reports:
                if self.files(f'rm -f {name} {name}.tmp && echo OK') != 'OK':
                    raise RuntimeError('Could not clear disposable VPN status')
        for name in self.lab_dirs() - before:
            if self.files("rm -rf " + name + " && echo OK") != "OK":
                raise RuntimeError("Could not remove disposable node directory")

    def front(self, section=""):
        extra = " --ps weavePage " + section if section else ""
        if "start ability successfully" not in self.shell(f"aa start -a EntryAbility -b {BUNDLE}" + extra):
            raise RuntimeError("Unable to open WeavePath. Check that the device is unlocked.")
        time.sleep(1)
        return wait_for(lambda: self.view() or None, "WeavePath UI")

    def view(self):
        # Read only our controls. Never log a hierarchy, login URL or personal node details.
        if self.lab_pid and self.shell('pidof ' + BUNDLE).strip() != self.lab_pid:
            raise RuntimeError("The isolated UI process did not survive the test")
        raw = self.shell(f"uitest dumpLayout -b {BUNDLE} -p {self.path} >/dev/null && cat {self.path}; rm -f {self.path}")
        if not raw.startswith("{"):
            return {}
        result = {}

        def walk(node, owned=False):
            attrs = node["attributes"]
            owned = (attrs.get("bundleName") or (BUNDLE if owned else "")) == BUNDLE
            if owned:
                key = attrs.get("key") or attrs.get("id")
                title = attrs.get('text', '')
                if title in ('网络诊断', '收起诊断'):
                    result['localDiagnostic'] = attrs
                if title == '再次验证 100 次':
                    result['localRepeat'] = attrs
                if title.startswith('本次启动已通过 '):
                    result['localRuns'] = attrs
                if title.startswith('UDP 往返成功 · VPN 已释放'):
                    result['localEcho'] = attrs
                if title in ('✓  路由计算通过', '✓  Tailscale 核心加载与节点密钥自检通过', '✓  本地文件描述符收发通过'):
                    result[title] = True
                if key in ("connect", "connectingPhase", "dnsToggle", "routeToggle", "routeState", "subnets", "subnetBytes",
                           "dnsState", "applyOptions", "servicePanel", "serviceHost", "serviceCheck", "serviceResult",
                           "appPolicyEdit", "appPolicyLabel", "appMode0", "appMode1", "appMode2", "switchApps",
                           "appPolicySave", "appPolicyError", "addBrowser", "appItem0", "appSwitchTitle",
                           "sessionUsage", "pingSelected", "pingSample0", "vpnTest",
                           "exitPanel", "exitState", "exitSelect0", "exitStop", "exitLAN", "exitLANState", "exitError",
                           "exitPause", "exitResume", "exitForget", "pausedDetails",
                           "section0", "section1", "exitAuto", "peer0", "favorite", "ping", "pingResult", "stopPing",
                           "sharePanel", "shareState", "addRoute", "sharePrefix", "sharePrompt", "shareConfirm",
                           "withdrawRoute0", "routeApproval0", "routeApproval1", "actionError", "managedBanner",
                           "manageAccounts", "addAccount", "confirmAccount", "nextLogin", "loginIssue",
                           "localDetails", "incoming", "logout",
                           "compose", "draft", "prepareMessage", "receiver0", "sendFiles", "transferDone",
                           "previewOutgoing", "fileMessage", "inbox", "showMessage0", "inlineText",
                           "newFiles", "viewInbox", "showSend", "readFile0", "receivingFiles", "receiveProgress",
                           "removeFile0", "keepFile", "confirmDelete",
                           "hostStart", "hostConfirm", "hostCancel", "hostTraffic", "hostDNS", "hostStop") or (
                               self.lab_pid and key and key.startswith("switch-")):
                    result[key] = attrs
                if attrs.get("text") == "已连接 · VPN 已就绪":
                    result["ready"] = True
            for child in node.get("children", []):
                walk(child, owned)

        root = json.loads(raw)
        self.width, self.height = map(int, re.findall(r"\d+", root["attributes"]["bounds"])[-2:])
        walk(root)
        return result

    def scroll(self, up):
        x = self.width // 2
        start, end = int(self.height * .70), int(self.height * .38)
        if up:
            start, end = end, start
        self.shell(f"uitest uiInput swipe {x} {start} {x} {end} 1100")
        time.sleep(.3)

    def snapshot(self):
        raw = self.read_state()
        if not raw.startswith("{"):
            return {}
        s = json.loads(raw)
        if s.get("DeviceLab") is not True:
            return {}
        if s.get("Error") and s.get("State") == "Failed":
            raise RuntimeError("Isolated device backend failed")
        if s.get("Action", {}).get("Error"):
            raise RuntimeError("Isolated device action rejected")
        return s

    def node_hash(self):
        raw = self.run("shell", "-b", BUNDLE, "cd data/storage/el2/base/haps/entry/files && " +
                       "if test -f node/client.state; then sha256sum node/client.state; else echo empty; fi").strip()
        if raw == "empty":
            return ""
        match = re.fullmatch(r"([a-f0-9]{64})\s+node/client.state", raw)
        if not match:
            raise RuntimeError("Unable to verify encrypted node state")
        return match[1]

    def center(self, key, text):
        for i in range(8):
            ui = self.view()
            if not ui:
                if i == 0:
                    time.sleep(.5)
                    continue
                raise RuntimeError("Test application is no longer in front")
            btn = ui.get(key)
            if not btn:
                up = key in ("connect", "section0", "section1", "exitPanel", "exitStop", "exitLAN", "servicePanel",
                             "exitPause", "exitResume", "exitForget", "compose", "sendFiles", "transferDone",
                             "dnsToggle", "routeToggle", "localDetails", "peer0")
                self.scroll(up if i < 4 else not up)
                continue
            if (text is not None and btn.get("text") != text) or btn.get("enabled") != "true":
                raise RuntimeError(f"Unexpected state for {key}")
            a, b, c, d = map(int, re.findall(r"-?\d+", btn["bounds"]))
            x, y = (a + c) // 2, (b + d) // 2
            if 0 < x < self.width and self.height * .075 < y < self.height * .925 and a < c and b < d:
                return f"{x} {y}"
            self.scroll(y < self.height / 2)
        raise RuntimeError(f"{key} is off screen")

    def click(self, text, key="connect"):
        self.shell(f"uitest uiInput click {self.center(key, text)}")
        time.sleep(.6)

    def enter_lab(self, key, value):
        if key == 'draft':
            if not self.snapshot().get('DeviceLab') or not re.fullmatch(r'Weave[A-Z2-7]{26}', value):
                raise RuntimeError('Expected a fresh synthetic message')
        elif value not in ("198.51.100.42:8080", "203.0.113.0/24", "2001:db8:55::/64"):
            raise RuntimeError("Expected a documentation prefix")
        field = self.view().get(key, {}).get("text")
        if field not in ("", "域名或子网 IP:端口", "例如 192.168.1.0/24", "输入要发送给自己其他设备的内容"):
            raise RuntimeError("Expected an empty test field")
        point = self.center(key, field)
        self.shell(f"uitest uiInput inputText {point} {value}")
        time.sleep(.6)
        if self.view().get(key, {}).get("text") != value:
            raise RuntimeError("Unexpected test input")
        self.shell("uitest uiInput keyEvent Back")
        time.sleep(.5)
        # With an external keyboard there is no soft keyboard to dismiss.
        # Back can put the whole task in the background. Resume the same
        # page, then revalidate the input before pressing any controls.
        visible = self.view()
        if not visible:
            visible = self.front()
        if visible.get(key, {}).get("text") != value:
            raise RuntimeError("Isolated page was lost after keyboard dismissal")
        print("PASS test field", key, flush=True)

    def service_check(self, require_dns=True):
        # This action is restricted to the lab's placeholder subnet and port.
        s = self.snapshot()
        if (s.get('State') != 'Running' or not s.get('Attached') or set(s.get('Subnets') or []) != ROUTES or
                (require_dns and not s.get('MagicDNSEnabled'))):
            raise RuntimeError("Lab routes missing")
        self.click("测试服务路由", "servicePanel")
        self.enter_lab("serviceHost", "198.51.100.42:8080")
        self.click("开始测试", "serviceCheck")
        wait_for(lambda: "TCP 8080 已连接 · 匹配 198.51.100.0/24" in
                 self.view().get("serviceResult", {}).get("text", ""), "in-app TCP connection", 12)
        print("PASS ArkTS TCP handshake and subnet match", flush=True)
        self.click("收起服务测试", "servicePanel")

    def install(self, path, launch=True):
        if "install bundle successfully" not in self.run("install", "-r", str(path)):
            raise RuntimeError(f"Failed to install {path.name}")
        if launch:
            return self.front()

    def lab_ready(self, routed):
        state = self.snapshot()
        if state.get("State") != "Running" or not state.get("Attached") or not state.get("MagicDNSEnabled"):
            return False
        return set(state.get("Subnets") or []) == (ROUTES if routed else set())

    def check_drop(self, directory, info, before=None):
        outgoing = 'Weave' + info['token']
        reply = '织径回执 ' + info['token']

        def only_peer():
            state = self.snapshot()
            files = state.get('Files') or {}
            peers = state.get('Peers') or []
            if files.get('Automatic') or files.get('Inbox') or len(peers) > 1:
                raise RuntimeError('Unexpected files or nodes on the disposable network')
            if files.get('Enabled') and len(peers) == 1 and peers[0].get('CanSend') and peers[0].get('Online'):
                return peers[0]

        peer = wait_for(only_peer, 'one test receiver')
        self.front('files')
        self.click('文字或链接', 'compose')
        self.center('draft', None)
        self.enter_lab('draft', outgoing)
        self.click('预览并选择设备', 'prepareMessage')
        self.center('previewOutgoing', outgoing)
        self.click('选择', 'receiver0')
        current = only_peer()
        if not current or current['ID'] != peer['ID']:
            raise RuntimeError('Changed test receiver')
        self.click('发送给 ' + peer['Name'], 'sendFiles')

        def sent():
            view = self.snapshot().get('Files') or {}
            job = view.get('Job') or {}
            if job.get('Error') or view.get('Error'):
                raise RuntimeError('Synthetic Taildrop transfer failed')
            return job.get('Action') == 'send-file' and job.get('Finished') and job.get('Bytes') == len(outgoing)

        wait_for(sent, 'Taildrop upload')
        (directory / 'verify-drop').touch()
        wait_for(lambda: (directory / 'drop-received').exists(), 'peer byte validation')
        print('PASS ArkTS text to tsnet via PeerAPI, Android filename and exact bytes checked', flush=True)
        expected = {'Name': hashlib.md5(reply.encode(), usedforsecurity=False).hexdigest() + '.txt',
                    'Size': len(reply.encode())}
        wait_for(lambda: expected in (self.snapshot().get('Files', {}).get('Inbox') or []), 'device inbox')
        self.front('devices')
        wait_for(lambda: self.view().get('newFiles', {}).get('text') == '1 项新收件', 'Taildrop banner')
        self.click('查看收件箱', 'viewInbox')
        self.click('标为已读', 'readFile0')
        wait_for(lambda: self.snapshot().get('Files', {}).get('Unread') == [], 'unread cleared')
        if self.snapshot().get('Files', {}).get('Inbox') != [expected]:
            raise RuntimeError('Marking read modified received files')
        print('PASS unread banner and mark read with original retained', flush=True)
        self.click('预览文字或链接', 'showMessage0')
        wait_for(lambda: self.view().get('inlineText', {}).get('text') == reply, 'UTF-8 preview', 15)
        self.click('删除', 'removeFile0')
        self.click('取消', 'keepFile')
        if expected not in self.snapshot()['Files']['Inbox']:
            raise RuntimeError('Cancel removed a file')
        self.click('删除', 'removeFile0')
        self.click('确认删除', 'confirmDelete')
        wait_for(lambda: not self.snapshot()['Files']['Inbox'], 'remove confirmed test file', 15)
        print('PASS tsnet reply, UTF-8 preview, cancel and confirmed inbox removal', flush=True)
        if before is not None:
            self.check_binary_drop(directory, info, before)

    def check_binary_drop(self, directory, info, before):
        size = info['binarySize']
        name = 'WeaveUSB-' + info['token'] + '.bin'
        dirs = self.lab_dirs() - before
        if (len(dirs) != 1 or not re.fullmatch(r'WeaveUSB-[a-zA-Z0-9]{20,40}\.bin', name)
                or size != (2 << 20) + 37 or not re.fullmatch('[0-9a-f]{64}', info['binaryHash'])):
            raise RuntimeError('Unexpected binary transfer setup')
        base = dirs.pop()
        initial = self.snapshot()['ExitSession']

        def inbox():
            s = self.snapshot()
            files = s.get('Files') or {}
            if s.get('ExitSession') != initial or not files.get('Enabled') or files.get('Automatic'):
                raise RuntimeError('Test receiver or delivery preference changed')
            return files

        def progress(offset):
            f = inbox()
            if f.get('Inbox') or f.get('Unread') or f.get('Saved'):
                raise RuntimeError('Incomplete Taildrop file was published')
            return f.get('Receiving') == 1 and f.get('ReceivedBytes') == offset and f.get('ReceivingSize') == size

        def visible(label):
            v = self.view()
            return label in v.get('receivingFiles', {}).get('text', '') and 'receiveProgress' in v

        for action, offset, release in [('binary-start', 1 << 20, 'abort-body'),
                                        ('binary-retry', 3 << 19, 'finish-body')]:
            (directory / action).touch()
            wait_for(lambda: progress(offset), 'exact partial byte count', 24)
            label = f'{offset / 1048576:.1f} MiB / 2.0 MiB'
            wait_for(lambda: visible(label), 'inbox progress indicator', 12)
            print('PASS in-progress Taildrop', label, 'with no completed or unread file', flush=True)
            (directory / release).touch()
            wait_for((directory / (release + '-ok')).exists, 'sender interruption or completion', 25)
            wait_for(lambda: not inbox().get('Receiving'), 'transfer completion', 12)
            if action == 'binary-start':
                f = inbox()
                if any(f.get(k) for k in ('Unread', 'Inbox', 'Saved', 'ReceivingSize', 'ReceivedBytes')):
                    raise RuntimeError('Cancelled file or progress leaked into the inbox')
        expected = [{'Name': name, 'Size': size}]
        wait_for(lambda: inbox().get('Inbox') == expected and inbox().get('Unread') == [name], 'completed inbox', 20)
        # Never enumerate the user's normal files or read the received body
        # over USB. Hash only our generated name in this run's disposable node.
        def checksum():
            return self.files(f'find {base} -type f -name {name} -exec sha256sum {{}} \\;')
        digest = checksum().split()
        if len(digest) != 2 or digest[0] != info['binaryHash']:
            raise RuntimeError('Completed binary digest did not match the sender')
        self.click('删除', 'removeFile0')
        self.click('确认删除', 'confirmDelete')
        wait_for(lambda: not inbox().get('Inbox') and not inbox().get('Unread') and not checksum(),
                 'binary inbox deletion', 20)
        print(f'PASS interrupted send, retry, {size} bytes, SHA-256 and deletion', flush=True)

    def check_cycles(self, count=2):
        # The VPN process is allowed to exit. The UI process (and its native
        # observer) must survive transitions, GC, and permission reuse.
        for cycle in range(1, count + 1):
            last = self.snapshot()['ExitSession']
            prior = self.files('cat tun-state')
            self.front('devices')
            started = time.monotonic()
            process = self.shell('pidof ' + BUNDLE + ':vpn').strip()
            if not process:
                print('NOTE extension not addressed by pidof :vpn', flush=True)
            self.click('断开连接')
            wait_for(lambda: not self.shell('pidof ' + BUNDLE + ':vpn').strip(), 'VPN process exit', 12)
            observed = []

            def disconnected():
                ui = self.view()
                button = ui.get('connect', {})
                raw = self.read_state()
                state = json.loads(raw) if raw.startswith('{') else {}
                stage = state.get('State') if state.get('DeviceLab') else ('STOP' if raw == 'STOP' else 'other')
                caption = button.get('text', '')
                if caption not in ('连接 Tailscale', '断开连接', '取消连接', ''):
                    caption = 'other'
                enabled = button.get('enabled') == 'true'
                tun = 'vpn-tun' in self.shell('ifconfig')
                status = (stage, caption, enabled, tun, bool(ui.get('ready')))
                if not observed or status != observed[-1]:
                    observed.append(status)
                    print(f'Cycle {cycle} +{time.monotonic() - started:.1f}s snapshot, button, enabled, TUN, UI ready',
                          status, flush=True)
                return caption == '连接 Tailscale' and enabled and not tun and stage in ('Stopped', 'STOP')

            wait_for(disconnected, 'disconnected', 10)
            match = re.fullmatch(r'(CONNECT|CHOOSE_LOGIN):([0-9a-f]{32})', prior)
            if match:
                report = 'tun-report.' + match[2]
                if self.files(f'test ! -e {report} && test ! -e {report}.tmp && echo OK') != 'OK':
                    raise RuntimeError('Old VPN report survived a user disconnect')
            self.click('连接 Tailscale')
            wait_for(lambda: self.lab_ready(True) and self.snapshot()['ExitSession'] != last, 'fresh VPN session')
            wait_for(lambda: self.view().get('ready'), 'refreshed UI')
            print(f"PASS fresh isolated VPN session {cycle}/{count} in the same UI process", flush=True)

    def check_profiles(self):
        # Only the dedicated test binary creates DeviceLab snapshots. Do not
        # use a caller-supplied profile, account name, server or credential.
        def account(count, phase='Running'):
            s = self.snapshot()
            a = s.get('Accounts') or {}
            if a.get('Error'):
                raise RuntimeError("Isolated profile operation failed")
            if (s.get('State') != phase or len(a.get('Profiles') or []) != count or
                    not s.get('ExitSession') or (phase == 'Running' and not s.get('Attached'))):
                return None
            return s

        def before_action(expected, count):
            current = account(count)
            if not current or not expected or current['Accounts'].get('Current') != expected:
                raise RuntimeError("Isolated identity changed during test")

        def manager():
            v = self.front('devices')
            if 'manageAccounts' not in v:
                raise RuntimeError("Missing test profile controls")
            if v['manageAccounts']['text'] == '管理账号':
                self.click('管理账号', 'manageAccounts')

        a = wait_for(lambda: account(1), 'first isolated account')
        first = a['Accounts']['Current']
        self.front('devices')
        self.click('本机详情', 'localDetails')
        before_action(first, 1)
        self.click('已允许', 'incoming')
        wait_for(lambda: (self.snapshot().get('Local') or {}).get('ShieldsUp'), 'block incoming')
        print('PASS incoming connections blocked for the first isolated account', flush=True)
        manager()
        self.click('添加账号', 'addAccount')
        self.click('继续', 'nextLogin')
        before_action(first, 1)
        self.click('确认登录', 'nextLogin')
        b = wait_for(lambda: account(2), 'second isolated login')
        second = b['Accounts']['Current']
        if (first == second or b['IPs'] == a['IPs'] or b['ExitSession'] == a['ExitSession'] or
                b['Local']['ShieldsUp'] or b.get('ExitActive')):
            raise RuntimeError("Account settings not isolated")
        print("PASS second account has independent identity, addresses and incoming settings", flush=True)
        manager()
        self.click('切换', 'switch-' + first)
        before_action(second, 2)
        self.click('继续', 'confirmAccount')
        def switched():
            s = account(2)
            return s if s and s['Accounts']['Current'] == first else None
        back = wait_for(switched, 'return to first profile')
        if (back['IPs'] != a['IPs'] or back['ExitSession'] in (a['ExitSession'], b['ExitSession']) or
                not back['Local']['ShieldsUp']):
            raise RuntimeError("First account lost its identity or preferences")
        print("PASS original test profile restored its own addresses and preferences", flush=True)
        manager()
        before_action(first, 2)
        self.click('退出当前账号', 'logout')
        before_action(first, 2)
        self.click('确认退出', 'confirmAccount')
        out = wait_for(lambda: account(1, 'SignedOut'), 'logout')
        if (out['Accounts']['Current'] or out.get('IPs') or out.get('Peers') or out.get('Attached') or
                out['Accounts']['Profiles'][0]['ID'] != second):
            raise RuntimeError("Stale account data after logout")
        self.click('切换', 'switch-' + second)
        returned = wait_for(lambda: account(1), 'login as second account')
        if returned['Accounts']['Current'] != second or returned['IPs'] != b['IPs']:
            raise RuntimeError("Wrong profile after logout")
        print("PASS logout detached TUN, cleared peers, retained and resumed second isolated profile", flush=True)

    def browse(self, directory, session, label, host):
        url = f"http://{host}:8080/{session['token']}/{label}"
        command = ("aa start -a MainAbility -b com.huawei.hmos.browser "
                   f"-A ohos.want.action.viewData -U '{url}'")
        if "start ability successfully" not in self.shell(command):
            raise RuntimeError("Unable to open Huawei Browser")
        try:
            wait_for((directory / (label + "-ack")).exists, f"{label} browser response acknowledgement", 20)
        except RuntimeError:
            progress = [stage for stage in ("start", "sent") if (directory / (label + "-" + stage)).exists()]
            print(label, "server events", progress, self.front().get("subnetBytes", {}).get("text", ""), flush=True)
            return False
        print(f"PASS {label} HTTP GET and response-specific GET", flush=True)
        return True

    def exit_ready(self, status, lan=None):
        v = self.view()
        if v.get("connect", {}).get("text") == "连接 Tailscale" or "exitError" in v:
            raise RuntimeError("Exit request failed or device lab disconnected")
        if not self.snapshot().get("Attached") or v.get("exitState", {}).get("text") != status:
            return False
        if lan is None:
            return True
        return v.get("exitLAN", {}).get("checked") == str(lan).lower() and (
            v.get("exitLANState", {}).get("text") == ("直连当前网络中的设备" if lan else "局域网流量也通过出口"))

    def check_peer(self):
        if not self.lab_ready(True):
            raise RuntimeError("Isolated backend required")
        self.click("设备", "section0")
        screen = self.view()
        if "connect" in screen and "localDetails" in screen:
            def midpoint(key):
                a, b, c, d = map(int, re.findall(r"-?\d+", screen[key]["bounds"]))
                return (a + c) // 2, (b + d) // 2
            left, right = midpoint("connect"), midpoint("localDetails")
            kind = "two columns" if right[0] - left[0] > self.width // 4 else "single column"
            print(f"INFO {self.width}x{self.height}, {kind}, connect {left}, details {right}", flush=True)
        self.click(None, 'localDetails')
        wait_for(lambda: re.search(r'本次连接.*分钟\s+本机流量\s+↑ .+↓ .+',
                                   self.view().get('sessionUsage', {}).get('text', '')), 'session traffic and duration', 10)
        self.click('收起', 'localDetails')
        print('PASS local device shows current duration and traffic', flush=True)
        self.click(None, "peer0")
        for enabled in (True, False):
            last = (self.snapshot().get("Action") or {}).get("Serial", 0)
            self.click("收藏" if enabled else "取消收藏", "favorite")
            def acknowledged():
                state = self.snapshot()
                peers = state.get("Peers") or []
                return ((state.get("Action") or {}).get("Serial", 0) > last and len(peers) == 1 and
                        bool(peers[0].get("Favorite")) == enabled)
            wait_for(acknowledged, "favorite core acknowledgement", 9)
            wait_for(lambda: self.view().get("favorite", {}).get("text") == ("取消收藏" if enabled else "收藏"),
                     "favorite UI", 9)
            print("PASS favorite", "saved" if enabled else "removed", flush=True)
        self.click("Ping", "ping")
        wait_for(lambda: any(x >= 0 for x in (self.snapshot().get("Ping") or {}).get("Times") or []),
                 "discovery pong", 25)
        wait_for(lambda: "ms" in self.view().get("pingResult", {}).get("text", ""), "ping measurement")
        self.click(None, 'pingSample0')
        wait_for(lambda: '第 1 次' in self.view().get('pingSelected', {}).get('text', ''), 'selected Ping sample', 8)
        first = self.snapshot()['Ping']['Times'][0]
        caption = self.view()['pingSelected']['text']
        if first < 0:
            if '超时' not in caption:
                raise RuntimeError('Missing Ping timeout')
        elif 'DERP 中继' not in caption or 'ms' not in caption:
            raise RuntimeError('Wrong direct vs relay path or missing peer measurement')
        print('PASS selected chart sample matches the isolated discovery result', flush=True)
        self.click("网络", "section1")
        print("PASS favorite toggle and discovery Ping over loopback DERP", flush=True)

    def check_exit(self, directory, info):
        normal = "未使用 · 保留默认网络"
        active = "使用中 · lab-router"
        wait_for(lambda: self.exit_ready(normal), "approved, unselected lab exit")
        self.click("管理", "exitPanel")
        self.click("自动选择出口", "exitAuto")
        wait_for(lambda: self.exit_ready("自动选择 · lab-router", False), "automatic exit")
        if not self.snapshot().get("Exit", {}).get("Auto"):
            raise RuntimeError("Core did not select the automatic exit")
        self.check_pause("自动选择", "自动选择 · lab-router", True, False)
        self.click("固定使用", "exitSelect0")
        wait_for(lambda: self.exit_ready(active, False), "selected lab exit")
        print("PASS automatic selection and pinning of eligible lab exit", flush=True)
        if "hostStart" in self.view():
            raise RuntimeError("Both exit roles can be selected at the same time")
        if not self.lab_ready(True):
            raise RuntimeError("DNS or subnet routes changed after selecting exit")
        print("PASS manual exit selection with both subnets and MagicDNS", flush=True)
        # Neither address belongs to a published subnet. Only a default route
        # to the test peer can reach these isolated services.
        v4 = self.browse(directory, info, "exit4", "203.0.113.42")
        v6 = self.browse(directory, info, "exit6", "[2001:db8:55::42]")
        self.front()
        for action, subnets in [("exit-only", False), ("all-routes", True)]:
            (directory / action).touch()
            wait_for(lambda: self.lab_ready(subnets), action)
            if not self.exit_ready(active, False):
                raise RuntimeError("Subnet change interrupted selected exit")
            print(f"PASS {action} with exit selected", flush=True)
        self.click("", "exitLAN")
        wait_for(lambda: self.exit_ready(active, True), "LAN access enabled")
        self.check_pause("lab-router", active, False, True)
        dns = self.browse(directory, info, "exitdns", info["exitDNS"])
        answered = (directory / "peer-dns-answered").exists()
        print(("PASS" if answered else "FAIL") + " exit PeerAPI DNS query for unique external test name", flush=True)
        self.front()
        self.click("", "exitLAN")
        wait_for(lambda: self.exit_ready(active, False), "LAN access disabled")
        print("PASS LAN toggle on and off", flush=True)
        for action, expected in [("exit-off", "出口不可用 · 已保留出口路由"), ("exit-on", active)]:
            (directory / action).touch()
            wait_for(lambda: self.exit_ready(expected, False), action)
            print(f"PASS {action} without clearing selected exit", flush=True)
        self.click("停止使用出口节点", "exitStop")
        wait_for(lambda: self.exit_ready(normal), "split tunnel restored")
        wait_for(lambda: self.lab_ready(True), "original subnets and DNS")
        print("PASS manual exit removal", flush=True)
        if not (v4 and v6 and dns and answered):
            raise RuntimeError("Some exit HTTP exchanges did not complete")

    def check_pause(self, caption, active, automatic, lan):
        self.click("暂停使用出口", "exitPause")
        wait_for(lambda: self.exit_ready("已暂停 · " + caption), "paused " + caption)
        s = self.snapshot()
        e = s.get("Exit", {})
        p = e.get("Paused") or {}
        if (e.get("ID") or s.get("ExitActive") or not p.get("Available") or
                p.get("Auto") != automatic or p.get("AllowLAN") != lan or not self.lab_ready(True)):
            raise RuntimeError("Pause did not restore split tunnel with prior selection")
        self.click("恢复使用", "exitResume")
        wait_for(lambda: self.exit_ready(active, lan), "restored " + caption)
        s = self.snapshot()
        if not s.get("ExitActive") or s.get("Exit", {}).get("Paused"):
            raise RuntimeError("Previous exit role not restored")
        print(f"PASS pause, retain DNS + subnets, restore auto={automatic} LAN={lan}", flush=True)

    def check_host(self, directory, background=None):
        self.front("exit")
        def action(name):
            (directory / name).touch()
            wait_for((directory / (name + "-sent")).exists, name, 50)

        normal = "未使用 · 暂无获批节点"
        pending = "本机已发布 · 等待批准"
        active = "本机出口已启用"
        action("host-prepare")
        wait_for(lambda: self.exit_ready(normal), "unselected split tunnel")
        self.click("发布本机为出口节点", "hostStart")
        self.click("取消", "hostCancel")
        wait_for(lambda: self.exit_ready(normal), "cancelled publication")
        self.click("发布本机为出口节点", "hostStart")
        before = self.snapshot().get("ExitSerial", 0)
        self.click("确认发布", "hostConfirm")
        def published():
            state = self.snapshot()
            if state.get("ExitError"):
                raise RuntimeError("Isolated exit command rejected: " + state["ExitError"])
            return (state.get("ExitHost") or {}).get("Advertising") and state.get("ExitSerial", 0) > before
        try:
            wait_for(published, "native publication", 8)
        except RuntimeError:
            visible = self.view()
            print("Exit host controls", sorted(visible.keys()),
                  "acknowledged", self.snapshot().get("ExitSerial", 0) > before,
                  "confirm bounds", visible.get("hostConfirm", {}).get("bounds"), flush=True)
            raise
        print("PASS native exit advertisement", flush=True)
        wait_for(lambda: self.exit_ready(pending), "pending exit host approval")
        if "hostTraffic" in self.view():
            raise RuntimeError("Host forwarded before approval")
        print("PASS host opt-in, cancellation and waiting for approval", flush=True)
        action("host-approve")
        wait_for(lambda: self.exit_ready(active), "active dual-stack exit host")
        if not self.lab_ready(True):
            raise RuntimeError("Hosting changed split-tunnel DNS or subnet routes")
        action("host-probe")
        print("PASS independent peer selected the device, TCP + UDP over IPv4 and IPv6, PeerAPI DNS A + AAAA", flush=True)
        def traffic():
            v = self.view()
            label = v.get("hostTraffic", {}).get("text", "")
            return label if re.search(r"↑ [1-9].*↓ [1-9]", label) and "当前网络的解析服务" in v.get("hostDNS", {}).get("text", "") else ""
        print("PASS", wait_for(traffic, "exit traffic and DNS status", 15), flush=True)
        if background:
            background()
            return
        action("host-revoke")
        wait_for(lambda: self.exit_ready(pending), "revoked exit host")
        action("host-paused")
        print("PASS revoking approval blocked a previously active TCP flow", flush=True)
        action("host-reapprove")
        wait_for(lambda: self.exit_ready(active), "reapproved exit host")
        action("host-resume")
        self.click("停止发布本机出口", "hostStop")
        wait_for(lambda: self.exit_ready(normal), "local exit host disabled")
        action("host-stopped")
        wait_for(lambda: self.lab_ready(True), "split DNS and subnet routes after hosting")
        print("PASS reapproval, local withdrawal, TCP cutoff and unchanged MagicDNS + subnets", flush=True)


    def check_published_subnets(self, directory):
        def action(name):
            (directory / name).touch()
            wait_for((directory / (name + "-sent")).exists, name, 45)

        def routes():
            return (self.snapshot().get("SubnetHost") or {}).get("Routes") or []

        def active():
            return {r["Prefix"] for r in routes() if r.get("Approved") and r.get("Active")}

        v4, v6 = "203.0.113.0/24", "2001:db8:55::/64"
        if not self.lab_ready(True) or routes():
            raise RuntimeError("Expected a fresh isolated subnet publisher")
        self.click("管理", "sharePanel")
        for count, prefix in enumerate((v4, v6), 1):
            self.click("添加网段", "addRoute")
            self.enter_lab("sharePrefix", prefix)
            self.click("下一步", "shareConfirm")
            if prefix not in self.view().get("sharePrompt", {}).get("text", ""):
                raise RuntimeError("Wrong test subnet")
            self.click("确认发布", "shareConfirm")
            wait_for(lambda: len(routes()) == count, "subnet registered")
        if active() or {r["Prefix"] for r in routes()} != {v4, v6}:
            raise RuntimeError("Unapproved or unexpected subnet")
        action("subnet-approve")
        wait_for(lambda: active() == {v4, v6}, "both subnets approved")
        action("subnet-probe")
        print("PASS device-published subnets, IPv4 and IPv6 TCP/UDP from an independent peer", flush=True)
        action("subnet-revoke")
        wait_for(lambda: active() == {v6}, "IPv4 revocation")
        action("subnet-check")
        for count in (1, 0):
            self.click("停止发布", "withdrawRoute0")
            if not any(p in self.view().get("sharePrompt", {}).get("text", "") for p in (v4, v6)):
                raise RuntimeError("Unexpected withdrawal prompt")
            self.click("确认停止", "shareConfirm")
            wait_for(lambda: len(routes()) == count, "local subnet withdrawal")
        action("subnet-stopped")
        print("PASS IPv4 flow closed on revocation, IPv6 continued then stopped on withdrawal", flush=True)


def exercise(device, directory, lab_port, publish_only=False, profiles_only=False, drop_only=False, fixture=None,
             cycles=0):
    # Keep immutable copies available for cleanup even during another build.
    test_hap, regular_hap = directory / LAB.name, directory / NORMAL.name
    shutil.copyfile(fixture.hap if fixture else LAB, test_hap)
    shutil.copyfile(NORMAL, regular_hap)
    check_binaries(test_hap, regular_hap)
    info = json.loads((directory / "ready").read_text())
    if not re.fullmatch("[A-Za-z0-9]+", info["token"]):
        raise RuntimeError("Invalid session")
    if not drop_only and not re.fullmatch(r"via-[a-z0-9]{20,40}\.example\.test", info["exitDNS"]):
        raise RuntimeError("Invalid isolated DNS test name")
    prior = device.front("network")
    if "managedBanner" in prior:
        raise RuntimeError("Only unmanaged test devices are supported")
    if any(prior.get(k, {}).get("checked") != "true" for k in ("dnsToggle", "routeToggle")) or "applyOptions" in prior:
        raise RuntimeError("This test requires both options enabled and no unapplied settings")
    connected = prior.get("ready", False)
    if not connected and prior["connect"]["text"] != "连接 Tailscale":
        raise RuntimeError("Wait for the current VPN transition to finish")
    digest = device.node_hash() if not connected else None
    before = device.lab_dirs()
    idle = not connected and device.files("cat tun-state") == "STOP"
    if (profiles_only or drop_only or fixture or cycles) and not idle:
        raise RuntimeError("Start this isolated test only when fully disconnected")
    if fixture:
        fixture.preflight(device, test_hap)
    ports = []
    replaced = False
    try:
        for key in ("control", "derp"):
            port = int(info[key])
            local = lab_port if key == "control" else port
            if fixture and fixture.outage:
                port = int(info[key + "Relay"])
            if not (1024 <= local <= 65535 and 1024 <= port <= 65535):
                raise RuntimeError("Invalid lab ports")
            rule, remote = f"tcp:{local}", f"tcp:{port}"
            if "result:OK" not in device.run("rport", rule, remote):
                raise RuntimeError("Unable to start temporary loopback forwarding")
            ports.append((rule, remote))
            listening = device.shell(f"netstat -an | grep ':{local} '")
            if f"127.0.0.1:{local} " not in listening or f"0.0.0.0:{local} " in listening:
                raise RuntimeError("Unexpected device listener")
        if connected:
            device.click("断开连接")
        replaced = True
        device.install(test_hap)
        device.lab_pid = device.shell('pidof ' + BUNDLE).strip()
        if not device.lab_pid.isdecimal():
            raise RuntimeError("Expected one foreground test process")
        if fixture:
            fixture.arm(device)
        device.click("连接 Tailscale")
        wait_for(lambda: device.lab_ready(True), "device lab VPN")
        print("PASS disposable HUKS key and device attached to the isolated tailnet with both prefixes", flush=True)
        if fixture:
            fixture.run(device, directory, info)
            return
        if cycles:
            device.check_cycles(cycles)
            return
        if drop_only:
            device.check_drop(directory, info, before)
            return
        if profiles_only:
            device.check_profiles()
            return
        if publish_only:
            wait_for(lambda: device.view().get('ready'), 'ready UI')
        else:
            device.check_peer()
            device.service_check()
            v4 = device.browse(directory, info, "v4", "198.51.100.42")
            v6 = device.browse(directory, info, "v6", "[2001:db8:44::42]")
            device.front()
            if v4 and v6:
                def traffic():
                    label = device.view().get("subnetBytes", {}).get("text", "")
                    return label if re.search(r"↑ [1-9].*↓ [1-9]", label) else ""
                print("PASS", wait_for(traffic, "subnet traffic counters", 12), flush=True)
            for action, routed in [("withdraw", False), ("restore", True)]:
                (directory / action).touch()
                wait_for(lambda: device.lab_ready(routed), f"route {action}")
                print(f"PASS route {action} while VPN is running", flush=True)
            dns = device.browse(directory, info, "dns", "web.harmony.test")
            if not (v4 and v6 and dns):
                raise RuntimeError("Some subnet HTTP exchanges did not complete")
            device.front()
            device.check_exit(directory, info)
        device.check_host(directory)
        device.check_published_subnets(directory)
        device.check_cycles()
    finally:
        try:
            if replaced:
                try:
                    if fixture and fixture.background:
                        fixture.stop_in_background(device)
                    elif device.front("devices").get("connect", {}).get("text") == "断开连接":
                        device.click("断开连接")
                        wait_for(lambda: not device.shell("pidof " + BUNDLE + ":vpn").strip(), "extension exit", 6)
                except (RuntimeError, subprocess.SubprocessError) as err:
                    print("Closing isolated VPN during package restore", type(err).__name__,
                          str(err) if isinstance(err, RuntimeError) else "", flush=True)
                finally:
                    device.lab_pid = ''
                    device.install(regular_hap, launch=False)
                    print("Restored the regular signed build", flush=True)
                    device.clean_lab(before, idle)
                    if fixture:
                        fixture.cleanup(device)
                if digest is not None:
                    if device.node_hash() != digest:
                        raise RuntimeError("Original encrypted node file changed")
                    print("PASS original encrypted node file unchanged", flush=True)
                if connected:
                    device.front()
                    device.click("连接 Tailscale")
                    wait_for(lambda: device.view().get("ready"), "regular VPN reconnection")
                    print("PASS regular VPN reconnected", flush=True)
        finally:
            uncleared = []
            for rule, remote in reversed(ports):
                try:
                    if "success" not in device.run("fport", "rm", rule, remote):
                        uncleared.append(rule)
                except (OSError, RuntimeError, subprocess.SubprocessError):
                    uncleared.append(rule)
            if uncleared:
                raise RuntimeError("Check temporary forwarding rules " + str(uncleared))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("target", nargs="?", help="unlocked hdc target with VPN permission and both options enabled")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--prepare", action="store_true", help="build and check the two signed packages without a device")
    mode.add_argument("--prepared", action="store_true", help="use the two previously checked packages unchanged")
    scope = parser.add_mutually_exclusive_group()
    scope.add_argument("--publish-only", action="store_true",
                       help="test exit/subnet publication and reconnects without opening a browser")
    scope.add_argument("--profiles-only", action="store_true",
                       help="check changing and logging out of two disposable lab identities")
    scope.add_argument("--drop-only", action="store_true",
                       help="check messages and an interrupted binary transfer with a local tsnet PeerAPI")
    scope.add_argument("--cycles", type=int, choices=range(1, 31), metavar='1..30',
                       help="disconnect and reconnect an isolated VPN in one foreground process")
    scope.add_argument("--live-only", action="store_true", help="check live DNS, route and browser policy changes")
    scope.add_argument("--background-seconds", type=int, metavar="60..43200",
                       help="observe a test exit in the background without waking the display")
    scope.add_argument("--stress", type=int, choices=range(1, 31), metavar="1..30",
                       help="test reconnects while publishing state at high frequency")
    scope.add_argument("--expiry-only", action="store_true",
                       help="verify the background test VPN expires without a host shutdown request")
    parser.add_argument("--outage-seconds", type=int, metavar="15..180",
                        help="cut the test control and DERP channels, optionally after a background check")
    args = parser.parse_args()
    if args.prepare:
        prepare(49152 + secrets.randbelow(16000))
        return
    if not args.target:
        parser.error("an explicit hdc target is required")
    fixture = None
    seconds = args.background_seconds
    if args.outage_seconds is not None:
        if not 15 <= args.outage_seconds <= 180:
            parser.error("interruption duration must be 15..180 seconds")
        if any((args.live_only, args.stress, args.publish_only, args.profiles_only, args.drop_only, args.cycles,
                args.expiry_only)):
            parser.error("outage checks can be combined only with --background-seconds")
    if seconds is not None and not 60 <= seconds <= 43200:
        parser.error("background duration must be 60..43200 seconds")
    if args.live_only or seconds or args.stress or args.outage_seconds or args.expiry_only:
        if not args.prepared:
            parser.error("run --prepare and tests/usb_build.py [--background|--stress] first, then use --prepared")
        sys.path.insert(0, str(ROOT / 'tests'))
        from usb_live import Fixture
        fixture = Fixture(wait_for, seconds or 0, args.stress or 0, args.outage_seconds or 0, args.expiry_only)
    if args.prepared:
        checked = json.loads(RECEIPT.read_text())
        port = int(checked["port"])
        if not 1024 <= port <= 65535 or build_receipt(port) != checked:
            raise RuntimeError("Rebuild the USB lab packages first")
    device = Device(args.target)
    device.front()  # Fail early when the device is locked or the app is not present.
    with tempfile.TemporaryDirectory() as temp:
        directory = Path(temp)
        env = dict(os.environ, GOTOOLCHAIN="go1.27.5", WEAVEPATH_TEST_DIR=temp)
        env['WEAVEPATH_TEST_SOAK'] = str(seconds or '')
        env['WEAVEPATH_TEST_OUTAGE'] = '1' if args.outage_seconds else ''
        subprocess.run(["python3", "-B", "ohos/dns_overlay.py"], cwd=ROOT / "probe", env=env, check=True)
        scenario = "^TestUSBDeviceDrop$" if args.drop_only else "^TestUSBDeviceLab$"
        server = subprocess.Popen(["go", "test", "-count=1", f"-timeout={960 + (seconds or 0)}s", "-tags=harmony_dns",
                                   "-overlay=out/dns-overlay.json", "-run", scenario, "./mobile"],
                                  cwd=ROOT / "probe", env=env)
        try:
            wait_for(lambda: (directory / "ready").exists() or server.poll() is not None, "local lab", 90)
            if server.poll() is not None:
                raise RuntimeError("Lab server exited before setup")
            if not args.prepared:
                port = json.loads((directory / "ready").read_text())["control"]
                prepare(port)
            exercise(device, directory, port, args.publish_only, args.profiles_only, args.drop_only, fixture, args.cycles)
        finally:
            (directory / "stop").touch()
            if server.wait(timeout=30) != 0:
                raise RuntimeError("Local lab server failed")


if __name__ == "__main__":
    main()
