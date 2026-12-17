package mobile

import (
	"errors"
	"net/netip"
	"slices"
	"strings"

	ranges "github.com/tailscale/tailscale-android/libtailscale/ranges_calc"
	"tailscale.com/net/dns"
	"tailscale.com/net/tsaddr"
	"tailscale.com/util/dnsname"
	"tailscale.com/wgengine/router"
)

// Options are supplied at startup and via an acknowledged network-options
// action. RouteAll controls acceptance of peer subnets. Exit choice is separate.
type Options struct {
	AcceptDNS    bool
	AcceptRoutes bool
}

type Config struct {
	Exit          bool
	Addresses     []string
	Routes        []string
	Subnets       []string
	Nameservers   []string
	SearchDomains []string
}

func (a *Config) sameVPN(b *Config) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Exit == b.Exit &&
		slices.Equal(a.Addresses, b.Addresses) && slices.Equal(a.Routes, b.Routes) &&
		slices.Equal(a.Nameservers, b.Nameservers) && slices.Equal(a.SearchDomains, b.SearchDomains)
}

var spaces = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

func tailIP(p netip.Prefix) bool {
	for _, space := range spaces {
		if p.Bits() >= space.Bits() && space.Contains(p.Addr()) {
			return true
		}
	}
	return false
}

func serviceIP(a netip.Addr) bool {
	return a == tsaddr.TailscaleServiceIP() || a == tsaddr.TailscaleServiceIPv6()
}

func validDNSIP(a netip.Addr) bool {
	return a.IsValid() && a.Zone() == "" && a.IsGlobalUnicast()
}

// Recover only DNS from the physical network, never the VPN's own service.
// Never invent a public fallback if the OS cannot provide upstream resolvers.
func physicalDNS(n *Network) (dns.OSConfig, error) {
	var base dns.OSConfig
	if n != nil {
		for _, raw := range n.Nameservers {
			a, err := netip.ParseAddr(strings.TrimSpace(raw))
			a = a.Unmap()
			if err != nil || !validDNSIP(a) || serviceIP(a) || slices.Contains(base.Nameservers, a) {
				continue
			}
			base.Nameservers = append(base.Nameservers, a)
		}
		for _, raw := range strings.Fields(strings.ReplaceAll(n.Domains, ",", " ")) {
			d, err := dnsname.ToFQDN(strings.ToLower(raw))
			if err == nil && d != "." && !slices.Contains(base.SearchDomains, d) {
				base.SearchDomains = append(base.SearchDomains, d)
			}
		}
	}
	if len(base.Nameservers) == 0 {
		return dns.OSConfig{}, dns.ErrGetBaseConfigNoResolvers
	}
	return base, nil
}

func (c *Client) vpnFacade() *VPNFacade {
	vf := &VPNFacade{SetBoth: c.configure, InitialMTU: defaultMTU}
	vf.GetBaseConfigFunc = func() (dns.OSConfig, error) {
		cfg, err := physicalDNS(activeLink.Load())
		if err != nil {
			// wgengine caches routes first, then skips ReconfigureVPN when
			// DNS compilation fails. Keep the routes usable without retaining
			// a stale resolver. A later successful SetDNS replaces the empty
			// config, even if control supplies an explicit global resolver.
			_ = vf.SetDNS(dns.OSConfig{})
			_ = vf.ReconfigureVPN()
		}
		return cfg, err
	}
	return vf
}

func plan(r *router.Config, d *dns.OSConfig, options Options) (*Config, error) {
	return networkPlan(r, d, options, ExitState{}, nil)
}

