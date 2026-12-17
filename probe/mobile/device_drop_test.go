//go:build !ohos

package mobile

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tailscale.com/envknob"
)

// TestUSBDeviceDrop uses the real tsnet PeerAPI on the other end of the
// WireGuard connection. In particular, it must not install deviceExitDNS's
// synthetic PeerAPI service. No real accounts or other file targets exist.
func TestUSBDeviceDrop(t *testing.T) {
	dir := os.Getenv("WEAVEPATH_TEST_DIR")
	if dir == "" {
		t.Skip("requires verify-subnets.py --drop-only")
	}
	envknob.SetenvForTest(t, "TS_DEBUG_ALWAYS_USE_DERP", "true")
	ctrl := labControl(t, true)
	ctrl.AllNodesSameUser = true
	l := labRouter(t, ctrl, "drop-receiver")
	l.routes = []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("2001:db8:44::/64")}
	l.advertise(t, l.routes)
	lc, err := l.router.LocalClient()
	if err != nil {
		t.Fatal(err)
	}
	tok := rand.Text()
	outgoing := []byte("Weave" + tok)
	reply := []byte("织径回执 " + tok)
	binary := make([]byte, (2<<20)+37)
	rand.Read(binary)
	// MD5 is only the interoperable Android inline-message filename.
	name := func(body []byte) string { return fmt.Sprintf("%x.txt", md5.Sum(body)) }
	info, err := json.Marshal(map[string]any{
		"control": ctrl.HTTPTestServer.Listener.Addr().(*net.TCPAddr).Port,
		"derp":    ctrl.DERPMap.Regions[1].Nodes[0].DERPPort, "token": tok,
		"binarySize": len(binary), "binaryHash": fmt.Sprintf("%x", sha256.Sum256(binary)),
	})
	if err != nil {
		t.Fatal(err)
	}
	publish := func(file string, body []byte) {
		path := filepath.Join(dir, file)
		if err := os.WriteFile(path+".tmp", body, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}
	publish("ready", info)
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	// Hold each transfer at a known byte count until the tablet confirms
	// both native progress and the displayed progress bar. Simulate a sender
	// cancellation on the first request, then retry the identical file.
	transfer := func(resume bool) {
		node := waitHost(t, l, false)
		ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
		defer cancel()
		r, w := io.Pipe()
		defer w.Close()
		offset := 1 << 20
		release := "abort-body"
		if resume {
			offset += 1 << 19
			release = "finish-body"
		}
		done := make(chan error, 1)
		go func() {
			defer r.Close()
			src := io.MultiReader(bytes.NewReader(binary[:offset]), r)
			done <- lc.PushFile(ctx, node.StableID, int64(len(binary)), "WeaveUSB-"+tok+".bin", src)
		}()
		for {
			select {
			case <-ctx.Done():
				t.Fatal("timed out waiting for Taildrop progress")
			case err := <-done:
				t.Fatalf("binary transfer ended prematurely: %v", err)
			case <-tick.C:
				if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
					return
				}
				if os.Remove(filepath.Join(dir, release)) == nil {
					if resume {
						if _, err := w.Write(binary[offset:]); err != nil {
							t.Fatal(err)
						}
						w.Close()
					} else {
						cancel()
						w.CloseWithError(context.Canceled)
					}
					if err := <-done; (err == nil) != resume {
						t.Fatalf("unexpected binary transfer result, resume=%t: %v", resume, err)
					}
					publish(release+"-ok", nil)
					return
				}
			}
		}
	}
	deadline := time.After(15 * time.Minute)
	for {
		select {
		case <-deadline:
			t.Fatal("USB Taildrop lab timeout")
		case <-tick.C:
			if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
				return
			}
			if os.Remove(filepath.Join(dir, "binary-start")) == nil {
				transfer(false)
				continue
			}
			if os.Remove(filepath.Join(dir, "binary-retry")) == nil {
				transfer(true)
				continue
			}
			if os.Remove(filepath.Join(dir, "verify-drop")) != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			rd, n, err := lc.GetWaitingFile(ctx, name(outgoing))
			if err != nil {
				cancel()
				t.Fatal("missing Android-compatible inline file")
			}
			data, err := io.ReadAll(io.LimitReader(rd, 1024))
			rd.Close()
			if err != nil || n != int64(len(outgoing)) || !bytes.Equal(data, outgoing) {
				cancel()
				t.Fatal("Taildrop outgoing bytes mismatch")
			}
			node := waitHost(t, l, false)
			err = lc.PushFile(ctx, node.StableID, int64(len(reply)), name(reply), bytes.NewReader(reply))
			cancel()
			if err != nil {
				t.Fatal("failed to send synthetic reply")
			}
			publish("drop-received", nil)
		}
	}
}
