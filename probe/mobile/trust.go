package mobile

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// These are HarmonyOS certificate manager's read-only shared directories.
// Only certificateManager.getCertificateStorePath supplies these two names.
// Never accept an arbitrary path or PEM data from a command or UI request.
func validStores(dirs []string) bool {
	const prefix = "/data/certificates/user_cacerts/"
	if len(dirs) != 2 || dirs[1] != prefix+"0" {
		return false
	}
	id, ok := strings.CutPrefix(dirs[0], prefix)
	n, err := strconv.ParseUint(id, 10, 32)
	return ok && err == nil && strconv.FormatUint(n, 10) == id
}

var errCertStore = errors.New("无法读取用户 CA 证书目录，请检查系统设置或关闭用户 CA 信任")

// Load fresh certificates on each connection. Never change the Go process's
// system pool: turning the preference off must also remove trust on reconnect.
func clientRoots(n Network) (*x509.CertPool, int, error) {
	if n.UserCADirs == nil {
		return n.testRoots, 0, nil
	}
	if !validStores(n.UserCADirs) {
		return nil, 0, errCertStore
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		return nil, 0, errCertStore
	}
	seen := make(map[[32]byte]bool)
	for i, dir := range n.UserCADirs {
		if i == 1 && n.UserCADirs[0] == dir {
			continue
		}
		if err := appendUserCAs(dir, pool, seen); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, 0, errCertStore
		}
	}
	if len(seen) == 0 {
		return nil, 0, nil
	}
	return pool, len(seen), nil
}

func appendUserCAs(dir string, pool *x509.CertPool, seen map[[32]byte]bool) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	entries, err := f.ReadDir(1025)
	if err != nil && err != io.EOF {
		return err
	}
	if len(entries) > 1024 {
		return errCertStore
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || strings.HasPrefix(name, ".") || !filepath.IsLocal(name) {
			continue
		}
		file, err := root.Open(name)
		if err != nil {
			continue
		}
		const maxSize = 16 << 10
		raw, err := io.ReadAll(io.LimitReader(file, maxSize+1))
		file.Close()
		if err != nil || len(raw) > maxSize {
			continue
		}
		block, _ := pem.Decode(raw)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) > 0 {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !cert.BasicConstraintsValid || !cert.IsCA ||
			(cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageCertSign == 0) {
			continue
		}
		sum := sha256.Sum256(cert.Raw)
		if !seen[sum] {
			pool.AddCert(cert)
			seen[sum] = true
		}
	}
	return nil
}
