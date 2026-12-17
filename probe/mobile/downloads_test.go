//go:build !ohos

package mobile

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"
)

func TestUnreadInbox(t *testing.T) {
	n := testNetwork(t)
	store, _, err := openNodeStore(filepath.Join(n.Dir, "state"), n.keySource)
	if err != nil {
		t.Fatal(err)
	}
	d := delivery{aead: store.aead, path: filepath.Join(n.Dir, "prefs"), id: "first"}
	list := []apitype.WaitingFile{{Name: "a-empty", Size: 0}, {Name: "b-secret", Size: 41}}
	newNames, rev := d.unread(list[:1])
	if !slices.Equal(newNames, []string{"a-empty"}) || d.markRead(list, "", rev) == "" || len(d.prefs.Read) != 0 {
		t.Fatal("a stale bulk action should not acknowledge a newly arrived file")
	}
	_, rev = d.unread(list)
	if d.markRead(list, "b-secret", rev) != "" {
		t.Fatal("mark one")
	}
	only, revision := d.unread(list)
	if !slices.Equal(only, []string{"a-empty"}) || d.markRead(list, "", revision) != "" {
		t.Fatal("mark remaining")
	}
	if left, current := d.unread(list); len(left) != 0 || current != "" {
		t.Fatal("pending after acknowledgement")
	}
	raw, err := os.ReadFile(d.path)
	if err != nil || bytes.Contains(raw, []byte("b-secret")) {
		t.Fatal("plaintext inbox metadata")
	}
	d.id = "second"
	if _, err := d.aead.Open(nil, nil, raw, d.aad()); err == nil {
		t.Fatal("metadata crossed identity")
	}
	d.id = "first"
	d.forget("a-empty")
	list[1].Size++
	if pending, _ := d.unread(list); len(pending) != 2 {
		t.Fatal("deleted or changed file treated as read")
	}
	d.path = ""
	_, current := d.unread(list)
	if d.markRead(list, "", current) == "" {
		t.Fatal("failed persistence not reported")
	}
	if pending, _ := d.unread(list); len(pending) != 2 {
		t.Fatal("persistence failure lost unread state")
	}
}

