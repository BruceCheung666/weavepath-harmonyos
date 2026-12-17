//go:build !ohos || harmony_lab

package mobile

import (
	"crypto/sha256"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// This fixture exists only in host tests and the separate USB lab HAP.
// It replaces the last hop *after* routing, authorization and target checks.
// All TCP/UDP sockets, DNS queries, and WireGuard paths are real. No traffic
// from the disposable client is allowed to reach a real external endpoint.
const (
	hostTest4      = "203.0.113.79:18080"
	hostTest6      = "[2001:db8:55::79]:18080"
	hostTestSuffix = ".host-lab.test."
)

func exitFixture() (*exitTestNetwork, func(), error) {
	var servers []io.Closer
	closeAll := func() {
		for _, c := range servers {
			c.Close()
		}
	}
	aliases := map[string]map[netip.AddrPort]netip.AddrPort{"tcp": {}, "udp": {}}
	for addr, local := range map[string]string{hostTest4: "127.0.0.1:0", hostTest6: "[::1]:0"} {
		dst := netip.MustParseAddrPort(addr)
		tcp, err := net.Listen("tcp", local)
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		servers = append(servers, tcp)
		aliases["tcp"][dst] = tcp.Addr().(*net.TCPAddr).AddrPort()
		go func() {
			for {
				c, err := tcp.Accept()
				if err != nil {
					return
				}
				go func() {
					defer c.Close()
					c.SetDeadline(time.Now().Add(45 * time.Second))
					var buf [32]byte
					for {
						if _, err := io.ReadFull(c, buf[:]); err != nil {
							return
						}
						res := sha256.Sum256(buf[:])
						if _, err := c.Write(res[:]); err != nil {
							return
						}
					}
				}()
			}
		}()
		udp, err := net.ListenPacket("udp", local)
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		servers = append(servers, udp)
		aliases["udp"][dst] = udp.LocalAddr().(*net.UDPAddr).AddrPort()
		go func() {
			var buf [33]byte
			for {
				n, src, err := udp.ReadFrom(buf[:])
				if err != nil {
					return
				}
				if n == 32 {
					res := sha256.Sum256(buf[:n])
					_, _ = udp.WriteTo(res[:], src)
				}
			}
		}()
	}
	dns, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		closeAll()
		return nil, nil, err
	}
	servers = append(servers, dns)
	go fixtureDNS(dns)
	return &exitTestNetwork{dns: dns.LocalAddr().(*net.UDPAddr).AddrPort(), target: func(proto string, dst netip.AddrPort) (netip.AddrPort, bool) {
		addr, ok := aliases[proto][dst]
		return addr, ok
	}}, closeAll, nil
}

func fixtureDNS(dns net.PacketConn) {
	var buf [4096]byte
	for {
		n, src, err := dns.ReadFrom(buf[:])
		if err != nil {
			return
		}
		var req dnsmessage.Message
		if req.Unpack(buf[:n]) != nil || req.Response || len(req.Questions) != 1 {
			continue
		}
		q := req.Questions[0]
		res := dnsmessage.Message{Header: dnsmessage.Header{ID: req.ID, Response: true, RecursionDesired: req.RecursionDesired, RecursionAvailable: true}, Questions: req.Questions}
		h := dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: q.Class, TTL: 5}
		if q.Class != dnsmessage.ClassINET || !strings.HasSuffix(strings.ToLower(q.Name.String()), hostTestSuffix) {
			res.RCode = dnsmessage.RCodeNameError
		} else if q.Type == dnsmessage.TypeA {
			res.Answers = []dnsmessage.Resource{{Header: h, Body: &dnsmessage.AResource{A: netip.MustParseAddrPort(hostTest4).Addr().As4()}}}
		} else if q.Type == dnsmessage.TypeAAAA {
			res.Answers = []dnsmessage.Resource{{Header: h, Body: &dnsmessage.AAAAResource{AAAA: netip.MustParseAddrPort(hostTest6).Addr().As16()}}}
		}
		if raw, err := res.Pack(); err == nil {
			_, _ = dns.WriteTo(raw, src)
		}
	}
}
