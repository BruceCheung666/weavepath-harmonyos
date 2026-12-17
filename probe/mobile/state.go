package mobile

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"sync"

	"tailscale.com/atomicfile"
	"tailscale.com/ipn"
)

const stateHeader = "TNSTATE\x01"

// The provider may create a key only for a new installation or when
// migrating an existing Tailscale FileStore. Never replace a missing key
// for an encrypted file.
type keySource func(create bool) ([32]byte, error)

type nodeStore struct {
	mu   sync.RWMutex
	path string
	aead cipher.AEAD
	data map[ipn.StateKey][]byte
}

var _ ipn.StateStore = (*nodeStore)(nil)

func openNodeStore(path string, loadKey keySource) (*nodeStore, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, "", err
	}
	sealed := bytes.HasPrefix(raw, []byte(stateHeader))
	s := &nodeStore{path: path, data: make(map[ipn.StateKey][]byte)}
	mode := "created"
	if err == nil && !sealed {
		// This is the exact JSON map written by store.NewFileStore.
		if json.Unmarshal(raw, &s.data) != nil || s.data == nil {
			return nil, "", errors.New("invalid previous node state")
		}
		mode = "migrated"
	}
	key, err := loadKey(!sealed)
	defer clear(key[:])
	if err != nil {
		return nil, "", err
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, "", err
	}
	s.aead, err = cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, "", err
	}
	if sealed {
		plain, err := s.open(raw)
		if err != nil {
			return nil, "", err
		}
		defer clear(plain)
		if json.Unmarshal(plain, &s.data) != nil || s.data == nil {
			return nil, "", errors.New("invalid encrypted node state")
		}
		return s, "opened", nil
	}
	// Verify that the OS can return the key again before the first write.
	again, err := loadKey(false)
	defer clear(again[:])
	if err != nil || again != key {
		return nil, "", errors.New("node key read-back failed")
	}
	if err := s.commit(s.data); err != nil {
		return nil, "", err
	}
	return s, mode, nil
}

func (s *nodeStore) open(data []byte) ([]byte, error) {
	if !bytes.HasPrefix(data, []byte(stateHeader)) {
		return nil, errors.New("invalid state header")
	}
	plain, err := s.aead.Open(nil, nil, data[len(stateHeader):], []byte(stateHeader))
	if err != nil {
		return nil, errors.New("node state authentication failed")
	}
	return plain, nil
}

func (s *nodeStore) commit(data map[ipn.StateKey][]byte) error {
	plain, err := json.Marshal(data)
	if err != nil {
		return err
	}
	defer clear(plain)
	buf := s.aead.Seal([]byte(stateHeader), nil, plain, []byte(stateHeader))
	check, err := s.open(buf)
	defer clear(check)
	if err != nil || !bytes.Equal(plain, check) {
		return errors.New("node state verification failed")
	}
	return atomicfile.WriteFile(s.path, buf, 0600)
}

func (s *nodeStore) ReadState(k ipn.StateKey) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.data[k]
	if !ok {
		return nil, ipn.ErrStateNotExist
	}
	return bytes.Clone(b), nil
}

func (s *nodeStore) WriteState(k ipn.StateKey, v []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, exists := s.data[k]; exists == (v != nil) && bytes.Equal(prev, v) {
		return nil
	}
	next := maps.Clone(s.data)
	if v == nil {
		delete(next, k)
	} else {
		next[k] = bytes.Clone(v)
	}
	if err := s.commit(next); err != nil {
		return err
	}
	s.data = next
	return nil
}