func TestDownloadsPath(t *testing.T) {
	for _, bundle := range []string{"", "x", "download/else", "../downloads", "a...b", "valid.name/path"} {
		if downloadsFor(Network{Bundle: bundle}) != "" {
			t.Fatalf("bad app %q", bundle)
		}
	}
	if downloadsFor(Network{Bundle: "example.test.client"}) != "/storage/Users/currentUser/Download/example.test.client" {
		t.Fatal("wrong download directory")
	}
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "original.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "file.txt")); err != nil {
		t.Fatal(err)
	}
	write := func(name string, size int64, ctx context.Context) error {
		_, err := exportDownload(ctx, dir, apitype.WaitingFile{Name: name, Size: size}, strings.NewReader("ok"))
		return err
	}
	for _, name := range []string{"../bad", "/bad", "a/b", "foo.partial", "link.desktop", ".hidden", "unsafe.LNK", "shortcut.URL", strings.Repeat("a", 32) + ".txt"} {
		if err := write(name, 2, t.Context()); err == nil {
			t.Fatalf("saved %s", name)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(write("abort", 2, ctx), context.Canceled) || write("short", 3, t.Context()) == nil || write("long", 1, t.Context()) == nil {
		t.Fatal("accepted a canceled or changed file")
	}
	if err := write("file.txt", 2, t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(outside); err != nil || string(got) != "outside" {
		t.Fatal("overwrote existing symlink")
	}
	if got, err := os.ReadFile(filepath.Join(dir, "file (1).txt")); err != nil || string(got) != "ok" {
		t.Fatal("collision not resolved")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatal("stray partial files")
	}
	long := strings.Repeat("网", 83) + ".txt"
	if err := write(long, 2, t.Context()); err != nil {
		t.Fatal(err)
	}
	copyName, err := exportDownload(t.Context(), dir, apitype.WaitingFile{Name: long, Size: 2}, strings.NewReader("ok"))
	if err != nil || copyName != strings.Repeat("网", 82)+" (1).txt" {
		t.Fatalf("incorrect UTF-8 suffix: %q, %v", copyName, err)
	}
	linked := filepath.Join(t.TempDir(), "link")
	if os.Symlink(dir, linked) != nil {
		t.Fatal("test setup")
	}
	dir = linked
	if write("symlink.txt", 2, t.Context()) == nil {
		t.Fatal("followed alternate directory")
	}
}

type replacedDownloadReader struct {
	dir   string
	wrote bool
}

func (r *replacedDownloadReader) Read(buf []byte) (int, error) {
	if !r.wrote {
		r.wrote = true
		return copy(buf, "part"), nil
	}
	path := filepath.Join(r.dir, "copy.txt")
	if err := os.Rename(path, path+".moved"); err != nil {
		return 0, err
	}
	if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
		return 0, err
	}
	return 0, context.Canceled
}

func TestInterruptedDownload(t *testing.T) {
	dir := t.TempDir()
	file := apitype.WaitingFile{Name: "copy.txt", Size: 25}
	_, err := exportDownload(t.Context(), dir, file, &replacedDownloadReader{dir: dir})
	if !errors.Is(err, context.Canceled) || !errors.Is(err, errPartialDownload) {
		t.Fatalf("missing cleanup result: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "copy.txt.moved")); err != nil || len(b) != 0 {
		t.Fatalf("partial contents retained, size=%d err=%v", len(b), err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, file.Name)); err != nil || string(b) != "replacement" {
		t.Fatal("replacement was modified")
	}
	d := &delivery{active: &deliveryCopy{file: file, cancel: func() {}, err: err}}
	d.finish()
	if d.saved(file) || !strings.Contains(d.issue, "文件管理") {
		t.Fatal("missing guidance after cleanup failure")
	}
}

func TestDownloadsRecent(t *testing.T) {
	n := testNetwork(t)
	store, _, err := openNodeStore(filepath.Join(n.Dir, "state"), n.keySource)
	if err != nil {
		t.Fatal(err)
	}
	d := delivery{aead: store.aead, path: filepath.Join(n.Dir, "prefs"), id: "a"}
	for i, peer := range []string{"one", "two", "three", "four", "three"} {
		d.sent(&FileProgress{Action: "send-file", Serial: int64(i + 1), ID: tailcfg.StableNodeID(peer), Finished: true})
	}
	d.sent(&FileProgress{Action: "send-file", Serial: 6, ID: "failed", Finished: true, Error: "failed"})
	if !slices.Equal(d.prefs.Recent, []tailcfg.StableNodeID{"three", "four", "two"}) {
		t.Fatal("incorrect recent order")
	}
	data, err := os.ReadFile(d.path)
	if err != nil || bytes.Contains(data, []byte("three")) {
		t.Fatal("unprotected preference")
	}
	d.id = "b"
	if _, err := store.aead.Open(nil, nil, data, d.aad()); err == nil {
		t.Fatal("recipient data shared across profiles")
	}
}

func TestInterruptedDownloadRecovery(t *testing.T) {
	n := testNetwork(t)
	store, _, err := openNodeStore(filepath.Join(n.Dir, "state"), n.keySource)
	if err != nil {
		t.Fatal(err)
	}
	base := delivery{aead: store.aead, path: filepath.Join(n.Dir, "prefs"), id: "first", dir: n.Dir}
	d := base
	d.prefs.Enabled, d.prefs.Pending = true, true
	if !d.persist() {
		t.Fatal(d.issue)
	}
	d = base
	d.restore()
	view := DropState{Inbox: []apitype.WaitingFile{{Name: "file.txt", Size: 314}}}
	d.tick(t.Context(), nil, &view)
	if d.active != nil || !view.Automatic || !strings.Contains(view.SaveError, "上次保存") {
		t.Fatal("incomplete export retried without consent")
	}
	if d.configure(true) != "" || d.prefs.Pending || d.issue != "" {
		t.Fatal("manual retry did not clear warning")
	}
	d.prefs.Pending = true
	d.active = &deliveryCopy{file: view.Inbox[0], cancel: func() {}, err: errPartialDownload, done: make(chan struct{})}
	close(d.active.done)
	if d.configure(false) != "" || d.prefs.Enabled || !strings.Contains(d.issue, "文件管理") {
		t.Fatal("cancellation hid a partial download")
	}
	d = base
	d.restore()
	if d.prefs.Enabled || !d.prefs.Pending || d.issue == "" {
		t.Fatal("cleanup warning lost on restart")
	}
}
