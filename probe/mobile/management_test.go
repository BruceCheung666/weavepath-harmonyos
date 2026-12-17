//go:build !ohos

package mobile

import (
	"crypto/x509"
	"encoding/json"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/types/views"
	"tailscale.com/util/syspolicy/pkey"
	"tailscale.com/util/syspolicy/ptype"
)

func managed(t *testing.T, raw string) Management {
	t.Helper()
	m, err := parseManagement([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestManagement(t *testing.T) {
	root := fstest.MapFS{}
	if m, err := readManagement(root); err != nil || m.PublicJSON() != "{}" {
		t.Fatal("not managed by default")
	}
	root["forAll/weavepath.json"] = &fstest.MapFile{Data: []byte(`{"LoginURL":"https://corp.example.test","AuthKey":"fixture-no-export","AuthKey.ConnectAutomatically":true,
 "UseTailscaleDNSSettings":"never","UseTailscaleSubnets":"always","AllowIncomingConnections":"never","RunExitNode":"hide",
 "KeyExpirationNotice":"2h","IncludedPackageNames":"org.test.chat, org.test.app","ExitNodeID":"auto:any","AllowedSuggestedExitNodes":["a"]}`)}
	m, err := readManagement(root)
	if err != nil || !m.view.HasKey || !m.view.AutoLogin || m.view.NoticeMS != 7200000 || m.view.Include[1] != "org.test.app" || !m.view.HideHosting || strings.Contains(m.PublicJSON(), "fixture-") {
		t.Fatal("exposure or incorrect flags")
	}
	if m.options(Options{AcceptDNS: true}) != (Options{AcceptRoutes: true}) {
		t.Fatal("options not applied")
	}
	if v, _ := m.GetPreferenceOption(pkey.EnableIncomingConnections, ptype.ShowChoiceByPolicy); !v.IsNever() {
		t.Fatal("incoming rule")
	}
	if v, _ := m.GetString(pkey.ExitNodeID, ""); v != "auto:any" {
		t.Fatal("missing managed exit")
	}
	if v, _ := m.HasAnyOf(pkey.ExitNodeID, pkey.ExitNodeIP); !v {
		t.Fatal("missing managed flag")
	}
	if v, _ := m.GetString(pkey.AuthKey, ""); v != "" {
		t.Fatal("key exposed to arbitrary policy client")
	}
	if got, _ := m.GetStringArray(pkey.AllowedSuggestedExitNodes, nil); len(got) != 1 || got[0] != "a" {
		t.Fatal("allowlist")
	}
	root["currentUser/weavepath.json"] = &fstest.MapFile{Data: []byte(`{"LoginURL":"https://other.example.test"}`)}
	user, err := readManagement(root)
	if err != nil || user.auth != "" || user.view.HasKey || user.view.Revision == m.view.Revision || user.acceptsControl(m.view.Control) {
		t.Fatal("combined separate configurations")
	}
	for _, raw := range []string{`[]`, `null`, `{"Unknown":true}`, `{"AuthKey.ConnectAutomatically":true}`, `{"LoginURL":"http://corp.test"}`, `{"UseTailscaleSubnets":"must"}`, `{"ExitNodesPicker":"true"}`,
		`{"AuthKey":"not valid"}`, `{"Hostname":"bad name"}`, `{"ManagedByURL":"https://x@corp.test"}`, `{"ManagedByURL":"javascript:bad"}`, `{"Tailnet":"required:"}`, `{"KeyExpirationNotice":"-2h"}`,
		`{"IncludedPackageNames":"org.test.chat","ExcludedPackageNames":"org.test.app"}`, `{"ExcludedPackageNames":"com.app,com.app"}`, `{"ExcludedPackageNames":"wrong"}`, strings.Repeat(" ", 65537)} {
		root["currentUser/weavepath.json"] = &fstest.MapFile{Data: []byte(raw)}
		if _, err := readManagement(root); err == nil {
			t.Fatal("invalid user policy was ignored or inherited a server")
		}
	}
}

func TestManagedDeviceVisibility(t *testing.T) {
	tags := views.SliceOf([]string{"tag:lab"})
	st := &ipnstate.Status{Self: &ipnstate.PeerStatus{UserID: 1}, Peer: map[key.NodePublic]*ipnstate.PeerStatus{}}
	for i, id := range []string{"mine", "other", "tagged"} {
		p := &ipnstate.PeerStatus{ID: tailcfg.StableNodeID(id), HostName: id, UserID: tailcfg.UserID(i + 1),
			TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.66.7.8")}, ExitNodeOption: true,
			CapMap: tailcfg.NodeCapMap{tailcfg.NodeAttrSuggestExitNode: nil}}
		if i == 2 {
			p.Tags = &tags
		}
		st.Peer[key.NewNode().Public()] = p
	}
	m := managed(t, `{"HiddenNetworkDevices":["current-user","tagged-devices"],"AllowedSuggestedExitNodes":[]}`)
	if rows := m.peers(st); len(rows) != 1 || rows[0].Name != "other" || rows[0].AutoEligible {
		t.Fatal("device visibility")
	}
	m = managed(t, `{"HiddenNetworkDevices":["other-users"],"AllowedSuggestedExitNodes":["mine"]}`)
	if rows := m.peers(st); len(rows) != 1 || rows[0].Name != "mine" || !rows[0].AutoEligible {
		t.Fatal("current user")
	}
}

func TestManagedPausedExit(t *testing.T) {
	peer := &ipnstate.PeerStatus{ID: "router", Online: true, ExitNodeOption: true,
		TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.66.7.8")},
		CapMap:       tailcfg.NodeCapMap{tailcfg.NodeAttrSuggestExitNode: nil}}
	st := &ipnstate.Status{Peer: map[key.NodePublic]*ipnstate.PeerStatus{key.NewNode().Public(): peer},
		TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.66.7.9"), netip.MustParseAddr("fd7a:115c:a1e0::9")}}
	prefs := ipn.NewPrefs()
	prefs.InternalExitNodePrior = "auto:any"
	for _, tc := range []struct {
		policy string
		ok     bool
	}{
		{`{}`, true},
		{`{"AllowedSuggestedExitNodes":[]}`, false},
		{`{"AllowedSuggestedExitNodes":["different"]}`, false},
		{`{"AllowedSuggestedExitNodes":["router"]}`, true},
	} {
		m := managed(t, tc.policy)
		if p := m.exitState(prefs.View(), st).Paused; p == nil || !p.Auto || p.Available != tc.ok ||
			(m.checkExit(ExitRequest{Auto: true}, st) == "") != tc.ok || m.checkExit(ExitRequest{ID: peer.ID}, st) != "" {
			t.Errorf("incorrect availability for %s: %+v", tc.policy, p)
		}
	}
}

func TestManagedEnrollment(t *testing.T) {
	n := testNetwork(t)
	ctrl := labControl(t, true)
	ctrl.HTTPTestServer.Close()
	ctrl.RequireAuthKey = "fixture-admin-bootstrap-only"
	n.testRoots = x509.NewCertPool()
	serveTestControlTLS(t, ctrl, n.testRoots)
	m := managed(t, `{"LoginURL":"`+ctrl.BaseURL()+`","AuthKey":"`+ctrl.RequireAuthKey+`","Hostname":"fleet-pad","AllowIncomingConnections":"never","UseTailscaleDNSSettings":"never",
 "UseTailscaleSubnets":"never","ExitNodeID":"unavailable","ManageTailnetLock":"hide"}`)
	n.PolicyRevision = m.view.Revision
	c := NewManaged(m)
	var source atomic.Pointer[Management]
	source.Store(&m)
	c.readPolicy = func() (Management, error) { return *source.Load(), nil }
	go c.Run(n)
	t.Cleanup(func() { stopClient(t, c) })
	s := waitForPlan(t, c, "managed login", func(s Snapshot) bool { return s.Local != nil && s.Accounts.Current != "" && s.Config.Exit })
	if s.Local.Hostname != "fleet-pad" || !s.Local.ShieldsUp || s.Exit.ID != "unavailable" || !routed(s.Config, exitIPv4) || !routed(s.Config, exitIPv6) || len(s.Config.Nameservers) > 0 || len(s.Config.Subnets) > 0 ||
		strings.Contains(c.JSON(), ctrl.RequireAuthKey) || s.Login.Control != ctrl.BaseURL() {
		t.Fatal("mandatory policy not applied")
	}
	for _, req := range []ActionRequest{{Action: "shields"}, {Action: "rename", Value: "other"}, {Action: "lock-status"}} {
		req.Session, req.Serial = s.ExitSession, 1
		if c.RequestAction(req) {
			t.Fatal("managed action accepted")
		}
	}
	if c.RequestExit(ExitRequest{Session: s.ExitSession, Serial: 1}) || c.RequestAccount(AccountRequest{Action: "add", Session: s.ExitSession, Serial: 1, From: s.Accounts.Current, Control: "https://wrong.example.test"}) {
		t.Fatal("managed override accepted")
	}
	// Changing just the secret has no public fingerprint. It must still
	// retire the backend before resuming on a different network.
	rotated := m
	rotated.auth = "fixture-admin-rotated"
	source.Store(&rotated)
	if err := c.NetworkChanged(n); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.Done():
		var stopped Snapshot
		if json.Unmarshal([]byte(c.JSON()), &stopped) != nil || stopped.State != "Failed" ||
			stopped.Error != errPolicyChanged.Error() || stopped.Accounts.Current != "" || stopped.ExitSession != "" ||
			stopped.Config != nil || stopped.URL != "" || len(stopped.Peers) != 0 || strings.Contains(c.JSON(), rotated.auth) {
			t.Fatal("rotated policy retained a stale session")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("key change ignored on network transition")
	}
	stopClient(t, c)
	// A server change must stop at the chooser, not reconnect with the old key.
	other := managed(t, `{"LoginURL":"https://elsewhere.example.test"}`)
	n.PolicyRevision = other.view.Revision
	next := NewManaged(other)
	go next.Run(n)
	t.Cleanup(func() { stopClient(t, next) })
	s = waitAccount(t, next, "ChooseLogin", 0, 0)
	if s.Config != nil || s.URL != "" || s.Login.WithKey || ctrl.NumNodes() != 1 {
		t.Fatal("profile redirected")
	}
	stopClient(t, next)
	n.PolicyRevision = "stale"
	stale := NewManaged(other)
	go stale.Run(n)
	select {
	case <-stale.Done():
		var s Snapshot
		if json.Unmarshal([]byte(stale.JSON()), &s) != nil || s.State != "Failed" {
			t.Fatal("accepted unbound extension settings")
		}
	case <-time.After(3 * time.Second):
		stopClient(t, stale)
		t.Fatal("policy change not detected at startup")
	}
}

func TestPolicyRefresh(t *testing.T) {
	start := managed(t, `{"AuthKey":"fake-original-value","HiddenNetworkDevices":["current-user"]}`)
	c := NewManaged(start)
	defer c.cancel()
	var latest Management
	c.readPolicy = func() (Management, error) { return latest, nil }
	latest = managed(t, `{ "HiddenNetworkDevices": [ "current-user" ], "AuthKey": "fake-original-value" }`)
	if err := c.checkManagement(); err != nil {
		t.Fatal("equivalent policy treated as changed")
	}
	for _, raw := range []string{
		`{"AuthKey":"fake-changed-value","HiddenNetworkDevices":["current-user"]}`,
		`{"AuthKey":"fake-original-value","HiddenNetworkDevices":["other-users"]}`,
		`{"AuthKey":"fake-original-value","HiddenNetworkDevices":["current-user"],"AllowedSuggestedExitNodes":[]}`,
		`{"AuthKey":"fake-original-value","HiddenNetworkDevices":["current-user"],"DeviceSerialNumber":"secret"}`,
	} {
		latest = managed(t, raw)
		if latest.PublicJSON() != start.PublicJSON() || c.checkManagement() != errPolicyChanged {
			t.Fatal("private update missed or exposed")
		}
	}
	latest = Management{}
	if c.checkManagement() != errPolicyChanged {
		t.Fatal("removal ignored")
	}
	c.readPolicy = func() (Management, error) { return Management{}, errPolicy }
	if c.checkManagement() != errPolicy {
		t.Fatal("invalid update ignored")
	}
}

func TestPolicyAppearsWhileIdle(t *testing.T) {
	n := testNetwork(t)
	n.LoginOnly = true
	var active atomic.Bool
	managed := managed(t, `{"Hostname":"enrolled"}`)
	c := New()
	c.readPolicy = func() (Management, error) {
		if active.Load() {
			return managed, nil
		}
		return Management{}, nil
	}
	go c.Run(n)
	t.Cleanup(func() { stopClient(t, c) })
	waitAccount(t, c, "ChooseLogin", 0, 0)
	active.Store(true)
	select {
	case <-c.Done():
		var stopped Snapshot
		if json.Unmarshal([]byte(c.JSON()), &stopped) != nil || stopped.State != "Failed" ||
			stopped.Error != errPolicyChanged.Error() || stopped.ExitSession != "" {
			t.Fatal("did not retire the old session")
		}
	case <-time.After(16 * time.Second):
		t.Fatal("new policy missed without user activity")
	}
}
