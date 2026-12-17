//go:build !ohos

package mobile

import (
	"net/netip"
	"os"
	"slices"
	"testing"
	"time"

	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
)

func routed(cfg *Config, raw string) bool {
	ip := netip.MustParseAddr(raw)
	return slices.ContainsFunc(cfg.Routes, func(s string) bool { return netip.MustParsePrefix(s).Contains(ip) })
}

func labClient(t *testing.T, n Network) *Client {
	t.Helper()
	c := New()
	go c.Run(n)
	t.Cleanup(func() {
		c.Stop()
		select {
		case <-c.Done():
		case <-time.After(10 * time.Second):
			t.Error("exit client shutdown timeout")
		}
	})
	return c
}

func TestLocalExitNode(t *testing.T) {
	for _, k := range []string{"HOME", "STATE_DIRECTORY", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "TMPDIR"} {
		t.Setenv(k, os.Getenv(k))
	}
	n := Network{
		Dir: t.TempDir(), NetID: 1, Name: "lab0", MTU: 1500, IPs: []string{"192.0.2.20/24", "2001:db8:99::20/64"},
		Options: Options{AcceptDNS: true, AcceptRoutes: true}, Nameservers: []string{"192.0.2.53"},
		keySource: func(bool) ([32]byte, error) { return [32]byte{42}, nil },
	}
	useLink(n)
	registerNetwork()
	l := startLab(t)
	l.advertise(t, l.withExit())
	answered := make(chan struct{})
	deviceExitDNS(t, l, "via-lab.example.test", func() { close(answered) })
	n.controlURL = l.ctrl.HTTPTestServer.URL
	c := labClient(t, n)
	id := l.ctrl.Node(l.key).StableID
	offer := func(s Snapshot) bool {
		return len(s.Peers) == 1 && s.Peers[0].ExitID == id && s.Peers[0].Online && s.Peers[0].Port4 == labDNSPort
	}
	s := waitForPlan(t, c, "approved exit option", offer)
	if s.Exit.ID != "" || s.Config.Exit || routed(s.Config, exitIPv4) || routed(s.Config, exitIPv6) {
		t.Fatal("approved exits must be opt-in")
	}
	req := func(id tailcfg.StableNodeID, lan bool, expectError bool) Snapshot {
		t.Helper()
		request := ExitRequest{Session: s.ExitSession, Serial: s.ExitSerial + 1, ID: id, AllowLAN: lan}
		if !c.RequestExit(request) {
			t.Fatal("request not queued")
		}
		s = waitForPlan(t, c, "exit preference acknowledgement", func(s Snapshot) bool {
			return s.ExitSerial == request.Serial
		})
		if (s.ExitError != "") != expectError || (!expectError && (s.Exit.ID != id || s.Exit.AllowLAN != lan || s.Config.Exit != (id != ""))) {
			t.Fatalf("exit prefs mismatch: %+v error=%q plan=%+v", s.Exit, s.ExitError, s.Config)
		}
		if c.RequestExit(request) {
			t.Fatal("replayed request accepted")
		}
		return s
	}
	req("invalid", false, true)
	req("", true, true)
	if s.Config.Exit {
		t.Fatal("invalid request enabled default routes")
	}
	req(id, false, false)
	full := func(s Snapshot) bool {
		return s.Config.Exit && slices.Equal(s.Config.Routes, []string{"0.0.0.0/0", "::/0"}) && s.Exit.ID == id
	}
	if !full(s) || len(s.Config.Subnets) != 2 || !s.Exit.Offered || !s.Exit.Online || !slices.Contains(s.Config.Nameservers, tsaddr.TailscaleServiceIP().String()) {
		t.Fatalf("unexpected exit state: %+v config=%+v", s.Exit, s.Config)
	}
	conflict := ExitRequest{Session: s.ExitSession, Serial: s.ExitSerial + 1, Serve: new(true)}
	if !c.RequestExit(conflict) {
		t.Fatal("cannot queue conflicting host request")
	}
	s = waitForPlan(t, c, "refusal to host while using a remote exit", func(s Snapshot) bool {
		return s.ExitSerial == conflict.Serial
	})
	if s.ExitError == "" || s.ExitHost.Advertising || !full(s) {
		t.Fatal("hosting request replaced an active remote exit")
	}
	waitHost(t, l, false)
	app := attachLabTUN(t, c, s.Generation)
	checkLabDNS(t, app, s, "egress."+labDomain+".", netip.MustParseAddr(exitIPv4), 10)
	if s.Peers[0].Port4 != labDNSPort {
		t.Fatalf("unexpected PeerAPI port %d", s.Peers[0].Port4)
	}
	checkLabDNS(t, app, s, "via-lab.example.test.", netip.MustParseAddr(exitIPv4), 11)
	select {
	case <-answered:
		t.Log("verified exit DNS over the peer's WireGuard connection")
	default:
		t.Fatal("did not query the exit DNS service")
	}
	checkLabSubnet(t, l, app, s, exitIPv4, 31501)
	checkLabSubnet(t, l, app, s, exitIPv6, 31502)
	checkLabSubnet(t, l, app, s, labIPv4, 31503)
	generation := s.Generation
	l.ctrl.SetSubnetRoutes(l.key, tsaddr.ExitRoutes())
	s = waitForPlan(t, c, "subnet withdrawal under exit defaults", func(s Snapshot) bool {
		return full(s) && len(s.Config.Subnets) == 0
	})
	if s.Generation != generation || s.SubnetSent != 0 || s.SubnetReceived != 0 {
		t.Fatal("subnet withdrawal replaced the full tunnel or retained its counters")
	}
	checkLabSubnet(t, l, app, s, exitIPv4, 31507)
	l.ctrl.SetSubnetRoutes(l.key, l.withExit())
	s = waitForPlan(t, c, "subnet restoration under exit defaults", func(s Snapshot) bool {
		return full(s) && len(s.Config.Subnets) == 2
	})
	if s.Generation != generation {
		t.Fatal("subnet restoration replaced the full tunnel")
	}
	checkLabSubnet(t, l, app, s, labIPv6, 31508)
	waitForPlan(t, c, "updated subnet accounting on same TUN", func(s Snapshot) bool {
		return s.SubnetSent > 0 && s.SubnetReceived > 0
	})
	t.Log("verified subnet withdrawal and re-addition without replacing the exit TUN")
	c.Detach()
	t.Log("verified explicit dual-stack default routes, MagicDNS and more-specific subnets")
	req(id, true, false)
	if routed(s.Config, "192.0.2.1") || routed(s.Config, "2001:db8:99::1") || !routed(s.Config, "10.1.1.1") || !routed(s.Config, exitIPv6) {
		t.Fatalf("invalid LAN exceptions: %v", s.Config.Routes)
	}
	n.IPs = []string{"192.168.55.1/24"}
	n.NetID = 2
	if err := c.NetworkChanged(n); err != nil {
		t.Fatal(err)
	}
	s = waitForPlan(t, c, "updated LAN exceptions", func(s Snapshot) bool {
		return routed(s.Config, "192.0.2.1") && routed(s.Config, "2001:db8:99::1") && !routed(s.Config, "192.168.55.4")
	})
	t.Log("verified LAN bypass follows the physical link")
	old := s
	c.Stop()
	<-c.Done()
	n.Options.AcceptRoutes = false
	c = labClient(t, n)
	s = waitForPlan(t, c, "restored exit preference", func(s Snapshot) bool {
		return offer(s) && s.Exit.ID == id && s.Config.Exit && s.Exit.AllowLAN && len(s.Config.Subnets) == 0
	})
	if c.RequestExit(ExitRequest{Session: old.ExitSession, Serial: old.ExitSerial + 1}) || !slices.Equal(s.IPs, old.IPs) || routed(s.Config, "192.168.55.6") {
		t.Fatal("stale session accepted or encrypted profile not restored")
	}
	req(id, false, false)
	if !full(s) || len(s.Config.Subnets) != 0 {
		t.Fatal("exit node depends on RouteAll")
	}
	app = attachLabTUN(t, c, s.Generation)
	checkLabSubnet(t, l, app, s, exitIPv4, 31504)
	checkLabSubnet(t, l, app, s, exitIPv6, 31505)
	l.ctrl.SetSubnetRoutes(l.key, l.routes)
	s = waitForPlan(t, c, "withdrawn exit stays selected", func(s Snapshot) bool {
		return !offer(s) && !s.Exit.Offered && full(s)
	})
	req(id, true, true)
	if !full(s) {
		t.Fatal("traffic leaked to underlay after exit withdrawal")
	}
	l.ctrl.SetSubnetRoutes(l.key, l.withExit())
	s = waitForPlan(t, c, "exit re-approved", func(s Snapshot) bool { return offer(s) && full(s) })
	checkLabSubnet(t, l, app, s, exitIPv4, 31506)
	c.Detach()
	l.ctrl.SetSubnetRoutes(l.key, l.routes)
	s = waitForPlan(t, c, "withdrawal before explicit removal", func(s Snapshot) bool { return !offer(s) && full(s) })
	req("", false, false)
	if s.Config.Exit || routed(s.Config, exitIPv4) || routed(s.Config, exitIPv6) || !routed(s.Config, l.routerIP.String()) {
		t.Fatal("removing exit did not restore normal routing")
	}
	t.Log("verified encrypted restart, RouteAll off, withdrawal, recovery and explicit removal")
}

