//go:build !ohos

package mobile

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tailscale.com/tailcfg"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/tstest/tlstest"
)

func TestProfileOrigin(t *testing.T) {
	const origin = "https://login.example.test:9443"
	for _, s := range []string{"", origin, "https://192.0.2.1", "https://[2001:db8::a]:443", "https://headscale", "https://xn--tst-qla.example"} {
		if !validControl(s) {
			t.Errorf("denied %q", s)
		}
	}
	for _, s := range []string{"https://", "example.test", "http://head.example", origin + "/", origin + "/path", origin + "?", "https://.invalid", origin + "#",
		"https://x@host", "https://host\\@x", "https://::1", "https://[fe80::1%25wlan0]", "https://0192.1",
		"https://127.1", "https://1.2.3.999", "https://0.0.0.0", "https://bad..test", "https://-start", "https://end-",
		"https://evil%2f.test", "https://host:", "https://host:0", "https://host:99999", "https://example:080", "https://h\n.test"} {
		if validControl(s) {
			t.Errorf("accepted %q", s)
		}
	}
	if !loginURL(origin+"/register/a?next=ok", origin) {
		t.Fatal("denied same-origin browser flow")
	}
	for _, raw := range []string{origin, origin + "@evil.example/login", "https://user@login.example.test:9443/",
		"https://login.example.test/login", "https://login.example.test.evil:9443/register", "https://login.tailscale.com/a/test", origin + "/\\evil"} {
		if loginURL(raw, origin) {
			t.Errorf("unsafe login redirect %q", raw)
		}
	}
	if got, err := profileControl(origin, "", ""); err != nil || got != origin {
		t.Fatal("did not restore custom server")
	}
	if got, err := profileControl("", origin, ""); err != nil || got != origin {
		t.Fatal("could not set new origin")
	}
	for _, args := range [][3]string{{origin, "https://other.example", ""}, {"http://local", "", ""}, {"", origin, "http://local"}} {
		if _, err := profileControl(args[0], args[1], args[2]); err == nil {
			t.Fatal("unsafe profile change")
		}
	}
}

func TestSealedLogin(t *testing.T) {
	c := New()
	defer c.Stop()
	const fixture = "tskey-auth-TEST-ONLY-synthetic"
	req := AccountRequest{Action: "add", Session: c.snap.ExitSession, From: "abcd", Control: "https://head.example.test", Serial: 123}
	req.Sealed = SealLogin(req, c.snap.Login.Public, []byte(fixture))
	raw, _ := json.Marshal(req)
	if req.Sealed == "" || bytes.Contains(raw, []byte(fixture)) {
		t.Fatal("invalid request envelope")
	}
	if key, ok := c.login.open(req); !ok || string(key) != fixture {
		t.Fatal("wrong session decryption")
	}
	for i := 0; i < 7; i++ {
		bad := req
		switch i {
		case 0:
			bad.Session += "2"
		case 1:
			bad.Serial++
		case 2:
			bad.From = ""
		case 3:
			bad.Control = ""
		case 4:
			bad.Action = "switch"
		case 5:
			bad.Sealed = strings.Repeat("A", len(req.Sealed))
		case 6:
			bad.ID = "abc"
		}
		if _, ok := c.login.open(bad); ok {
			t.Errorf("accepted altered request %d", i)
		}
	}
	c.rotateLoginLocked()
	if _, ok := c.login.open(req); ok {
		t.Fatal("accepted previous session")
	}
	req.Sealed = ""
	for _, invalid := range []string{"", "test\nkey", "test key", "test\x00key", strings.Repeat("k", 2049)} {
		if SealLogin(req, c.snap.Login.Public, []byte(invalid)) != "" {
			t.Fatal("invalid auth material")
		}
	}
}

