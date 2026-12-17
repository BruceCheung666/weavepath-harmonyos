//go:build !ohos

package mobile

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"tailscale.com/ipn"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
	"tailscale.com/types/nettype"
)

func waitHost(t *testing.T, l *lab, advertising bool) *tailcfg.Node {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
		for _, n := range l.ctrl.AllNodes() {
			if n.Key == l.key || !n.Hostinfo.Valid() || n.Hostinfo.Hostname() != "harmonyos" {
				continue
			}
			routes := n.Hostinfo.RoutableIPs()
			if tsaddr.ContainsExitRoutes(routes) == advertising && (advertising || !tsaddr.ContainsExitRoute(routes)) {
				return n
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("control did not observe host advertisement=%v", advertising)
	return nil
}

// The node selecting the HarmonyOS exit is a separate tsnet peer. Only dial
// through WireGuard, never permit a fallback to the test machine's network.
func selectHost(t *testing.T, l *lab, n *tailcfg.Node) {
	t.Helper()
	lc, err := l.router.LocalClient()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for {
		st, err := lc.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if p := st.Peer[n.Key]; p != nil && p.ExitNodeOption && len(p.PeerAPIURL) > 0 {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("exit not available on client")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := lc.EditPrefs(ctx, &ipn.MaskedPrefs{Prefs: ipn.Prefs{ExitNodeID: n.StableID, CorpDNS: true}, ExitNodeIDSet: true, CorpDNSSet: true}); err != nil {
		t.Fatal(err)
	}
	d := l.router.Sys().Dialer.Get()
	for !d.UseNetstackForIP(netip.MustParseAddrPort(hostTest4).Addr()) || !d.UseNetstackForIP(netip.MustParseAddrPort(hostTest6).Addr()) {
		if ctx.Err() != nil {
			t.Fatal("test client did not install dual defaults")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func hostFlow(t *testing.T, l *lab, proto, addr string) net.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c, err := l.router.Sys().Dialer.Get().UserDialViaTailscale(ctx, proto, addr)
	if err != nil {
		t.Fatalf("exit %s %s: %v", proto, addr, err)
	}
	t.Cleanup(func() { c.Close() })
	var q [32]byte
	rand.Read(q[:])
	want := sha256.Sum256(q[:])
	for i := 0; i < 8; i++ {
		if err := c.SetDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write(q[:]); err != nil {
			t.Fatal(err)
		}
		var got [32]byte
		_, err = io.ReadFull(c, got[:])
		if err != nil && proto == "udp" && os.IsTimeout(err) {
			continue
		}
		if err != nil || !bytes.Equal(got[:], want[:]) {
			t.Fatalf("exit reply %s %s: %v", proto, addr, err)
		}
		t.Logf("verified host %s through %s", proto, addr)
		c.SetDeadline(time.Time{})
		return c
	}
	t.Fatalf("no exit reply %s %s", proto, addr)
	return nil
}

func hostDNS(t *testing.T, l *lab) {
	t.Helper()
	lc, err := l.router.LocalClient()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for _, qt := range []string{"A", "AAAA"} {
		name := "q-" + strings.ToLower(rand.Text()) + hostTestSuffix
		raw, resolvers, err := lc.QueryDNS(ctx, name, qt)
		if err != nil {
			t.Fatalf("query %s: %v", qt, err)
		}
		var rsp dnsmessage.Message
		if len(resolvers) != 1 || !strings.HasSuffix(resolvers[0].Addr, "/dns-query") || rsp.Unpack(raw) != nil || len(rsp.Answers) != 1 {
			t.Fatalf("expected one %s answer through PeerAPI, got %d, response code %v, resolvers %v", qt, len(rsp.Answers), rsp.RCode, len(resolvers))
		}
		ok := false
		switch a := rsp.Answers[0].Body.(type) {
		case *dnsmessage.AResource:
			ok = qt == "A" && netip.AddrFrom4(a.A) == netip.MustParseAddrPort(hostTest4).Addr()
		case *dnsmessage.AAAAResource:
			ok = qt == "AAAA" && netip.AddrFrom16(a.AAAA) == netip.MustParseAddrPort(hostTest6).Addr()
		}
		if !ok {
			t.Fatalf("wrong %s answer from exit DNS", qt)
		}
		t.Logf("verified host DNS %s via PeerAPI", qt)
	}
}

func TestServeExit(t *testing.T) {
	for _, k := range []string{"HOME", "STATE_DIRECTORY", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "TMPDIR"} {
		t.Setenv(k, os.Getenv(k))
	}
	fixture, closeAll, err := exitFixture()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeAll)
	addPacketFixture(t, fixture)
	n := Network{NetID: 1, Name: "lab0", MTU: 1500, IPs: []string{"192.0.2.20/24"}, Dir: t.TempDir(),
		Nameservers: []string{"192.0.2.53"}, Options: Options{AcceptDNS: true, AcceptRoutes: true}, keySource: func(bool) ([32]byte, error) { return [32]byte{74}, nil }, exitTest: fixture}
	useLink(n)
	registerNetwork()
	l := startLab(t)
	n.controlURL = l.ctrl.HTTPTestServer.URL
	c := labClient(t, n)
	s := waitForPlan(t, c, "initial split tunnel", func(s Snapshot) bool { return len(s.Config.Subnets) == 2 && len(s.Peers) == 1 })
	if s.ExitHost.Advertising || s.ExitHost.Active || s.Config.Exit {
		t.Fatal("exit roles must default to off")
	}
	waitHost(t, l, false)
	attachLabTUN(t, c, s.Generation)
	initial := s.Config
	set := func(serve *bool, id tailcfg.StableNodeID, reject bool) {
		t.Helper()
		req := ExitRequest{Session: s.ExitSession, Serial: s.ExitSerial + 1, ID: id, Serve: serve}
		if !c.RequestExit(req) {
			t.Fatal("host request not queued")
		}
		s = waitForPlan(t, c, "host acknowledgement", func(s Snapshot) bool { return s.ExitSerial == req.Serial })
		if (s.ExitError != "") != reject {
			t.Fatalf("host request rejected=%v, error %q", reject, s.ExitError)
		}
	}
	set(new(true), "invalid", true)
	set(new(true), "", false)
	node := waitHost(t, l, true)
	if !s.ExitHost.Advertising || s.ExitHost.Active || s.ExitHost.Approved || !s.Config.sameVPN(initial) {
		t.Fatalf("publishing hijacked local routes: %+v", s.ExitHost)
	}
	l.ctrl.SetSubnetRoutes(node.Key, []netip.Prefix{tsaddr.AllIPv4()})
	time.Sleep(1100 * time.Millisecond)
	if c.host.running() != nil {
		t.Fatal("partial approval allowed forwarding")
	}
	l.ctrl.SetSubnetRoutes(node.Key, tsaddr.ExitRoutes())
	s = waitForPlan(t, c, "approved dual-stack host", func(s Snapshot) bool { return s.ExitHost.Active && s.ExitHost.Approved && s.ExitHost.DNSReady })
	if !s.Config.sameVPN(initial) || !slices.Equal(s.Config.Subnets, initial.Subnets) {
		t.Fatal("local VPN changed when host was approved")
	}
	set(nil, l.ctrl.Node(l.key).StableID, true)
	t.Log("verified opt-in, pending, both approvals and mutually exclusive roles")
	selectHost(t, l, node)
	held := hostFlow(t, l, "tcp", hostTest4)
	hostFlow(t, l, "tcp", hostTest6).Close()
	hostFlow(t, l, "udp", hostTest4).Close()
	hostFlow(t, l, "udp", hostTest6).Close()
	if shortNamesSupported {
		hostDNS(t, l)
	}
	s = waitForPlan(t, c, "host payload counters", func(s Snapshot) bool {
		return s.ExitTraffic != nil && s.ExitTraffic.Sent >= 128 && s.ExitTraffic.Received >= 128 && (!shortNamesSupported || s.ExitTraffic.DNSQueries > 0)
	})
	before := c.host.current.Load()
	l.ctrl.SetSubnetRoutes(node.Key, nil)
	s = waitForPlan(t, c, "revocation", func(s Snapshot) bool { return s.ExitHost.Advertising && !s.ExitHost.Active && !s.ExitHost.Approved })
	requireDrained(t, before)
	requireHostBlocked(t, held)
	l.ctrl.SetSubnetRoutes(node.Key, tsaddr.ExitRoutes())
	s = waitForPlan(t, c, "re-approval", func(s Snapshot) bool { return s.ExitHost.Active })
	selectHost(t, l, node)
	before = c.host.current.Load()
	held = hostFlow(t, l, "tcp", hostTest6)
	set(new(false), "", false)
	requireDrained(t, before)
	requireHostBlocked(t, held)
	waitHost(t, l, false)
	if s.ExitHost.Active || s.ExitHost.Advertising || !s.Config.sameVPN(initial) {
		t.Fatal("stop advertising failed")
	}
	t.Log("verified active TCP termination, reapproval and explicit stop")
	set(new(true), "", false)
	s = waitForPlan(t, c, "re-enabled host", func(s Snapshot) bool { return s.ExitHost.Active })
	checkExitTransport(t, l)
	checkExitPolicy(t, l, node, c.host.current.Load())
	checkExitHandover(t, c, l, s, n)
	before = c.host.current.Load()
	// Leave a UDP DNS socket open across a physical network change. Its
	// resolver may still be awaiting a response when the OS goes offline.
	pending, err := c.host.dialDNS(t.Context(), "udp", "ignored")
	if err != nil {
		t.Fatal(err)
	}
	defer pending.Close()
	if err := c.NetworkChanged(Network{}); err != nil {
		t.Fatal(err)
	}
	requireDrained(t, before)
	if _, err := pending.Write([]byte("pending")); err == nil {
		t.Fatal("DNS socket survived link loss")
	}
	if c.host.running() != nil {
		t.Fatal("host still active while offline")
	}
	n.NetID++
	if err := c.NetworkChanged(n); err != nil {
		t.Fatal(err)
	}
	s = waitForPlan(t, c, "new network", func(s Snapshot) bool {
		r := c.host.current.Load()
		return s.ExitHost.Active && r != nil && r.link.NetID == n.NetID
	})
	if shortNamesSupported {
		// Keep this peer's HTTP transport warm just before shutdown. A slow
		// earlier transfer must not hide a stale PeerAPI connection on restart.
		hostDNS(t, l)
	}
	before = c.host.current.Load()
	c.Detach()
	requireDrained(t, before)
	if _, err := c.host.dialDNS(t.Context(), "udp", "ignored"); err == nil {
		t.Fatal("detached TUN answered exit DNS")
	}
	old := s
	c.Stop()
	<-c.Done()
	n.Options = Options{} // local DNS and subnet consumption both disabled
	c = labClient(t, n)
	s = waitForPlan(t, c, "restored hosting preference", func(s Snapshot) bool {
		return s.ExitHost.Advertising && s.ExitHost.Approved
	})
	if s.ExitHost.Active || s.Config.Exit || len(s.Config.Subnets) != 0 || len(s.Config.Nameservers) != 0 ||
		!slices.Equal(s.IPs, old.IPs) || c.RequestExit(ExitRequest{Session: old.ExitSession, Serial: old.ExitSerial + 1, Serve: new(false)}) {
		t.Fatal("unsafe exit host restore")
	}
	attachLabTUN(t, c, s.Generation)
	s = waitForPlan(t, c, "restored host activated after TUN attach", func(s Snapshot) bool { return s.ExitHost.Active })
	selectHost(t, l, waitHost(t, l, true))
	hostFlow(t, l, "udp", hostTest6).Close()
	if shortNamesSupported {
		probe := labRouter(t, l.ctrl, "lab-fresh-peer")
		selectHost(t, probe, waitHost(t, l, true))
		hostDNS(t, probe)
		t.Log("verified new DNS transport after restart")
		hostDNS(t, l)
	}
	set(new(false), "", false)
	waitHost(t, l, false)
	c.Stop()
	<-c.Done()
	c = labClient(t, n)
	s = waitForPlan(t, c, "disabled host restart", func(s Snapshot) bool { return len(s.Peers) >= 1 })
	if s.ExitHost.Advertising || s.ExitHost.Active || s.Config.Exit {
		t.Fatal("restored disabled host as enabled")
	}
	t.Log("verified network loss, DNS socket close, TUN detach, encrypted restart, local options off, persistent opt-out")
}

// Exercise more than a single frame. The last SHA-256 response must arrive
// after CloseWrite, when client-to-exit TCP is already half closed.
func checkExitTransport(t *testing.T, l *lab) {
	t.Helper()
	tcp := hostFlow(t, l, "tcp", hostTest4)
	defer tcp.Close()
	half, ok := tcp.(nettype.TCPWriteCloser)
	if !ok {
		t.Fatal("test transport cannot half-close TCP")
	}
	req := make([]byte, 128<<10)
	rand.Read(req)
	var want []byte
	for offset := 0; offset < len(req); offset += 32 {
		digest := sha256.Sum256(req[offset : offset+32])
		want = append(want, digest[:]...)
	}
	tcp.SetDeadline(time.Now().Add(10 * time.Second))
	if n, err := tcp.Write(req); err != nil || n != len(req) {
		t.Fatalf("multi-frame TCP write: %d, %v", n, err)
	}
	if err := half.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(io.LimitReader(tcp, int64(len(want)+1)))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("multi-frame TCP reply: %d bytes, %v", len(got), err)
	}
	udp := hostFlow(t, l, "udp", packetFixtureAddr)
	defer udp.Close()
	for _, size := range []int{1, 1200, 256, 1232, 512} {
		msg := req[:size]
		hash := sha256.Sum256(msg)
		udp.SetDeadline(time.Now().Add(2 * time.Second))
		if n, err := udp.Write(msg); err != nil || n != len(msg) {
			t.Fatalf("UDP %d-byte write: %d %v", size, n, err)
		}
		var reply [33]byte
		n, err := udp.Read(reply[:])
		if err != nil || !bytes.Equal(reply[:n], hash[:]) {
			t.Fatalf("UDP datagram boundary at %d bytes: %d %v", size, n, err)
		}
	}
	t.Log("verified bidirectional 128 KiB TCP with half-close, multiple IPv6 UDP datagrams up to 1232 bytes")
}

const packetFixtureAddr = "[2001:db8:55::88]:18081"

func addPacketFixture(t *testing.T, network *exitTestNetwork) {
	t.Helper()
	server, err := net.ListenPacket("udp6", "[::1]:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	dest := netip.MustParseAddrPort(packetFixtureAddr)
	orig := network.target
	network.target = func(proto string, dst netip.AddrPort) (netip.AddrPort, bool) {
		if proto == "udp" && dst == dest {
			return server.LocalAddr().(*net.UDPAddr).AddrPort(), true
		}
		return orig(proto, dst)
	}
	go func() {
		var buf [1500]byte
		for {
			n, src, err := server.ReadFrom(buf[:])
			if err != nil {
				return
			}
			hash := sha256.Sum256(buf[:n])
			_, _ = server.WriteTo(hash[:], src)
		}
	}()
}

func checkExitPolicy(t *testing.T, l *lab, node *tailcfg.Node, r *exitRun) {
	t.Helper()
	set := func(block bool) {
		t.Helper()
		l.ctrl.SetJailed(node.Key, l.key, block)
		for end := time.Now().Add(6 * time.Second); time.Now().Before(end); {
			nm := r.lb.NetMapWithPeers()
			if nm != nil && slices.ContainsFunc(nm.Peers, func(p tailcfg.NodeView) bool { return p.Key() == l.key && p.IsJailed() == block }) {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("peer policy did not propagate")
	}
	set(true)
	sent := r.sent.Load()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	d := l.router.Sys().Dialer.Get()
	if tcp, err := d.UserDialViaTailscale(ctx, "tcp", hostTest4); err == nil {
		tcp.Close()
		t.Fatal("restricted peer opened a TCP exit flow")
	}
	udp, err := d.UserDialViaTailscale(t.Context(), "udp", hostTest6)
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	udp.SetDeadline(time.Now().Add(700 * time.Millisecond))
	var q [32]byte
	rand.Read(q[:])
	if _, err := udp.Write(q[:]); err != nil {
		t.Fatal(err)
	}
	if n, _ := udp.Read(q[:]); n != 0 || r.sent.Load() != sent {
		t.Fatal("restricted peer reached the UDP fixture")
	}
	set(false)
	hostFlow(t, l, "tcp", hostTest4).Close()
	hostFlow(t, l, "udp", hostTest6).Close()
	t.Log("verified core peer filter blocked fresh TCP and UDP flows, then allowed both after removal")
}

// OHOS may reuse the addresses of a previous network under another netId,
// or report several defaults while switching transports. Even when updates
// coalesce, no forwarded socket may stay bound to the retired network.
func checkExitHandover(t *testing.T, c *Client, peer *lab, initial Snapshot, wifi Network) {
	t.Helper()
	replaced := wifi
	replaced.NetID = 17
	cell := Network{NetID: 18, Name: "lab1", MTU: 1400, IPs: []string{"192.0.2.30/32", "2001:db8:19::30/128"},
		Nameservers: []string{"192.0.2.54"}}
	for _, events := range [][]Network{{replaced}, {{}, wifi, {}, replaced, cell}, {wifi}} {
		held := hostFlow(t, peer, "tcp", hostTest4)
		before := c.host.running()
		if before == nil {
			t.Fatal("exit unavailable before handover")
		}
		for _, update := range events {
			if err := c.NetworkChanged(update); err != nil {
				t.Fatal(err)
			}
		}
		requireDrained(t, before)
		requireHostBlocked(t, held)
		target := events[len(events)-1]
		s := waitForPlan(t, c, "active exit on new uplink", func(s Snapshot) bool {
			r := c.host.running()
			return s.ExitHost.Active && s.ExitHost.DNSReady && r != nil &&
				r.link.NetID == target.NetID && r.link.Name == target.Name &&
				slices.Equal(r.link.IPs, target.IPs) && slices.Equal(r.link.Nameservers, target.Nameservers)
		})
		if s.ExitSession != initial.ExitSession || !slices.Equal(s.IPs, initial.IPs) ||
			!s.Config.sameVPN(initial.Config) || !s.ExitHost.Approved {
			t.Fatal("handover changed the node, local tunnel or exit approval")
		}
		hostFlow(t, peer, "tcp", hostTest6).Close()
		hostFlow(t, peer, "udp", hostTest4).Close()
		hostFlow(t, peer, "udp", hostTest6).Close()
		if shortNamesSupported {
			hostDNS(t, peer)
		}
		t.Logf("verified active exit handover to netId=%d after %d updates", target.NetID, len(events))
	}
}

func TestExitLimitsAndResolvers(t *testing.T) {
	h := &exitHost{}
	// No dialer is installed. At capacity the gate must fail before dialing.
	r := &exitRun{}
	r.sockets.Store(maxExitSockets)
	if _, err := h.dial(t.Context(), r, "tcp", netip.MustParseAddrPort(hostTest4)); err == nil || r.sockets.Load() != maxExitSockets {
		t.Fatal("connection limit or slot rollback failed")
	}
	if _, err := h.dialDNS(t.Context(), "udp", "ignored"); err == nil {
		t.Fatal("inactive host accepted DNS")
	}
	n := &Network{Nameservers: []string{"127.0.0.1", "100.100.100.100", "fd7a:115c:a1e0::53", "bad"}}
	if len(h.nameservers(n)) != 0 {
		t.Fatal("host used loopback, service IP, or invented a fallback resolver")
	}
	n.Nameservers = append(n.Nameservers, "192.0.2.53", "192.0.2.53", "2001:db8::53")
	want := []netip.AddrPort{netip.MustParseAddrPort("192.0.2.53:53"), netip.MustParseAddrPort("[2001:db8::53]:53")}
	if !slices.Equal(h.nameservers(n), want) {
		t.Fatal("unexpected physical DNS selection")
	}
}

func TestExitTarget(t *testing.T) {
	n := &Network{IPs: []string{"192.0.2.10/24", "2001:db8:12::10/64", "198.51.100.99/32"}}
	for _, raw := range []string{"0.0.0.1", "127.0.0.1", "169.254.169.254", "10.1.1.1", "192.168.1.1", "172.16.1.1",
		"100.115.92.1", "100.100.100.100", "100.64.0.9", "224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::1", "::", "::ffff:203.0.113.10", "fd00::8", "fd7a:115c:a1e0::53", "ff02::1", "fe80::1%test",
		"192.0.2.12", "2001:db8:12::99", "198.51.100.99"} {
		if internetTarget(n, netip.AddrPortFrom(netip.MustParseAddr(raw), 443)) {
			t.Errorf("unexpected exit target %s", raw)
		}
	}
	for _, raw := range []string{hostTest4, hostTest6} {
		dst := netip.MustParseAddrPort(raw)
		if !internetTarget(n, dst) || internetTarget(n, netip.AddrPortFrom(dst.Addr(), 0)) {
			t.Errorf("invalid port policy on %s", raw)
		}
	}
}

func requireDrained(t *testing.T, r *exitRun) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
		if r.ctx.Err() != nil && r.flows.Load() == 0 && r.sockets.Load() == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("exit still live after cancellation: %d flows, %d sockets", r.flows.Load(), r.sockets.Load())
}

// Withdrawal also removes the peer's return path for FIN/RST. An existing
// connection must not be able to exchange a fresh challenge after revocation.
func requireHostBlocked(t *testing.T, c net.Conn) {
	t.Helper()
	defer c.Close()
	c.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	var q [32]byte
	rand.Read(q[:])
	if _, err := c.Write(q[:]); err == nil {
		if n, _ := c.Read(q[:]); n != 0 {
			t.Fatal("exit still forwarded traffic")
		}
	}
}
