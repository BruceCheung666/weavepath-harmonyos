//go:build !ohos && harmony_dns

package mobile

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tailscale.com/posture"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
	"tailscale.com/util/syspolicy/pkey"
	"tailscale.com/util/syspolicy/ptype"
)

// Software keys exist only in this test file. They never enter a HAP.
type fixtureKeys struct {
	mu     sync.Mutex
	keys   map[string]*ecdsa.PrivateKey
	broken atomic.Bool
}

var testKeys = &fixtureKeys{keys: map[string]*ecdsa.PrivateKey{}}

func init() { registerDeviceKeys(testKeys) }
func (f *fixtureKeys) generate(a string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.broken.Load() || f.keys[a] != nil {
		return errHardware
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err == nil {
		f.keys[a] = k
	}
	return err
}
func (f *fixtureKeys) public(a string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keys[a] == nil {
		return nil, errHardware
	}
	return x509.MarshalPKIXPublicKey(&f.keys[a].PublicKey)
}
func (f *fixtureKeys) sign(a string, b []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := f.keys[a]
	if k == nil {
		return nil, errHardware
	}
	sum := sha256.Sum256(b)
	if f.broken.Load() {
		sum[0] ^= 1
	}
	return ecdsa.SignASN1(rand.Reader, k, sum[:])
}
func (f *fixtureKeys) remove(a string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.keys, a)
	return nil
}
func (f *fixtureKeys) aliases() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Collect(maps.Keys(f.keys)), nil
}

func TestDeviceKey(t *testing.T) {
	k, err := createDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	defer testKeys.remove(k.alias)
	b, err := json.Marshal(k)
	if err != nil || !bytes.Contains(b, []byte(k.alias)) || !bytes.Contains(b, []byte("Public")) || bytes.Contains(b, []byte("Private")) {
		t.Fatal("unexpected key encoding")
	}
	var back platformSigner
	if err := json.Unmarshal(b, &back); err != nil || !back.pub.Equal(k.pub) {
		t.Fatal("key restore")
	}
	clone := back.Clone()
	clone.Close()
	message := []byte("1700000000|nodekey:fixture")
	if _, err := back.Sign(nil, message, crypto.SHA256); err == nil {
		t.Fatal("prehash accepted")
	}
	if _, err := back.SignMessage(nil, message, crypto.SHA512); err == nil {
		t.Fatal("incorrect algorithm")
	}
	if _, err := crypto.SignMessage(clone, nil, message, crypto.SHA256); err != nil {
		t.Fatal(err)
	}
	testKeys.broken.Store(true)
	_, err = crypto.SignMessage(clone, nil, message, crypto.SHA256)
	testKeys.broken.Store(false)
	if !errors.Is(err, errHardware) {
		t.Fatal("wrong digest accepted")
	}
	if err := testKeys.remove(k.alias); err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal(b, &back) == nil {
		t.Fatal("missing alias accepted")
	}
	if err := testKeys.generate(k.alias); err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal(b, &back) == nil {
		t.Fatal("replacement public key accepted")
	}
}

func TestManagedPosture(t *testing.T) {
	for _, s := range []string{`{"HardwareAttestation":null}`, `{"HostName":"oops"}`, `{"AuthKey":"a","AuthKey":"b"}`, `{"PostureChecking":"yes"}`, `{"DeviceSerialNumber":"x/y"}`, `{"OnboardingFlow":"never"}`} {
		if _, err := parseManagement([]byte(s)); err == nil {
			t.Fatalf("accepted key %s", s)
		}
	}
	for _, mode := range []string{"always", "never", "user-decides"} {
		m := managed(t, `{"PostureChecking":"`+mode+`","DeviceSerialNumber":"synthetic-only","OnboardingFlow":"hide"}`)
		choice, _ := m.GetPreferenceOption(pkey.PostureChecking, ptype.ShowChoiceByPolicy)
		serial, err := posture.GetSerialNumbers(m, t.Logf)
		if err != nil || choice.ShouldEnable(false) != (mode == "always") || (len(serial) == 1) != (mode == "always") ||
			strings.Contains(m.PublicJSON(), "synthetic") || !m.view.HideIntro {
			t.Fatal("serial number scope")
		}
		if mode == "always" && (serial[0] != "synthetic-only" || m.acceptsControl("https://other.example")) {
			t.Fatal("posture value redirected")
		}
	}
	if addrs, err := posture.GetHardwareAddrs(); len(addrs) > 0 || err != nil {
		t.Fatal("collected hardware addresses")
	}
}