// The two peers offer identical routes. Verifying which one receives fresh
// flows detects implementations that only rename the selection in the UI.
func TestSwitchAndOfflineExit(t *testing.T) {
	for _, k := range []string{"HOME", "STATE_DIRECTORY", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "TMPDIR"} {
		t.Setenv(k, os.Getenv(k))
	}
	n := Network{
		Dir: t.TempDir(), NetID: 1, Name: "lab0", MTU: 1500, IPs: []string{"192.0.2.1/24"},
		Options: Options{}, Nameservers: []string{"192.0.2.53"},
		keySource: func(bool) ([32]byte, error) { return [32]byte{24}, nil },
	}
	useLink(n)
	registerNetwork()
	ctrl := labControl(t, false)
	left, right := labRouter(t, ctrl, "first"), labRouter(t, ctrl, "second")
	for _, l := range []*lab{left, right} {
		l.advertise(t, tsaddr.ExitRoutes())
		l.online(true)
	}
	n.controlURL = ctrl.HTTPTestServer.URL
	c := labClient(t, n)
	s := waitForPlan(t, c, "two exits", func(s Snapshot) bool {
		return len(s.Peers) == 2 && s.Peers[0].ExitID != "" && s.Peers[1].ExitID != "" && s.Peers[0].Online && s.Peers[1].Online
	})
	choose := func(l *lab, wantErr bool) {
		t.Helper()
		id := ctrl.Node(l.key).StableID
		r := ExitRequest{Session: s.ExitSession, Serial: s.ExitSerial + 1, ID: id}
		if !c.RequestExit(r) {
			t.Fatal("not queued")
		}
		s = waitForPlan(t, c, "switch acknowledgement", func(s Snapshot) bool { return s.ExitSerial == r.Serial })
		if (s.ExitError != "") != wantErr || !wantErr && s.Exit.ID != id || !s.Config.Exit || len(s.Config.Nameservers)+len(s.Config.Subnets) != 0 {
			t.Fatalf("unexpected switch %+v %q routes %+v", s.Exit, s.ExitError, s.Config)
		}
	}
	choose(left, false)
	gen := s.Generation
	app := attachLabTUN(t, c, gen)
	checkLabSubnet(t, left, app, s, exitIPv4, 31701)
	choose(right, false)
	if s.Generation != gen {
		t.Fatal("equivalent default routes rebuilt the TUN")
	}
	checkLabSubnet(t, right, app, s, exitIPv4, 31702)
	checkLabSubnet(t, right, app, s, exitIPv6, 31703)
	right.online(false)
	s = waitForPlan(t, c, "selected peer offline", func(s Snapshot) bool {
		return s.Exit.ID == ctrl.Node(right.key).StableID && s.Exit.Offered && !s.Exit.Online && s.Config.Exit
	})
	if s.Generation != gen || !routed(s.Config, exitIPv4) || !routed(s.Config, exitIPv6) {
		t.Fatal("lost defaults on offline event")
	}
	choose(left, false)
	choose(right, true)
	if s.Exit.ID != ctrl.Node(left.key).StableID || !s.Exit.Online {
		t.Fatal("offline peer replaced working exit")
	}
	checkLabSubnet(t, left, app, s, exitIPv6, 31704)
	right.online(true)
	s = waitForPlan(t, c, "second peer online again", func(s Snapshot) bool { return len(s.Peers) == 2 && s.Peers[0].Online && s.Peers[1].Online })
	choose(right, false)
	checkLabSubnet(t, right, app, s, exitIPv4, 31705)
	t.Log("verified exit A to B and back without replacing the TUN, offline rejection and online recovery, DNS and subnets off")
}

