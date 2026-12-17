//go:build !ohos

package mobile

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"tailscale.com/ipn"
)

func testNetwork(t *testing.T) Network {
	t.Helper()
	for _, k := range []string{"HOME", "STATE_DIRECTORY", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "TMPDIR"} {
		t.Setenv(k, os.Getenv(k))
	}
	n := Network{
		Dir: t.TempDir(), NetID: 1, Name: "lab0", MTU: 1500, IPs: []string{"192.0.2.20/24", "2001:db8:99::20/64"},
		Options: Options{AcceptDNS: true, AcceptRoutes: true}, Nameservers: []string{"192.0.2.53"},
		keySource: func(bool) ([32]byte, error) { return [32]byte{42}, nil },
	}
	useLink(n)
	registerNetwork()
	return n
}

func waitAccount(t *testing.T, c *Client, state string, serial int64, profiles int) Snapshot {
	t.Helper()
	end := time.Now().Add(20 * time.Second)
	var s Snapshot
	for time.Now().Before(end) {
		s = Snapshot{}
		if err := json.Unmarshal([]byte(c.JSON()), &s); err != nil {
			t.Fatal(err)
		}
		if s.State == "Failed" || s.ConfigError != "" || s.Accounts.Error != "" {
			break
		}
		if s.State == state && s.Accounts.Serial == serial && len(s.Accounts.Profiles) == profiles &&
			(state != "Running" || (s.Accounts.Current != "" && s.Config != nil && len(s.IPs) != 0 && len(s.Peers) != 0)) {
			return s
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("waiting for %s serial %d: state %s, profiles %d, serial %d, %q %q %q", state, serial, s.State, len(s.Accounts.Profiles), s.Accounts.Serial, s.Error, s.ConfigError, s.Accounts.Error)
	return s
}

func TestAccounts(t *testing.T) {
	n := testNetwork(t)
	l := startLab(t)
	l.advertise(t, l.withExit())
	n.controlURL = l.ctrl.HTTPTestServer.URL
	c := labClient(t, n)
	s := waitAccount(t, c, "Running", 0, 1)
	old, oldIPs, token := s.Accounts.Current, s.IPs, s.ExitSession
	exit := ExitRequest{Session: token, Serial: 1, ID: l.ctrl.Node(l.key).StableID, AllowLAN: true}
	if !c.RequestExit(exit) {
		t.Fatal("request exit")
	}
	s = waitForPlan(t, c, "first account exit", func(s Snapshot) bool { return s.Exit.ID == exit.ID && s.Config.Exit })
	app := attachLabTUN(t, c, s.Generation)
	checkLabDNS(t, app, s, "lab-router."+labDomain+".", l.routerIP, 1)
	waitForPlan(t, c, "first account usage", func(s Snapshot) bool {
		return s.TunSent > 0 && s.TunReceived > 0
	})
	command := func(action string, id ipn.ProfileID) AccountRequest {
		return AccountRequest{Session: s.ExitSession, Serial: s.Accounts.Serial + 1, From: s.Accounts.Current, Action: action, ID: id}
	}
	req := command("add", "")
	if c.RequestAccount(req) {
		t.Fatal("identity change with an attached tunnel")
	}
	c.Detach()
	if !c.RequestAccount(req) {
		t.Fatal("add rejected")
	}
	generation := s.Generation
	s = waitAccount(t, c, "Running", 1, 2)
	if s.TunSent != 0 || s.TunReceived != 0 || s.SessionSeconds != 0 {
		t.Fatal("usage crossed the account boundary")
	}
	second := s.Accounts.Current
	if second == old || s.ExitSession == token || s.Config.Exit || s.Exit.ID != "" || s.ExitHost.Advertising || slices.Equal(s.IPs, oldIPs) || s.Generation <= generation {
		t.Fatal("profiles not isolated")
	}
	if c.RequestAccount(req) || c.RequestExit(exit) || c.RequestAccount(command("remove", second)) || c.RequestAccount(command("switch", "bad-id")) {
		t.Fatal("stale or invalid action accepted")
	}
	stale := exit
	stale.Use, stale.Serial = new(false), s.ExitSerial+1
	if c.RequestExit(stale) || s.Exit.Paused != nil {
		t.Fatal("exit pause crossed an account switch")
	}
	if !c.RequestAccount(command("switch", old)) {
		t.Fatal("switch rejected")
	}
	s = waitAccount(t, c, "Running", 2, 2)
	if s.Accounts.Current != old || !slices.Equal(s.IPs, oldIPs) || s.Exit.ID != exit.ID || !s.Exit.AllowLAN || !s.Config.Exit {
		t.Fatal("original account preferences or addresses missing")
	}
	data, err := os.ReadFile(filepath.Join(n.Dir, "client.state"))
	if err != nil || !bytes.HasPrefix(data, []byte(stateHeader)) || bytes.Contains(data, []byte(s.Accounts.Profiles[0].Login)) {
		t.Fatal("unexpected plaintext in node store")
	}
	c = labClient(t, n)
	s = waitAccount(t, c, "Running", 0, 2)
	if s.Accounts.Current != old || s.Exit.ID != exit.ID || l.ctrl.NumNodes() != 3 {
		t.Fatal("cold start changed identity")
	}
	if !c.RequestAccount(command("logout", old)) {
		t.Fatal("logout rejected")
	}
	s = waitAccount(t, c, "SignedOut", 1, 1)
	if s.Accounts.Current != "" || s.Accounts.Profiles[0].ID != second || s.URL != "" || s.Exit.ID != "" || s.Config != nil || len(s.Peers) != 0 || len(s.IPs) != 0 {
		t.Fatal("logout retained information")
	}
	if !c.RequestAccount(command("switch", second)) {
		t.Fatal("switch after logout rejected")
	}
	s = waitAccount(t, c, "Running", 2, 1)
	if s.Accounts.Current != second || s.Exit.ID != "" || s.Config.Exit {
		t.Fatal("remaining profile was affected")
	}
	if !c.RequestAccount(command("add", "")) {
		t.Fatal("add after logout")
	}
	s = waitAccount(t, c, "Running", 3, 2)
	attachLabTUN(t, c, s.Generation)
	if !c.RequestAccount(command("remove", second)) {
		t.Fatal("delete inactive")
	}
	final := waitAccount(t, c, "Running", 4, 1)
	if final.Accounts.Current != s.Accounts.Current || final.Generation != s.Generation || !c.host.attached.Load() {
		t.Fatal("inactive profile removal disturbed current tunnel")
	}
}
