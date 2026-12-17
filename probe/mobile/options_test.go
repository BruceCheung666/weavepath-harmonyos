//go:build !ohos

package mobile

import (
	"net/netip"
	"slices"
	"testing"

	"tailscale.com/net/tsaddr"
)

func TestNetworkEditValidation(t *testing.T) {
	off := Options{}
	valid := ActionRequest{Session: "here", Serial: 1, Action: "network-options", Options: off.edit()}
	c := New()
	defer c.Stop()
	c.snap = Snapshot{State: "Running", ExitSession: "here", Accounts: Accounts{Current: "known"}}
	for _, update := range []func(*ActionRequest){
		func(req *ActionRequest) { req.Options = nil },
		func(req *ActionRequest) { req.Options.AcceptDNS = nil },
		func(req *ActionRequest) { req.Options.AcceptRoutes = nil },
		func(req *ActionRequest) { req.Session = "there" },
		func(req *ActionRequest) { req.Action = "shields" },
		func(req *ActionRequest) { req.Value = "other" },
		func(req *ActionRequest) { req.Serial = 0 },
	} {
		req := valid
		req.Options = off.edit()
		update(&req)
		if c.RequestAction(req) {
			t.Fatal("accepted invalid network change")
		}
	}
	c.managed.view.DNS = new(true)
	if c.RequestAction(valid) {
		t.Fatal("overrode managed DNS")
	}
	c.managed.view.DNS = nil
	c.managed.view.Routes = new(true)
	if c.RequestAction(valid) {
		t.Fatal("overrode managed subnet preference")
	}
	c.managed.view.Routes = nil
	if !c.RequestAction(valid) {
		t.Fatal("a complete, explicit opt-out should be accepted")
	}
	*valid.Options.AcceptRoutes = true
	if req := <-c.actions; req.Options.values() != off {
		t.Fatal("queued options changed after enqueue")
	}
}

func TestLiveNetworkEdits(t *testing.T) {
	n := testNetwork(t)
	n.Options = Options{}
	l := startLab(t)
	l.advertise(t, l.withExit())
	n.controlURL = l.ctrl.HTTPTestServer.URL
	c := labClient(t, n)
	s := waitForPlan(t, c, "exit offered with both switches off", func(s Snapshot) bool {
		return len(s.Peers) == 1 && s.Peers[0].ExitID != "" && s.Peers[0].Online && s.Accounts.Current != ""
	})
	if len(s.Config.Subnets) != 0 || len(s.Config.Nameservers) != 0 || s.Config.Exit {
		t.Fatal("initial switches ignored")
	}
	app := attachLabTUN(t, c, s.Generation)
	initial := s
	edit := func(dns, subnets, replace bool) {
		t.Helper()
		before := s
		want := Options{AcceptDNS: dns, AcceptRoutes: subnets}
		s = deviceAction(t, c, s, ActionRequest{Action: "network-options", Options: want.edit()})
		cfg := s.Config
		if (before.Generation != s.Generation) != replace || s.Options != want ||
			s.Accounts.Current != initial.Accounts.Current || s.ExitSession != initial.ExitSession ||
			!slices.Equal(s.IPs, initial.IPs) || s.Exit.ID != before.Exit.ID || s.ExitSerial != before.ExitSerial ||
			s.TunSent < before.TunSent || s.TunReceived < before.TunReceived {
			t.Fatalf("unstable state on %+v: gen=%d->%d options=%+v", want, before.Generation, s.Generation, s.Options)
		}
		if dns != slices.Contains(cfg.Nameservers, tsaddr.TailscaleServiceIP().String()) ||
			(!dns && (len(cfg.Nameservers) != 0 || len(cfg.SearchDomains) != 0)) ||
			(subnets && len(cfg.Subnets) != 2) || (!subnets && len(cfg.Subnets) != 0) ||
			(cfg.Exit && !slices.Equal(cfg.Routes, []string{"0.0.0.0/0", "::/0"})) ||
			(!cfg.Exit && (routed(cfg, labIPv4) != subnets || routed(cfg, labIPv6) != subnets)) {
			t.Fatalf("plan disagrees with %+v: %+v", want, cfg)
		}
		if replace {
			c.Detach()
			app.Close()
			app = attachLabTUN(t, c, s.Generation)
		}
	}
	edit(false, false, false)
	edit(true, false, true)
	if shortNamesSupported {
		checkLabDNS(t, app, s, "lab-router.", l.routerIP, 15)
	}
	edit(true, true, true)
	checkLabDNS(t, app, s, "web."+labDomain+".", netip.MustParseAddr(labIPv4), 16)
	checkLabSubnet(t, l, app, s, labIPv4, 32400)
	edit(false, true, true)
	checkLabSubnet(t, l, app, s, labIPv6, 32401)
	edit(false, false, true)
	edit(true, true, true)
	id := s.Peers[0].ExitID
	if !c.RequestExit(ExitRequest{Session: s.ExitSession, Serial: 1, ID: id}) {
		t.Fatal("exit rejected")
	}
	s = waitForPlan(t, c, "exit active", func(s Snapshot) bool { return s.ExitSerial == 1 && s.Config.Exit })
	c.Detach()
	app.Close()
	app = attachLabTUN(t, c, s.Generation)
	edit(true, false, false)
	checkLabSubnet(t, l, app, s, exitIPv4, 32402)
	edit(false, false, true)
	checkLabSubnet(t, l, app, s, exitIPv6, 32403)
	edit(true, true, true)
	checkLabDNS(t, app, s, "egress."+labDomain+".", netip.MustParseAddr(exitIPv4), 17)
}
