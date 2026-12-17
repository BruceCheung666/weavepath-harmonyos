package mobile

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"tailscale.com/tailcfg"
	"tailscale.com/types/dnstype"
	"tailscale.com/types/netmap"
)

func TestDNSDetails(t *testing.T) {
	nm := &netmap.NetworkMap{DNS: tailcfg.DNSConfig{
		Resolvers:         []*dnstype.Resolver{nil, {Addr: "192.0.2.53"}, {Addr: "192.0.2.53"}, {Addr: "https://token@dns.test/secret?q=token"}},
		FallbackResolvers: []*dnstype.Resolver{{Addr: "[2001:db8::53]:9999"}},
		Domains:           []string{"home.test"},
		Routes:            map[string][]*dnstype.Resolver{"s.example": {{Addr: "192.0.2.8"}}, "a.example": nil, "x.example": {{Addr: "invalid-secret"}}},
	}}
	v := dnsDetails(nm)
	raw, _ := json.Marshal(v)
	if !slices.Equal(v.Defaults, []string{"192.0.2.53", "https://dns.test"}) || v.Fallback[0] != "[2001:db8::53]:9999" ||
		v.Search[0] != "home.test" || v.Routes[0].Domain != "a.example" || !v.Routes[0].Builtin || v.Routes[2].Builtin ||
		strings.Contains(string(raw), "token") || strings.Contains(string(raw), "secret") || dnsDetails(nil) != nil {
		t.Fatal("incorrect or sensitive resolver details")
	}
}
