//go:build !ohos

package mobile

import (
	"context"
	"net/netip"
	"slices"
	"testing"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/net/tsaddr"
)

func TestSubnetPolicy(t *testing.T) {
	for _, raw := range []string{"0.0.0.0/0", "::/0", "10.0.0.1/24", "127.0.0.0/8", "224.0.0.0/4", "169.254.0.0/16", "100.64.0.0/10", "100.0.0.0/8", "fd7a:115c:a1e0::/48", "fe80::/64", "::1/128", "::ffff:10.0.0.1/128", "ff00::/8"} {
		if publishable(netip.MustParsePrefix(raw)) {
			t.Fatal("unsafe prefix", raw)
		}
	}
	n := &Network{NetID: 8, IPs: []string{"10.1.2.3/24", "fd01:ab::3/64", "192.0.2.7/32", "100.64.1.3/32"}}
	if !slices.Equal(suggestedSubnets(n), []string{"10.1.2.0/24", "fd01:ab::/64"}) {
		t.Fatal("invalid suggestions")
	}
	routes := []netip.Prefix{netip.MustParsePrefix("10.1.2.0/24"), netip.MustParsePrefix("fd01:ab::/64")}
	for _, raw := range []string{"10.1.2.0:9", "10.1.2.255:9", "10.1.2.2:0", "10.1.2.3:9", "10.1.3.2:400", "[fd01:ab::3]:80", "[fd02::2]:80", "100.100.100.100:53", "127.0.0.1:443", "[::ffff:10.1.2.2]:443"} {
		if subnetTarget(n, routes, netip.MustParseAddrPort(raw)) {
			t.Fatal("should not forward", raw)
		}
	}
	for _, raw := range []string{"10.1.2.4:443", "[fd01:ab::2]:53"} {
		addr := netip.MustParseAddrPort(raw)
		if !subnetTarget(n, routes, addr) || internetTarget(n, addr) {
			t.Fatal("incorrect target policy", raw)
		}
	}
}

