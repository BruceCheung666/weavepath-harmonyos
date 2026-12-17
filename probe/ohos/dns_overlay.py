"""Share networking and profile-storage adapters between native and host tests."""
import json
from pathlib import Path

root = Path(__file__).resolve().parent
third_party = root.parents[1] / "third_party"
core = third_party / "tailscale"
android = third_party / "tailscale-android" / "libtailscale"
if not (core / "go.mod").is_file() or not (android / "multitun.go").is_file():
    raise SystemExit("Missing sources. Run git submodule update --init --recursive from the repository root.")
source = core / "ipn/ipnlocal"
netstack = core / "wgengine/netstack"
files = {source / "harmony_hosts.go": root / "hosts.inc",
         netstack / "harmony_stack.go": root / "netstack.inc"}
out = root.parent / "out"
out.mkdir(exist_ok=True)

# multiTUN is private to libtailscale. Compile just these files in our package
# without importing the Android application or changing the submodule.
for filename in ("multitun.go", "multitun_test.go", "vpnfacade.go"):
    text = (android / filename).read_text()
    if text.count("package libtailscale\n") != 1:
        raise RuntimeError(f"Review the upstream package declaration in {filename}")
    adapted = out / filename
    adapted.write_text(text.replace("package libtailscale\n", "package mobile\n"))
    files[root.parent / "mobile" / filename] = adapted

# Keep generated Go overlays out of the host's ./... package discovery, even
# on the first checkout before the cross compiler has run.
(out / "go.mod").write_text("module example.invalid/generated\n")

# The public UDP hook takes over the complete non-local flow lifetime.
# Revisit this small accessor if upstream starts releasing the address there.
stack = (netstack / "netstack.go").read_text()
hook = stack[stack.index("func (ns *Impl) acceptUDP("):stack.index("func (ns *Impl) forwardUDP(")]
if "ns.addSubnetAddress(ip)" not in stack or "go h(gonet.NewUDPConn" not in hook or "removeSubnetAddress" in hook:
    raise RuntimeError("Review upstream UDP flow reference ownership")

# GOOS=linux would read /etc/resolv.conf to answer peer queries. Reuse
# Android's upstream lookup code with a physical-network resolver injected
# only on the HarmonyOS instance, after the core's source and name checks.
resolver = core / "net/dns/resolver/tsdns.go"
src = resolver.read_text()
field = "type Resolver struct {"
branch = '\tswitch runtime.GOOS {\n\tdefault:\n\t\treturn nil, errors.New("unsupported exit node OS")'
if src.count(field) != 1 or src.count(branch) != 1 or not (
        src.index("func (r *Resolver) HandlePeerDNSQuery") < src.index("if !allowName(name)") < src.index(branch)):
    raise RuntimeError("Review upstream exit DNS authorization and forwarding")
src = src.replace(field, field + "\n\tHarmonyExitResolver func() *net.Resolver")
src = src.replace(branch, '''	if r.HarmonyExitResolver != nil {
		physical := r.HarmonyExitResolver()
		if physical == nil {
			return nil, errors.New("exit DNS unavailable")
		}
		return handleExitNodeDNSQueryWithNetPkg(ctx, r.logf, physical, resp)
	}
''' + branch)
files[resolver] = out / "tsdns.go"
files[resolver].write_text(src)

# Taildrop's default Linux storage path embeds the remote login and numeric
# user ID, which are not unique across coordination servers. Use the local
# profile directory just like favorites. Profile deletion cleans both up.
# Keep upstream file validation, ACLs and file ops.
drop = core / "feature/taildrop/ext.go"
src = drop.read_text()
login = 'activeLogin := profile.UserProfile().LoginName()'
base = '''baseDir := fmt.Sprintf("%s-uid-%d",
		strings.ReplaceAll(activeLogin, "@", "-"),
		uid)
	return filepath.Join(varRoot, "files", baseDir), false'''
if src.count(login) != 1 or src.count(base) != 1 or src.count("fmt.") != 1:
    raise RuntimeError("Review upstream Taildrop profile storage")
