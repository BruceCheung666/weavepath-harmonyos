package mobile

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"

	"tailscale.com/types/key"
)

// The platform owns the private key. No method allows exporting it or
// signing arbitrary strings received through the UI or command files.
type attestationStore interface {
	generate(alias string) error
	public(alias string) ([]byte, error)
	sign(alias string, message []byte) ([]byte, error)
	remove(alias string) error
	aliases() ([]string, error)
}

var deviceKeys attestationStore

const keyPrefix = "wp-hw-v1-"

var keyAlias = regexp.MustCompile("^" + keyPrefix + "[0-9a-f]{32}$")
var errHardware = errors.New("系统密钥库无法完成设备认证")

type keyReference struct {
	Alias  string
	Public []byte
}

type platformSigner struct {
	alias string
	pub   *ecdsa.PublicKey
}

var _ key.HardwareAttestationKey = (*platformSigner)(nil)
var _ crypto.MessageSigner = (*platformSigner)(nil)

func registerDeviceKeys(store attestationStore) {
	deviceKeys = store
	key.RegisterHardwareAttestationKeyFns(
		func() key.HardwareAttestationKey { return &platformSigner{} },
		func() (key.HardwareAttestationKey, error) { return createDeviceKey() },
	)
}

func createDeviceKey() (*platformSigner, error) {
	if deviceKeys == nil {
		return nil, key.ErrUnsupported
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	alias := keyPrefix + hex.EncodeToString(token[:])
	if err := deviceKeys.generate(alias); err != nil {
		return nil, err
	}
	k, err := loadDeviceKey(alias)
	if err != nil {
		deviceKeys.remove(alias)
		return nil, err
	}
	return k, nil
}

func loadDeviceKey(alias string) (*platformSigner, error) {
	if !keyAlias.MatchString(alias) || deviceKeys == nil {
		return nil, errHardware
	}
	der, err := deviceKeys.public(alias)
	if err != nil {
		return nil, err
	}
	any, err := x509.ParsePKIXPublicKey(der)
	pk, ok := any.(*ecdsa.PublicKey)
	if err != nil || !ok || pk.Curve != elliptic.P256() {
		return nil, errHardware
	}
	return &platformSigner{alias: alias, pub: pk}, nil
}

func (s *platformSigner) IsZero() bool             { return s == nil || s.pub == nil }
func (s *platformSigner) Public() crypto.PublicKey { return s.pub }
func (s *platformSigner) Clone() key.HardwareAttestationKey {
	if s == nil {
		return nil
	}
	k := *s
	return &k
}

// Clones share the persistent key. Close is not a deletion signal.
func (s *platformSigner) Close() error { return nil }

// ECC/SHA-256 in HUKS accepts messages, not pre-hashed digests. The
// HarmonyOS overlay uses crypto.SignMessage to hash exactly once.
func (s *platformSigner) Sign(io.Reader, []byte, crypto.SignerOpts) ([]byte, error) {
	return nil, errors.New("HUKS requires the original message")
}

func (s *platformSigner) SignMessage(_ io.Reader, message []byte, opts crypto.SignerOpts) ([]byte, error) {
	if s.IsZero() || opts == nil || opts.HashFunc() != crypto.SHA256 || len(message) == 0 || len(message) > 1024 {
		return nil, errHardware
	}
	sig, err := deviceKeys.sign(s.alias, message)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(message)
	if !ecdsa.VerifyASN1(s.pub, digest[:], sig) {
		return nil, errHardware
	}
	return sig, nil
}

func (s *platformSigner) MarshalJSON() ([]byte, error) {
	if s.IsZero() {
		return []byte("null"), nil
	}
	pk, err := s.pub.Bytes()
	if err != nil {
		return nil, err
	}
	return json.Marshal(keyReference{Alias: s.alias, Public: pk})
}

func (s *platformSigner) UnmarshalJSON(raw []byte) error {
	var ref keyReference
	if json.Unmarshal(raw, &ref) != nil || len(ref.Public) != 65 {
		return errHardware
	}
	loaded, err := loadDeviceKey(ref.Alias)
	if err != nil {
		return err
	}
	pk, err := loaded.pub.Bytes()
	if err != nil || !bytes.Equal(ref.Public, pk) {
		return errHardware
	}
	*s = *loaded
	return nil
}

func (s *nodeStore) hasDeviceKeys() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, b := range s.data {
		if bytes.Contains(b, []byte(keyPrefix)) {
			return true
		}
	}
	return false
}

// Collect only this feature's random aliases, after the sole LocalBackend
// has shut down and all StateStore writes are committed. This also covers
// keys created by an abandoned login. Unrelated aliases are never removed.
func (s *nodeStore) collectDeviceKeys() {
	if deviceKeys == nil {
		return
	}
	names, err := deviceKeys.aliases()
	if err != nil {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
outer:
	for _, name := range names {
		if !keyAlias.MatchString(name) {
			continue
		}
		for _, b := range s.data {
			if bytes.Contains(b, []byte(name)) {
				continue outer
			}
		}
		deviceKeys.remove(name)
	}
}
