// Injected by dns_overlay.py only into the host Taildrop package tests.
package taildrop

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tailscale.com/tstest"
	"tailscale.com/tstime"
	"tailscale.com/util/must"
)

func TestHarmonyIncoming(t *testing.T) {
	dir := t.TempDir()
	mgr := managerOptions{
		Logf: t.Logf, Clock: tstime.DefaultClock{}, fileOps: must.Get(newFileOps(dir)),
		SendFileNotify: func() {},
	}.New()
	defer mgr.Shutdown()
	id := clientID("same-device")
	const name = "report.txt"
	read := func(want string) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != want {
			t.Fatalf("received %q want %q, error %v", got, want, err)
		}
	}
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	end := make(chan error, 1)
	go func() {
		_, err := mgr.PutFile(id, name, r, 0, 9)
		end <- err
	}()
	if _, err := io.WriteString(w, "part-"); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(2 * time.Second)
	for {
		a := mgr.IncomingFiles()
		if len(a) == 1 && a[0].Received == 5 && a[0].DeclaredSize == 9 && !a[0].Done {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("wrong progress %+v", a)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := mgr.PutFile(id, name, strings.NewReader("overlap"), 1, 7); !errors.Is(err, ErrFileExists) {
		t.Fatalf("duplicate was not rejected: %v", err)
	}
	if _, err := io.WriteString(w, "done"); err != nil {
		t.Fatal(err)
	}
	w.Close()
	if err := <-end; err != nil {
		t.Fatal(err)
	}
	read("part-done")
	if len(mgr.IncomingFiles()) != 0 {
		t.Fatal("completed file still counted")
	}
}

func TestHarmonyRetryTimer(t *testing.T) {
	dir := t.TempDir()
	clock := tstest.NewClock(tstest.ClockOpts{Start: time.Unix(100, 0)})
	mgr := managerOptions{Logf: t.Logf, Clock: tstime.DefaultClock{Clock: clock},
		fileOps: must.Get(newFileOps(dir))}.New()
	t.Cleanup(mgr.Shutdown)
	id := clientID("retry")
	const name = "resume.txt"
	partial := name + id.partialSuffix()
	queued := func() bool {
		mgr.deleter.mu.Lock()
		defer mgr.deleter.mu.Unlock()
		return mgr.deleter.byName[partial] != nil
	}
	// Hold the first timer immediately after creation. Starting another PUT
	// must not wait for the old timer to enter its select loop.
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	mgr.deleter.event = func(event string) {
		if event == "start waitAndDelete" {
			started <- struct{}{}
			<-release
		}
	}
	if _, err := mgr.PutFile(id, name, strings.NewReader("part-"), 0, 9); err == nil || !queued() {
		t.Fatal("missing partial or timer")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timer not started")
	}
	clock.Advance(deleteDelay + time.Second)
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	end := make(chan error, 1)
	go func() {
		_, err := mgr.PutFile(id, name, r, 5, 4)
		end <- err
	}()
	until := time.Now().Add(2 * time.Second)
	for {
		active := mgr.IncomingFiles()
		if len(active) == 1 && active[0].Received == 5 && active[0].DeclaredSize == 9 && !queued() {
			break
		}
		if time.Now().After(until) {
			t.Fatal("resumed partial still queued, blocked, or missing prefix")
		}
		time.Sleep(5 * time.Millisecond)
	}
	unblock()
	mgr.deleter.group.Wait()
	if _, err := io.WriteString(w, "done"); err != nil {
		t.Fatal(err)
	}
	w.Close()
	if err := <-end; err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != "part-done" {
		t.Fatal("old timer interrupted the transfer", err)
	}
}

func TestHarmonyRetry(t *testing.T) {
	for _, tc := range []struct {
		suffix, want string
		offset       int64
	}{
		{"ok", "ok", 0},
		{"", "", 0},
		{"rest", "part-rest", 5},
	} {
		dir := t.TempDir()
		mgr := managerOptions{
			Logf: t.Logf, Clock: tstime.DefaultClock{}, fileOps: must.Get(newFileOps(dir)),
			SendFileNotify: func() {},
		}.New()
		t.Cleanup(mgr.Shutdown)
		id := clientID("retry")
		const name = "retry.txt"
		if _, err := mgr.PutFile(id, name, strings.NewReader("part-cancelled"), 0, 99); err == nil {
			t.Fatal("short data was marked complete")
		}
		if len(mgr.IncomingFiles()) != 0 {
			t.Fatal("interrupted file still counted")
		}
		if _, err := mgr.PutFile(id, name, strings.NewReader(tc.suffix), tc.offset, int64(len(tc.suffix))); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != tc.want {
			t.Errorf("offset %d: got %q want %q, error %v", tc.offset, got, tc.want, err)
		}
	}
}
