//go:build !ohos

package mobile

import (
	"context"
	"encoding/json"
	"math"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"tailscale.com/health"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/tailcfg/nodecap"
	"tailscale.com/types/key"
	"tailscale.com/types/views"
)

func TestTailnetOwnerHelp(t *testing.T) {
	self := &ipnstate.PeerStatus{CapMap: tailcfg.NodeCapMap{nodecap.Admin: nil}}
	st := &ipnstate.Status{Self: self, Peer: map[key.NodePublic]*ipnstate.PeerStatus{
		key.NewNode().Public(): {CapMap: tailcfg.NodeCapMap{nodecap.Owner: nil}},
	}}
	owns := func() bool { return localDevice(st, ipn.NewPrefs().View(), nil).TailnetOwner }
	if owns() {
		t.Fatal("admin or a different device incorrectly granted owner help")
	}
	self.CapMap[nodecap.Owner] = nil
	if !owns() {
		t.Fatal("owner help missing")
	}
	self.CapMap = nil
	if owns() {
		t.Fatal("owner help retained after capability change")
	}
}

func TestHealthWarningDependencies(t *testing.T) {
	st := &ipnstate.Status{Self: &ipnstate.PeerStatus{}}
	h := &health.State{Warnings: map[health.WarnableCode]health.UnhealthyState{
		"network-status":     {ImpactsConnectivity: true},
		"no-derp-connection": {Severity: health.SeverityHigh, DependsOn: []health.WarnableCode{"network-status"}},
		"control-health.private-id": {Severity: health.SeverityHigh, Text: "private-text",
			PrimaryAction: &health.UnhealthyStateAction{URL: "https://private.example"}},
		"control-health.private-other": {Severity: health.SeverityHigh},
		"is-using-unstable-version":    {}, "wantrunning-false": {},
	}}
	project := func() *LocalDevice { return localDevice(st, ipn.NewPrefs().View(), h) }
	view := project()
	if !slices.Equal(view.Health, []string{"network-status", "other"}) ||
		!slices.Equal(view.HealthHigh, []string{"other"}) || !slices.Equal(view.HealthImpacts, []string{"network-status"}) {
		t.Fatalf("unexpected health state: %+v", view)
	}
	if raw, _ := json.Marshal(view); strings.Contains(string(raw), "private") {
		t.Fatal("private control data in health status")
	}
	delete(h.Warnings, "network-status")
	if !slices.Contains(project().HealthHigh, "no-derp-connection") {
		t.Fatal("missing independent high warning")
	}
	h.Warnings["warming-up"] = health.UnhealthyState{}
	view = project()
	if !slices.Equal(view.Health, []string{"warming-up"}) || len(view.HealthHigh)+len(view.HealthImpacts) != 0 {
		t.Fatal("warnings during warm-up")
	}
	h = nil
	if len(project().Health) > 0 {
		t.Fatal("warnings without a tracker")
	}
}

func TestDeviceProjection(t *testing.T) {
	now := time.Now()
	routes := views.SliceOf([]netip.Prefix{netip.MustParsePrefix("10.21.0.0/16"), netip.MustParsePrefix("::/0")})
	node := &ipnstate.PeerStatus{ID: "n1", UserID: 1, OS: "linux", DNSName: "lab.example.test.", Online: true,
		LastSeen: now, KeyExpiry: &now, CurAddr: "192.0.2.1:8999", Active: true, PrimaryRoutes: &routes, PeerRelay: "relay-private",
		TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.70.1.7")}}
	st := &ipnstate.Status{Self: node, User: map[tailcfg.UserID]tailcfg.UserProfile{1: {LoginName: "user@example.test", DisplayName: "A User"}}, Peer: map[key.NodePublic]*ipnstate.PeerStatus{
		key.NewNode().Public(): node, key.NewNode().Public(): {ID: "hidden", ShareeNode: true, TailscaleIPs: node.TailscaleIPs}}}
	p := listedPeers(st)
	if len(p) != 1 || p[0].Path != "peer-relay" || p[0].Owner != "user@example.test" || p[0].LastSeen != now.UnixMilli() || p[0].KeyExpiry != now.UnixMilli() || len(p[0].Routes) != 1 || p[0].Routes[0] != "10.21.0.0/16" {
		t.Fatalf("bad peer projection %+v", p)
	}
	if !p[0].Mine || p[0].OwnerName != "A User" {
		t.Fatal("lost peer grouping information")
	}
	tagged := *node
	tags := views.SliceOf([]string{"tag:gateway"})
	tagged.Tags = &tags
	if v := describePeer(st, &tagged); v.Owner != "" || v.OwnerName != "" || v.Mine || len(v.Tags) != 1 {
		t.Fatal("tagged devices must not inherit personal information")
	}
	d := localDevice(st, ipn.NewPrefs().View(), &health.State{Warnings: map[health.WarnableCode]health.UnhealthyState{"network-status": {Text: "private-args"}, "https://private": {}}})
	if d.Node.OS != "HarmonyOS" || len(d.Health) != 2 || d.Health[0] != "network-status" || d.Health[1] != "other" {
		t.Fatal("bad local status")
	}
	raw, _ := json.Marshal(d)
	if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "192.0.2.") {
		t.Fatal("sensitive diagnostics in projection")
	}
	if pathName("direct", "", "abc") != "direct" || pathName("", "", "abc") != "derp" {
		t.Fatal("path classification")
	}
}

