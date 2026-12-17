//go:build !ohos

package mobile

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/feature/taildrop"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/tailcfg"
)

const dropToken = "a1b2c3d4e5f60123456789abcdef0123"

func TestIncomingTotals(t *testing.T) {
	check := func(view DropState, count int32, received, expected int64) {
		t.Helper()
		if view.Receiving != count || view.ReceivedBytes != received || view.ReceivingSize != expected {
			t.Fatalf("incoming totals: %d %d %d", view.Receiving, view.ReceivedBytes, view.ReceivingSize)
		}
	}
	var view DropState
	a := ipn.PartialFile{DeclaredSize: 8, Received: 3, Name: "not displayed"}
	b := ipn.PartialFile{DeclaredSize: 13, Received: 2}
	view.incoming([]ipn.PartialFile{a, b, {DeclaredSize: 5, Received: 5, Done: true}})
	check(view, 2, 5, 21)
	for _, size := range []int64{-1, 0, 1, 1<<53 - 1} {
		b.DeclaredSize = size
		view.incoming([]ipn.PartialFile{a, b})
		check(view, 2, 5, 0)
	}
	view.incoming(nil)
	check(view, 0, 0, 0)
}

func TestOfflineFileTargets(t *testing.T) {
	const addr = "http://100.64.1.1:345"
	targets := targetIDs([]*apitype.FileTarget{nil, {}, {Node: &tailcfg.Node{StableID: "no-port"}},
		{Node: &tailcfg.Node{StableID: "allowed"}, PeerAPIURL: addr},
		{Node: &tailcfg.Node{StableID: "expired"}, PeerAPIURL: addr},
		{Node: &tailcfg.Node{StableID: "online"}, PeerAPIURL: addr},
		{Node: &tailcfg.Node{StableID: "hidden"}, PeerAPIURL: addr}})
	f := transfers{ext: &taildrop.Extension{}, targets: targets, nextTargets: time.Now().Add(time.Minute)}
	peers := []Peer{{ID: "allowed"}, {ID: "expired", Expired: true}, {ID: "online", Online: true, CanSend: true},
		{ID: "other"}, {ID: "no-port"}}
	f.markOffline(peers, &DropState{Enabled: true})
	if len(peers) != 5 || !peers[0].OfflineTarget || peers[0].CanSend || !peers[2].CanSend ||
		slices.ContainsFunc(peers[1:], func(p Peer) bool { return p.OfflineTarget }) {
		t.Fatal("wrong offline peer projection", peers)
	}
	f.reset()
	if f.targets != nil || !f.nextTargets.IsZero() {
		t.Fatal("targets survived account change")
	}
}

func TestFilePolicy(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "file.partial", "file.deleted", "../client.state", "/external", "bad\x00name", "a\\b", "a\u202eb", "file://invalid", " filename", strings.Repeat("一", 86)} {
		if safeFilename(bad) {
			t.Fatal("accepted", bad)
		}
	}
	if !safeFilename("交接记录 10% + #1.txt") {
		t.Fatal("ordinary filename rejected")
	}
	c := New()
	defer c.Stop()
	c.snap.State = "Running"
	c.snap.Accounts.Current = "profile"
	c.snap.Peers = []Peer{{ID: "peer", CanSend: true}, {ID: "denied"}, {ID: "offline", OfflineTarget: true}}
	c.snap.Files = &DropState{Enabled: true, Inbox: []apitype.WaitingFile{{Name: "file", Size: 5}}}
	req := ActionRequest{Action: "send-file", Session: c.session(), Serial: 1, ID: "peer", Token: dropToken, Value: "file", Size: 20}
	if !validAction(req, c.snap) {
		t.Fatal("valid transfer rejected")
	}
	for _, bad := range []ActionRequest{
		{Action: "send-file", ID: "offline", Value: "file", Token: dropToken},
		{Action: "send-file", ID: "denied", Value: "file", Token: dropToken},
		{Action: "send-file", ID: "peer", Value: "file", Token: "../../secrets"},
		{Action: "send-file", ID: "peer", Value: "bad/../path", Token: dropToken},
		{Action: "delete-file", Value: "unknown", Size: 5},
		{Action: "delete-file", Value: "file", Size: 3},
		{Action: "save-file", Value: "file", Size: 5, Token: "x"},
	} {
		bad.Session, bad.Serial = req.Session, 1
		if validAction(bad, c.snap) {
			t.Fatal("unsafe request accepted", bad.Action)
		}
	}
}

