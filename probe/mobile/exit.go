package mobile

import (
	"net/netip"
	"slices"
	"strings"

	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnauth"
	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
)

// ExitRequest is a one-shot command, never a source of startup preferences.
// A command left by an earlier UI or USB lab session cannot change this one.
type ExitRequest struct {
	Session  string
	Serial   int64
	ID       tailcfg.StableNodeID
	AllowLAN bool
	Auto     bool
	Serve    *bool `json:",omitempty"` // nil selects a remote exit as before
	Use      *bool `json:",omitempty"` // pause or resume the exact choice shown in the UI
}

// Stored in the current profile's upstream prefs, never in a UI preference.
// A paused choice must not appear as the active ID in networkPlan.
type PausedExit struct {
	ID        tailcfg.StableNodeID
	Name      string
	Auto      bool
	AllowLAN  bool
	Available bool
}

type ExitState struct {
	ID       tailcfg.StableNodeID
	Name     string
	AllowLAN bool
	Auto     bool
	Offered  bool
	Online   bool
	Paused   *PausedExit `json:",omitempty"`
}

func describeExit(e *ExitState, st *ipnstate.Status) {
	if st != nil {
		for _, p := range st.Peer {
			if p != nil && p.ID == e.ID {
				e.Name, _, _ = strings.Cut(p.DNSName, ".")
				if e.Name == "" {
					e.Name = p.HostName
				}
				e.Offered, e.Online = p.ExitNodeOption && !p.ShareeNode && !p.Expired, p.Online
				break
			}
		}
	}
}

func (m Management) exitState(prefs ipn.PrefsView, st *ipnstate.Status) ExitState {
	if !prefs.Valid() {
		return ExitState{}
	}
	if prefs.ExitNodeID() == "" {
		prior := prefs.InternalExitNodePrior()
		if prior == "" || prefs.AdvertisesExitNode() || prefs.ExitNodeIP().IsValid() || prefs.AutoExitNode().IsSet() {
			return ExitState{}
		}
		p := &PausedExit{ID: prior, AllowLAN: prefs.ExitNodeAllowLANAccess()}
		if expr, auto := ipn.ParseAutoExitNodeString(prior); auto {
			if expr != ipn.AnyExitNode {
				return ExitState{}
			}
			p.ID, p.Auto = "", true
		} else {
			peer := ExitState{ID: prior}
			describeExit(&peer, st)
			p.Name = peer.Name
		}
		p.Available = m.checkExit(ExitRequest{ID: p.ID, Auto: p.Auto}, st) == ""
		return ExitState{Paused: p}
	}
	e := ExitState{ID: prefs.ExitNodeID(), AllowLAN: prefs.ExitNodeAllowLANAccess(), Auto: prefs.AutoExitNode().IsSet()}
	describeExit(&e, st)
	// Retain the selected ID on withdrawal or disappearance so that the
	// default routes stay in place and the user can explicitly opt out.
	return e
}

func (c *Client) RequestExit(req ExitRequest) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.managed.view
	if req.Use != nil && (req.Serve != nil || (!req.Auto && req.ID == "")) {
		return false
	}
	if m.ExitNode != "" || (req.Serve != nil && *req.Serve && m.HideHosting) ||
		(req.Serve == nil && m.HidePicker && (req.ID != "" || req.Auto)) {
		return false
	}
	if m.LAN != nil && (req.ID != "" || req.Auto) {
		req.AllowLAN = *m.LAN
	}
	if req.Auto && (req.ID != "" || req.Serve != nil) || c.ctx.Err() != nil || req.Session != c.snap.ExitSession || req.Serial <= c.snap.ExitSerial || c.editing || len(c.accounts) != 0 {
		return false
	}
	select {
	case c.exits <- req:
		return true
	default:
		return false
	}
}

func (m Management) allowedSuggestion(id tailcfg.StableNodeID) bool {
	return m.allowed == nil || slices.Contains(m.allowed, string(id))
}

func (m Management) checkExit(req ExitRequest, st *ipnstate.Status) string {
	if req.ID == "" && !req.Auto {
		if req.AllowLAN {
			return "请先选择出口节点"
		}
		return ""
	}
	if st == nil {
		return "正在获取可用出口"
	}
	var v4, v6 bool
	for _, ip := range st.TailscaleIPs {
		v4 = v4 || ip.Is4()
		v6 = v6 || ip.Is6() && !ip.Is4In6()
	}
	if !v4 || !v6 {
		return "本机需要同时具备 Tailscale IPv4 和 IPv6 地址"
	}
	for _, p := range st.Peer {
		if p == nil || !p.ExitNodeOption || !p.Online || p.Expired || p.ID == "" || p.ShareeNode {
			continue
		}
		if (req.Auto && p.CapMap.Contains(tailcfg.NodeAttrSuggestExitNode) && m.allowedSuggestion(p.ID)) || (!req.Auto && p.ID == req.ID) {
			for _, ip := range p.TailscaleIPs {
				if ip.IsValid() && tailIP(netip.PrefixFrom(ip, ip.BitLen())) {
					return ""
				}
			}
		}
	}
	if req.Auto {
		return "当前网络没有可自动选择的在线出口"
	}
	return "出口节点已离线或不再可用"
}

