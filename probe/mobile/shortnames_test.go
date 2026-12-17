//go:build harmony_dns && !ohos

package mobile

import (
	"net/netip"
	"testing"

	"tailscale.com/net/dns/resolver"
	"tailscale.com/tailcfg"
	"tailscale.com/types/netmap"
	"tailscale.com/util/dnsname"
)

type labHosts struct{ resolver.MagicDNSHosts }

func (labHosts) LookupHost(name dnsname.FQDN) ([]netip.Addr, bool) {
	if name == "printer.lab.test." {
		return []netip.Addr{netip.MustParseAddr("100.70.1.3")}, true
	}
	return nil, false
}

func TestShortNamePolicy(t *testing.T) {
	var current *netmap.NetworkMap
	h := shortNameHosts{labHosts{}, func() *netmap.NetworkMap { return current }}
	check := func(name dnsname.FQDN, want bool) {
		t.Helper()
		if _, ok := h.LookupHost(name); ok != want {
			t.Fatalf("name %q: got %v want %v", name, ok, want)
		}
	}
	check("printer.", false)
	current = &netmap.NetworkMap{
		SelfNode: (&tailcfg.Node{Name: "phone.lab.test."}).View(),
		DNS:      tailcfg.DNSConfig{Proxied: true, Domains: []string{"other.test"}},
	}
	check("printer.", false)
	current.DNS.Domains = []string{"LAB.TEST."}
	check("printer.", true)
	check("printer.other.", false)
	check("unknown.", false)
	check("printer.lab.test.", true)
	current.DNS.Proxied = false
	check("printer.", false)
	check("printer.lab.test.", true)
}
