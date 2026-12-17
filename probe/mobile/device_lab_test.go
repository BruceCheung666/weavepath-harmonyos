//go:build !ohos

package mobile

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"tailscale.com/envknob"
	"tailscale.com/ipn"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
)

const labDNSPort = 48351

// Give the disposable exit a PeerAPI DNS endpoint that can only resolve the
// random test name. There is no ExtraRecord for it and no upstream resolver.
// This exercises the client's exit DNS policy and transport, independently
// from MagicDNS, without sending any browser queries to a public service.
func deviceExitDNS(t *testing.T, l *lab, name string, answered func()) {
	t.Helper()
	ln, err := l.router.Listen("tcp", netip.AddrPortFrom(l.routerIP, labDNSPort).String())
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/dns-query" || r.Header.Get("Content-Type") != "application/dns-message" {
			http.NotFound(w, r)
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		var req dnsmessage.Message
		if err != nil || req.Unpack(raw) != nil || len(req.Questions) != 1 || req.Response {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		q := req.Questions[0]
		res := dnsmessage.Message{Header: dnsmessage.Header{ID: req.ID, Response: true, RecursionDesired: req.RecursionDesired, RecursionAvailable: true}, Questions: req.Questions}
		if !strings.EqualFold(q.Name.String(), name+".") {
			res.RCode = dnsmessage.RCodeNameError
		} else if q.Type == dnsmessage.TypeA && q.Class == dnsmessage.ClassINET {
			res.Answers = []dnsmessage.Resource{{
				Header: dnsmessage.ResourceHeader{Name: q.Name, Class: q.Class, Type: q.Type, TTL: 5},
				Body:   &dnsmessage.AResource{A: netip.MustParseAddr(exitIPv4).As4()},
			}}
		}
		reply, err := res.Pack()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/dns-message")
		if _, err := w.Write(reply); err == nil && len(res.Answers) > 0 {
			once.Do(answered)
		}
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	// tsnet asynchronously updates Hostinfo as its built-in PeerAPI comes
	// up. Keep the synthetic service registered on this test node only.
	publish := func() {
		n := l.ctrl.Node(l.key)
		for _, svc := range n.Hostinfo.Services().All() {
			if svc.Proto == tailcfg.PeerAPI4 && svc.Port == labDNSPort {
				return
			}
		}
		hi := n.Hostinfo.AsStruct()
		hi.Services = []tailcfg.Service{{Proto: tailcfg.PeerAPI4, Port: labDNSPort}, {Proto: tailcfg.PeerAPIDNS, Port: 1}}
		n.Hostinfo = hi.View()
		l.ctrl.UpdateNode(n)
	}
	publish()
	done := make(chan struct{})
	ctx := t.Context()
	go func() {
		defer close(done)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				publish()
			}
		}
	}()
	t.Cleanup(func() { <-done })
}

