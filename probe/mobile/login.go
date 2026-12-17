package mobile

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/nacl/box"
	"tailscale.com/ipn"
)

// Login is safe to publish to the UI. Only the VPN process holds the matching
// private key. A new key pair is made whenever the backend changes identity.
type Login struct {
	Control string
	Public  string
	WithKey bool
	Reauth  bool
	Expires int64
}

const loginLifetime = 10 * time.Minute

func (c *Client) clearBrowserLocked() {
	c.snap.URL = ""
	c.snap.Login.Reauth = false
	c.snap.Login.Expires = 0
}

func (c *Client) expireBrowserLocked(now time.Time) {
	if end := c.snap.Login.Expires; end != 0 && now.UnixMilli() >= end {
		c.clearBrowserLocked()
		c.snap.Error = "登录链接已过期，请重新获取"
	}
}

// The browser URL is itself a short-lived credential. Seal it before
// handing the snapshot to the VPN extension. Different associated data
// prevents substitution of a node-state blob, server or previous session.
type BrowserLogin struct {
	Session string
	Control string
	URL     string
}

func (b BrowserLogin) aad() []byte {
	return []byte("TNLOGIN\x01" + b.Session + "\x00" + b.Control)
}

func (b BrowserLogin) seal(aead cipher.AEAD, now time.Time) string {
	if b.Session == "" || !loginURL(b.URL, b.Control) {
		return ""
	}
	raw := []byte(strconv.FormatInt(now.Unix(), 10) + "\n" + b.URL)
	defer clear(raw)
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nil, nil, raw, b.aad()))
}

func (b BrowserLogin) open(load keySource, now time.Time) string {
	if b.Session == "" || len(b.URL) > 6000 || !validControl(b.Control) {
		return ""
	}
	data, err := base64.RawURLEncoding.DecodeString(b.URL)
	if err != nil || len(data) < 28 {
		return ""
	}
	key, err := load(false)
	defer clear(key[:])
	if err != nil {
		return ""
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return ""
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return ""
	}
	raw, err := aead.Open(nil, nil, data, b.aad())
	if err != nil {
		return ""
	}
	defer clear(raw)
	ts, link, ok := bytes.Cut(raw, []byte{'\n'})
	created, err := strconv.ParseInt(string(ts), 10, 64)
	age := now.Sub(time.Unix(created, 0))
	if !ok || err != nil || age < 0 || age >= loginLifetime || !loginURL(string(link), b.Control) {
		return ""
	}
	return string(link)
}

func OpenLogin(b BrowserLogin) string { return b.open(platformKey, time.Now()) }

type loginBox struct {
	pub, priv *[32]byte
}

func (c *Client) rotateLoginLocked() {
	pub, priv, err := box.GenerateKey(rand.Reader)
	c.login = loginBox{}
	c.snap.Login = Login{}
	if err == nil {
		c.login = loginBox{pub, priv}
		c.snap.Login.Public = base64.RawURLEncoding.EncodeToString(pub[:])
	}
}

// Require an HTTPS origin, never a raw URL with userinfo, arbitrary path,
// credentials, query or fragment. The in-package USB/lab override is separate.
func validControl(origin string) bool {
	if origin == "" {
		return true
	}
	if len(origin) > 300 || !strings.HasPrefix(origin, "https://") || strings.ContainsAny(origin[8:], "/?#@\\%") {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || u.Host == "" || u.Host != origin[8:] || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 || p[0] == '0' {
			return false
		}
	}
	h := u.Hostname()
	if h == "" || len(h) > 253 || h != strings.ToLower(h) {
		return false
	}
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Zone() == "" && !a.IsUnspecified() && !a.IsMulticast() &&
			a.Is6() == strings.HasPrefix(u.Host, "[")
	}
	if strings.ContainsAny(u.Host, "[]") {
		return false
	}
	labels := strings.Split(h, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
				return false
			}
		}
	}
	last := labels[len(labels)-1]
	return strings.Trim(last, "0123456789") != "" && !strings.HasPrefix(last, "0x")
}

func loginURL(raw, control string) bool {
	if !validControl(control) || len(raw) > 4096 || !strings.HasPrefix(raw, "https://") ||
		strings.ContainsAny(raw, "\\ \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || !strings.HasPrefix(u.Path, "/") {
		return false
	}
	origin := "https://" + u.Host
	if control == "" || ipn.IsLoginServerSynonym(control) {
		return ipn.IsLoginServerSynonym(origin)
	}
	return origin == control
}

func profileControl(saved, requested, lab string) (string, error) {
	if lab != "" {
		if requested != "" || (saved != "" && saved != lab && !ipn.IsLoginServerSynonym(saved)) {
			return "", errors.New("test profile has different control")
		}
		return lab, nil
	}
	if !validControl(saved) || !validControl(requested) || (saved != "" && requested != "" && saved != requested) {
		return "", errors.New("invalid profile origin")
	}
	if saved != "" {
		return saved, nil
	}
	return requested, nil
}

func validAuth(key []byte) bool {
	if len(key) < 1 || len(key) > 2048 {
		return false
	}
	for _, ch := range key {
		if ch < '!' || ch > '~' {
			return false
		}
	}
	return true
}

// Bind this one-shot ciphertext to the exact action, account, server, session
// and serial number. An old command cannot be relabelled for another server.
func loginPrefix(req AccountRequest) []byte {
	req.Sealed = ""
	data, _ := json.Marshal(req)
	return append(data, 0)
}

// SealLogin runs inside the UI process, before the command reaches disk.
func SealLogin(req AccountRequest, public string, key []byte) string {
	if req.Action != "add" || req.ID != "" || req.Session == "" || req.Serial < 1 ||
		!validAuth(key) || !validControl(req.Control) || req.Sealed != "" {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(public)
	if err != nil || len(raw) != 32 || bytes.Equal(raw, make([]byte, 32)) {
		return ""
	}
	msg := append(loginPrefix(req), key...)
	defer clear(msg)
	out, err := box.SealAnonymous(nil, msg, (*[32]byte)(raw), rand.Reader)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(out)
}

func (b loginBox) open(req AccountRequest) ([]byte, bool) {
	if req.Sealed == "" {
		return nil, true
	}
	if b.priv == nil || req.Action != "add" || len(req.Sealed) > 4096 {
		return nil, false
	}
	data, err := base64.RawURLEncoding.DecodeString(req.Sealed)
	if err != nil {
		return nil, false
	}
	msg, ok := box.OpenAnonymous(nil, data, b.pub, b.priv)
	if !ok {
		return nil, false
	}
	k, ok := bytes.CutPrefix(msg, loginPrefix(req))
	if !ok || !validAuth(k) {
		clear(msg)
		return nil, false
	}
	return k, true
}