func TestFileAvailability(t *testing.T) {
	for _, sameUser := range []bool{true, false} {
		t.Run(map[bool]string{true: "owned", false: "other"}[sameUser], func(t *testing.T) {
			n := testNetwork(t)
			ctrl := labControl(t, false)
			ctrl.AllNodesSameUser = sameUser
			l := labRouter(t, ctrl, "sleeper")
			l.online(true)
			n.controlURL = ctrl.HTTPTestServer.URL
			c := labClient(t, n)
			id := ctrl.Node(l.key).StableID
			assertView := func(online bool) Snapshot {
				t.Helper()
				view := waitForPlan(t, c, "recipient availability", func(s Snapshot) bool {
					return s.Files != nil && s.Files.Enabled && len(s.Peers) == 1 &&
						s.Peers[0].ID == id && s.Peers[0].Online == online &&
						(!sameUser || (s.Peers[0].CanSend == online && s.Peers[0].OfflineTarget == !online))
				})
				p := view.Peers[0]
				if p.CanSend != (online && sameUser) || p.OfflineTarget != (!online && sameUser) {
					t.Fatalf("unexpected target while online=%v: %+v", online, p)
				}
				return view
			}
			assertView(true)
			l.online(false)
			offline := assertView(false)
			if c.RequestAction(ActionRequest{Action: "send-file", ID: id, Session: offline.ExitSession, Serial: 1,
				Token: dropToken, Value: "should-not-send.txt", Size: 42}) {
				t.Fatal("queued a transfer for an offline peer")
			}
			l.online(true)
			assertView(true)
		})
	}
}