src = src.replace(login, 'activeLogin := string(profile.ID())').replace('\t"fmt"\n', '')
src = src.replace(base, 'return filepath.Join(varRoot, ipnlocal.ProfileDataDir, activeLogin, "taildrop"), false')
files[drop] = out / "taildrop_ext.go"
files[drop].write_text(src + '''
// HarmonyIncoming is a snapshot of the current profile, including an
// empty result after cancellation. No file handles leave the manager.
func (e *Extension) HarmonyIncoming() []ipn.PartialFile {
	if mgr := e.manager(); mgr != nil {
		return mgr.IncomingFiles()
	}
	return nil
}
''')

# This revision constructs the upstream progress writer but copies into
# its underlying wc directly. Reuse incomingFile.Write and its throttled
# notifications. Claim the transfer before opening the partial, so even
# a concurrent duplicate cannot rewrite a live writer or its file.
send = drop.with_name("send.go")
src = send.read_text()
opening = "// Create (if not already) the partial file"
claiming = "// Check whether there is an in-progress transfer for the file."
path_block = '''if m.opts.DirectFileMode {
			inFile.partialPath = partialPath
		}'''
claim_done = "defer m.incomingFiles.Delete(inFileKey)"
checks = (opening, claiming, path_block, claim_done, "inFile.w = wc", "io.Copy(wc, r)", "inFile.finalPath = finalPath",
          "m.deleter.Remove(baseName)", "wc, partialPath, err :=", 'return 0, m.redactAndLogError("Create", err)')
if any(src.count(token) != 1 for token in checks) or not (
        src.index(opening) < src.index(claiming) < src.index("inFile.w = wc") < src.index(claim_done)):
    raise RuntimeError("Review upstream Taildrop receive progress and writer ownership")
writer = src[src.index(opening):src.index(claiming)].rstrip()
# A cancelled PUT queued the device-specific partial name for cleanup, not
# the final name. A resumed upload must take ownership before opening it.
writer = writer.replace("wc, partialPath, err :=", "wasQueued := m.deleter.Remove(partialName)\n\twc, partialPath, err :=")
create_err = 'return 0, m.redactAndLogError("Create", err)'
writer = writer.replace(create_err, "if wasQueued { m.deleter.Insert(partialName) }\n\t\t" + create_err)
src = src[:src.index(opening)] + src[src.index(claiming):]
src = src.replace("m.deleter.Remove(baseName)", "")
src = src.replace(path_block, "").replace("inFile.w = wc", "")
src = src.replace(claim_done, claim_done + "\n\t" + writer + '''
	// This revision truncates non-zero resumes only. Start a fresh
	// transfer at zero without retaining a longer attempt's trailing bytes.
	// Work on our already-open partial file and preserve resume offsets.
	if offset == 0 {
		if file, ok := wc.(interface{ Truncate(int64) error }); ok {
			if err := file.Truncate(0); err != nil {
				return 0, m.redactAndLogError("Reset", err)
			}
		}
	}
	inFile.mu.Lock()
	inFile.w = wc
	// Content-Length covers only the remainder of a resumed PUT. The UI
	// measures whole files. Count the verified prefix once the file has
	// opened at the requested offset, keeping unknown totals unknown.
	if offset > 0 {
		inFile.copied = offset
		inFile.size = -1
		if length >= 0 && length <= (1<<63-1)-offset {
			inFile.size = offset + length
		}
	}
	if m.opts.DirectFileMode {
		inFile.partialPath = partialPath
	}
	inFile.mu.Unlock()''')
src = src.replace("io.Copy(wc, r)", "io.Copy(inFile, r)")
src = src.replace("inFile.finalPath = finalPath", "inFile.mu.Lock()\n\tinFile.finalPath = finalPath\n\tinFile.mu.Unlock()")
files[send] = out / "taildrop_send.go"
files[send].write_text(src)

