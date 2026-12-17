package mobile

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"tailscale.com/ipn"
	"tailscale.com/ipn/store"
)

func TestStateMigration(t *testing.T) {
	p := filepath.Join(t.TempDir(), "client.state")
	old, err := store.NewFileStore(t.Logf, p)
	if err != nil {
		t.Fatal(err)
	}
	const k ipn.StateKey = "sample-node"
	v := []byte("persisted-test-value")
	if err := old.WriteState(k, v); err != nil {
		t.Fatal(err)
	}
	readFile := func() []byte {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	raw := readFile()
	failing := func(create bool) ([32]byte, error) {
		if !create {
			return [32]byte{}, errors.New("locked device")
		}
		return [32]byte{1}, nil
	}
	if _, _, err := openNodeStore(p, failing); err == nil || !bytes.Equal(raw, readFile()) {
		t.Fatal("migration must leave legacy data in place when key verification fails")
	}
	key := func(bool) ([32]byte, error) { return [32]byte{4}, nil }
	s, mode, err := openNodeStore(p, key)
	if err != nil || mode != "migrated" {
		t.Fatal(mode, err)
	}
	if x, err := s.ReadState(k); err != nil || !bytes.Equal(v, x) {
		t.Fatal("migration changed state")
	}
	enc := readFile()
	if !bytes.HasPrefix(enc, []byte(stateHeader)) || bytes.Contains(enc, []byte(k)) || bytes.Contains(enc, v) {
		t.Fatal("expected encrypted format")
	}
	if _, _, err := openNodeStore(p, func(create bool) ([32]byte, error) {
		if create {
			t.Fatal("tried to generate another key")
		}
		return [32]byte{7}, nil
	}); err == nil || !bytes.Equal(enc, readFile()) {
		t.Fatal("wrong key accepted or ciphertext modified")
	}
	s, mode, err = openNodeStore(p, key)
	if err != nil || mode != "opened" {
		t.Fatal(mode, err)
	}
	x, err := s.ReadState(k)
	if err != nil || !bytes.Equal(v, x) {
		t.Fatal("reopen changed state")
	}
	x[0] ^= 1
	if y, _ := s.ReadState(k); !bytes.Equal(y, v) {
		t.Fatal("returned a mutable alias")
	}
	if err := s.WriteState(k, nil); err != nil {
		t.Fatal(err)
	}
	s, _, err = openNodeStore(p, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadState(k); !errors.Is(err, ipn.ErrStateNotExist) {
		t.Fatal(err)
	}
	if err := s.WriteState(k, v); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(enc, readFile()) {
		t.Fatal("reused ciphertext")
	}
	enc[len(enc)-1] ^= 1
	for _, invalid := range [][]byte{enc, enc[:len(stateHeader)+1], {}, []byte("null"), []byte("broken")} {
		if err := os.WriteFile(p, invalid, 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := openNodeStore(p, key); err == nil || !bytes.Equal(invalid, readFile()) {
			t.Fatal("corrupted state accepted or modified")
		}
	}
}

func TestStateWriteRollback(t *testing.T) {
	p := filepath.Join(t.TempDir(), "client.state")
	s, _, err := openNodeStore(p, func(bool) ([32]byte, error) { return [32]byte{1}, nil })
	if err != nil {
		t.Fatal(err)
	}
	s.path = filepath.Dir(p) // Deliberately cannot be replaced with a regular file.
	if s.WriteState("missing", []byte("uncommitted")) == nil {
		t.Fatal("write succeeded")
	}
	if _, err := s.ReadState("missing"); !errors.Is(err, ipn.ErrStateNotExist) {
		t.Fatal(err)
	}
}
