//go:build !ohos && harmony_dns

package mobile

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Exercise an implicit change on the same server without using the account
// switch command. A different owner must not inherit the active profile.
func TestOwnerChangeStopsBeforePersistence(t *testing.T) {
	n := testNetwork(t)
	l := startLab(t)
	n.controlURL = l.ctrl.HTTPTestServer.URL
	c := labClient(t, n)
	s := waitAccount(t, c, "Running", 0, 1)
	attachLabTUN(t, c, s.Generation)
	id, login := s.Accounts.Current, s.Accounts.Profiles[0].Login
	self := waitHost(t, l, false)
	owner := self.User
	other := l.ctrl.Node(l.key).User
	if other == owner || other == 0 || owner == 0 {
		t.Fatal("expected two distinct owners")
	}
	self.User = other
	l.ctrl.UpdateNode(self)
	select {
	case <-c.Done():
	case <-time.After(12 * time.Second):
		t.Fatal("implicit owner change was not blocked")
	}
	var stopped Snapshot
	if json.Unmarshal([]byte(c.JSON()), &stopped) != nil || stopped.State != "Failed" ||
		!strings.Contains(stopped.Error, "账号归属已变化") || stopped.Files != nil || stopped.Local != nil ||
		stopped.ExitHost.Active || len(stopped.Peers) != 0 || len(stopped.Accounts.Profiles) != 1 ||
		stopped.Accounts.Profiles[0].Login != login {
		t.Fatal("new owner was published or original profile leaked")
	}
	self.User = owner
	l.ctrl.UpdateNode(self)
	c = labClient(t, n)
	restored := waitAccount(t, c, "Running", 0, 1)
	if restored.Accounts.Current != id || restored.Accounts.Profiles[0].Login != login ||
		s.ExitSession == restored.ExitSession || l.ctrl.NumNodes() != 2 {
		t.Fatal("saved account was replaced")
	}
}
