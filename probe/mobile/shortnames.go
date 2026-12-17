//go:build ohos || harmony_dns

package mobile

import (
	"net"
	"net/netip"
	"slices"
	"strings"

	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/net/dns/resolver"
	"tailscale.com/types/netmap"
	"tailscale.com/util/dnsname"
	"tailscale.com/wgengine/netstack"
)

const shortNamesSupported = true

func watchOwner(lb *ipnlocal.LocalBackend, signal func()) { lb.HarmonyWatchOwner(signal) }

func releaseExitUDP(ns *netstack.Impl, dst netip.Addr) { ns.HarmonyReleaseUDP(dst) }
func drainNetstack(ns *netstack.Impl)                  { ns.HarmonyDrain() }

// HarmonyOS can send a single-label DNS query without applying the VPN's
// searchDomains. Delegate answers, reverse lookups, address family policy and
// changes to Tailscale's live indexes. Do not cache a separate copy of peers.
type shortNameHosts struct {
	resolver.MagicDNSHosts
	netMap func() *netmap.NetworkMap
}

func (h shortNameHosts) LookupHost(name dnsname.FQDN) ([]netip.Addr, bool) {
	if name.NumLabels() != 1 || dnsname.ValidLabel(name.WithoutTrailingDot()) != nil {
		return h.MagicDNSHosts.LookupHost(name)
	}
	nm := h.netMap()
	if nm == nil || !nm.DNS.Proxied {
		return nil, false
	}
	suffix := nm.MagicDNSSuffix()
	if suffix == "" || !slices.ContainsFunc(nm.DNS.Domains, func(domain string) bool {
		return strings.EqualFold(strings.TrimSuffix(domain, "."), suffix)
	}) {
		return nil, false
	}
	fqdn, err := dnsname.ToFQDN(string(name) + suffix)
	if err != nil {
		return nil, false
	}
	return h.MagicDNSHosts.LookupHost(fqdn)
}

func installShortNames(lb *ipnlocal.LocalBackend, r *resolver.Resolver) {
	r.SetMagicDNSHosts(shortNameHosts{lb.HarmonyMagicDNSHosts(), func() *netmap.NetworkMap {
		if p := lb.Prefs(); !p.Valid() || !p.CorpDNS() {
			return nil
		}
		return lb.NetMapNoPeers()
	}})
}

func installExitDNS(r *resolver.Resolver, host *exitHost) {
	r.HarmonyExitResolver = func() *net.Resolver {
		if host.running() == nil {
			return nil
		}
		return &net.Resolver{PreferGo: true, Dial: host.dialDNS}
	}
}