func TestServeSubnets(t *testing.T) {
	fixture, closeAll, err := exitFixture()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeAll)
	n := testNetwork(t)
	n.IPs = []string{"203.0.113.1/24", "2001:db8:55::10/64"}
	n.exitTest = fixture
	l := startLab(t)
	n.controlURL = l.ctrl.HTTPTestServer.URL
	c := labClient(t, n)
	s := waitAccount(t, c, "Running", 0, 1)
	attachLabTUN(t, c, s.Generation)
	self := waitHost(t, l, false)
	v4, v6 := netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8:55::/64")
	edit := func(old, val string) {
		t.Helper()
		action := "publish-route"
		if val == "" {
			action = "withdraw-route"
		}
		s = deviceAction(t, c, s, ActionRequest{Action: action, Old: old, Value: val})
	}
	edit("", v4.String())
	edit("", v6.String())
	if len(s.SubnetHost.Routes) != 2 || s.SubnetHost.Routes[0].Approved || s.ExitHost.Advertising || c.host.activeSubnets() != nil {
		t.Fatal("routes must be pending")
	}
	for end := time.Now().Add(8 * time.Second); ; {
		got := l.ctrl.Node(self.Key).Hostinfo.RoutableIPs().AsSlice()
		if slices.Contains(got, v4) && slices.Contains(got, v6) {
			break
		}
		if time.Now().After(end) {
			t.Fatal("control missing advertised routes")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Full-tunnel approval alone must not open the on-link subnet.
	l.ctrl.SetSubnetRoutes(self.Key, tsaddr.ExitRoutes())
	serve := func(enable bool) {
		t.Helper()
		req := ExitRequest{Session: s.ExitSession, Serial: s.ExitSerial + 1, Serve: &enable}
		if !c.RequestExit(req) {
			t.Fatal("exit command rejected")
		}
		s = waitForPlan(t, c, "host transition", func(s Snapshot) bool { return s.ExitSerial == req.Serial && s.ExitHost.Active == enable })
		if s.ExitError != "" || len(s.SubnetHost.Routes) != 2 {
			t.Fatal("exit overwrote subnets", s.ExitError)
		}
	}
	serve(true)
	if c.host.activeSubnets() != nil || s.SubnetHost.Routes[1].Active {
		t.Fatal("exit bypassed subnet approval")
	}
	if _, out := c.host.open("tcp", netip.MustParseAddrPort(hostTest4)); out != nil {
		out.Close()
		t.Fatal("exit opened a local service")
	}
	l.ctrl.SetSubnetRoutes(self.Key, append(tsaddr.ExitRoutes(), v4))
	s = waitForPlan(t, c, "only IPv4 approved", func(s Snapshot) bool {
		return len(s.SubnetHost.Routes) == 2 && s.SubnetHost.Routes[0].Active && !s.SubnetHost.Routes[1].Active
	})
	if _, out := c.host.open("tcp", netip.MustParseAddrPort(hostTest6)); out != nil {
		out.Close()
		t.Fatal("partial approval opened IPv6")
	}
	serve(false)
	l.ctrl.SetSubnetRoutes(self.Key, []netip.Prefix{v4, v6})
	s = waitForPlan(t, c, "both routes approved", func(s Snapshot) bool {
		return len(s.SubnetHost.Routes) == 2 && s.SubnetHost.Routes[0].Active && s.SubnetHost.Routes[1].Active
	})
	if c.host.running() != nil || s.ExitHost.Active || s.Config.Exit {
		t.Fatal("subnet advertising enabled exit")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	lc, err := l.router.LocalClient()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lc.EditPrefs(ctx, &ipn.MaskedPrefs{Prefs: ipn.Prefs{RouteAll: true}, RouteAllSet: true}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{hostTest4, hostTest6} {
		for !l.router.Sys().Dialer.Get().UseNetstackForIP(netip.MustParseAddrPort(raw).Addr()) {
			if ctx.Err() != nil {
				t.Fatal("peer hasn't installed route", raw)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	held := hostFlow(t, l, "tcp", hostTest4)
	hostFlow(t, l, "udp", hostTest4).Close()
	hostFlow(t, l, "tcp", hostTest6).Close()
	hostFlow(t, l, "udp", hostTest6).Close()
	s = waitForPlan(t, c, "forwarded payload", func(s Snapshot) bool {
		return s.HostTraffic != nil && s.HostTraffic.Sent >= 128 && s.HostTraffic.Received >= 128
	})
	old := c.host.subnets.Load()
	l.ctrl.SetSubnetRoutes(self.Key, []netip.Prefix{v6})
	s = waitForPlan(t, c, "revoke IPv4", func(s Snapshot) bool { return !s.SubnetHost.Routes[0].Active && s.SubnetHost.Routes[1].Active })
	requireDrained(t, old)
	requireHostBlocked(t, held)
	s = deviceAction(t, c, s, ActionRequest{Action: "shields", Enabled: true})
	if s.SubnetHost.Routes[1].Active || c.host.activeSubnets() != nil {
		t.Fatal("shield left forwarding active")
	}
	s = deviceAction(t, c, s, ActionRequest{Action: "shields"})
	if !s.SubnetHost.Routes[1].Active {
		t.Fatal("did not resume")
	}
	edit(v4.String(), "203.0.113.64/26")
	if len(s.SubnetHost.Routes) != 2 {
		t.Fatal("edit removed another subnet")
	}
	stopClient(t, c)
	c = labClient(t, n)
	s = waitAccount(t, c, "Running", 0, 1)
	if len(s.SubnetHost.Routes) != 2 || s.SubnetHost.Routes[0].Active {
		t.Fatal("restore without TUN")
	}
	attachLabTUN(t, c, s.Generation)
	s = waitForPlan(t, c, "reconnected subnet", func(s Snapshot) bool { return c.host.activeSubnets() != nil })
	edit(v6.String(), "")
	edit("203.0.113.64/26", "")
	if len(s.SubnetHost.Routes) != 0 || c.host.activeSubnets() != nil {
		t.Fatal("withdrawal left forwarding active")
	}
}
