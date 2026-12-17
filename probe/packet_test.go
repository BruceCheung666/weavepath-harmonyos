//go:build !harmony_release

package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestEcho(t *testing.T) {
	token := []byte("test")
	p := []byte{0x45, 0, 0, 32, 0, 0, 64, 0, 64, 17, 0, 0, 192, 0, 2, 1, 192, 0, 2, 2, 0x12, 0x34, 0, 0, 0, 12, 0, 0}
	binary.BigEndian.PutUint16(p[22:], peerPort)
	p = append(p, token...)
	for i := 0; i < len(p); i++ {
		if reply(p[:i], token, 0x1234) != nil {
			t.Fatal("short packet")
		}
	}
	for _, i := range []int{0, 2, 6, 9, 16, 20, 22, 24, 28} {
		p[i] ^= 1
		if reply(p, token, 0x1234) != nil {
			t.Fatalf("accepted mutation at %d", i)
		}
		p[i] ^= 1
	}
	out := reply(p, token, 0x1234)
	if len(out) != len(p) || checksum(out[:20]) != 0 || !bytes.Equal(out[12:16], p[16:20]) || !bytes.Equal(out[16:20], p[12:16]) || !bytes.Equal(out[20:22], p[22:24]) || !bytes.Equal(out[22:24], p[20:22]) || !bytes.Equal(out[28:], token) {
		t.Fatalf("bad reply %x", out)
	}
}

func TestLocalFD(t *testing.T) {
	for i := 0; i < 100; i++ {
		if s := checkFD(); s != "PASS socketpair" {
			t.Fatal(s)
		}
	}
}

func TestInvalidFD(t *testing.T) {
	if HarmonyStart(-1) != -2 {
		t.Fatal("accepted invalid fd")
	}
	HarmonyCancel()
	HarmonyCancel()
}

func TestCore(t *testing.T) {
	if s := checkCore(); s != "PASS wgengine ipnlocal node_box" {
		t.Fatal(s)
	}
}
