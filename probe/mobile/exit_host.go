package mobile

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/net/netns"
	"tailscale.com/net/packet"
	"tailscale.com/net/tsaddr"
	"tailscale.com/net/tstun"
	"tailscale.com/types/ipproto"
	"tailscale.com/types/nettype"
	"tailscale.com/util/pipetcp"
	"tailscale.com/wgengine/filter"
	"tailscale.com/wgengine/netstack"
	"tailscale.com/wgengine/netstack/gro"
)

// Advertising is the local preference. Approval must come back from control
// in the self node's AllowedIPs. Neither alone authorizes any forwarding.
type ExitHostState struct {
	Advertising bool
	Approved    bool
	Active      bool
	DNSReady    bool
}

type ExitTraffic struct {
	Sent, Received, DNSQueries uint64
	Flows                      int64
}

// Only tests can redirect a documentation address to an isolated fixture.
// This is never exposed as an option through the application bridge.
type exitTestNetwork struct {
	target func(string, netip.AddrPort) (netip.AddrPort, bool)
	dns    netip.AddrPort
}

type exitHost struct {
	attached atomic.Bool
	mu       sync.Mutex
	current  atomic.Pointer[exitRun]
	subnets  atomic.Pointer[exitRun]
	dialer   netns.Dialer
	test     *exitTestNetwork
}

// Each generation owns all its outgoing sockets. Cancel the entire generation
// on revocation, opt-out, TUN detach, or change of the physical network.
type exitRun struct {
	ctx                     context.Context
	cancel                  context.CancelFunc
	lb                      *ipnlocal.LocalBackend
	link                    *Network
	routes                  []netip.Prefix // immutable, nil for an internet exit
	sent, received, queries atomic.Uint64
	flows                   atomic.Int64
	sockets                 atomic.Int32
}

// Keep an upper bound on the extension's file descriptors and packet buffers,
// including outstanding TCP handshakes and DNS lookups.
const maxExitSockets = 256

func runTraffic(r *exitRun) *ExitTraffic {
	if r == nil {
		return nil
	}
	return &ExitTraffic{Sent: r.sent.Load(), Received: r.received.Load(), DNSQueries: r.queries.Load(), Flows: r.flows.Load()}
}

func (h *exitHost) stopExit() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if old := h.current.Swap(nil); old != nil {
		old.cancel()
	}
}
func (h *exitHost) pause() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if old := h.current.Swap(nil); old != nil {
		old.cancel()
	}
	if old := h.subnets.Swap(nil); old != nil {
		old.cancel()
	}
}

func approvedExit(lb *ipnlocal.LocalBackend) bool {
	nm := lb.NetMapNoPeers()
	return nm != nil && nm.SelfNode.Valid() && tsaddr.ContainsExitRoutes(nm.SelfNode.AllowedIPs())
}

func (h *exitHost) refresh(ctx context.Context, lb *ipnlocal.LocalBackend, prefs ipn.PrefsView) ExitHostState {
	s := ExitHostState{Advertising: prefs.Valid() && prefs.AdvertisesExitNode()}
	s.Approved = s.Advertising && approvedExit(lb)
	link := activeLink.Load()
	h.mu.Lock()
	defer h.mu.Unlock()
	s.Active = s.Approved && !prefs.ShieldsUp() && prefs.ExitNodeID() == "" && !prefs.ExitNodeIP().IsValid() && prefs.AutoExitNode() == "" &&
		lb.State() == ipn.Running &&
		link != nil && link.NetID > 0 && h.attached.Load() && ctx.Err() == nil
	if !s.Active {
		if old := h.current.Swap(nil); old != nil {
			old.cancel()
		}
		return s
	}
	if old := h.current.Load(); old == nil || old.link != link || old.ctx.Err() != nil {
		if old != nil {
			old.cancel()
		}
		child, cancel := context.WithCancel(ctx)
		h.current.Store(&exitRun{ctx: child, cancel: cancel, link: link, lb: lb})
	}
	s.DNSReady = len(h.nameservers(link)) > 0
	return s
}

