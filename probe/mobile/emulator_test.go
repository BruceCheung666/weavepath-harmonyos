//go:build !ohos && harmony_dns

package mobile

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tailscale.com/envknob"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

// TestEmulatorControl is started by tests/emulator_core.py. Both listeners
// and all access grants belong to a single disposable testcontrol instance.
func TestEmulatorControl(t *testing.T) {
	dir := os.Getenv("WEAVEPATH_EMULATOR_QA")
	if dir == "" {
		t.Skip("requires isolated emulator runner")
	}
	write := func(name string, v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Error(err)
			return
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p+".tmp", b, 0600); err != nil {
			t.Error(err)
			return
		}
		if err := os.Rename(p+".tmp", p); err != nil {
			t.Error(err)
		}
	}
	// The host and emulator have separate loopbacks. Only the test DERP
	// listener is bridged for data, so no peer traffic needs LAN access.
	envknob.SetenvForTest(t, "TS_DEBUG_ALWAYS_USE_DERP", "true")
	ctrl := labControl(t, true)
	ctrl.AllNodesSameUser = true
	tls := httptest.NewTLSServer(ctrl)
	t.Cleanup(tls.Close)
	ctrl.ExplicitBaseURL = tls.URL
	var mu sync.Mutex
	var router key.NodePublic
	var identity key.HardwareAttestationPublic
	var verified, authorized, bad int
	var received, sent bool
	packets := map[string]bool{}
	proof := func() {
		write("proof.json", map[string]any{"verified": verified, "bad": bad, "authorized": authorized,
			"received": received, "sent": sent, "packets": packets})
	}
	ctrl.HoldMapRequest = func(req *tailcfg.MapRequest) func() {
		ts := req.HardwareAttestationKeySignatureTimestamp
		digest := sha256.Sum256(fmt.Appendf(nil, "%d|%s", ts.Unix(), req.NodeKey.String()))
		pk := req.HardwareAttestationKey
		mu.Lock()
		defer mu.Unlock()
		if router.IsZero() || router == req.NodeKey {
			return nil
		}
		if ts.IsZero() || pk.IsZero() || !ecdsa.VerifyASN1(pk.Verifier(), digest[:], req.HardwareAttestationKeySignature) ||
			!identity.IsZero() && !identity.Equal(pk) {
			bad++
		} else {
			identity = pk
			verified++
		}
		proof()
		return nil
	}
	l := labRouter(t, ctrl, "qa-receiver")
	mu.Lock()
	router = l.key
	mu.Unlock()
	ctrl.RequireAuth = true
	l.routes = []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("2001:db8:44::/64")}
	l.advertise(t, l.withExit())
	// Only tsnet listens on the synthetic subnet and default route
	// destinations. No host socket or HDC forward accepts this traffic.
	// Distinct ports require independent responses before and after recovery.
	for port := uint16(8081); port <= 8088; port++ {
		ips := []string{labIPv4, labIPv6}
		if (port-8081)%4 >= 2 {
			ips = []string{exitIPv4, exitIPv6}
		}
		for i, ip := range ips {
			addr := netip.AddrPortFrom(netip.MustParseAddr(ip), port)
			ln, err := l.router.Listen("udp", addr.String())
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			id := fmt.Sprintf("%d-%d", port, i)
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(10 * time.Second))
				var buf [64]byte
				n, err := conn.Read(buf[:])
				if err != nil || string(buf[:n]) != "qa-"+id {
					return
				}
				if _, err := conn.Write([]byte("ack-" + id)); err != nil {
					return
				}
				mu.Lock()
				packets[id] = true
				proof()
				mu.Unlock()
			}()
		}
	}
	lc, err := l.router.LocalClient()
	if err != nil {
		t.Fatal(err)
	}
	filename := "qa-" + rand.Text() + ".txt"
	exchange := func() {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		files, err := lc.WaitingFiles(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			return
		}
		const name = "091916c2cb89352e3846e085fe57abec.txt"
		const msg = "来自鸿蒙\n第二行 😀"
		if len(files) != 1 || files[0].Name != name || files[0].Size != int64(len(msg)) {
			t.Fatal("unexpected Taildrop message")
		}
		r, size, err := lc.GetWaitingFile(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(io.LimitReader(r, 1024))
		r.Close()
		if err != nil || size != int64(len(msg)) || string(got) != msg {
			t.Fatal("incorrect Taildrop content")
		}
		if err := lc.DeleteWaitingFile(ctx, name); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		received = true
		proof()
		mu.Unlock()
		status, err := lc.Status(ctx)
		if err != nil || len(status.Peer) != 1 {
			t.Fatal("single emulator peer expected")
		}
		for _, peer := range status.Peer {
			data := []byte("来自电脑\nQA ✓")
			if err := lc.PushFile(ctx, peer.ID, int64(len(data)), filename, bytes.NewReader(data)); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			sent = true
			proof()
			mu.Unlock()
			t.Logf("verified %d inline bytes and returned %d bytes via Taildrop", len(msg), len(data))
		}
	}
	auth, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	write("ready.json", map[string]any{
		"control":  tls.Listener.Addr().(*net.TCPAddr).Port,
		"derp":     ctrl.DERPMap.Regions[1].Nodes[0].DERPPort,
		"auth":     auth.Addr().(*net.TCPAddr).Port,
		"cert":     base64.StdEncoding.EncodeToString(tls.Certificate().Raw),
		"filename": filename,
	})
	deadline := time.Now().Add(6 * time.Minute)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
			tls.CloseClientConnections()
			mu.Lock()
			v, a, b, flows := verified, authorized, bad, len(packets)
			mu.Unlock()
			t.Logf("device verified=%d authorizations=%d rejected=%d flows=%d", v, a, b, flows)
			if b != 0 || a != 2 || v < 3 || !sent || !received || flows != 16 {
				t.Error("incomplete emulator run")
			}
			return
		}
		if authorized >= 2 && !sent {
			exchange()
		}
		auth.SetDeadline(time.Now().Add(300 * time.Millisecond))
		conn, err := auth.AcceptTCP()
		if err != nil {
			if e, ok := err.(net.Error); ok && e.Timeout() {
				continue
			}
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		line, err := bufio.NewReaderSize(conn, 512).ReadSlice('\n')
		raw := strings.TrimSpace(string(line))
		if err != nil || !strings.HasPrefix(raw, ctrl.BaseURL()+"/auth/") || !ctrl.CompleteAuth(raw) {
			conn.Close()
			t.Fatal("invalid local authorization")
		}
		mu.Lock()
		authorized++
		mu.Unlock()
		conn.Close()
	}
	t.Fatal("local QA deadline")
}
