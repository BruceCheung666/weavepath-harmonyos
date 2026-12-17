"""Prepare a manual distribution CSR on macOS. Never replace an existing key."""
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import string
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
BUNDLE = json.loads((ROOT / 'AppScope/app.json5').read_text())['app']['bundleName']
ALIAS = 'weavepath-release'
SERVICE = BUNDLE + '.release'
KEYS = Path.home() / 'Library/Application Support/WeavePath/Signing' / BUNDLE
SECURITY = '/usr/bin/security'


def tool(args, data=None):
    # Never forward keytool input or security's interactive transcript to a log.
    result = subprocess.run(args, input=data, capture_output=True)
    if result.returncode:
        raise SystemExit(f'{args[0]} {args[1]} failed ({result.returncode}). No keys were replaced.')
    return result.stdout


def keytool(command, directory, password, *args):
    return tool(['keytool', command, '-alias', ALIAS, '-storetype', 'PKCS12',
                 '-keystore', directory / 'distribution.p12', '-storepass:file', '/dev/stdin',
                 *args], password + b'\n')


def verify(directory, password):
    csr = directory / 'distribution.csr'
    cert = keytool('-exportcert', directory, password, '-rfc')
    key = tool(['openssl', 'x509', '-noout', '-pubkey'], cert)
    # OpenSSL 4 prints the verification result on stdout, LibreSSL on stderr.
    req = subprocess.run(['openssl', 'req', '-verify', '-noout', '-in', csr], capture_output=True)
    public_key = tool(['openssl', 'req', '-noout', '-pubkey', '-in', csr])
    if req.returncode or b'verify ok' not in (req.stderr + req.stdout).lower() or public_key != key:
        raise SystemExit('CSR signature or public key does not match the private keystore.')


def prepare():
    if sys.platform != 'darwin' or not re.fullmatch(r'[A-Za-z][A-Za-z0-9_]*(?:\.[A-Za-z0-9_]+)+', BUNDLE):
        raise SystemExit('Use macOS Keychain and a valid bundle name, or generate the CSR in DevEco.')
    os.umask(0o077)
    lookup = [SECURITY, 'find-generic-password', '-a', ALIAS, '-s', SERVICE]
    existing = subprocess.run(lookup, capture_output=True).returncode
    if existing == 44 and not KEYS.exists():
        KEYS.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=KEYS.parent) as temp:
            private = Path(temp)
            chars = string.ascii_letters + string.digits
            password = ('W9!' + ''.join(secrets.choice(chars) for _ in range(24)) + 'x').encode()
            keytool('-genkeypair', private, password, '-keyalg', 'EC', '-groupname', 'secp256r1',
                    '-sigalg', 'SHA256withECDSA', '-validity', '9125', '-dname', 'CN=WeavePath,O=cld.pub')
            csr = keytool('-certreq', private, password, '-sigalg', 'SHA256withECDSA', '-rfc')
            (private / 'distribution.csr').write_bytes(csr.replace(b'NEW CERTIFICATE REQUEST', b'CERTIFICATE REQUEST'))
            verify(private, password)
            # Pass the secret over a pipe, never argv, shell history or the project.
            # Do not use -U (replace) or -A (allow all applications).
            command = f'add-generic-password -s {SERVICE} -a {ALIAS} -w '.encode()
            tool([SECURITY, '-i'], command + password + b'\n')
            if tool(lookup + ['-w']).strip() != password:
                raise SystemExit('Could not confirm the new Keychain item.')
            private.rename(KEYS)
    elif existing or not (KEYS / 'distribution.p12').is_file() or not (KEYS / 'distribution.csr').is_file():
        raise SystemExit('Existing signing material is incomplete or Keychain unavailable. Restore it before continuing.')
    verify(KEYS, tool(lookup + ['-w']).strip())
    public = ROOT / 'build/signing' / (BUNDLE + '.csr')
    public.parent.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(KEYS / 'distribution.csr', public)
    print(f'Verified distribution CSR: {public}\nPrivate keystore: {KEYS / "distribution.p12"}')
    print(f'Keychain service: {SERVICE}  Alias: {ALIAS}. An AGC release certificate and profile are still required.')


if __name__ == '__main__':
    prepare()
