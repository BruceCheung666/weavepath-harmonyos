package mobile

import (
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"tailscale.com/types/dnstype"
	"tailscale.com/types/netmap"
)

type DNSDetails struct {
	Defaults, Search, Fallback []string
	Routes                     []DNSRoute
}
type DNSRoute struct {
	Domain    string
	Resolvers []string
	Builtin   bool
}

// DoH URLs may contain personal tokens, usernames or tenant-specific paths.
// Only show an IP / literal port or the scheme and authority of the resolver.
func resolverLabels(in []*dnstype.Resolver) []string {
	var names []string
	for _, r := range in {
		if r == nil {
			continue
		}
		label := ""
		if ip, err := netip.ParseAddr(r.Addr); err == nil && ip.Zone() == "" {
			label = ip.String()
		} else if ap, err := netip.ParseAddrPort(r.Addr); err == nil && ap.Addr().Zone() == "" {
			label = ap.String()
		} else if u, err := url.Parse(r.Addr); err == nil && (u.Scheme == "https" || u.Scheme == "http" || u.Scheme == "tls") && u.Hostname() != "" {
			label = u.Scheme + "://" + u.Host
		}
		if label != "" && !slices.Contains(names, label) {
			names = append(names, label)
		}
	}
	return names
}

func dnsDetails(nm *netmap.NetworkMap) *DNSDetails {
	if nm == nil {
		return nil
	}
	d := &DNSDetails{Defaults: resolverLabels(nm.DNS.Resolvers), Search: slices.Clone(nm.DNS.Domains), Fallback: resolverLabels(nm.DNS.FallbackResolvers)}
	for domain, resolvers := range nm.DNS.Routes {
		d.Routes = append(d.Routes, DNSRoute{Domain: domain, Resolvers: resolverLabels(resolvers), Builtin: len(resolvers) == 0})
	}
	slices.SortFunc(d.Routes, func(x, y DNSRoute) int { return strings.Compare(x.Domain, y.Domain) })
	return d
}