// Keep the core's packet filter and ACLs in front of gVisor. Only handle
// TCP/UDP flows for a permitted exit or approved subnet. Do not
// launch Linux's external ping helper from a HarmonyOS extension.
func (h *exitHost) install(ns *netstack.Impl, tun *tstun.Wrapper, dialer netns.Dialer, test *exitTestNetwork) {
	h.dialer, h.test = dialer, test
	next := tun.PostFilterPacketInboundFromWireGuard
	tun.PostFilterPacketInboundFromWireGuard = func(p *packet.Parsed, w *tstun.Wrapper, g *gro.GRO) (filter.Response, *gro.GRO) {
		if ip := p.Dst.Addr(); !tsaddr.IsTailscaleIP(ip) && !serviceIP(ip) {
			if (h.current.Load() == nil && h.subnets.Load() == nil) || (p.IPProto != ipproto.TCP && p.IPProto != ipproto.UDP) {
				return filter.Drop, g
			}
		}
		return next(p, w, g)
	}
	ns.GetTCPHandlerForFlow = h.tcp
	ns.GetUDPHandlerForFlow = func(_, dst netip.AddrPort) (func(nettype.ConnPacketConn), bool) {
		return func(peer nettype.ConnPacketConn) {
			defer releaseExitUDP(ns, dst.Addr())
			h.udp(peer, dst)
		}, true
	}
}

func (h *exitHost) running() *exitRun {
	r := h.current.Load()
	if r == nil || r.ctx.Err() != nil || !h.attached.Load() || r.link != activeLink.Load() ||
		r.lb.State() != ipn.Running || !approvedExit(r.lb) {
		return nil
	}
	return r
}

func internetTarget(link *Network, dst netip.AddrPort) bool {
	ip := dst.Addr()
	if !dst.IsValid() || dst.Port() == 0 || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is4In6() ||
		ip.Zone() != "" || tsaddr.CGNATRange().Contains(ip) || serviceIP(ip) {
		return false
	}
	if ip.Is4() {
		if first := ip.As4()[0]; first == 0 || first >= 240 {
			return false
		}
	}
	// Defense in depth for directly attached public prefixes and the host
	// itself. /32 and /128 addresses may be the only info from a cellular link.
	for _, raw := range link.IPs {
		p, err := netip.ParsePrefix(raw)
		if err == nil && p.Contains(ip) {
			return false
		}
	}
	return true
}

func (h *exitHost) open(network string, dst netip.AddrPort) (*exitRun, net.Conn) {
	r := h.activeSubnets()
	if r == nil || !subnetTarget(r.link, r.routes, dst) {
		r = h.running()
		if r == nil || !internetTarget(r.link, dst) {
			return nil, nil
		}
	}
	if h.test != nil {
		if h.test.target == nil {
			return nil, nil
		}
		var ok bool
		dst, ok = h.test.target(network, dst)
		if !ok {
			return nil, nil
		}
	}
	conn, err := h.dial(r.ctx, r, network, dst)
	if err != nil {
		return nil, nil
	}
	return r, conn
}

// Close outstanding physical sockets on cancellation, including DNS requests
// already handed off to net.Resolver. Preserve PacketConn for UDP DNS framing.
type boundStream struct {
	net.Conn
	close func() error
}

type boundDatagram struct {
	nettype.ConnPacketConn
	close func() error
}

func (c boundStream) Close() error   { return c.close() }
func (c boundDatagram) Close() error { return c.close() }
func (c boundStream) CloseWrite() error {
	if half, ok := c.Conn.(nettype.TCPWriteCloser); ok {
		return half.CloseWrite()
	}
	return c.Close()
}

func (h *exitHost) dial(ctx context.Context, r *exitRun, network string, dst netip.AddrPort) (net.Conn, error) {
	if r.sockets.Add(1) > maxExitSockets {
		r.sockets.Add(-1)
		return nil, errors.New("exit connection limit")
	}
	conn, err := h.dialer.DialContext(ctx, network, dst.String())
	if err != nil {
		r.sockets.Add(-1)
		return nil, err
	}
	closeOnce := sync.OnceValue(func() error {
		defer r.sockets.Add(-1)
		return conn.Close()
	})
	stop := context.AfterFunc(r.ctx, func() { closeOnce() })
	closeSocket := func() error {
		stop()
		return closeOnce()
	}
	if (len(r.routes) == 0 && r != h.running()) || (len(r.routes) > 0 && r != h.activeSubnets()) {
		closeSocket()
		return nil, net.ErrClosed
	}
	if strings.HasPrefix(network, "udp") {
		if pc, ok := conn.(nettype.ConnPacketConn); ok {
			return boundDatagram{pc, closeSocket}, nil
		}
		closeSocket()
		return nil, errors.New("exit requires connected UDP")
	}
	return boundStream{conn, closeSocket}, nil
}