func TestManagedAttestation(t *testing.T) {
	n := testNetwork(t)
	ctrl := labControl(t, true)
	ctrl.HTTPTestServer.Close()
	// RequireAuthKey in the testcontrol implementation rejects every
	// registration including existing nodes. The separate enrollment test
	// requires a key. Here a returning node must use its saved credentials.
	var mu sync.Mutex
	var accepted []key.HardwareAttestationPublic
	var invalid atomic.Int32
	ctrl.HoldMapRequest = func(req *tailcfg.MapRequest) func() {
		ts := req.HardwareAttestationKeySignatureTimestamp
		digest := sha256.Sum256(fmt.Appendf(nil, "%d|%s", ts.Unix(), req.NodeKey.String()))
		if ts.IsZero() || req.HardwareAttestationKey.IsZero() ||
			!ecdsa.VerifyASN1(req.HardwareAttestationKey.Verifier(), digest[:], req.HardwareAttestationKeySignature) {
			invalid.Add(1)
		} else {
			mu.Lock()
			accepted = append(accepted, req.HardwareAttestationKey)
			mu.Unlock()
		}
		return nil
	}
	ctrl.HTTPTestServer = httptest.NewTLSServer(ctrl)
	t.Cleanup(ctrl.HTTPTestServer.Close)
	n.testRoots = x509.NewCertPool()
	n.testRoots.AddCert(ctrl.HTTPTestServer.Certificate())
	m := managed(t, `{"HardwareAttestation":true,"LoginURL":"`+ctrl.BaseURL()+`","AuthKey":"fixture-hardware-only"}`)
	n.PolicyRevision = m.view.Revision
	start := func() *Client {
		c := NewManaged(m)
		go c.Run(n)
		t.Cleanup(func() { stopClient(t, c) })
		return c
	}
	testKeys.broken.Store(true)
	bad := start()
	select {
	case <-bad.Done():
	case <-time.After(6 * time.Second):
		testKeys.broken.Store(false)
		t.Fatal("key creation failure did not stop enrollment")
	}
	testKeys.broken.Store(false)
	if ctrl.NumNodes() != 0 {
		t.Fatal("unattested registration")
	}
	if err := testKeys.generate("another-feature"); err != nil {
		t.Fatal(err)
	}
	defer testKeys.remove("another-feature")
	c := start()
	s := waitForPlan(t, c, "first signed map", func(s Snapshot) bool { return s.Local != nil && s.Accounts.Current != "" })
	if strings.Contains(c.JSON(), keyPrefix) || strings.Contains(c.JSON(), "hwattestpub:") {
		t.Fatal("published device key")
	}
	stopClient(t, c)
	names, _ := testKeys.aliases()
	if len(names) != 2 || !slices.Contains(names, "another-feature") {
		t.Fatalf("unretained or extra aliases %d", len(names))
	}
	mu.Lock()
	nBefore := len(accepted)
	mu.Unlock()
	if nBefore == 0 || invalid.Load() != 0 {
		t.Fatalf("map signatures successful %d invalid %d", nBefore, invalid.Load())
	}
	c = start()
	next := waitForPlan(t, c, "restored signed map", func(q Snapshot) bool { return q.Accounts.Current == s.Accounts.Current && q.Local != nil })
	if !c.RequestAccount(AccountRequest{Session: next.ExitSession, From: next.Accounts.Current, ID: next.Accounts.Current, Serial: 1, Action: "logout"}) {
		t.Fatal("logout refused")
	}
	waitAccount(t, c, "SignedOut", 1, 0)
	stopClient(t, c)
	mu.Lock()
	defer mu.Unlock()
	if len(accepted) <= nBefore || invalid.Load() != 0 {
		t.Fatal("missing or invalid restored map signature")
	}
	for _, pk := range accepted {
		if !pk.Equal(accepted[0]) {
			t.Fatal("changed device key on restart")
		}
	}
	names, _ = testKeys.aliases()
	if len(names) != 1 || names[0] != "another-feature" {
		t.Fatalf("incorrect cleanup after logout: %d aliases", len(names))
	}
}
