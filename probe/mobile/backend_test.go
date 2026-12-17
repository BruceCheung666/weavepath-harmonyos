package mobile

import (
	"net/netip"
	"tailscale.com/wgengine/router"
	"testing"
)

func TestPlan(t *testing.T) {
	p := netip.MustParsePrefix
	r := &router.Config{
		LocalAddrs:  []netip.Prefix{p("100.70.1.2/32"), p("fd7a:115c:a1e0::1/128")},
		Routes:      []netip.Prefix{p("0.0.0.0/0"), p("::/0"), p("192.168.0.0/16"), p("100.64.0.0/10"), p("fd7a:115c:a1e0::/48")},
		LocalRoutes: []netip.Prefix{p("100.96.0.0/11")},
	}
	cfg, err := plan(r, nil, Options{})
	if err != nil || len(cfg.Addresses) != 2 || len(cfg.Routes) != 2 || cfg.Routes[0] != "100.64.0.0/11" || cfg.Routes[1] != "fd7a:115c:a1e0::/48" {
		t.Fatalf("plan %#v %v", cfg, err)
	}
	c := New()
	defer c.Stop()
	for range 2 {
		if err := c.configure(r, nil); err != nil {
			t.Fatal(err)
		}
	}
	if c.snap.Generation != 1 {
		t.Fatal("duplicate reconfiguration")
	}
	r.Routes = r.Routes[:3]
	if err := c.configure(r, nil); err != nil || c.snap.Config != nil || c.snap.Generation != 2 {
		t.Fatalf("empty route plan: %+v %v", c.snap, err)
	}
	if c.Attach(1, -1) == nil {
		t.Fatal("stale generation accepted")
	}
}
func TestLoginDestination(t *testing.T) {
	if !authURL("https://login.tailscale.com/a/test") {
		t.Fatal("official URL rejected")
	}
	for _, s := range []string{"http://login.tailscale.com/a/test", "https://login.tailscale.com.example.org/", "https://x@login.tailscale.com/a/test", "file:///tmp"} {
		if authURL(s) {
			t.Fatal("accepted", s)
		}
	}
}
