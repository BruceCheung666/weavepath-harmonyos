//go:build !harmony_release

package main

import "C"
import (
	"bytes"
	"encoding/binary"
	"syscall"

	"github.com/BruceCheung666/weavepath-harmonyos/probe/tunfd"
)

// Exercise descriptor handoff even on images without the VPN service.
// All I/O here is nonblocking and confined to a local datagram pair.
func checkFD() string {
	ends, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
	if err != nil {
		return "FAIL pair " + err.Error()
	}
	defer syscall.Close(ends[0])
	defer syscall.Close(ends[1])
	d, err := tunfd.Open(ends[1], 1280)
	if err != nil {
		return "FAIL adapter " + err.Error()
	}
	defer d.Close()
	if err := syscall.SetNonblock(ends[0], true); err != nil {
		return "FAIL flags " + err.Error()
	}
	token := []byte("weavepath")
	p := []byte{0x45, 0, 0, 0, 0, 0, 64, 0, 64, 17, 0, 0, 192, 0, 2, 1, 192, 0, 2, 2, 0x12, 0x34, 0, 0, 0, 0, 0, 0}
	p = append(p, token...)
	binary.BigEndian.PutUint16(p[2:], uint16(len(p)))
	binary.BigEndian.PutUint16(p[22:], peerPort)
	binary.BigEndian.PutUint16(p[24:], uint16(len(p)-20))
	binary.BigEndian.PutUint16(p[10:], checksum(p[:20]))
	if n, err := syscall.Write(ends[0], p); err != nil || n != len(p) {
		return "FAIL request"
	}
	done := make(chan bool, 1)
	go func() {
		n, w, err := echoOne(d, make([]byte, 2048), token, 0x1234, nil)
		done <- err == nil && n == 1 && w == 1
	}()
	if !<-done {
		return "FAIL worker"
	}
	var buf [128]byte
	n, err := syscall.Read(ends[0], buf[:])
	if err != nil || n != len(p) || checksum(buf[:20]) != 0 || !bytes.Equal(buf[28:n], token) || !bytes.Equal(buf[12:16], peer[:]) || !bytes.Equal(buf[16:20], p[12:16]) {
		return "FAIL response"
	}
	return "PASS socketpair"
}

//export HarmonyFD
func HarmonyFD() *C.char { return C.CString(checkFD()) }
