// This overlay adds an accessor without editing Tailscale's resolver or indexes.
package ipnlocal

import (
	"tailscale.com/control/controlclient"
	"tailscale.com/net/dns/resolver"
)

// HarmonyWatchOwner is installed once before Start. The signal must never
// block or re-enter the backend. Ordinary tsnet clients do not opt in.
func (b *LocalBackend) HarmonyWatchOwner(signal func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.harmonyOwnerChanged = signal
}

func (b *LocalBackend) harmonyNewOwnerLocked(st controlclient.Status) bool {
	p := b.pm.CurrentProfile()
	if !p.Valid() || p.ID() == "" || p.UserProfile().ID() == 0 {
		return false // first enrollment
	}
	owner := p.UserProfile().ID()
	if st.Persist.Valid() {
		if id := st.Persist.UserProfile().ID(); id != 0 && id != owner {
			return true
		}
	}
	if nm := st.NetMap; nm != nil && nm.SelfNode.Valid() {
		if id := nm.SelfNode.User(); id != 0 && id != owner {
			return true
		}
	}
	return false
}

// HarmonyMagicDNSHosts returns the live record source used by quad-100.
func (b *LocalBackend) HarmonyMagicDNSHosts() resolver.MagicDNSHosts {
	return magicDNSHosts{b}
}
