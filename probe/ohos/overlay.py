"""Generate the local-only ARM64 adaptations. Never modify either checkout."""
import json
from pathlib import Path
import sys
from dns_overlay import core, files as dns_files

runtime = Path(sys.argv[1]) / "src/runtime"
root = Path(__file__).resolve().parent
out = root.parent / "out"
ns = core / "net/netns"

# OHOS shared-object constructors have no Linux process argument vector.
startup = (runtime / "rt0_android_arm64.s").read_text()
if "_rt0_arm64_android_lib" not in startup:
    raise RuntimeError("Review the new Go runtime entry point")
(out / "rt0_linux_arm64.s").write_text(
    startup.replace("_arm64_android", "_arm64_linux").replace("gojni", "gonapi")
)
callbacks = runtime / "cgo/callbacks.go"
(out / "callbacks.go").write_text(callbacks.read_text() + (root / "callbacks.inc").read_text())

# Use Android's upstream outbound socket hooks and retain the Linux
# peer-API listener binding helper used by this GOOS=linux build.
hooks = (ns / "netns_android.go").read_text()
hooks = hooks.replace("//go:build android", "//go:build linux && !android")
hooks = hooks.replace("import (", 'import (\n "errors"\n "net"\n "log"\n "golang.org/x/sys/unix"', 1)
linux = (ns / "netns_linux.go").read_text()
hooks += "\n" + linux[linux.index("// SetListenConfigInterfaceName sets"):]
(out / "netns_linux.go").write_text(hooks)

files = {
    **dns_files,
    runtime / "tls_arm64.s": root / "tls_arm64.s",
    runtime / "rt0_linux_arm64.s": out / "rt0_linux_arm64.s",
    callbacks: out / "callbacks.go",
    runtime / "cgo/gcc_ohos_arm64.S": root / "gcc_ohos_arm64.S",
    ns / "netns_linux.go": out / "netns_linux.go",
}
if len(sys.argv) == 4 and sys.argv[2] == "--emulator-qa":
    import base64
    config = json.loads(Path(sys.argv[3]).read_text())
    port = int(config["control"])
    der = base64.b64decode(config["cert"], validate=True)
    if not 1024 <= port <= 65535 or not 128 <= len(der) < 8192:
        raise RuntimeError("Unexpected local test configuration")
    client = root.parent / "client.go"
    src = client.read_text()
    if src.count("m, err := mobile.ReadManagement()") != 2:
        raise RuntimeError("Review emulator client bootstrap")
    src = src.replace("m, err := mobile.ReadManagement()\n\tif err != nil {\n\t\treturn -3",
                      "m, err := mobile.EmulatorQA(&n)\n\tif err != nil {\n\t\treturn -3")
    if src.count("mobile.EmulatorQA(&n)") != 1:
        raise RuntimeError("Could not isolate the emulator")
    # This QA binary never accepts a descriptor from the OS. The injected
    # method uses the same datagram pair driver as the host integration tests.
    if src.count("c.Attach(int(gen), int(fd))") != 1:
        raise RuntimeError("Review emulator TUN entry point")
    src = src.replace("c.Attach(int(gen), int(fd))", "c.EmulatorAttach(int(gen))")
    dest = out / 'emulator-core'
    files[client] = dest / "client.go"
    files[client].write_text(src)
    qa = root.parent / "mobile/emulator_qa.go"
    files[qa] = dest / "qa_scope.go"
    files[qa].write_text((root / "emulator.inc").read_text().replace("QA_HTTPS_PORT", str(port))
                        .replace("QA_LOOPBACK_CERTIFICATE", base64.b64encode(der).decode()))
elif len(sys.argv) > 2:
    # A lab HAP talks only to the local disposable coordinator. The ordinary
    # build has neither this entry point nor a run-time control URL setting.
    if len(sys.argv) != 4 or sys.argv[2] != "--device-lab" or not 1024 <= int(sys.argv[3]) <= 65535:
        raise SystemExit("usage: build.sh [--device-lab LOOPBACK_PORT]")
    client = root.parent / "client.go"
    src = client.read_text()
    if src.count("go c.Run(n)") != 1:
        raise RuntimeError("Review the new client entry point before running the device lab")
    (out / "lab_client.go").write_text(src.replace("go c.Run(n)", "go c.RunDeviceLab(n)"))
    (out / "lab_network.go").write_text((root / "lab.inc").read_text().replace("PORT_NUMBER", str(int(sys.argv[3]))))
    files[client] = out / "lab_client.go"
    files[root.parent / "mobile/lab_network.go"] = out / "lab_network.go"
(out / "overlay.json").write_text(json.dumps({"Replace": {str(k): str(v) for k, v in files.items()}}))
