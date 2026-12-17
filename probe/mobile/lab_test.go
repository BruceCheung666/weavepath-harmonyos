//go:build !ohos

package mobile

import (
	"context"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/net/netns"
	"tailscale.com/net/tsaddr"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
)

const (
	labDomain = "harmony.test"
	labIPv4   = "198.51.100.42"
	labIPv6   = "2001:db8:44::42"
	exitIPv4  = "203.0.113.42"
	exitIPv6  = "2001:db8:55::42"
)

type lab struct {
	ctrl     *testcontrol.Server
	router   *tsnet.Server
	key      key.NodePublic
	routerIP netip.Addr
	routes   []netip.Prefix
}

func labDNS() *tailcfg.DNSConfig {
	return &tailcfg.DNSConfig{
		Proxied: true, Domains: []string{labDomain},
		ExtraRecords: []tailcfg.DNSRecord{
			{Name: "web." + labDomain, Type: "A", Value: labIPv4},
			{Name: "egress." + labDomain, Type: "A", Value: exitIPv4},
		},
	}
}

// Start a disposable tailnet. The Tailscale routing engine and WireGuard
// transport are real. Control, DERP, STUN and both example subnets stay local.
func startLab(t *testing.T) *lab {
	t.Helper()
	ctrl := labControl(t, true)
	l := labRouter(t, ctrl, "lab-router")
	l.routes = []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("2001:db8:44::/64")}
	l.advertise(t, l.routes)
	return l
}

func labControl(t *testing.T, allOnline bool) *testcontrol.Server {
	t.Helper()
	netns.SetEnabled(false)
	t.Cleanup(func() { netns.SetEnabled(true) })
	ctrl := &testcontrol.Server{
		DERPMap:        integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"),
		MagicDNSDomain: labDomain, DNSConfig: labDNS(), AllOnline: allOnline,
		Logf: logger.Discard,
	}
	ctrl.HTTPTestServer = httptest.NewServer(ctrl)
	t.Cleanup(ctrl.HTTPTestServer.Close)
	return ctrl
}

func labRouter(t *testing.T, ctrl *testcontrol.Server, name string) *lab {
	t.Helper()
	s := &tsnet.Server{
		Dir: t.TempDir(), ControlURL: ctrl.HTTPTestServer.URL, Hostname: name,
		Store: new(mem.Store), Ephemeral: true, UserLogf: logger.Discard,
	}
	t.Cleanup(func() { s.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	status, err := s.Up(ctx)
	if err != nil {
		t.Fatal(err)
	}
	l := &lab{ctrl: ctrl, router: s, key: status.Self.PublicKey}
	for _, ip := range status.TailscaleIPs {
		if ip.Is4() {
			l.routerIP = ip
		}
	}
	return l
}

func (l *lab) online(online bool) {
	n := l.ctrl.Node(l.key)
	n.Online = &online
	l.ctrl.UpdateNode(n)
}

func (l *lab) withExit() []netip.Prefix {
	return append(append([]netip.Prefix(nil), l.routes...), tsaddr.ExitRoutes()...)
}

func (l *lab) advertise(t *testing.T, routes []netip.Prefix) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	lc, err := l.router.LocalClient()
	if err != nil {
		t.Fatal(err)
	}
	_, err = lc.EditPrefs(ctx, &ipn.MaskedPrefs{Prefs: ipn.Prefs{AdvertiseRoutes: routes}, AdvertiseRoutesSet: true})
	if err != nil {
		t.Fatal(err)
	}
	l.ctrl.SetSubnetRoutes(l.key, routes)
}
