//go:build !ohos

package mobile

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUserCAStores(t *testing.T) {
	const global = "/data/certificates/user_cacerts/0"
	const user = "/data/certificates/user_cacerts/100"
	if !validStores([]string{user, global}) || !validStores([]string{global, global}) {
		t.Fatal("current user and global stores")
	}
	if p, count, err := clientRoots(Network{}); err != nil || p != nil || count != 0 {
		t.Fatal("user trust without opt-in")
	}
	for _, roots := range [][]string{{}, {user}, {global, user}, {user, global, "/tmp"},
		{"/tmp", global}, {global + "/../100", global}, {user + "/", global},
		{global + "0", global}, {user + "00000000", global}} {
		if _, _, err := clientRoots(Network{UserCADirs: roots}); err == nil {
			t.Errorf("accepted untrusted directory %v", roots)
		}
	}
}

func TestUserCAs(t *testing.T) {
	// A private CA and leaf that exist for this test only.
	issue := func(parent *x509.Certificate, signer *ecdsa.PrivateKey, ca bool) (*x509.Certificate, *ecdsa.PrivateKey) {
		t.Helper()
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "coord.example.test"},
			DNSNames: []string{"coord.example.test"}, IsCA: ca, BasicConstraintsValid: true, NotBefore: time.Now().Add(-time.Hour),
			NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
		if ca {
			tpl.KeyUsage |= x509.KeyUsageCertSign
			tpl.SerialNumber = big.NewInt(1)
			tpl.Subject.CommonName = "Temporary Authority"
		}
		if parent == nil {
			parent = tpl
			signer = k
		}
		raw, err := x509.CreateCertificate(rand.Reader, tpl, parent, &k.PublicKey, signer)
		if err != nil {
			t.Fatal(err)
		}
		cert, err := x509.ParseCertificate(raw)
		if err != nil {
			t.Fatal(err)
		}
		return cert, k
	}
	ca, signer := issue(nil, nil, true)
	leaf, _ := issue(ca, signer, false)
	pemBytes := func(cert *x509.Certificate) []byte {
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	}
	root, outside := t.TempDir(), t.TempDir()
	write := func(dir, name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(outside, "root", pemBytes(ca))
	if err := os.Symlink(filepath.Join(outside, "root"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	write(root, "leaf", pemBytes(leaf))
	write(root, ".pending", pemBytes(ca))
	write(root, "garbage", []byte("invalid certificate"))
	write(root, "oversize", append(pemBytes(ca), make([]byte, 16385)...))
	load := func(n int) *x509.CertPool {
		t.Helper()
		p := x509.NewCertPool()
		seen := map[[32]byte]bool{}
		if err := appendUserCAs(root, p, seen); err != nil || len(seen) != n {
			t.Fatalf("loaded %d CAs, want %d: %v", len(seen), n, err)
		}
		return p
	}
	opts := x509.VerifyOptions{DNSName: "coord.example.test", Roots: load(0)}
	if _, err := leaf.Verify(opts); err == nil {
		t.Fatal("trusted a leaf, symlink or invalid file")
	}
	write(root, "user.pem", pemBytes(ca))
	write(root, "duplicate", pemBytes(ca))
	opts.Roots = load(1)
	if _, err := leaf.Verify(opts); err != nil {
		t.Fatal(err)
	}
	opts.DNSName = "other.example.test"
	if _, err := leaf.Verify(opts); err == nil {
		t.Fatal("host mismatch")
	}
	opts.DNSName = "coord.example.test"
	opts.CurrentTime = time.Now().Add(2 * time.Hour)
	if _, err := leaf.Verify(opts); err == nil {
		t.Fatal("expired certificate")
	}
	for _, file := range []string{"user.pem", "duplicate"} {
		if err := os.Remove(filepath.Join(root, file)); err != nil {
			t.Fatal(err)
		}
	}
	load(0)
}