func TestPrivateLogin(t *testing.T) {
	n := testNetwork(t)
	n.LoginOnly = true
	server := labControl(t, true)
	const fixture = "tskey-auth-private-local-integration-only"
	server.RequireAuthKey = fixture
	n.controlURL = server.HTTPTestServer.URL
	c := labClient(t, n)
	s := waitAccount(t, c, "ChooseLogin", 0, 0)
	if s.URL != "" || s.Config != nil || s.Login.Public == "" {
		t.Fatal("bootstrap requested a login before user action")
	}
	req := AccountRequest{Session: s.ExitSession, From: s.Accounts.Current, Action: "add", Serial: 1}
	req.Sealed = SealLogin(req, s.Login.Public, []byte(fixture))
	bad := req
	bad.Serial++
	if c.RequestAccount(bad) || !c.RequestAccount(req) {
		t.Fatal("wrong sealed login decision")
	}
	after := waitForPlan(t, c, "key-authorized registration", func(s Snapshot) bool {
		return s.State == "Running" && s.Accounts.Current != "" && len(s.IPs) > 0
	})
	if after.Login.Public == s.Login.Public || after.ExitSession == s.ExitSession || c.RequestAccount(req) ||
		strings.Contains(c.JSON(), fixture) || after.Login.WithKey {
		t.Fatal("key or session reused")
	}
	stopClient(t, c)
	if err := filepath.WalkDir(n.Dir, func(name string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(name)
		if bytes.Contains(b, []byte(fixture)) || bytes.Contains(b, []byte(req.Sealed)) {
			t.Errorf("auth material persisted in %q", d.Name())
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Opening and immediately cancelling the chooser preserves the original account.
	chooser := labClient(t, n)
	s = waitAccount(t, chooser, "ChooseLogin", 0, 1)
	if s.Accounts.Current != after.Accounts.Current || s.Config != nil || s.URL != "" {
		t.Fatal("chooser changed old identity")
	}
	stopClient(t, chooser)
}

func TestLoginLinkPrivacy(t *testing.T) {
	n := testNetwork(t)
	store, _, err := openNodeStore(filepath.Join(n.Dir, "state"), n.keySource)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, original := range []BrowserLogin{
		{"token-1", "", "https://login.tailscale.com/a/synthetic"},
		{"token-2", "https://mesh.example.test", "https://mesh.example.test/register/synthetic"},
	} {
		env := original
		env.URL = original.seal(store.aead, now)
		if env.URL == "" || strings.Contains(env.URL, "synthetic") || env.open(n.keySource, now) != original.URL {
			t.Fatal("login link not sealed correctly")
		}
		if env.open(n.keySource, now.Add(10*time.Minute)) != "" || env.open(n.keySource, now.Add(-time.Second)) != "" {
			t.Fatal("expired or future login allowed")
		}
		changed := env
		changed.Session += "!"
		if changed.open(n.keySource, now) != "" {
			t.Fatal("previous session")
		}
		changed = env
		changed.Control = "https://other.example.test"
		if changed.open(n.keySource, now) != "" {
			t.Fatal("different server")
		}
		changed = env
		changed.URL = "bad"
		if changed.open(n.keySource, now) != "" {
			t.Fatal("corrupt envelope")
		}
		if env.open(func(bool) ([32]byte, error) { return [32]byte{7}, nil }, now) != "" {
			t.Fatal("wrong asset key")
		}
	}
}

// On the device (and the build.sh suite) the overlay verifies literal IP
// SANs. Unmodified upstream tlsdial requires an SNI hostname, so exercise
// the same HTTPS login on localhost when running plain host tests.
func serveTestControlTLS(t *testing.T, ctrl *testcontrol.Server, roots *x509.CertPool) {
	t.Helper()
	srv := httptest.NewUnstartedServer(ctrl)
	if !shortNamesSupported {
		srv.TLS = tlstest.Domain("localhost").ServerTLSConfig()
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	ctrl.HTTPTestServer = srv
	if !shortNamesSupported {
		ctrl.ExplicitBaseURL = strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	}
	roots.AddCert(srv.Certificate())
}

// Two independent HTTPS control servers, with the same generated user names
// and node IDs, must still have distinct profiles. No TLS verification bypass.
func TestCustomControl(t *testing.T) {
	n := testNetwork(t)
	n.LoginOnly = true
	n.testRoots = x509.NewCertPool()
	server := func(id string, interactive bool) *testcontrol.Server {
		ctrl := labControl(t, true)
		ctrl.HTTPTestServer.Close()
		ctrl.RequireAuth = interactive
		ctrl.TailnetID = tailcfg.StableTailnetID(id)
		if !interactive {
			ctrl.RequireAuthKey = "fixture-key-for-second-server"
		}
		serveTestControlTLS(t, ctrl, n.testRoots)
		return ctrl
	}
	one, two := server("first", true), server("second", false)
	c := labClient(t, n)
	s := waitAccount(t, c, "ChooseLogin", 0, 0)
	if one.NumNodes()+two.NumNodes() != 0 || s.DeviceLab {
		t.Fatal("unrequested login")
	}
	req := AccountRequest{Session: s.ExitSession, Serial: 1, Action: "add", Control: one.BaseURL()}
	if !c.RequestAccount(req) {
		t.Fatal("first login rejected")
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		s = Snapshot{}
		if err := json.Unmarshal([]byte(c.JSON()), &s); err != nil {
			t.Fatal(err)
		}
		if s.State == "Failed" || s.URL != "" {
			break
		}
		time.Sleep(60 * time.Millisecond)
	}
	if s.URL == "" || s.Login.Control != one.BaseURL() || s.State != "NeedsLogin" || s.DeviceLab {
		t.Fatalf("missing browser login: state=%s error=%q matched=%t", s.State, s.Error, s.Login.Control == one.BaseURL())
	}
	b := BrowserLogin{Session: s.ExitSession, Control: s.Login.Control, URL: s.URL}
	url := b.open(n.keySource, time.Now())
	if !strings.HasPrefix(url, one.BaseURL()+"/auth/") || strings.Contains(c.JSON(), "/auth/") || !one.CompleteAuth(url) {
		t.Fatal("first server browser authorization")
	}
	wait := func(client *Client, serial int64, count int, origin string) Snapshot {
		t.Helper()
		s := waitForPlan(t, client, "saved custom control", func(s Snapshot) bool {
			return s.Accounts.Current != "" && s.Accounts.Serial == serial && len(s.IPs) > 0
		})
		if len(s.Accounts.Profiles) != count || s.Login.Control != origin || s.DeviceLab || s.URL != "" {
			t.Fatalf("custom profile selection: count=%d wanted=%d serverMatch=%v", len(s.Accounts.Profiles), count, s.Login.Control == origin)
		}
		for _, p := range s.Accounts.Profiles {
			if p.ID == s.Accounts.Current && p.Control != origin {
				t.Fatal("profile stored wrong origin")
			}
		}
		return s
	}
	s = wait(c, 1, 1, one.BaseURL())
	id := s.Accounts.Current
	req = AccountRequest{Session: s.ExitSession, Serial: 2, From: id, Action: "add", Control: two.BaseURL()}
	req.Sealed = SealLogin(req, s.Login.Public, []byte(two.RequireAuthKey))
	if !c.RequestAccount(req) {
		t.Fatal("second login rejected")
	}
	s = wait(c, 2, 2, two.BaseURL())
	if s.Accounts.Current == id {
		t.Fatal("server collision")
	}
	bad := AccountRequest{Session: s.ExitSession, Serial: 3, From: s.Accounts.Current, Action: "switch", ID: id, Control: two.BaseURL()}
	if c.RequestAccount(bad) {
		t.Fatal("server override during switch")
	}
	bad.Control = ""
	if !c.RequestAccount(bad) {
		t.Fatal("switch rejected")
	}
	s = wait(c, 3, 2, one.BaseURL())
	if s.Accounts.Current != id {
		t.Fatal("wrong profile on switch")
	}
	attached := attachLabTUN(t, c, s.Generation)
	reauth := AccountRequest{Session: s.ExitSession, Serial: 4, From: id, Action: "reauth", ID: id}
	for _, mutate := range []func(*AccountRequest){
		func(r *AccountRequest) { r.ID = "" },
		func(r *AccountRequest) { r.Control = two.BaseURL() },
		func(r *AccountRequest) { r.Sealed = "invalid" },
		func(r *AccountRequest) { r.Session = "stale" },
	} {
		bad := reauth
		mutate(&bad)
		if c.RequestAccount(bad) {
			t.Fatal("invalid reauth accepted")
		}
	}
	if !c.RequestAccount(reauth) {
		t.Fatal("reauth rejected")
	}
	pending := waitForPlan(t, c, "reauth link", func(s Snapshot) bool {
		return s.Accounts.Serial == 4 && s.Login.Reauth && s.URL != ""
	})
	again := BrowserLogin{Session: s.ExitSession, Control: s.Login.Control, URL: pending.URL}
	link := again.open(n.keySource, time.Now())
	if link == url || !strings.HasPrefix(link, one.BaseURL()+"/auth/") || strings.Contains(c.JSON(), "/auth/") ||
		pending.Login.Expires <= time.Now().UnixMilli() || !one.CompleteAuth(link) {
		t.Fatal("reauth link was not a fresh account-bound envelope")
	}
	after := waitForPlan(t, c, "reauth completion", func(s Snapshot) bool {
		return !s.Login.Reauth && s.URL == "" && s.Login.Expires == 0
	})
	if after.Accounts.Current != id || after.ExitSession != s.ExitSession || after.Generation != s.Generation ||
		len(after.Accounts.Profiles) != 2 || !c.host.attached.Load() || c.RequestAccount(reauth) {
		t.Fatal("reauth reset active profile, session or tunnel")
	}
	c.Detach()
	attached.Close()
	stopClient(t, c)
	n.LoginOnly = false
	c = labClient(t, n)
	s = wait(c, 0, 2, one.BaseURL())
	if s.Accounts.Current != id || one.NumNodes() != 1 || two.NumNodes() != 1 {
		t.Fatal("identity changed after restart")
	}
}

func TestLoginBrowserExpiry(t *testing.T) {
	c := New()
	defer c.Stop()
	c.snap.State, c.snap.URL, c.snap.Login.Reauth = "Running", "sealed", true
	c.snap.Login.Expires = time.Now().Add(loginLifetime).UnixMilli()
	c.stage("Running")
	if c.snap.URL == "" || !c.snap.Login.Reauth {
		t.Fatal("running tunnel interrupted reauth")
	}
	c.expireBrowserLocked(time.UnixMilli(c.snap.Login.Expires))
	if c.snap.Login.Reauth || c.snap.URL != "" || c.snap.Login.Expires != 0 {
		t.Fatal("stale browser link")
	}
}

func TestCustomControlRejectsIPMismatch(t *testing.T) {
	n := testNetwork(t)
	n.LoginOnly = true
	var hellos, requests atomic.Int32
	// This fixture is trusted for its DNS name, but lacks a 127.0.0.1 SAN.
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.TLS = tlstest.ControlPlane.ServerTLSConfig()
	srv.TLS.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		hellos.Add(1)
		return nil, nil
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	n.testRoots = x509.NewCertPool()
	n.testRoots.AddCert(srv.Certificate())
	if srv.Certificate().VerifyHostname(string(tlstest.ControlPlane)) != nil || srv.Certificate().VerifyHostname("127.0.0.1") == nil {
		t.Fatal("invalid rejection fixture")
	}
	c := labClient(t, n)
	s := waitAccount(t, c, "ChooseLogin", 0, 0)
	if !c.RequestAccount(AccountRequest{Action: "add", Session: s.ExitSession, Serial: 1, Control: srv.URL}) {
		t.Fatal("refused valid form")
	}
	end := time.Now().Add(8 * time.Second)
	for time.Now().Before(end) && hellos.Load() < 3 && requests.Load() == 0 {
		time.Sleep(50 * time.Millisecond)
	}
	stopClient(t, c)
	if hellos.Load() < 2 || requests.Load() != 0 {
		t.Fatalf("wrong-name TLS endpoint reached: client hellos %d requests %d", hellos.Load(), requests.Load())
	}
}
