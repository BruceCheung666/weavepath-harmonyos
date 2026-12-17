package mobile

import (
	"errors"
	"net/netip"
	"slices"
	"testing"

	"tailscale.com/net/dns"
	"tailscale.com/net/tsaddr"
	"tailscale.com/util/dnsname"
	"tailscale.com/wgengine/router"
)

func TestPhysicalDNS(t *testing.T) {
	n := &Network{
		Nameservers: []string{"invalid", "127.0.0.1", "::1", "0.0.0.0", "::", "ff02::1", "fe80::1%wlan0",
			"100.100.100.100", "::ffff:100.100.100.100", "fd7a:115c:a1e0::53"},
		Domains: "Lab.Test.,lab.test . invalid..test\tOffice.TEST",
	}
	for _, link := range []*Network{nil, {}, n} {
		if cfg, err := physicalDNS(link); !errors.Is(err, dns.ErrGetBaseConfigNoResolvers) || len(cfg.Nameservers) > 0 {
			t.Fatalf("missing or recursive base DNS: %+v %v", cfg, err)
		}
	}
	n.Nameservers = append(n.Nameservers, " 192.0.2.53 ", "::ffff:192.0.2.53", "2001:db8::53")
	cfg, err := physicalDNS(n)
	if err != nil || !slices.Equal(cfg.Nameservers, []netip.Addr{netip.MustParseAddr("192.0.2.53"), netip.MustParseAddr("2001:db8::53")}) ||
		!slices.Equal(cfg.SearchDomains, []dnsname.FQDN{"lab.test.", "office.test."}) {
		t.Fatalf("unexpected base DNS: %+v %v", cfg, err)
	}
}

func TestDNSAndRouteOptions(t *testing.T) {
	p := netip.MustParsePrefix
	r := &router.Config{
		LocalAddrs: []netip.Prefix{p("100.70.1.2/32"), p("fd7a:115c:a1e0::1/128")},
		Routes: []netip.Prefix{
			p("0.0.0.0/0"), p("128.0.0.0/1"), p("::/0"), p("8000::/1"), p("224.0.0.0/4"),
			p("100.70.1.3/32"), p("fd7a:115c:a1e0::2/128"),
			p("192.0.2.23/24"), p("192.0.2.96/27"), p("198.51.100.4/32"), p("2001:db8:1::/64"),
		},
		LocalRoutes: []netip.Prefix{p("192.0.2.128/25"), p("2001:db8:1::/65")},
	}
	d := &dns.OSConfig{
		Nameservers:   []netip.Addr{tsaddr.TailscaleServiceIP(), tsaddr.TailscaleServiceIPv6(), tsaddr.TailscaleServiceIP()},
		SearchDomains: []dnsname.FQDN{".", "lab.test.", "office.test.", "lab.test."},
	}
	for _, dnsOn := range []bool{false, true} {
		for _, accept := range []bool{false, true} {
			o := Options{AcceptDNS: dnsOn, AcceptRoutes: accept}
			cfg, err := plan(r, d, o)
			if err != nil || cfg == nil {
				t.Fatalf("plan %+v: %v", o, err)
			}
			wanted := []string{"100.70.1.3/32", "fd7a:115c:a1e0::2/128"}
			if dnsOn {
				if !slices.Equal(cfg.SearchDomains, []string{"lab.test", "office.test"}) ||
					!slices.Equal(cfg.Nameservers, []string{"100.100.100.100", "fd7a:115c:a1e0::53"}) {
					t.Fatalf("DNS %+v", cfg)
				}
				wanted = append(wanted, "100.100.100.100/32", "fd7a:115c:a1e0::53/128")
			} else if len(cfg.SearchDomains)+len(cfg.Nameservers) > 0 {
				t.Fatalf("DNS applied despite opt-out: %+v", cfg)
			}
			var subnets []string
			if accept {
				subnets = []string{"192.0.2.0/25", "198.51.100.4/32", "2001:db8:1:0:8000::/65"}
			}
			wanted = append(wanted, subnets...)
			slices.Sort(wanted)
			slices.Sort(cfg.Routes)
			if !slices.Equal(cfg.Routes, wanted) || !slices.Equal(cfg.Subnets, subnets) {
				t.Fatalf("options %+v: routes %v, subnets %v; want %v", o, cfg.Routes, cfg.Subnets, wanted)
			}
		}
	}
}