# Remove must not block while holding the queue lock if the timer has
# already fired and is waiting for that lock. Closing a per-queue signal
# also stops a retired worker from deleting a later retry's partial file.
cleanup = drop.with_name("delete.go")
src = cleanup.read_text()
for old, new in [
    ("d.group.Go(func() { d.waitAndDelete(deleteDelay) })",
     "signal := make(chan struct{})\n\t\td.emptySignal = signal\n\t\td.group.Go(func() { d.waitAndDelete(deleteDelay, signal) })"),
    ("waitAndDelete(wait time.Duration)", "waitAndDelete(wait time.Duration, signal <-chan struct{})"),
    ("case <-d.emptySignal:", "case <-signal:"),
    ("// Iterate over all files to delete,", "if signal != d.emptySignal { return }\n\t\t// Iterate over all files to delete,"),
    ("d.waitAndDelete(retryAfter)", "d.waitAndDelete(retryAfter, signal)"),
    ("func (d *fileDeleter) Remove(baseName string) {", "func (d *fileDeleter) Remove(baseName string) (removed bool) {"),
    ("delete(d.byName, baseName)", "delete(d.byName, baseName)\n\t\tremoved = true"),
    ("\n}\n\n// Shutdown shuts down", "\n\treturn removed\n}\n\n// Shutdown shuts down"),
    ("select {\n\t\t\tcase <-d.shutdownCtx.Done():\n\t\t\tcase d.emptySignal <- struct{}{}:\n\t\t\t}", "close(d.emptySignal)"),
]:
    if src.count(old) != 1:
        raise RuntimeError("Review upstream Taildrop cleanup timer and cancellation")
    src = src.replace(old, new)
files[cleanup] = out / "taildrop_delete.go"
files[cleanup].write_text(src)

# TLS omits SNI on literal addresses. dnscache.TLSDialer sets ServerName
# on a clone, but tlsdial.Config's verifier reads the original config.
# Bind a fresh verifier to the actual dial destination for IP literals.
# Keep the standard DNS/proxy path and every upstream certificate check.
direct = core / "control/controlclient/direct.go"
src = direct.read_text()
tls_base = "tr.TLSClientConfig = tlsdial.Config(opts.HealthTracker, tr.TLSClientConfig)"
tls_dial = "tr.DialTLSContext = dnscache.TLSDialer(dialFunc, dnsCache, tr.TLSClientConfig)"
if src.count(tls_base) != 1 or src.count(tls_dial) != 1 or src.index(tls_dial) < src.index(tls_base):
    raise RuntimeError("Review upstream HTTPS control transport for literal addresses")
src = src.replace(tls_base, "baseTLS, healthTracker := tr.TLSClientConfig, opts.HealthTracker\n\t\t" + tls_base)
src = src.replace(tls_dial, tls_dial + '''
		dialName := tr.DialTLSContext
		tr.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if dst, err := netip.ParseAddrPort(addr); err == nil && dst.Addr().Zone() == "" {
				cfg := tlsdial.Config(healthTracker, baseTLS)
				cfg.ServerName = dst.Addr().String()
				return dnscache.TLSDialer(dialFunc, dnsCache, cfg)(ctx, network, addr)
			}
			return dialName(ctx, network, addr)
		}''')
# HUKS ECC accepts the original message and hashes it in the system
# keystore. SignMessage preserves Sign(SHA256(msg)) for digest-only signers.
# When a managed key is present, never send an unsigned fallback on error.
prehash = '''digest := sha256.Sum256([]byte(msg))
			sig, err := k.Sign(nil, digest[:], crypto.SHA256)'''
log_failure = 'c.logf("failed to sign node key with hardware attestation key: %v", err)'
if src.count(prehash) != 1 or src.count("sha256.") != 1 or src.count(log_failure) != 1:
    raise RuntimeError("Review control map request signing")
src = src.replace(prehash, 'sig, err := crypto.SignMessage(k, nil, []byte(msg), crypto.SHA256)')
src = src.replace('\t"crypto/sha256"\n', '').replace(log_failure, 'return errors.New("device signing unavailable")')
files[direct] = out / "control_direct.go"
files[direct].write_text(src)