func deviceAction(t *testing.T, c *Client, s Snapshot, req ActionRequest) Snapshot {
	t.Helper()
	req.Session, req.Serial = s.ExitSession, s.Action.Serial+1
	if !c.RequestAction(req) {
		t.Fatalf("rejected %s", req.Action)
	}
	s = waitForPlan(t, c, req.Action, func(s Snapshot) bool { return s.Action.Serial == req.Serial })
	if s.Action.Error != "" || c.RequestAction(req) {
		t.Fatalf("action %s: %q or duplicate accepted", req.Action, s.Action.Error)
	}
	return s
}

func stopClient(t *testing.T, c *Client) {
	t.Helper()
	c.Stop()
	select {
	case <-c.Done():
	case <-time.After(8 * time.Second):
		t.Fatal("backend shutdown stalled")
	}
}

func TestPingHistory(t *testing.T) {
	s := PingState{}
	const endpoint = "192.0.2.99:256"
	s.record(&ipnstate.PingResult{DERPRegionID: 2, DERPRegionCode: "sea", LatencySeconds: .03128}, nil)
	s.record(&ipnstate.PingResult{PeerRelay: endpoint, LatencySeconds: .0042}, nil)
	s.record(nil, context.DeadlineExceeded)
	s.record(&ipnstate.PingResult{Endpoint: endpoint, DERPRegionCode: "old"}, nil)
	s.record(&ipnstate.PingResult{Err: endpoint}, nil)
	s.record(&ipnstate.PingResult{LatencySeconds: math.NaN()}, nil)
	if s.Path != "direct" || s.Region != "" ||
		!slices.Equal(s.Times, []float64{31.3, 4.2, -1, 0, -1, -1}) ||
		!slices.Equal(s.Paths, []PingPath{{"derp", "SEA"}, {"peer-relay", ""}, {}, {"direct", ""}, {}, {}}) {
		t.Fatalf("history: %+v", s)
	}
	if data, err := json.Marshal(s); err != nil || strings.Contains(string(data), endpoint) {
		t.Fatal("invalid or sensitive ping results")
	}
}

func TestDeviceActions(t *testing.T) {
	n := testNetwork(t)
	l := startLab(t)
	n.controlURL = l.ctrl.HTTPTestServer.URL
	c := labClient(t, n)
	s := waitAccount(t, c, "Running", 0, 1)
	id := l.ctrl.Node(l.key).StableID
	if s.Local == nil || s.Local.Node.ID == "" || s.Local.Hostname != "harmonyos" || s.Local.ShieldsUp || s.Peers[0].ID != id || s.Peers[0].Favorite {
		t.Fatal("initial device details")
	}
	for _, bad := range []ActionRequest{{Action: "rename", Value: "?"}, {Action: "rename", Value: "-invalid"}, {Action: "ping", ID: "192.0.2.1"}, {Action: "favorite", ID: s.Local.Node.ID}, {Action: "unknown"}} {
		bad.Session, bad.Serial = s.ExitSession, 1
		if c.RequestAction(bad) {
			t.Fatal("invalid accepted", bad.Action)
		}
	}
	s = deviceAction(t, c, s, ActionRequest{Action: "favorite", ID: id, Enabled: true})
	if !s.Peers[0].Favorite {
		t.Fatal("pin not saved")
	}
	s = deviceAction(t, c, s, ActionRequest{Action: "rename", Value: "weave-test"})
	s = deviceAction(t, c, s, ActionRequest{Action: "shields", Enabled: true})
	if !s.Local.ShieldsUp || s.Local.Hostname != "weave-test" {
		t.Fatal("prefs not saved")
	}
	stopClient(t, c)
	c = labClient(t, n)
	s = waitAccount(t, c, "Running", 0, 1)
	if !s.Local.ShieldsUp || s.Local.Hostname != "weave-test" || !s.Peers[0].Favorite {
		t.Fatal("cold-start preferences missing")
	}
	s = deviceAction(t, c, s, ActionRequest{Action: "shields"})
	saved := s.Accounts.Current
	s = deviceAction(t, c, s, ActionRequest{Action: "ping", ID: id})
	s = waitForPlan(t, c, "ping reply", func(s Snapshot) bool {
		if s.Ping == nil || s.Ping.Path == "" {
			return false
		}
		for _, ms := range s.Ping.Times {
			if ms >= 0 {
				return true
			}
		}
		return false
	})
	if !s.Ping.Running || s.Ping.ID != id || s.Ping.Serial != s.Action.Serial ||
		len(s.Ping.Paths) != len(s.Ping.Times) || s.Ping.Paths[len(s.Ping.Paths)-1].Path != s.Ping.Path {
		t.Fatal("missing live ping")
	}
	t.Logf("local WireGuard ping path=%s samples=%v", s.Ping.Path, s.Ping.Times)
	if !c.RequestAccount(AccountRequest{Session: s.ExitSession, From: saved, Serial: 1, Action: "add"}) {
		t.Fatal("profile change")
	}
	next := waitAccount(t, c, "Running", 1, 2)
	if next.Ping != nil || next.Action.Serial != 0 || next.Local.Hostname != "harmonyos" {
		t.Fatal("stale preferences")
	}
	for _, p := range next.Peers {
		if p.Favorite {
			t.Fatal("stale favorite")
		}
	}
	if c.RequestAction(ActionRequest{Session: s.ExitSession, Action: "favorite", ID: id, Serial: 9}) {
		t.Fatal("retired session accepted")
	}
	if !c.RequestAccount(AccountRequest{Session: next.ExitSession, From: next.Accounts.Current, Serial: 2, Action: "switch", ID: saved}) {
		t.Fatal("switch back")
	}
	s = waitAccount(t, c, "Running", 2, 2)
	if !s.Peers[0].Favorite || s.Peers[0].ID != id || s.Local.Hostname != "weave-test" || s.Ping != nil {
		t.Fatal("failed to restore preferences")
	}
	s = deviceAction(t, c, s, ActionRequest{Action: "favorite", ID: id})
	for _, p := range s.Peers {
		if p.Favorite {
			t.Fatal("unpin failed")
		}
	}
	s = deviceAction(t, c, s, ActionRequest{Action: "ping", ID: id})
	s = waitForPlan(t, c, "ping progress", func(s Snapshot) bool { return s.Ping != nil && s.Ping.Running })
	s = deviceAction(t, c, s, ActionRequest{Action: "stop-ping", ID: id})
	if s.Ping != nil {
		t.Fatal("cancel failed")
	}
}

