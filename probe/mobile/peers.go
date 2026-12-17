package mobile

import (
	"cmp"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
)

// Only publish addresses assigned to the actual peer. A diagnostic may use
// the declared PeerAPI TCP port but never an arbitrary endpoint or URL.
type Peer struct {
	ID                             tailcfg.StableNodeID
	CanSend, AutoEligible, Mullvad bool   `json:",omitempty"`
	OfflineTarget                  bool   `json:",omitempty"`
	Priority                       int    `json:",omitempty"`
	Country, CountryCode, City     string `json:",omitempty"`
	Name, DNSName                  string
	OS, Owner, Location            string   `json:",omitempty"`
	OwnerName                      string   `json:",omitempty"`
	Mine                           bool     `json:",omitempty"`
	Path, Region                   string   `json:",omitempty"`
	Expired, Favorite              bool     `json:",omitempty"`
	LastSeen, KeyExpiry            int64    `json:",omitempty"`
	Tags, Routes                   []string `json:",omitempty"`
	Online                         bool
	IPv4, IPv6                     string
	Port4, Port6                   uint16
	ExitID                         tailcfg.StableNodeID `json:",omitempty"`
}

func describePeer(st *ipnstate.Status, p *ipnstate.PeerStatus) Peer {
	name, _, _ := strings.Cut(p.DNSName, ".")
	if name == "" {
		name = p.HostName
	}
	row := Peer{ID: p.ID, OS: p.OS, Expired: p.Expired, Name: name, DNSName: strings.TrimSuffix(p.DNSName, "."), Online: p.Online}
	row.CanSend = p.ID != "" && p.Online && !p.Expired && p.TaildropTarget == ipnstate.TaildropTargetAvailable
	if p.ExitNodeOption {
		row.ExitID = p.ID
		row.AutoEligible = p.CapMap.Contains(tailcfg.NodeAttrSuggestExitNode) && !p.Expired
		row.Mullvad = strings.HasSuffix(strings.ToLower(row.DNSName), ".mullvad.ts.net")
		if row.Mullvad && p.Location != nil {
			row.Country, row.CountryCode, row.City, row.Priority = p.Location.Country, p.Location.CountryCode, p.Location.City, p.Location.Priority
		}
	}
	for _, ip := range p.TailscaleIPs {
		if !ip.IsValid() || !tailIP(netip.PrefixFrom(ip, ip.BitLen())) {
			continue
		}
		if ip.Is4() {
			row.IPv4 = ip.String()
		} else {
			row.IPv6 = ip.String()
		}
	}

	if p.Tags != nil && p.Tags.Len() > 0 {
		row.Tags = slices.Clone(p.Tags.AsSlice())
	} else if p.UserID != 0 {
		user := st.User[p.UserID]
		row.Owner, row.OwnerName = user.LoginName, user.DisplayName
		row.Mine = st.Self != nil && p.UserID == st.Self.UserID
	}
	if p.PrimaryRoutes != nil {
		for _, route := range p.PrimaryRoutes.All() {
			if route.IsValid() && route.Bits() > 0 {
				row.Routes = append(row.Routes, route.String())
			}
		}
	}
	if !p.LastSeen.IsZero() {
		row.LastSeen = p.LastSeen.UnixMilli()
	}
	if p.KeyExpiry != nil && !p.KeyExpiry.IsZero() {
		row.KeyExpiry = p.KeyExpiry.UnixMilli()
	}
	if p.Location != nil {
		row.Location = strings.Trim(strings.Join([]string{p.Location.Country, p.Location.City}, " · "), " ·")
	}
	if p.Active {
		row.Path = pathName(p.CurAddr, p.PeerRelay, p.Relay)
		if row.Path == "derp" {
			row.Region = strings.ToUpper(p.Relay)
		}
	}
	return row
}

func listedPeers(st *ipnstate.Status) []Peer {
	return (Management{}).peers(st)
}

func (m Management) peers(st *ipnstate.Status) []Peer {
	var out []Peer
	for _, p := range st.Peer {
		if p == nil || p.ShareeNode {
			continue
		}
		row := describePeer(st, p)
		mine := st.Self != nil && st.Self.UserID == p.UserID
		if (mine && slices.Contains(m.hidden, "current-user")) || (!mine && slices.Contains(m.hidden, "other-users")) ||
			(len(row.Tags) != 0 && slices.Contains(m.hidden, "tagged-devices")) {
			continue
		}
		if row.AutoEligible && !m.allowedSuggestion(row.ID) {
			row.AutoEligible = false
		}
		if row.IPv4 == "" && row.IPv6 == "" {
			continue
		}
		for _, raw := range p.PeerAPIURL {
			u, err := url.Parse(raw)
			if err != nil || u.Scheme != "http" || u.User != nil {
				continue
			}
			a, err := netip.ParseAddrPort(u.Host)
			if err != nil || a.Port() == 0 {
				continue
			}
			switch a.Addr().String() {
			case row.IPv4:
				row.Port4 = a.Port()
			case row.IPv6:
				row.Port6 = a.Port()
			}
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b Peer) int {
		if a.Online != b.Online {
			if a.Online {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.IPv4, b.IPv4), cmp.Compare(a.IPv6, b.IPv6))
	})
	return out
}
