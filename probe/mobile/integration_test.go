//go:build !ohos

package mobile

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tailscale.com/net/netns"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
)

// Exercise the real backend over a loopback coordinator. Never use a live
// account, public coordination server or VPN permissions in this test.
func TestLocalEnrollmentAndRestart(t *testing.T) {
	for _, k := range []string{"HOME", "STATE_DIRECTORY", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "TMPDIR"} {
		t.Setenv(k, os.Getenv(k))
	}
	netns.SetEnabled(false)
	defer netns.SetEnabled(true)
	ctrl := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, func(string, ...any) {}, "127.0.0.1"), Logf: func(string, ...any) {}}
	ctrl.HTTPTestServer = httptest.NewUnstartedServer(ctrl)
	ctrl.HTTPTestServer.Start()
	defer ctrl.HTTPTestServer.Close()
	n := Network{NetID: 1, Dir: t.TempDir(), Name: "lab0", IPs: []string{"192.0.2.20/24"}, MTU: 1500, controlURL: ctrl.HTTPTestServer.URL}
	n.keySource = func(bool) ([32]byte, error) { return [32]byte{42}, nil }
	for i := 0; i < 2; i++ {
		c := New()
		go c.Run(n)
		var snap Snapshot
		end := time.Now().Add(12 * time.Second)
		for time.Now().Before(end) {
			if err := json.Unmarshal([]byte(c.JSON()), &snap); err != nil {
				t.Fatal(err)
			}
			if snap.State == "Failed" || snap.State == "Running" && len(snap.IPs) > 0 {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if i == 0 && snap.State == "Running" {
			// Drop the link and restore it with a different ID, while keeping
			// the same backend and its node credentials.
			for _, update := range []Network{{}, {NetID: 2, Name: "lab1", MTU: 1500, IPs: []string{"198.51.100.1/24"}}} {
				if err := c.NetworkChanged(update); err != nil {
					t.Error(err)
					break
				}
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) && activeLink.Load().NetID != update.NetID {
					time.Sleep(10 * time.Millisecond)
				}
				if activeLink.Load().NetID != update.NetID {
					t.Error("network change not applied")
				}
				time.Sleep(400 * time.Millisecond)
			}
		}
		c.Stop()
		select {
		case <-c.Done():
		case <-time.After(10 * time.Second):
			t.Fatal("backend shutdown timed out")
		}
		if snap.State != "Running" || len(snap.IPs) == 0 {
			t.Fatalf("iteration %d: state %s error %q", i, snap.State, snap.Error)
		}
		if i == 0 && snap.Storage != "created" || i == 1 && snap.Storage != "opened" {
			t.Fatalf("unexpected storage mode %q after startup %d", snap.Storage, i)
		}
		if ctrl.NumNodes() != 1 {
			t.Fatalf("registered %d nodes after startup %d", ctrl.NumNodes(), i)
		}
		info, err := os.Stat(filepath.Join(n.Dir, "client.state"))
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("state permissions", err)
		}
	}
}