func TestDNSAndRouteReconfiguration(t *testing.T) {
	p := netip.MustParsePrefix
	r := &router.Config{
		LocalAddrs: []netip.Prefix{p("100.70.1.2/32")},
		Routes:     []netip.Prefix{p("100.64.0.0/10"), p("2001:db8:1::/64")},
	}
	d := &dns.OSConfig{
		Nameservers:   []netip.Addr{tsaddr.TailscaleServiceIP(), tsaddr.TailscaleServiceIPv6()},
		SearchDomains: []dnsname.FQDN{"first.test."},
	}
	c := New()
	defer c.Stop()
	c.options = Options{AcceptDNS: true, AcceptRoutes: true}
	check := func(generation, nameservers, subnets int) {
		t.Helper()
		if err := c.configure(r, d); err != nil {
			t.Fatal(err)
		}
		cfg := c.snap.Config
		if c.snap.Generation != generation || cfg == nil || len(cfg.Nameservers) != nameservers || len(cfg.Subnets) != subnets {
			t.Fatalf("got generation %d: %+v", c.snap.Generation, cfg)
		}
	}
	check(1, 1, 0)
	check(1, 1, 0)
	d.SearchDomains[0] = "second.test."
	check(2, 1, 0)
	r.Routes = append(r.Routes, p("192.0.2.0/24"))
	check(3, 1, 1)
	previous := d
	d = nil
	check(4, 0, 1)
	d = previous
	check(5, 1, 1)
	r.Routes = r.Routes[:2]
	check(6, 1, 0)
	r.LocalRoutes = []netip.Prefix{p("100.100.100.100/32")}
	check(7, 0, 0)
	if len(c.snap.Config.SearchDomains) != 0 {
		t.Fatal("left stale search suffix after removing the service route")
	}
	r.LocalAddrs = []netip.Prefix{p("192.0.2.3/32")}
	if err := c.configure(r, d); err == nil || c.snap.ConfigError == "" || c.snap.Config != nil {
		t.Fatal("an invalid update must retract the old VPN plan")
	}
}

func TestExitPlanSafety(t *testing.T) {
	p := netip.MustParsePrefix
	r := &router.Config{
		LocalAddrs:  []netip.Prefix{p("100.70.1.2/32"), p("fd7a:115c:a1e0::1/128")},
		Routes:      []netip.Prefix{tsaddr.AllIPv4(), tsaddr.AllIPv6(), p("192.0.2.0/24"), p("100.70.1.3/32"), p("198.51.100.0/24")},
		LocalRoutes: []netip.Prefix{p("192.0.2.0/24"), p("10.0.0.0/8"), p("100.0.0.0/8"), p("fc00::/7"), p("::/0")},
	}
	physical := &Network{NetID: 1, IPs: []string{"192.0.2.5/24", "100.1.2.3/8", "fc00::10/7", "::/0", "bogus"}}
	o := Options{AcceptRoutes: true}
	full := ExitState{ID: "active", Online: false, Offered: false}
	cfg, err := networkPlan(r, nil, o, full, physical)
	if err != nil || !cfg.Exit || !slices.Equal(cfg.Routes, []string{"0.0.0.0/0", "::/0"}) ||
		!slices.Equal(cfg.Subnets, []string{"198.51.100.0/24"}) {
		t.Fatalf("offline exit did not retain the two defaults or counted a physical route: %+v %v", cfg, err)
	}
	full.AllowLAN = true
	cfg, err = networkPlan(r, nil, o, full, physical)
	if err != nil {
		t.Fatal(err)
	}
	for ip, want := range map[string]bool{
		"192.0.2.3": false, "10.1.2.3": true, "100.100.100.100": true, "fd7a:115c:a1e0::53": true,
		"198.51.100.1": true, "203.0.113.1": true, "2001:db8:55::1": true,
	} {
		got := slices.ContainsFunc(cfg.Routes, func(s string) bool { return p(s).Contains(netip.MustParseAddr(ip)) })
		if got != want {
			t.Errorf("route %s: got %v want %v", ip, got, want)
		}
	}
	for _, incomplete := range []*router.Config{
		{LocalAddrs: r.LocalAddrs[:1], Routes: r.Routes},
		{LocalAddrs: r.LocalAddrs[1:], Routes: r.Routes},
		{LocalAddrs: r.LocalAddrs, Routes: r.Routes[:1]},
		{LocalAddrs: r.LocalAddrs, Routes: r.Routes[1:]},
		{LocalAddrs: r.LocalAddrs, Routes: []netip.Prefix{p("0.0.0.0/1"), p("128.0.0.0/1"), tsaddr.AllIPv6()}},
	} {
		if cfg, err := networkPlan(incomplete, nil, o, full, physical); cfg != nil || err == nil {
			t.Fatalf("accepted partial exit plan %+v", cfg)
		}
	}
}