// TestUSBDeviceLab is run by verify-subnets.py. Only the disposable control
// server and DERP relay are forwarded. The device must use the synthetic
// subnet router or explicitly select it as the exit to reach the
// loopback-only HTTP backends. A third node then selects the device as its
// exit. Its only reachable targets are the HAP's own loopback fixtures.
func TestUSBDeviceLab(t *testing.T) {
	dir := os.Getenv("WEAVEPATH_TEST_DIR")
	if dir == "" {
		t.Skip("requires verify-subnets.py")
	}
	envknob.SetenvForTest(t, "TS_DEBUG_ALWAYS_USE_DERP", "true")
	l := startLab(t)
	l.advertise(t, l.withExit())
	l.ctrl.SetNodeCapMap(l.key, tailcfg.NodeCapMap{tailcfg.NodeAttrSuggestExitNode: nil})
	write := func(name string, content []byte) {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path+".tmp", content, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}
	token := rand.Text()
	splitPath := "/" + rand.Text() + "/"
	splitReply := rand.Text()
	type hit struct{ step, family string }
	hits := make(chan hit, 16)
	dnsName := "via-" + strings.ToLower(rand.Text()) + ".example.test"
	deviceExitDNS(t, l, dnsName, func() { hits <- hit{"answered", "peer-dns"} })
	for _, addr := range []string{labIPv4, labIPv6, exitIPv4, exitIPv6} {
		var pending sync.Map
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			label := map[string]string{labIPv4: "v4", labIPv6: "v6", exitIPv4: "exit4", exitIPv6: "exit6"}[addr]
			switch {
			case r.Host == net.JoinHostPort(addr, "8080"):
			case addr == labIPv4 && r.Host == "web."+labDomain+":8080":
				label = "dns"
			case addr == exitIPv4 && r.Host == dnsName+":8080":
				label = "exitdns"
			default:
				label = ""
			}
			if r.Method != "GET" || label == "" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Connection", "close")
			// Only the isolated IPv6 subnet listener returns this random response.
			// The browser must read it. A loopback request alone cannot pass.
			if label == "v6" {
				for _, step := range []string{"allow", "deny", "again"} {
					if r.URL.Path == splitPath+step {
						hits <- hit{"hit", "split-" + step}
						w.Header().Set("Access-Control-Allow-Origin", "*")
						w.Header().Set("Content-Type", "text/plain")
						io.WriteString(w, splitReply)
						return
					}
				}
			}
			if challenge, ok := pending.LoadAndDelete(r.URL.Path); ok && challenge == label {
				hits <- hit{"ack", label}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				fmt.Fprintf(w, "<!doctype html><meta name=viewport content='width=device-width'><title>WeavePath</title><h1>WeavePath %s OK</h1>", label)
				return
			}
			if r.URL.Path != "/"+token+"/"+label {
				http.NotFound(w, r)
				return
			}
			next := "/" + token + "/" + label + "/" + rand.Text()
			pending.Store(next, label)
			// A same-origin redirect works even for browsers with image loading
			// disabled. Only the response discloses the second random path.
			hits <- hit{"start", label}
			w.Header().Set("Content-Length", "0")
			w.Header().Set("Location", next)
			w.WriteHeader(http.StatusFound)
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Logf("lab HTTP flush: %v", err)
			} else {
				hits <- hit{"sent", label}
			}
		})
		// Keep the subnet flow handler active until the entire exchange has
		// completed. netstack removes its transient destination address when
		// the handler returns, which is too early with an async Accept handoff.
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)
		target := netip.AddrPortFrom(netip.MustParseAddr(addr), 8080)
		forward := func(peer net.Conn) {
			defer peer.Close()
			local, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), 2*time.Second)
			if err != nil {
				return
			}
			defer local.Close()
			deadline := time.Now().Add(10 * time.Second)
			peer.SetDeadline(deadline)
			local.SetDeadline(deadline)
			go func() {
				io.Copy(local, peer)
				local.Close()
			}()
			io.Copy(peer, local)
		}
		unregister := l.router.RegisterFallbackTCPHandler(func(src, dst netip.AddrPort) (func(net.Conn), bool) {
			if dst == target {
				return forward, true
			}
			return nil, false
		})
		t.Cleanup(unregister)
	}
	ctrlPort := l.ctrl.HTTPTestServer.Listener.Addr().(*net.TCPAddr).Port
	derpPort := l.ctrl.DERPMap.Regions[1].Nodes[0].DERPPort
	setup := map[string]any{
		"control": ctrlPort, "derp": derpPort, "token": token, "exitDNS": dnsName,
		"splitPath": splitPath, "splitReply": splitReply,
	}
	var control, relay *usbRelay
	if os.Getenv("WEAVEPATH_TEST_OUTAGE") == "1" {
		control = newUSBRelay(t, ctrlPort)
		relay = newUSBRelay(t, derpPort)
		setup["controlRelay"], setup["derpRelay"] = control.port(), relay.port()
	}
	info, _ := json.Marshal(setup)
	write("ready", info)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var extra time.Duration
	if raw := os.Getenv("WEAVEPATH_TEST_SOAK"); raw != "" {
		seconds, err := strconv.Atoi(raw)
		if err != nil || seconds < 60 || seconds > 43200 {
			t.Fatal("invalid USB background duration")
		}
		extra = time.Duration(seconds) * time.Second
	}
	timeout := time.After(15*time.Minute + extra)
	var client *lab
	var held net.Conn
	v4 := netip.MustParsePrefix("203.0.113.0/24")
	v6 := netip.MustParsePrefix("2001:db8:55::/64")
	actions := []string{"withdraw", "restore", "exit-only", "all-routes", "exit-off", "exit-on",
		"host-prepare", "host-approve", "host-probe", "host-check", "host-revoke", "host-paused", "host-reapprove", "host-resume", "host-stopped",
		"subnet-approve", "subnet-probe", "subnet-revoke", "subnet-check", "subnet-stopped"}
	if control != nil {
		actions = append(actions, "outage", "outage-end", "outage-routes")
	}
	for {
		select {
		case h := <-hits:
			write(h.family+"-"+h.step, nil)
		case <-timeout:
			t.Fatal("USB device test timeout")
		case <-ticker.C:
			if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
				return
			}
			for _, action := range actions {
				if os.Remove(filepath.Join(dir, action)) == nil {
					switch action {
					case "host-probe", "host-check", "host-resume", "outage", "outage-end":
						if client == nil {
							t.Fatalf("USB action %q before peer setup", action)
						}
					case "host-paused", "host-stopped":
						if held == nil {
							t.Fatalf("USB action %q without an open TCP flow", action)
						}
					}
					switch action {
					case "outage":
						if control.pause(true) == 0 || relay.pause(true) == 0 {
							t.Fatal("expected active USB control and relay sessions")
						}
						waitUSBPath(t, client, false)
						// Only a fresh map response can install this change.
						l.ctrl.SetSubnetRoutes(l.key, nil)
					case "outage-end":
						waitUSBPath(t, client, false)
						control.pause(false)
						relay.pause(false)
						waitUSBPath(t, client, true)
					case "outage-routes":
						l.ctrl.SetSubnetRoutes(l.key, l.routes)
					case "withdraw":
						l.ctrl.SetSubnetRoutes(l.key, nil)
					case "exit-off":
						l.ctrl.SetSubnetRoutes(l.key, l.routes)
					case "exit-only":
						l.ctrl.SetSubnetRoutes(l.key, tsaddr.ExitRoutes())
					case "host-prepare":
						l.advertise(t, l.routes)
						waitHost(t, l, false)
						client = labRouter(t, l.ctrl, "lab-client")
					case "host-approve", "host-reapprove":
						node := waitHost(t, l, true)
						l.ctrl.SetSubnetRoutes(node.Key, tsaddr.ExitRoutes())
					case "host-probe", "host-check":
						if action == "host-probe" {
							selectHost(t, client, waitHost(t, l, true))
							held = hostFlow(t, client, "tcp", hostTest4)
						} else {
							// Do not reconfigure, wake or bring the device to the
							// foreground between probes. Always create new flows.
							hostFlow(t, client, "tcp", hostTest4).Close()
						}
						hostFlow(t, client, "tcp", hostTest6).Close()
						hostFlow(t, client, "udp", hostTest4).Close()
						hostFlow(t, client, "udp", hostTest6).Close()
						hostDNS(t, client)
					case "host-revoke":
						l.ctrl.SetSubnetRoutes(waitHost(t, l, true).Key, nil)
					case "host-paused":
						requireHostBlocked(t, held)
					case "host-resume":
						selectHost(t, client, waitHost(t, l, true))
						held = hostFlow(t, client, "tcp", hostTest6)
					case "host-stopped":
						node := waitHost(t, l, false)
						// Keep approval in place while proving that local opt-out
						// alone stops the already-open TCP connection.
						requireHostBlocked(t, held)
						l.ctrl.SetSubnetRoutes(node.Key, nil)
					case "subnet-approve":
						// Authorize only the two documentation prefixes, after
						// observing their exact advertisement by the device.
						node := waitLabSubnets(t, l, []netip.Prefix{v4, v6})
						l.ctrl.SetSubnetRoutes(node.Key, []netip.Prefix{v4, v6})
					case "subnet-probe":
						// This peer never selected the device as an exit. Require
						// both more-specific routes before dialing through WG.
						enableLabSubnets(t, l)
						held = hostFlow(t, l, "tcp", hostTest4)
						hostFlow(t, l, "udp", hostTest4).Close()
						hostFlow(t, l, "tcp", hostTest6).Close()
						hostFlow(t, l, "udp", hostTest6).Close()
					case "subnet-revoke":
						l.ctrl.SetSubnetRoutes(waitHost(t, l, false).Key, []netip.Prefix{v6})
					case "subnet-check":
						requireHostBlocked(t, held)
						held = hostFlow(t, l, "tcp", hostTest6)
					case "subnet-stopped":
						node := waitLabSubnets(t, l, nil)
						requireHostBlocked(t, held)
						l.ctrl.SetSubnetRoutes(node.Key, nil)
					default:
						l.ctrl.SetSubnetRoutes(l.key, l.withExit())
					}
					write(action+"-sent", nil)
				}
			}
		}
	}
}

