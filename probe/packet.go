//go:build !harmony_release

package main

import (
	"bytes"
	"encoding/binary"
)

var peer = [4]byte{192, 0, 2, 2}

const peerPort = 45678

// IP checksum in network byte order. IPv4 permits a zero UDP checksum.
func checksum(b []byte) uint16 {
	var sum uint32
	for len(b) >= 2 {
		sum += uint32(binary.BigEndian.Uint16(b))
		b = b[2:]
	}
	if len(b) > 0 {
		sum += uint32(b[0]) << 8
	}
	for sum>>16 != 0 {
		sum = (sum & 65535) + (sum >> 16)
	}
	return ^uint16(sum)
}

// Only reply to this probe's own datagram. No forwarding or packet logging.
func reply(p []byte, nonce []byte, port int) []byte {
	if len(p) != 28+len(nonce) || p[0] != 0x45 || p[9] != 17 ||
		int(binary.BigEndian.Uint16(p[2:])) != len(p) || binary.BigEndian.Uint16(p[6:])&0x3fff != 0 ||
		!bytes.Equal(p[16:20], peer[:]) || int(binary.BigEndian.Uint16(p[20:])) != port ||
		binary.BigEndian.Uint16(p[22:]) != peerPort || int(binary.BigEndian.Uint16(p[24:])) != len(p)-20 ||
		!bytes.Equal(p[28:], nonce) {
		return nil
	}
	out := append([]byte(nil), p...)
	copy(out[12:16], p[16:20])
	copy(out[16:20], p[12:16])
	copy(out[20:22], p[22:24])
	copy(out[22:24], p[20:22])
	out[8] = 64
	clear(out[10:12])
	clear(out[26:28])
	binary.BigEndian.PutUint16(out[10:], checksum(out[:20]))
	return out
}
