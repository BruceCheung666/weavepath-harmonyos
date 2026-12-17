package mobile

import (
	"net/netip"
	"testing"

	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

func TestListedPeers(t *testing.T) {
	st := &ipnstate.Status{Peer: map[key.NodePublic]*ipnstate.PeerStatus{
		key.NewNode().Public(): {
			DNSName: "lab.example.test.", Online: true,
			TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.70.1.7"), netip.MustParseAddr("fd7a:115c:a1e0::7")},
			PeerAPIURL:   []string{"http://100.70.1.7:54321", "http://[fd7a:115c:a1e0::7]:45678", "http://100.70.1.8:1", "http://example.test:123"},
		},
		key.NewNode().Public(): {
			HostName: "aaa", TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.70.1.8")},
			PeerAPIURL: []string{"http://100.70.1.7:2345", "http://user@100.70.1.8:1234"},
		},
		key.NewNode().Public(): {TailscaleIPs: []netip.Addr{netip.MustParseAddr("192.0.2.1")}},
	}}
	rows := listedPeers(st)
	if len(rows) != 2 || rows[0].Name != "lab" || rows[0].DNSName != "lab.example.test" ||
		rows[0].Port4 != 54321 || rows[0].Port6 != 45678 || rows[1].Port4 != 0 || rows[1].DNSName != "" {
		t.Fatalf("bad peer mapping: %+v", rows)
	}
}
