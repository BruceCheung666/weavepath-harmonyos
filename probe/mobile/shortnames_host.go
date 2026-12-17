//go:build !ohos && !harmony_dns

package mobile

import (
	"net/netip"

	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/net/dns/resolver"
	"tailscale.com/wgengine/netstack"
)

// Ordinary host tests work with an unmodified Tailscale checkout.
// build.sh runs the full suite with the same DNS overlay as the device.
const shortNamesSupported = false

func watchOwner(*ipnlocal.LocalBackend, func()) {}

func releaseExitUDP(*netstack.Impl, netip.Addr) {}
func drainNetstack(*netstack.Impl)              {}

func installShortNames(*ipnlocal.LocalBackend, *resolver.Resolver) {}

func installExitDNS(*resolver.Resolver, *exitHost) {}
