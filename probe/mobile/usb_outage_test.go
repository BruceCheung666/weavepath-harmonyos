//go:build !ohos

package mobile

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"
)

// Only the phone-side HDC listeners go through these fixed loopback relays.
// The control server, DERP and the independent tsnet peers stay up. No network
// setting on the host or on the tablet needs to change for this experiment.
type usbRelay struct {
	listener net.Listener
	mu       sync.Mutex
	closed   bool
	active   map[net.Conn]struct{}
}

func newUSBRelay(t *testing.T, port int) *usbRelay {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &usbRelay{listener: ln, active: make(map[net.Conn]struct{})}
	t.Cleanup(func() {
		ln.Close()
		r.pause(true)
	})
	target := "127.0.0.1:" + strconv.Itoa(port)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			r.mu.Lock()
			if r.closed {
				conn.Close()
			} else {
				r.active[conn] = struct{}{}
				go r.forward(conn, target)
			}
			r.mu.Unlock()
		}
	}()
	return r
}

func (r *usbRelay) port() int { return r.listener.Addr().(*net.TCPAddr).Port }

func (r *usbRelay) forward(conn net.Conn, target string) {
	defer func() {
		conn.Close()
		r.mu.Lock()
		delete(r.active, conn)
		r.mu.Unlock()
	}()
	remote, err := net.DialTimeout("tcp4", target, 2*time.Second)
	if err != nil {
		return
	}
	defer remote.Close()
	go func() {
		io.Copy(remote, conn)
		remote.Close()
	}()
	io.Copy(conn, remote)
}

func (r *usbRelay) pause(paused bool) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = paused
	if paused {
		for conn := range r.active {
			conn.Close()
		}
	}
	return len(r.active)
}

// The peer must be able to create a new socket through the selected exit,
// but cannot get a reply during the interruption. Each recovery attempt uses
// a new flow and random payload, so delayed datagrams cannot pass this check.
func waitUSBPath(t *testing.T, peer *lab, connected bool) {
	t.Helper()
	deadline := time.Now().Add(65 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		c, err := peer.router.Sys().Dialer.Get().UserDialViaTailscale(ctx, "udp", hostTest4)
		cancel()
		if err != nil {
			t.Fatal("failed to open VPN-only test socket", err)
		}
		var payload, answer [32]byte
		rand.Read(payload[:])
		if err = c.SetDeadline(time.Now().Add(2 * time.Second)); err == nil {
			_, err = c.Write(payload[:])
		}
		if err != nil {
			c.Close()
			t.Fatal(err)
		}
		n, err := c.Read(answer[:])
		c.Close()
		if !connected {
			var e net.Error
			if n != 0 || !errors.As(err, &e) || !e.Timeout() {
				t.Fatal("expected a timeout through the isolated relay")
			}
			return
		}
		if err == nil && n == len(answer) && answer == sha256.Sum256(payload[:]) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("UDP did not recover after relay restoration")
		}
	}
}

func TestUSBRelayPause(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	r := newUSBRelay(t, ln.Addr().(*net.TCPAddr).Port)
	client := func() net.Conn {
		c, err := net.DialTimeout("tcp4", r.listener.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(3 * time.Second))
		return c
	}
	exchange := func(c net.Conn) bool {
		var in, out [24]byte
		rand.Read(in[:])
		if _, err := c.Write(in[:]); err != nil {
			return false
		}
		_, err := io.ReadFull(c, out[:])
		return err == nil && in == out
	}
	first := client()
	if !exchange(first) || r.pause(true) == 0 || exchange(first) || exchange(client()) {
		t.Fatal("existing and new connections must both be cut")
	}
	r.pause(false)
	if !exchange(client()) {
		t.Fatal("listener did not recover")
	}
}
