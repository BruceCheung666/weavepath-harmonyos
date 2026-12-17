package mobile

import (
	"context"
	"net/netip"
	"slices"

	"go4.org/netipx"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/net/tsaddr"
	"tailscale.com/types/views"
)

type PublishedRoute struct {
	Prefix           string
	Approved, Active bool
}

type SubnetHostState struct {
	Routes      []PublishedRoute
	Suggestions []string
}

var notForSubnet = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("224.0.0.0/3"),
	netip.MustParsePrefix("::/96"), netip.MustParsePrefix("::ffff:0:0/96"),
	netip.MustParsePrefix("fe80::/10"), netip.MustParsePrefix("ff00::/8"),
	tsaddr.CGNATRange(), spaces[1],
}

// Reject broad prefixes spanning a reserved range, not just destinations
// inside it. Never turn an invalid subnet into an exit advertisement.
func publishable(p netip.Prefix) bool {
	return p.IsValid() && p.Bits() > 0 && p == p.Masked() && p.Addr().IsGlobalUnicast() &&
		!p.Addr().Is4In6() && !slices.ContainsFunc(notForSubnet, p.Overlaps)
}

func suggestedSubnets(link *Network) []string {
	var result []string
	if link == nil || link.NetID <= 0 {
		return nil
	}
	for _, raw := range link.IPs {
		p, err := netip.ParsePrefix(raw)
		p = p.Masked()
		if err == nil && !p.IsSingleIP() && p.Addr().IsPrivate() && publishable(p) && !slices.Contains(result, p.String()) {
			result = append(result, p.String())
		}
	}
	return result
}

func (c *Client) editSubnet(lb *ipnlocal.LocalBackend, req ActionRequest) string {
	prev := lb.Prefs()
	if !prev.Valid() {
		return "当前账号尚未就绪"
	}
	routes := slices.Clone(prev.AdvertiseRoutes().AsSlice())
	if req.Old != "" {
		old, err := netip.ParsePrefix(req.Old)
		if err != nil || old.Bits() == 0 || !slices.Contains(routes, old) {
			return "原有网段已变化，请重新选择"
		}
		routes = slices.DeleteFunc(routes, func(p netip.Prefix) bool { return p == old })
	}
	if req.Action == "publish-route" {
		p, err := netip.ParsePrefix(req.Value)
		if err != nil || !publishable(p) {
			return "请输入规范的 IPv4 或 IPv6 网段，不能包含保留地址或默认路由"
		}
		if slices.Contains(routes, p) {
			return "这个网段已经发布"
		}
		routes = append(routes, p)
	} else if req.Old == "" || req.Value != "" {
		return "请选择要停止发布的网段"
	}
	mp := &ipn.MaskedPrefs{AdvertiseRoutesSet: true}
	mp.AdvertiseRoutes = routes
	// Tear down old flows on withdrawal or replacement. The exit role and
	// its internet sockets have a separate lifetime.
	if req.Old != "" {
		c.host.stopSubnets()
	}
	changed, err := lb.EditPrefs(mp)
	if err != nil || !changed.Valid() || changed.AdvertisesExitNode() != prev.AdvertisesExitNode() ||
		!views.SliceEqualAnyOrder(views.SliceOf(routes), changed.AdvertiseRoutes()) {
		return "未能更新子网，请检查当前网络的路由策略"
	}
	return ""
}

func (h *exitHost) stopSubnets() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if old := h.subnets.Swap(nil); old != nil {
		old.cancel()
	}
}

// Reconcile the local intent and the server's exact AllowedIPs. An approved
// exit default must never authorize a private subnet. The WireGuard ACL has
// already filtered each inbound packet before it reaches the stream handler.
func (h *exitHost) refreshSubnets(ctx context.Context, lb *ipnlocal.LocalBackend, prefs ipn.PrefsView) SubnetHostState {
	link := activeLink.Load()
	view := SubnetHostState{Suggestions: suggestedSubnets(link)}
	nm := lb.NetMapNoPeers()
	h.mu.Lock()
	defer h.mu.Unlock()
	ready := prefs.Valid() && !prefs.ShieldsUp() && lb.State() == ipn.Running &&
		link != nil && link.NetID > 0 && h.attached.Load() && ctx.Err() == nil
	var active []netip.Prefix
	if prefs.Valid() {
		for _, p := range prefs.AdvertiseRoutes().All() {
			if p.Bits() == 0 {
				continue
			}
			approved := publishable(p) && nm != nil && nm.SelfNode.Valid() && slices.Contains(nm.SelfNode.AllowedIPs().AsSlice(), p)
			row := PublishedRoute{Prefix: p.String(), Approved: approved, Active: ready && approved}
			view.Routes = append(view.Routes, row)
			if row.Active {
				active = append(active, p)
			}
		}
	}
	old := h.subnets.Load()
	if old != nil && old.link == link && old.ctx.Err() == nil && slices.Equal(old.routes, active) {
		return view
	}
	if old != nil {
		h.subnets.Store(nil)
		old.cancel()
	}
	if len(active) > 0 {
		child, cancel := context.WithCancel(ctx)
		h.subnets.Store(&exitRun{ctx: child, cancel: cancel, lb: lb, link: link, routes: active})
	}
	return view
}

func reservedSubnetAddress(p netip.Prefix, ip netip.Addr) bool {
	return ip.Is4() && p.Bits() <= 30 && (ip == p.Masked().Addr() || ip == netipx.PrefixLastIP(p))
}

func subnetTarget(link *Network, allowed []netip.Prefix, dst netip.AddrPort) bool {
	ip := dst.Addr()
	if link == nil || !dst.IsValid() || dst.Port() == 0 || !ip.IsGlobalUnicast() || ip.Zone() != "" || ip.Is4In6() ||
		tsaddr.IsTailscaleIP(ip) || serviceIP(ip) {
		return false
	}
	for _, raw := range link.IPs {
		p, err := netip.ParsePrefix(raw)
		if err == nil && (ip == p.Addr() || reservedSubnetAddress(p, ip)) {
			return false
		}
	}
	for _, p := range allowed {
		if publishable(p) && p.Contains(ip) && !reservedSubnetAddress(p, ip) {
			return true
		}
	}
	return false
}

func (h *exitHost) activeSubnets() *exitRun {
	r := h.subnets.Load()
	if r == nil || r.ctx.Err() != nil || !h.attached.Load() || r.link != activeLink.Load() || r.lb.State() != ipn.Running {
		return nil
	}
	nm, p := r.lb.NetMapNoPeers(), r.lb.Prefs()
	if nm == nil || !nm.SelfNode.Valid() || !p.Valid() || p.ShieldsUp() {
		return nil
	}
	for _, route := range r.routes {
		if !slices.Contains(nm.SelfNode.AllowedIPs().AsSlice(), route) || !slices.Contains(p.AdvertiseRoutes().AsSlice(), route) {
			return nil
		}
	}
	return r
}