func networkPlan(r *router.Config, d *dns.OSConfig, options Options, exit ExitState, link *Network) (*Config, error) {
	if r == nil || len(r.LocalAddrs) == 0 {
		return nil, nil
	}
	cfg := &Config{}
	var v4, v6 bool
	for _, p := range r.LocalAddrs {
		if p.IsSingleIP() && tailIP(p) {
			cfg.Addresses = append(cfg.Addresses, p.String())
			v4 = v4 || p.Addr().Is4()
			v6 = v6 || p.Addr().Is6()
		}
	}
	if len(cfg.Addresses) == 0 {
		return nil, errors.New("no local tailnet addresses")
	}
	hasFamily := func(ip netip.Addr) bool {
		return ip.Is4() && v4 || ip.Is6() && !ip.Is4In6() && v6
	}
	// A selected exit and both LocalBackend defaults are required. RouteAll
	// only controls subnets and can never enable a full tunnel by itself.
	cfg.Exit = exit.ID != ""
	if cfg.Exit && (!v4 || !v6 || !slices.Contains(r.Routes, tsaddr.AllIPv4()) ||
		!slices.Contains(r.Routes, tsaddr.AllIPv6())) {
		return nil, errors.New("incomplete dual-stack exit plan")
	}
	local := r.LocalRoutes
	var physical []netip.Prefix
	if cfg.Exit {
		// netmon exposes only this physical link, without loopback or VMs.
		// Restrict any LAN exceptions to on-link prefixes of the current link.
		// Never carry a previous Wi-Fi network's exclusions to another one.
		if link != nil {
			for _, raw := range link.IPs {
				p, err := netip.ParsePrefix(raw)
				if err == nil && p.Bits() > 1 && !p.IsSingleIP() && !p.Addr().Is4In6() &&
					(p.Addr().IsGlobalUnicast() || p.Addr().IsLinkLocalUnicast()) &&
					!slices.ContainsFunc(spaces, p.Overlaps) {
					physical = append(physical, p.Masked())
				}
			}
		}
		local = nil
		if exit.AllowLAN {
			for _, p := range r.LocalRoutes {
				if slices.Contains(physical, p.Masked()) {
					local = append(local, p.Masked())
				}
			}
		}
	}
	var allowed []netip.Prefix
	// Use only the selected routes from LocalBackend. In particular, never
	// reconstruct the route table from peers' unselected AllowedIPs.
	for _, p := range r.Routes {
		p = p.Masked()
		if !hasFamily(p.Addr()) || p.Bits() <= 1 || !p.Addr().IsGlobalUnicast() {
			continue
		}
		// LocalBackend adds direct LAN prefixes to Routes to prevent leaks
		// when LAN access is off. These are not peer subnet advertisements.
		if cfg.Exit && !exit.AllowLAN && slices.Contains(physical, p) {
			continue
		}
		if tailIP(p) || options.AcceptRoutes {
			allowed = append(allowed, p)
		}
	}
	if options.AcceptDNS && d != nil {
		for _, ip := range d.Nameservers {
			ip = ip.Unmap()
			if !validDNSIP(ip) || !hasFamily(ip) || slices.Contains(cfg.Nameservers, ip.String()) {
				continue
			}
			if serviceIP(ip) {
				// Ensure quad-100 always reaches the userspace resolver on TUN.
				allowed = append(allowed, netip.PrefixFrom(ip, ip.BitLen()))
			}
			cfg.Nameservers = append(cfg.Nameservers, ip.String())
		}
		for _, domain := range d.SearchDomains {
			if domain != "" && domain != "." {
				name := domain.WithoutTrailingDot()
				if !slices.Contains(cfg.SearchDomains, name) {
					cfg.SearchDomains = append(cfg.SearchDomains, name)
				}
			}
		}
	}
	r4, r6, err := ranges.Calculate(allowed, local)
	if err != nil {
		return nil, err
	}
	effective := append(r4, r6...)
	for _, p := range effective {
		if p.Bits() <= 1 {
			return nil, errors.New("unexpected default route")
		}
		if !tailIP(p) {
			cfg.Subnets = append(cfg.Subnets, p.String())
		}
	}
	if cfg.Exit {
		// WireGuard still prefers peer and subnet routes. Only the OS route
		// set is collapsed to dual defaults minus approved LAN exceptions.
		r4, r6, err = ranges.Calculate(tsaddr.ExitRoutes(), local)
		if err != nil || len(r4) == 0 || len(r6) == 0 {
			return nil, errors.New("invalid exit route exclusions")
		}
		effective = append(r4, r6...)
	}
	for _, p := range effective {
		cfg.Routes = append(cfg.Routes, p.String())
	}
	// An empty HarmonyOS route array would install default routes.
	if len(cfg.Routes) == 0 {
		return nil, nil
	}
	cfg.Nameservers = slices.DeleteFunc(cfg.Nameservers, func(raw string) bool {
		ip := netip.MustParseAddr(raw)
		return serviceIP(ip) && !slices.ContainsFunc(effective, func(p netip.Prefix) bool { return p.Contains(ip) })
	})
	if len(cfg.Nameservers) == 0 {
		// Never append private suffixes to lookups via an unrelated OS resolver.
		cfg.SearchDomains = nil
	}
	return cfg, nil
}

func (c *Client) configure(r *router.Config, d *dns.OSConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.editing {
		return nil
	}
	if c.nextExit != nil {
		c.snap.Exit = *c.nextExit
		c.nextExit = nil
	}
	cfg, err := networkPlan(r, d, c.options, c.snap.Exit, activeLink.Load())
	c.snap.ConfigError = ""
	if err != nil {
		c.snap.ConfigError = "路由配置无法安全应用"
	}
	if !c.snap.Config.sameVPN(cfg) {
		c.snap.Generation++
		c.snap.Config = cfg
	} else if cfg != nil && !slices.Equal(c.snap.Config.Subnets, cfg.Subnets) {
		// Exit defaults already cover every subnet. Do not briefly release
		// them merely because the peer routes used for accounting changed.
		if err := c.updateSubnets(cfg.Subnets); err != nil {
			return err
		}
		c.snap.Config = cfg
	}
	return err
}
