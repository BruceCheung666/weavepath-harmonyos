"""Collect module and package license files from the actual ARM64 package graph."""
import json
from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parents[1]
OUTPUT = ROOT / 'entry/src/apptest/resources/rawfile/open_source.json'


def license_files(directory):
    return [file for file in sorted(directory.iterdir())
            if file.is_file() and file.stem.upper() in ('LICENSE', 'LICENCE', 'COPYING', 'NOTICE', 'COPYRIGHT')]


def generate(goroot, graph):
    modules = {}
    packages = {}
    for line in graph.read_text().splitlines():
        if not line:
            continue
        name, module, package = line.split('|')
        directory = Path(module).resolve()
        modules[name] = directory
        # Some packages carry a different license from their parent module.
        subdir = Path(package).resolve()
        while subdir != directory:
            key = name + '/' + subdir.relative_to(directory).as_posix()
            if key in packages:
                break
            packages[key] = subdir
            subdir = subdir.parent
    required = ['tailscale.com', 'github.com/tailscale/tailscale-android']
    if not set(required).issubset(modules):
        raise SystemExit('Release dependency graph is incomplete.')
    modules['Go'] = goroot
    modules['WeavePath'] = ROOT
    modules.update({name: directory for name, directory in packages.items() if license_files(directory)})
    names = ['WeavePath', *required, 'Go']
    names += sorted(set(modules) - set(names))
    notices = []
    for name in names:
        files = license_files(modules[name])
        if not files:
            raise SystemExit(f'Check the license for new dependency {name}.')
        notices.append({'name': name, 'body': '\n\n'.join(f.read_text().strip() for f in files)})
    OUTPUT.parent.mkdir(parents=True, exist_ok=True)
    OUTPUT.write_text(json.dumps(notices, ensure_ascii=False) + '\n')
    print(f'Bundled {len(notices)} Go and dependency notices')


if __name__ == '__main__':
    generate(Path(sys.argv[1]), Path(sys.argv[2]))