func (m Management) toggleExit(lb *ipnlocal.LocalBackend, req ExitRequest) string {
	st := lb.Status()
	e := m.exitState(lb.Prefs(), st)
	const changed = "出口设置已变化，请重新确认"
	if *req.Use {
		p := e.Paused
		if p == nil || p.ID != req.ID || p.Auto != req.Auto || p.AllowLAN != req.AllowLAN {
			return changed
		}
		if msg := m.checkExit(req, st); msg != "" {
			return msg
		}
	} else if e.ID == "" || e.Auto != req.Auto || (!req.Auto && e.ID != req.ID) || e.AllowLAN != req.AllowLAN {
		return changed
	}
	// This also preserves the upstream "auto:any" expression (not the
	// transiently selected peer) and retains the LAN preference.
	if _, err := lb.SetUseExitNodeEnabled(ipnauth.Self, *req.Use); err != nil {
		return "无法更改出口使用状态，请检查网络策略"
	}
	return ""
}

func (c *Client) applyExit(lb *ipnlocal.LocalBackend, vf *VPNFacade, req ExitRequest) {
	c.mu.Lock()
	if req.Session != c.snap.ExitSession || req.Serial <= c.snap.ExitSerial {
		c.mu.Unlock()
		return
	}
	c.editing = true
	c.mu.Unlock()
	// Never hold c.mu across LocalBackend calls. They can synchronously
	// reconfigure the engine and call back into c.configure.
	msg := "请等待 Tailscale 连接就绪"
	if lb.State() == ipn.Running && req.Serve != nil {
		msg = c.advertiseExit(lb, req)
	} else if lb.State() == ipn.Running && lb.Prefs().AdvertisesExitNode() {
		msg = "请先停止将本机用作出口节点"
	} else if lb.State() == ipn.Running && req.Use != nil {
		msg = c.managed.toggleExit(lb, req)
	} else if lb.State() == ipn.Running {
		msg = c.managed.checkExit(req, lb.Status())
		if msg == "" {
			mp := &ipn.MaskedPrefs{
				Prefs:         ipn.Prefs{ExitNodeID: req.ID, ExitNodeAllowLANAccess: req.AllowLAN},
				ExitNodeIDSet: true, ExitNodeIPSet: true, ExitNodeAllowLANAccessSet: true, AutoExitNodeSet: true,
			}
			if req.Auto {
				// The backend owns live selection, including policy restrictions,
				// link changes and the unresolved exit's blackhole route.
				mp.AutoExitNode = ipn.AnyExitNode
			}
			_, err := lb.EditPrefs(mp)
			if err != nil {
				msg = "无法切换出口节点，请检查网络策略"
			}
		}
	}
	e := c.managed.exitState(lb.Prefs(), lb.Status())
	if msg == "" && req.Serve == nil {
		if req.Use != nil && !*req.Use {
			if p := e.Paused; p == nil || p.ID != req.ID || p.Auto != req.Auto || p.AllowLAN != req.AllowLAN {
				msg = "网络策略未允许暂停出口"
			}
		} else if e.Auto != req.Auto || (!req.Auto && e.ID != req.ID) || e.AllowLAN != req.AllowLAN || e.Paused != nil {
			msg = "网络策略未允许本次出口设置"
		}
	}
	c.mu.Lock()
	c.nextExit = &e
	c.editing = false
	c.mu.Unlock()
	// A change between two exits may have identical system routes.
	_ = vf.ReconfigureVPN()
	host := c.host.refresh(c.ctx, lb, lb.Prefs())
	c.mu.Lock()
	c.snap.ExitHost = host
	c.snap.ExitSerial, c.snap.ExitError = req.Serial, msg
	c.mu.Unlock()
}

func (c *Client) advertiseExit(lb *ipnlocal.LocalBackend, req ExitRequest) string {
	p := lb.Prefs()
	on := *req.Serve
	if req.ID != "" || req.AllowLAN || !p.Valid() {
		return "出口设置无效"
	}
	if on && (p.ExitNodeID() != "" || p.ExitNodeIP().IsValid() || p.AutoExitNode() != "") {
		return "请先停止使用其他出口节点"
	}
	if !on {
		c.host.stopExit()
	}
	// Only the two default routes are ours. Preserve any other advertisements
	// and leave RouteAll, CorpDNS and the local VPN plan unchanged.
	mp := &ipn.MaskedPrefs{AdvertiseRoutesSet: true}
	mp.AdvertiseRoutes = slices.Clone(p.AdvertiseRoutes().AsSlice())
	mp.SetAdvertiseExitNode(on)
	updated, err := lb.EditPrefs(mp)
	if err != nil || !updated.Valid() || updated.AdvertisesExitNode() != on {
		return "未能更新本机出口设置，请检查网络策略"
	}
	return ""
}
