//go:build !ohos || (harmony_emulator && !harmony_release)

// Package labpacket drives a client's real packet path from one end of
// a connected datagram pair. It is not part of an installed app.
package labpacket

import (
	"errors"
	"net/netip"
	"os"
	"syscall"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"tailscale.com/net/packet"
	"tailscale.com/net/tsaddr"
	"tailscale.com/types/ipproto"
)

// Attach stands in for VpnConnection.create. Attach duplicates its fd.
func Attach(generation int, attach func(int, int) error) (*os.File, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(fds[0])
	if err := syscall.SetNonblock(fds[1], true); err != nil {
		syscall.Close(fds[1])
		return nil, err
	}
	app := os.NewFile(uintptr(fds[1]), "mock-os")
	if err := attach(generation, fds[0]); err != nil {
		app.Close()
		return nil, err
	}
	return app, nil
}

func Exchange(app *os.File, ips []string, port uint16, target netip.AddrPort, payload []byte) ([]byte, error) {
	var src netip.Addr
	for _, raw := range ips {
		addr, err := netip.ParseAddr(raw)
		if err == nil && addr.Is4() == target.Addr().Is4() {
			src = addr
			break
		}
	}
	if !src.IsValid() {
		return nil, errors.New("missing test source")
	}
	var pkt []byte
	if src.Is4() {
		pkt = packet.Generate(packet.UDP4Header{IP4Header: packet.IP4Header{Src: src, Dst: target.Addr()}, SrcPort: port, DstPort: target.Port()}, payload)
	} else {
		pkt = packet.Generate(packet.UDP6Header{IP6Header: packet.IP6Header{Src: src, Dst: target.Addr()}, SrcPort: port, DstPort: target.Port()}, payload)
	}
	buf := make([]byte, 2048)
	for i := 0; i < 16; i++ {
		if err := app.SetDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
			return nil, err
		}
		if _, err := app.Write(pkt); err != nil {
			return nil, err
		}
		for {
			n, err := app.Read(buf)
			if errors.Is(err, os.ErrDeadlineExceeded) {
				break
			}
			if err != nil {
				return nil, err
			}
			var p packet.Parsed
			p.Decode(buf[:n])
			if p.IPProto == ipproto.UDP && p.Src == target && p.Dst == netip.AddrPortFrom(src, port) {
				return p.Payload(), nil
			}
		}
	}
	return nil, errors.New("no test reply")
}

func CheckDNS(app *os.File, ips []string, host string, want netip.Addr, id uint16) error {
	name, err := dnsmessage.NewName(host)
	if err != nil {
		return err
	}
	msg := dnsmessage.Message{Header: dnsmessage.Header{ID: id, RecursionDesired: true}, Questions: []dnsmessage.Question{
		{Name: name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET},
	}}
	query, err := msg.Pack()
	if err != nil {
		return err
	}
	wire, err := Exchange(app, ips, 31000+id, netip.AddrPortFrom(tsaddr.TailscaleServiceIP(), 53), query)
	if err != nil {
		return err
	}
	var reply dnsmessage.Message
	if err := reply.Unpack(wire); err != nil || reply.ID != id || !reply.Response || reply.RCode != dnsmessage.RCodeSuccess || len(reply.Answers) != 1 {
		return errors.New("invalid test DNS response")
	}
	a, ok := reply.Answers[0].Body.(*dnsmessage.AResource)
	if !ok || netip.AddrFrom4(a.A) != want {
		return errors.New("unexpected DNS answer")
	}
	return nil
}