func TestTailnetLockProjection(t *testing.T) {
	node := key.NewNode().Public()
	lock, other := key.NewTLPrivate().Public(), key.NewTLPrivate().Public()
	v := &ipnstate.TailnetLockStatus{Enabled: true, NodeKeySigned: true, NodeKey: &node, PublicKey: lock,
		TrustedKeys:   []ipnstate.TKAKey{{Key: other, Metadata: map[string]string{"private": "private-note"}}},
		FilteredPeers: []*ipnstate.TKAPeer{{Name: "private-peer"}}}
	if got := lockView(v); got.Trusted || !got.Enabled || !got.Signed || got.Node != node.String() || got.Public != lock.CLIString() || got.Filtered != 1 {
		t.Fatal("wrong trust verdict")
	}
	v.TrustedKeys = append(v.TrustedKeys, ipnstate.TKAKey{Key: lock})
	got := lockView(v)
	raw, _ := json.Marshal(got)
	if !got.Trusted || strings.Contains(string(raw), "private") || strings.Contains(string(raw), other.CLIString()) {
		t.Fatal("trusted state or private projection")
	}
	if empty := lockView(&ipnstate.TailnetLockStatus{}); empty.Public != "" || empty.Node != "" || empty.Trusted {
		t.Fatal("empty keys treated as trusted")
	}
}

func TestTailnetLockStatus(t *testing.T) {
	n := testNetwork(t)
	l := startLab(t)
	n.controlURL = l.ctrl.HTTPTestServer.URL
	c := labClient(t, n)
	s := waitAccount(t, c, "Running", 0, 1)
	if s.Local == nil || s.Local.Lock != nil {
		t.Fatal("key details should be on demand")
	}
	s = deviceAction(t, c, s, ActionRequest{Action: "lock-status"})
	lock := s.Local.Lock
	if lock == nil || lock.Enabled || lock.Trusted || !strings.HasPrefix(lock.Node, "nodekey:") || !strings.HasPrefix(lock.Public, "tlpub:") {
		t.Fatal("missing public keys or wrong enabled state")
	}
	if !c.RequestAccount(AccountRequest{Session: s.ExitSession, Serial: 1, From: s.Accounts.Current, Action: "add"}) {
		t.Fatal("add")
	}
	next := waitAccount(t, c, "Running", 1, 2)
	if next.Local == nil || next.Local.Lock != nil {
		t.Fatal("previous profile keys")
	}
	next = deviceAction(t, c, next, ActionRequest{Action: "lock-status"})
	if next.Local.Lock == nil || next.Local.Lock.Node == lock.Node || next.Local.Lock.Public == lock.Public {
		t.Fatal("keys reused across accounts")
	}
}