func TestFileExchange(t *testing.T) {
	n := testNetwork(t)
	n.Bundle = "example.test.client"
	n.testDownloads = t.TempDir()
	pub := downloadsFor(n)
	if err := os.Mkdir(pub, 0700); err != nil {
		t.Fatal(err)
	}
	ctrl := labControl(t, true)
	ctrl.AllNodesSameUser = true
	l := labRouter(t, ctrl, "receiver")
	n.controlURL = ctrl.HTTPTestServer.URL
	c := labClient(t, n)
	s := waitAccount(t, c, "Running", 0, 1)
	if s.Files == nil || !s.Files.Enabled || s.Files.Error != "" {
		t.Fatalf("taildrop not ready %+v", s.Files)
	}
	s = waitForPlan(t, c, "file target", func(s Snapshot) bool { return len(s.Peers) == 1 && s.Peers[0].CanSend })
	app := attachLabTUN(t, c, s.Generation)
	lc, err := l.router.LocalClient()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	dir := filepath.Join(n.Dir, "file-transfer", s.ExitSession)
	id := s.Peers[0].ID
	awaitJob := func(req ActionRequest) {
		t.Helper()
		s = deviceAction(t, c, s, req)
		s = waitForPlan(t, c, "file operation", func(s Snapshot) bool {
			return s.Files.Job != nil && s.Files.Job.Serial == s.Action.Serial && s.Files.Job.Finished
		})
		if j := s.Files.Job; j.Error != "" || j.Bytes != req.Size {
			t.Fatalf("job %s failed: bytes %d/%d err %s", j.Action, j.Bytes, req.Size, j.Error)
		}
	}
	for _, size := range []int{262171, 0} {
		name := "交接记录 10% + #1.txt"
		if size == 0 {
			name = "empty.txt"
		}
		data := make([]byte, size)
		rand.Read(data)
		path := filepath.Join(dir, "send-"+dropToken)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		awaitJob(ActionRequest{Action: "send-file", Value: name, ID: id, Token: dropToken, Size: int64(size)})
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("stale upload")
		}
		files, err := lc.WaitingFiles(ctx)
		if err != nil || !slices.Contains(files, apitype.WaitingFile{Name: name, Size: int64(size)}) {
			t.Fatalf("missing file on peer %v %v", files, err)
		}
		src, count, err := lc.GetWaitingFile(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(src)
		src.Close()
		if err != nil || count != int64(size) || !bytes.Equal(data, got) {
			t.Fatal("send content mismatch")
		}
		if err := lc.DeleteWaitingFile(ctx, name); err != nil {
			t.Fatal(err)
		}
		t.Logf("peer received and verified %d bytes", size)
	}
	inbound := make([]byte, 131105)
	rand.Read(inbound)
	file := apitype.WaitingFile{Name: "返回的文档.bin", Size: int64(len(inbound))}
	if _, live := any((*taildrop.Extension)(nil)).(incomingSource); live {
		// Interrupt a real PeerAPI transfer after a complete checksum block.
		// The partial file must never appear as an unread item or an export.
		localID := s.Local.Node.ID
		first, abort := io.Pipe()
		defer first.Close()
		defer abort.Close()
		cancelled := make(chan error, 1)
		firstCtx, interrupt := context.WithCancel(ctx)
		defer interrupt()
		go func() {
			defer first.Close()
			cancelled <- lc.PushFile(firstCtx, localID, file.Size, file.Name, io.MultiReader(bytes.NewReader(inbound[:65536]), first))
		}()
		waitForPlan(t, c, "initial block", func(s Snapshot) bool {
			return s.Files.Receiving == 1 && s.Files.ReceivedBytes == 65536 && s.Files.ReceivingSize == file.Size
		})
		interrupt()
		abort.CloseWithError(context.Canceled)
		if err := <-cancelled; err == nil {
			t.Fatal("incomplete send reported success")
		}
		s = waitForPlan(t, c, "cancelled inbound transfer", func(s Snapshot) bool {
			return s.Files.Receiving == 0 && s.Files.ReceivedBytes == 0
		})
		if len(s.Files.Inbox)+len(s.Files.Unread)+len(s.Files.Saved) != 0 {
			t.Fatal("partial file published")
		}
		// Resume with the identical first block and interrupt the sender
		// long enough to check that reported totals include the prefix.
		rest, writer := io.Pipe()
		defer writer.Close()
		defer rest.Close()
		pushed := make(chan error, 1)
		go func() {
			defer rest.Close()
			pushed <- lc.PushFile(ctx, localID, file.Size, file.Name, io.MultiReader(bytes.NewReader(inbound[:98304]), rest))
		}()
		s = waitForPlan(t, c, "resumed inbound transfer", func(s Snapshot) bool {
			return s.Files.Receiving == 1 && (s.Files.ReceivedBytes == 98304 ||
				(s.Files.ReceivedBytes == 32768 && s.Files.ReceivingSize == file.Size-65536))
		})
		if s.Files.ReceivedBytes != 98304 || s.Files.ReceivingSize != file.Size {
			t.Fatalf("resumed bytes exclude the prefix: %d/%d", s.Files.ReceivedBytes, s.Files.ReceivingSize)
		}
		generation, session := s.Generation, s.ExitSession
		s = deviceAction(t, c, s, ActionRequest{Action: "network-options", Options: Options{AcceptRoutes: true}.edit()})
		if s.Generation == generation || s.ExitSession != session || len(s.Config.Nameservers) != 0 || s.Files.Receiving == 0 {
			t.Fatal("DNS edit did not preserve in-flight transfer")
		}
		c.Detach()
		app.Close()
		attachLabTUN(t, c, s.Generation)
		if _, err := writer.Write(inbound[98304:]); err != nil {
			t.Fatal(err)
		}
		writer.Close()
		if err := <-pushed; err != nil {
			t.Fatal(err)
		}
	} else if err := lc.PushFile(ctx, s.Local.Node.ID, file.Size, file.Name, bytes.NewReader(inbound)); err != nil {
		t.Fatal(err)
	}
	s = waitForPlan(t, c, "inbox notification", func(s Snapshot) bool {
		return slices.Contains(s.Files.Inbox, file) && s.Files.Receiving == 0 && s.Files.ReceivedBytes == 0
	})
	if !slices.Equal(s.Files.Unread, []string{file.Name}) || !fileToken.MatchString(s.Files.InboxRevision) {
		t.Fatal("new file was not flagged")
	}
	revision := s.Files.InboxRevision
	for _, bad := range []ActionRequest{{}, {Value: "other", Token: revision}, {Token: dropToken}, {Token: revision, Enabled: true}} {
		bad.Session, bad.Serial, bad.Action = s.ExitSession, s.Action.Serial+1, "read-inbox"
		if c.RequestAction(bad) {
			t.Fatal("incomplete or stale read action")
		}
	}
	s = deviceAction(t, c, s, ActionRequest{Action: "read-inbox", Token: revision, Value: file.Name})
	if len(s.Files.Unread) != 0 || !slices.Contains(s.Files.Inbox, file) || s.Files.InboxRevision != "" {
		t.Fatal("marking read modified the original or left a stale revision")
	}
	if s.Files.Automatic || len(s.Files.Saved) != 0 || !slices.Equal(s.Files.Recent, []tailcfg.StableNodeID{id}) {
		t.Fatal("unexpected defaults or recent targets")
	}
	dest := filepath.Join(pub, file.Name)
	if err := os.WriteFile(dest, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if c.RequestAction(ActionRequest{Action: "downloads", Session: s.ExitSession, Serial: s.Action.Serial + 1, Value: pub, Enabled: true}) {
		t.Fatal("accepted download path from command")
	}
	s = deviceAction(t, c, s, ActionRequest{Action: "downloads", Enabled: true})
	s = waitForPlan(t, c, "automatic download", func(s Snapshot) bool {
		return s.Files.Automatic && !s.Files.Saving && slices.Contains(s.Files.Saved, file.Name)
	})
	savedCopy := filepath.Join(pub, "返回的文档 (1).bin")
	renamed := []DownloadName{{Name: file.Name, Copy: filepath.Base(savedCopy)}}
	if !slices.Equal(s.Files.Renamed, renamed) {
		t.Fatalf("wrong download destination %+v", s.Files.Renamed)
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "existing" {
		t.Fatal("replaced existing file")
	}
	if got, err := os.ReadFile(savedCopy); err != nil || !bytes.Equal(got, inbound) {
		t.Fatal("incorrect automatic copy")
	}
	awaitJob(ActionRequest{Action: "save-file", Value: file.Name, Size: file.Size, Token: dropToken})
	saved := filepath.Join(dir, "save-"+dropToken)
	if got, err := os.ReadFile(saved); err != nil || !bytes.Equal(got, inbound) {
		t.Fatal("incoming bytes not preserved", err)
	}
	profile := s.Accounts.Current
	t.Log("verified incoming file and prepared export")
	stopClient(t, c)
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Fatal("export not cleaned")
	}
	c = labClient(t, n)
	s = waitAccount(t, c, "Running", 0, 1)
	if s.Files == nil || !slices.Contains(s.Files.Inbox, file) || s.Files.Job != nil || len(s.Files.Unread) != 0 {
		t.Fatal("inbox lost across restart")
	}
	if !s.Files.Automatic || s.Files.Saving || !slices.Contains(s.Files.Saved, file.Name) || !slices.Equal(s.Files.Renamed, renamed) ||
		!slices.Equal(s.Files.Recent, []tailcfg.StableNodeID{id}) || s.Files.SaveError != "" {
		t.Fatal("did not restore saved files and recipients")
	}
	s = deviceAction(t, c, s, ActionRequest{Action: "downloads", Enabled: false})
	if s.Files.Automatic {
		t.Fatal("failed to disable downloads")
	}
	s = deviceAction(t, c, s, ActionRequest{Action: "delete-file", Value: file.Name, Size: file.Size})
	if len(s.Files.Inbox) != 0 {
		t.Fatal("file not deleted")
	}
	if !c.RequestAccount(AccountRequest{Session: s.ExitSession, Serial: 1, From: profile, ID: profile, Action: "logout"}) {
		t.Fatal("logout failed")
	}
	end := waitAccount(t, c, "SignedOut", 1, 0)
	if end.Files != nil {
		t.Fatal("left inbox visible")
	}
	if _, err := os.Stat(filepath.Join(n.Dir, ipnlocal.ProfileDataDir, string(profile))); !os.IsNotExist(err) {
		t.Fatal("files left after logout")
	}
	if files, err := os.ReadDir(pub); err != nil || len(files) != 2 {
		t.Fatal("restart duplicated or logout removed exported files")
	}
}
