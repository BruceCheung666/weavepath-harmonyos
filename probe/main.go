//go:build !harmony_release

package main

import "C"
import (
	"net/netip"
	"strings"

	ranges "github.com/tailscale/tailscale-android/libtailscale/ranges_calc"
)

func sampleRoutes() (string, error) {
	allowed := []netip.Prefix{
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
	}
	excluded := []netip.Prefix{netip.MustParsePrefix("100.96.0.0/11")}
	v4, v6, err := ranges.Calculate(allowed, excluded)
	if err != nil {
		return "", err
	}
	var out []string
	for _, p := range append(v4, v6...) {
		out = append(out, p.String())
	}
	return strings.Join(out, ","), nil
}

//export HarmonyRoutes
func HarmonyRoutes() *C.char {
	s, err := sampleRoutes()
	if err != nil {
		return nil
	}
	return C.CString(s)
}
