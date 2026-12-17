//go:build !harmony_release

package main

import "C"
import (
	"bytes"
	"crypto/rand"
	"fmt"
	"sync"
	"syscall"
	"time"

	"github.com/BruceCheung666/weavepath-harmonyos/probe/tunfd"
)

var session struct {
	sync.Mutex
	active bool
	status string
	cancel chan struct{}
}

//export HarmonySocket
func HarmonySocket() C.int {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, 0)
	if err != nil {
		return -1
	}
	syscall.CloseOnExec(fd)
	return C.int(fd)
}

//export HarmonyStart
func HarmonyStart(fd C.int) C.int {
	session.Lock()
	defer session.Unlock()
	if session.active {
		return -1
	}
	d, err := tunfd.Open(int(fd), 1280)
	if err != nil {
		return -2
	}
	session.active = true
	session.status = "RUNNING"
	cancel := make(chan struct{})
	session.cancel = cancel
	go func() {
		result := testTun(d, cancel)
		session.Lock()
		session.active = false
		session.cancel = nil
		session.status = result
		session.Unlock()
	}()
	return 0
}

//export HarmonyCancel
func HarmonyCancel() {
	session.Lock()
	defer session.Unlock()
	if session.cancel != nil {
		close(session.cancel)
		session.cancel = nil
	}
}

//export HarmonyStatus
func HarmonyStatus() *C.char {
	session.Lock()
	defer session.Unlock()
	return C.CString(session.status)
}

func transient(err error) bool { return err == syscall.EAGAIN || err == syscall.EINTR }

func testTun(d *tunfd.Device, cancel <-chan struct{}) string {
	defer d.Close()
	fd := int(HarmonySocket())
	if fd < 0 {
		return "FAIL udp socket"
	}
	defer syscall.Close(fd)
	if err := syscall.SetNonblock(fd, true); err != nil {
		return "FAIL udp flags " + err.Error()
	}
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{}); err != nil {
		return "FAIL bind " + err.Error()
	}
	src, err := syscall.Getsockname(fd)
	if err != nil {
		return "FAIL addr " + err.Error()
	}
	port := src.(*syscall.SockaddrInet4).Port
	dst := &syscall.SockaddrInet4{Addr: peer, Port: peerPort}
	token := make([]byte, 16)
	rand.Read(token)
	buf := make([]byte, 2048)
	deadline := time.Now().Add(5 * time.Second)
	next := time.Now()
	reads, writes := 0, 0
	var stats string
	for time.Now().Before(deadline) {
		select {
		case <-cancel:
			return "FAIL canceled"
		default:
		}
		if time.Now().After(next) && writes == 0 {
			if err := syscall.Sendto(fd, token, 0, dst); err != nil && !transient(err) {
				return "FAIL send " + err.Error()
			}
			next = time.Now().Add(400 * time.Millisecond)
		}
		r, w, err := echoOne(d, buf, token, port, &stats)
		if err != nil {
			return "FAIL tun io " + err.Error()
		}
		reads += r
		writes += w
		n, from, err := syscall.Recvfrom(fd, buf, 0)
		if err != nil && !transient(err) {
			return "FAIL recv " + err.Error()
		}
		if a, ok := from.(*syscall.SockaddrInet4); ok && writes > 0 && a.Port == peerPort && a.Addr == peer && n == len(token) && bytes.Equal(buf[:n], token) {
			return fmt.Sprintf("PASS tun_read=%d tun_write=%d udp_echo=%d", reads, writes, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Sprintf("FAIL timeout tun_read=%d tun_write=%d%s", reads, writes, stats)
}