func waitLabSubnets(t *testing.T, l *lab, want []netip.Prefix) *tailcfg.Node {
	t.Helper()
	for end := time.Now().Add(12 * time.Second); time.Now().Before(end); {
		n := waitHost(t, l, false)
		routes := n.Hostinfo.RoutableIPs().AsSlice()
		if len(routes) == len(want) && !slices.ContainsFunc(want, func(p netip.Prefix) bool {
			return !slices.Contains(routes, p)
		}) {
			return n
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("device subnet advertisements did not match")
	return nil
}

func enableLabSubnets(t *testing.T, l *lab) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	lc, err := l.router.LocalClient()
	if err != nil {
		t.Fatal(err)
	}
	p, err := lc.EditPrefs(ctx, &ipn.MaskedPrefs{Prefs: ipn.Prefs{RouteAll: true}, RouteAllSet: true})
	if err != nil || p.ExitNodeID != "" || p.ExitNodeIP.IsValid() {
		t.Fatal("expected subnet client without an exit")
	}
	for _, raw := range []string{hostTest4, hostTest6} {
		for !l.router.Sys().Dialer.Get().UseNetstackForIP(netip.MustParseAddrPort(raw).Addr()) {
			if ctx.Err() != nil {
				t.Fatal("test peer did not install subnet")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}