func TestAutoExit(t *testing.T) {
	n := testNetwork(t)
	// Unlike startLab, let this test explicitly take the candidate offline.
	l := labRouter(t, labControl(t, false), "lab-router")
	l.advertise(t, tsaddr.ExitRoutes())
	l.online(true)
	n.controlURL = l.ctrl.HTTPTestServer.URL
	c := labClient(t, n)
	s := waitAccount(t, c, "Running", 0, 1)
	id := l.ctrl.Node(l.key).StableID
	if c.RequestExit(ExitRequest{Session: s.ExitSession, Serial: 1, Auto: true, ID: id}) || c.RequestExit(ExitRequest{Session: s.ExitSession, Serial: 1, Auto: true, Serve: new(false)}) {
		t.Fatal("ambiguous role")
	}
	for _, bad := range []ExitRequest{{Use: new(false)}, {Use: new(true), Serve: new(false), ID: id}} {
		bad.Session, bad.Serial = s.ExitSession, 1
		if c.RequestExit(bad) {
			t.Fatal("accepted incomplete toggle")
		}
	}
	set := func(req ExitRequest, wantErr bool) {
		t.Helper()
		req.Session, req.Serial = s.ExitSession, s.ExitSerial+1
		if !c.RequestExit(req) {
			t.Fatal("not queued")
		}
		s = waitForPlan(t, c, "exit preference", func(s Snapshot) bool { return s.ExitSerial == req.Serial })
		if (s.ExitError != "") != wantErr {
			t.Fatalf("request auto=%v error=%q state=%+v", req.Auto, s.ExitError, s.Exit)
		}
	}
	set(ExitRequest{Auto: true}, true)
	if s.Config.Exit || s.Exit.Auto {
		t.Fatal("no eligible node")
	}
	l.ctrl.SetNodeCapMap(l.key, tailcfg.NodeCapMap{tailcfg.NodeAttrSuggestExitNode: nil})
	s = waitForPlan(t, c, "eligible gateway", func(s Snapshot) bool { return s.Peers[0].AutoEligible })
	set(ExitRequest{Auto: true}, false)
	if !s.Config.Exit || !s.Exit.Auto || !routed(s.Config, "203.0.113.1") || !routed(s.Config, "2001:db8::10") {
		t.Fatal("missing default coverage")
	}
	s = waitForPlan(t, c, "auto resolves", func(s Snapshot) bool { return s.Exit.ID == id && s.Exit.Online && s.Exit.Auto })
	set(ExitRequest{Auto: true, AllowLAN: true}, false)
	if !s.Exit.Auto || !s.Exit.AllowLAN {
		t.Fatal("LAN toggle cleared auto mode")
	}
	set(ExitRequest{Use: new(false), ID: id, AllowLAN: true}, true)
	if !s.Config.Exit || !s.Exit.Auto {
		t.Fatal("a stale manual pause changed the automatic selection")
	}
	set(ExitRequest{Use: new(false), Auto: true, AllowLAN: true}, false)
	if p := s.Exit.Paused; p == nil || !p.Auto || !p.AllowLAN || p.ID != "" || !p.Available ||
		s.Config.Exit || s.Exit.ID != "" || routed(s.Config, "203.0.113.1") || routed(s.Config, "2001:db8::10") {
		t.Fatalf("bad paused auto exit: %+v", p)
	}
	stopClient(t, c)
	c = labClient(t, n)
	s = waitForPlan(t, c, "paused after restart", func(s Snapshot) bool {
		return s.State == "Running" && s.Exit.Paused != nil && s.Exit.Paused.Available
	})
	if s.Config.Exit || !s.Exit.Paused.Auto || !s.Exit.Paused.AllowLAN {
		t.Fatal("restart enabled or forgot paused exit")
	}
	set(ExitRequest{Use: new(true), Auto: true}, true)
	set(ExitRequest{Use: new(true), Auto: true, AllowLAN: true}, false)
	if !s.Config.Exit || !s.Exit.Auto || !s.Exit.AllowLAN || s.Exit.Paused != nil {
		t.Fatalf("failed to restore automatic exit: %+v", s.Exit)
	}
	stopClient(t, c)
	c = labClient(t, n)
	s = waitAccount(t, c, "Running", 0, 1)
	if !s.Exit.Auto || !s.Config.Exit || !s.Exit.AllowLAN {
		t.Fatal("auto mode not persisted")
	}
	l.ctrl.SetNodeCapMap(l.key, tailcfg.NodeCapMap{})
	s = waitForPlan(t, c, "withdraw recommendation", func(s Snapshot) bool { return !s.Peers[0].AutoEligible })
	if !s.Exit.Auto || !s.Config.Exit || !routed(s.Config, "203.0.113.1") || !routed(s.Config, "2001:db8::10") {
		t.Fatal("fallback outside VPN")
	}
	set(ExitRequest{ID: id}, false)
	if s.Exit.Auto || s.Exit.ID != id {
		t.Fatal("manual override failed")
	}
	set(ExitRequest{Use: new(false), ID: id}, false)
	if p := s.Exit.Paused; p == nil || p.Auto || !p.Available || p.ID != id || p.Name == "" || s.Config.Exit {
		t.Fatalf("bad pinned exit pause: %+v", p)
	}
	l.online(false)
	s = waitForPlan(t, c, "prior offline", func(s Snapshot) bool {
		return s.Exit.Paused != nil && !s.Exit.Paused.Available
	})
	set(ExitRequest{Use: new(true), ID: id}, true)
	if s.Config.Exit || s.Exit.Paused == nil {
		t.Fatal("offline exit restored or lost")
	}
	l.online(true)
	s = waitForPlan(t, c, "prior back", func(s Snapshot) bool {
		return s.Exit.Paused != nil && s.Exit.Paused.Available
	})
	set(ExitRequest{Use: new(true), ID: "different"}, true)
	set(ExitRequest{Use: new(true), ID: id}, false)
	if s.Exit.ID != id || !s.Config.Exit {
		t.Fatal("failed to restore pinned exit")
	}
	set(ExitRequest{Use: new(false), ID: id}, false)
	set(ExitRequest{}, false)
	if s.Config.Exit || s.Exit.Auto || s.Exit.ID != "" || s.Exit.Paused != nil {
		t.Fatal("could not disable exit")
	}
	set(ExitRequest{Use: new(true), ID: id}, true)
}