# Start can receive a first-time profile without a Persist. Create the
# container in the caller so the upstream hook's new key survives login.
local = source / "local.go"
src = local.read_text()
# A reauthentication as another user must not overwrite this profile's
# persisted identity, route approvals, inbox and download settings. Check
# immediately after rejecting stale clients and control errors, while b.mu
# is held, before unblocking the engine or persisting any incoming data.
backend = "type LocalBackend struct {"
status = "func (b *LocalBackend) setControlClientStatusPrefsLocked("
before = "currCall := b.numClientStatusCalls.Add(1)"
if src.count(backend) != 1 or src.count(status) != 1 or src.count(before) != 1 or not (
        src.index(status) < src.index("if b.cc != c {", src.index(status)) <
        src.index("if st.Err != nil {", src.index(status)) < src.index(before) <
        src.index("b.pm.SetPrefs(", src.index(status))):
    raise RuntimeError("Review control identity checks before activating a new user")
src = src.replace(backend, backend + "\n\tharmonyOwnerChanged func()")
src = src.replace(before, '''if b.harmonyOwnerChanged != nil && b.harmonyNewOwnerLocked(st) {
		b.harmonyOwnerChanged()
		return ipn.PrefsView{}, false
	}
	''' + before)
gen = 'if genKey, ok := feature.HookGenerateAttestationKeyIfEmpty.GetOk(); ok {'
enabled = 'if buildfeatures.HasTPM && b.HardwareAttested() {'
failure = 'if newKey {\n\t\t\t\tprefsChanged = true'
if src.count(gen) != 1 or src.count(enabled) != 1 or src.count(failure) != 1:
    raise RuntimeError("Review LocalBackend device key persistence")
src = src.replace(enabled, enabled + '''
		if newPrefs.Persist == nil {
			newPrefs.Persist = new(persist.Persist)
		} else if _, broken := newPrefs.Persist.AttestationKey.(*noopAttestationKey); broken {
			return errors.New("managed device key could not be restored")
		}''')
src = src.replace(failure, '''if newPrefs.Persist.AttestationKey == nil || newPrefs.Persist.AttestationKey.IsZero() {
				return errors.New("managed device key unavailable")
			}
			''' + failure)
files[local] = out / "ipnlocal_hardware.go"
files[local].write_text(src)

# Use Tailscale's Android/iOS policy-only serial number provider. Do not
# read Linux SMBIOS or export adapter identifiers from HarmonyOS.
posture = core / 'posture'
mobile_serial = (posture / 'serialnumber_syspolicy.go').read_text()
if mobile_serial.count('//go:build android || ios') != 1 or 'pkey.DeviceSerialNumber' not in mobile_serial:
    raise RuntimeError("Review mobile posture identity")
for name in ('serialnumber_notmacos.go', 'serialnumber_macos.go', 'serialnumber_stub.go'):
    files[posture / name] = out / 'posture_disabled.go'
(out / 'posture_disabled.go').write_text('//go:build ignore\n\npackage posture\n')
files[posture / 'serialnumber_syspolicy.go'] = out / 'posture_mobile.go'
files[posture / 'serialnumber_syspolicy.go'].write_text(mobile_serial.replace('//go:build android || ios', ''))
files[posture / 'hwaddr.go'] = out / 'posture_noaddr.go'
files[posture / 'hwaddr.go'].write_text('package posture\n\nfunc GetHardwareAddrs() ([]string, error) { return nil, nil }\n')

if __name__ == "__main__":
    files[drop.with_name("harmony_progress_test.go")] = root / "taildrop_test.inc"
    # tsnet in integration tests imports the host TPM, which on Linux
    # would register a second key provider. Use the same single-provider
    # setup as the mobile client and keep test keys in the test binary.
    tpm = core / 'feature/tpm/tpm.go'
    src = tpm.read_text()
    if src.count('func init() {') != 1:
        raise RuntimeError("Review test-only TPM registration")
    files[tpm] = out / "host_tpm.go"
    files[tpm].write_text(src.replace('func init() {','func unusedHostInit() {'))
    (out / "dns-overlay.json").write_text(json.dumps({"Replace": {str(k): str(v) for k, v in files.items()}}))