// Count payload bytes on the physical side, without storing any addresses,
// names or content. Keep CloseWrite for the same half-close semantics as
// Tailscale's built-in TCP forwarder.
type exitSocket struct {
	net.Conn
	run *exitRun
}

func (s exitSocket) Read(p []byte) (int, error) {
	n, err := s.Conn.Read(p)
	s.run.received.Add(uint64(n))
	return n, err
}
func (s exitSocket) Write(p []byte) (int, error) {
	n, err := s.Conn.Write(p)
	s.run.sent.Add(uint64(n))
	return n, err
}
func (s exitSocket) CloseWrite() error {
	if half, ok := s.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return s.Conn.Close()
}

func (h *exitHost) tcp(_, dst netip.AddrPort) (func(net.Conn), bool) {
	// Dial before completing the inbound handshake, so refusal remains
	// observable to the remote application.
	r, out := h.open("tcp", dst)
	if out == nil {
		return nil, true
	}
	// gVisor may fail to establish the incoming endpoint after this hook.
	expire := time.AfterFunc(15*time.Second, func() { out.Close() })
	return func(peer net.Conn) {
		defer peer.Close()
		if !expire.Stop() {
			return
		}
		defer out.Close()
		r.flows.Add(1)
		defer r.flows.Add(-1)
		end := context.AfterFunc(r.ctx, func() { peer.Close() })
		defer end()
		_ = pipetcp.Pipe(exitSocket{out, r}, peer)
	}, true
}

func (h *exitHost) udp(peer nettype.ConnPacketConn, dst netip.AddrPort) {
	defer peer.Close()
	// A connected UDP socket only accepts replies from this destination.
	r, out := h.open("udp", dst)
	if out == nil {
		return
	}
	defer out.Close()
	r.flows.Add(1)
	defer r.flows.Add(-1)
	stop := context.AfterFunc(r.ctx, func() { peer.Close() })
	defer stop()
	idle := 2 * time.Minute
	if dst.Port() == 53 {
		idle = 30 * time.Second
	}
	relayUDP(peer, exitSocket{out, r}, idle)
}

func relayUDP(peer, out net.Conn, idle time.Duration) {
	closeBoth := func() { out.Close(); peer.Close() }
	timer := time.AfterFunc(idle, closeBoth)
	defer timer.Stop()
	copyPackets := func(dst, src net.Conn) {
		defer closeBoth()
		buf := make([]byte, 65535)
		for {
			n, err := src.Read(buf)
			if err != nil {
				return
			}
			if _, err := dst.Write(buf[:n]); err != nil {
				return
			}
			timer.Reset(idle)
		}
	}
	done := make(chan struct{})
	go func() { defer close(done); copyPackets(peer, out) }()
	copyPackets(out, peer)
	<-done
}

func (h *exitHost) nameservers(n *Network) []netip.AddrPort {
	if h.test != nil {
		if h.test.dns.IsValid() {
			return []netip.AddrPort{h.test.dns}
		}
		return nil
	}
	cfg, err := physicalDNS(n)
	if err != nil {
		return nil
	}
	var out []netip.AddrPort
	for _, ip := range cfg.Nameservers {
		out = append(out, netip.AddrPortFrom(ip, 53))
	}
	return out
}

// Used exclusively by the core's PeerAPI DNS handler after its source and
// domain checks. Ignore the Go runtime's /etc/resolv.conf candidates.
func (h *exitHost) dialDNS(ctx context.Context, network, _ string) (net.Conn, error) {
	r := h.running()
	if r == nil {
		return nil, net.ErrClosed
	}
	servers := h.nameservers(r.link)
	if len(servers) == 0 {
		return nil, errors.New("no physical DNS resolver")
	}
	seq := r.queries.Add(1)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	end := context.AfterFunc(r.ctx, cancel)
	defer end()
	server := servers[(seq-1)%uint64(len(servers))]
	return h.dial(ctx, r, network, server)
}
