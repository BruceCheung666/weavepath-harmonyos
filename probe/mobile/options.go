package mobile

import (
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnlocal"
)

// NetworkEdit requires both switches on the wire. Missing values are not a
// request to turn off DNS or routes. The application list stays in ArkTS.
type NetworkEdit struct {
	AcceptDNS    *bool
	AcceptRoutes *bool
}

func (w NetworkEdit) values() Options {
	return Options{AcceptDNS: *w.AcceptDNS, AcceptRoutes: *w.AcceptRoutes}
}

func (o Options) edit() *NetworkEdit {
	return &NetworkEdit{AcceptDNS: &o.AcceptDNS, AcceptRoutes: &o.AcceptRoutes}
}

// editOptions runs in the same loop as account changes and exit selection.
// Do not restart LocalBackend or disturb an existing transfer. The OS TUN
// needs replacement only if configure publishes a different VPN plan.
func (c *Client) editOptions(lb *ipnlocal.LocalBackend, vf *VPNFacade, want Options) string {
	if c.managed.options(want) != want {
		return "网络设置由组织管理"
	}
	c.mu.Lock()
	if c.options == want {
		c.mu.Unlock()
		return ""
	}
	c.editing = true
	c.mu.Unlock()
	// EditPrefs may synchronously call configure. The facade caches both
	// inputs while editing; replay once with the actual accepted values.
	_, err := lb.EditPrefs(&ipn.MaskedPrefs{
		Prefs:      ipn.Prefs{CorpDNS: want.AcceptDNS, RouteAll: want.AcceptRoutes},
		CorpDNSSet: true, RouteAllSet: true,
	})
	p := lb.Prefs()
	c.mu.Lock()
	if p.Valid() {
		c.options = Options{AcceptDNS: p.CorpDNS(), AcceptRoutes: p.RouteAll()}
	}
	actual := c.options
	c.editing = false
	c.mu.Unlock()
	if planErr := vf.ReconfigureVPN(); planErr != nil {
		return "无法安全更新 VPN 路由"
	}
	if err != nil || !p.Valid() || actual != want {
		return "网络设置未全部生效，请检查当前策略"
	}
	return ""
}
