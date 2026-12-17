#!/usr/bin/env python3
"""Check real browser traffic through a connected HarmonyOS VPN."""

import argparse
import http.server
import ipaddress
import json
import os
from pathlib import Path
import re
import secrets
import socket
import subprocess
import time

SPACES = (ipaddress.ip_network("100.64.0.0/10"), ipaddress.ip_network("fd7a:115c:a1e0::/48"))


def tail_ip(node, version):
    for value in node.get("TailscaleIPs", []):
        address = ipaddress.ip_address(value)
        if address.version == version and any(address in space for space in SPACES):
            return address
    raise SystemExit(f"No usable IPv{version} address found")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("target", help="hdc target ID")
    parser.add_argument("peer", type=ipaddress.ip_address, help="one Tailnet IP displayed on the pad")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--ipv6", action="store_true", help="use both nodes' IPv6 addresses")
    mode.add_argument("--magicdns", action="store_true", help="open the Mac's full MagicDNS name")
    mode.add_argument("--short", action="store_true", help="open the Mac's single-label MagicDNS name")
    args = parser.parse_args()
    sdk = Path(os.environ.get("DEVECO_SDK_HOME", "/Applications/DevEco-Studio.app/Contents/sdk"))
    hdc = sdk / "default/openharmony/toolchains/hdc"
    status = json.loads(subprocess.check_output(["tailscale", "status", "--json"], timeout=10))
    candidates = [p for p in status["Peer"].values() if str(args.peer) in p.get("TailscaleIPs", [])]
    if len(candidates) != 1:
        raise SystemExit("Expected one matching peer on the current tailnet")
    family = 6 if args.ipv6 else 4
    local = tail_ip(status, family)
    remote = tail_ip(candidates[0], family)
    host = f"[{local}]" if args.ipv6 else str(local)
    label = f"IPv{family}"
    if args.magicdns or args.short:
        name = status["Self"].get("DNSName", "").rstrip(".").lower()
        labels = name.split(".")
        if not status["CurrentTailnet"]["MagicDNSEnabled"] or len(labels) < 2 or len(name) > 253 or not all(
                re.fullmatch(r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?", part) for part in labels):
            raise SystemExit("Missing or invalid MagicDNS name")
        host = labels[0] if args.short else name
        label = "MagicDNS short name" if args.short else "MagicDNS FQDN"
    entry = "/" + secrets.token_hex(20)
    result = None
    ack = None

    class Server(http.server.HTTPServer):
        address_family = socket.AF_INET6 if args.ipv6 else socket.AF_INET

        def verify_request(self, request, addr):
            request.settimeout(2)
            return ipaddress.ip_address(addr[0]) == remote

        def handle_error(self, request, addr):
            # A browser can close a preconnected socket without requesting a page.
            pass

    class Check(http.server.BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass  # Do not log names, addresses or URLs.

        def do_GET(self):
            nonlocal ack, result
            if self.headers.get("Host", "").lower() != f"{host}:{self.server.server_port}":
                self.send_error(400)
                return
            if ack is not None and self.path == ack:
                self.send_response(204)
                self.end_headers()
                result = True
                return
            if self.path != entry:
                self.send_error(404)
                return
            if ack is None:
                ack = "/" + secrets.token_hex(20)
            payload = (
                '<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width">'
                '<title>WeavePath</title><style>body{background:#102d37;color:#63e5c5;'
                'padding:12%;font-family:sans-serif}</style><h1>WeavePath</h1>'
                f'<h2>已通过 {label} 收到对端页面</h2>'
                f'<img width="1" height="1" alt="" src="{ack}">'
            ).encode()
            self.send_response(200)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Cache-Control", "no-store")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

    with Server((str(local), 0), Check) as server:
        server.timeout = 1
        address = f"http://{host}:{server.server_port}{entry}"
        command = ("aa start -a MainAbility -b com.huawei.hmos.browser "
                   f"-A ohos.want.action.viewData -U '{address}'")
        start = subprocess.run([str(hdc), "-t", args.target, "shell", command],
                               capture_output=True, timeout=10)
        if start.returncode or b"start ability successfully" not in start.stdout:
            raise SystemExit("Unable to start Huawei Browser on the selected device")
        end = time.monotonic() + 20
        while result is None and time.monotonic() < end:
            server.handle_request()
        if result is None:
            raise SystemExit("No response-specific GET" if ack else "No browser GET from the expected peer")
    print(f"PASS {label} — browser GET and response-specific GET from the expected peer")


if __name__ == "__main__":
    main()
