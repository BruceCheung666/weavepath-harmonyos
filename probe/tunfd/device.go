// Package tunfd adapts a system-provided, raw layer-3 descriptor to the
// Tailscale fork of WireGuard. HarmonyOS owns interface setup and teardown.
package tunfd

import (
	"errors"
	"io"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/tailscale/wireguard-go/tun"
	"go4.org/netipx"
	"tailscale.com/net/packet"
)

type Device struct {
	f         *os.File
	mtu       int
	events    chan tun.Event
	closeOnce sync.Once
	closeErr  error
	requests  atomic.Uint64
	replies   atomic.Uint64
	totals    *Totals
	subnets   atomic.Pointer[subnetCounters]
}

// Totals can follow one session across several immutable OS TUN
// configurations. Replacing the object isolates a new account even if an
// in-flight packet on a retired descriptor completes after the switch.
type Totals struct {
	sent     atomic.Uint64
	received atomic.Uint64
}

type subnetCounters struct {
	set      *netipx.IPSet
	sent     atomic.Uint64
	received atomic.Uint64
}

var _ tun.Device = (*Device)(nil)

// Bytes counts complete packet bytes in each direction.
// No addresses, payloads or per-application information are retained.
func (d *Device) Bytes() (sent, received uint64) {
	return d.totals.Bytes()
}

func (t *Totals) Bytes() (sent, received uint64) {
	return t.sent.Load(), t.received.Load()
}

// IPv4EchoCounts reports requests delivered to the OS and replies read back
// from it. Never log addresses, retain payloads or synthesize an answer.
func (d *Device) IPv4EchoCounts() (requests, replies uint64) {
	return d.requests.Load(), d.replies.Load()
}

// SubnetBytes counts only the IP packet bytes exchanged with the system over
// effective subnet routes. It does not retain payloads or individual flows.
func (d *Device) SubnetBytes() (sent, received uint64) {
	if counters := d.subnets.Load(); counters != nil {
		return counters.sent.Load(), counters.received.Load()
	}
	return 0, 0
}

func (d *Device) countSubnet(b []byte, inbound bool) {
	counters := d.subnets.Load()
	if counters == nil || len(b) < 20 {
		return
	}
	var addr netip.Addr
	switch b[0] >> 4 {
	case 4:
		if inbound {
			addr = netip.AddrFrom4([4]byte(b[12:16]))
		} else {
			addr = netip.AddrFrom4([4]byte(b[16:20]))
		}
	case 6:
		if len(b) < 40 {
			return
		}
		if inbound {
			addr = netip.AddrFrom16([16]byte(b[8:24]))
		} else {
			addr = netip.AddrFrom16([16]byte(b[24:40]))
		}
	default:
		return
	}
	if counters.set.Contains(addr) {
		if inbound {
			counters.received.Add(uint64(len(b)))
		} else {
			counters.sent.Add(uint64(len(b)))
		}
	}
}

func (d *Device) countEcho(b []byte, inbound bool) {
	if len(b) < 28 || b[0]>>4 != 4 || b[9] != 1 {
		return
	}
	var p packet.Parsed
	p.Decode(b)
	if inbound && p.IsEchoRequest() {
		d.requests.Add(1)
	} else if !inbound && p.IsEchoResponse() {
		d.replies.Add(1)
	}
}

// Open duplicates a borrowed nonblocking VPN descriptor. The platform keeps
// ownership of the original. No Linux TUN configuration ioctl is required.
func Open(fd, mtu int) (*Device, error) {
	return OpenForSubnets(fd, mtu, nil)
}

// SetSubnets replaces the accounting filters without disrupting an existing
// full tunnel. In-flight packets can finish against the previous counters.
func (d *Device) SetSubnets(subnets []string) error {
	if len(subnets) == 0 {
		d.subnets.Store(nil)
		return nil
	}
	var builder netipx.IPSetBuilder
	for _, cidr := range subnets {
		p, err := netip.ParsePrefix(cidr)
		if err != nil {
			return err
		}
		builder.AddPrefix(p)
	}
	set, err := builder.IPSet()
	if err != nil {
		return err
	}
	d.subnets.Store(&subnetCounters{set: set})
	return nil
}

// OpenForSubnets attaches per-TUN counters before any packet is processed.
func OpenForSubnets(fd, mtu int, subnets []string) (*Device, error) {
	return new(Totals).Open(fd, mtu, subnets)
}

// Open attaches a fresh TUN to these totals. Subnet counters remain scoped
// to the current routing table.
func (t *Totals) Open(fd, mtu int, subnets []string) (*Device, error) {
	if mtu < 1 || mtu > 65535 {
		return nil, errors.New("invalid TUN MTU")
	}
	d := &Device{mtu: mtu, events: make(chan tun.Event, 1), totals: t}
	if err := d.SetSubnets(subnets); err != nil {
		return nil, err
	}
	dup, err := syscall.Dup(fd)
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(dup)
	if err := syscall.SetNonblock(dup, true); err != nil {
		syscall.Close(dup)
		return nil, err
	}
	f := os.NewFile(uintptr(dup), "harmony-vpn")
	// Reject unpollable descriptors rather than leave an uninterruptible reader.
	if err := f.SetDeadline(time.Time{}); err != nil {
		f.Close()
		return nil, err
	}
	d.f = f
	d.events <- tun.EventUp
	return d, nil
}

func (d *Device) Read(slab []byte, packets []tun.ReadPacket) (int, error) {
	const pad = tun.ReadPacketSpacing
	if len(packets) == 0 || len(slab) < 2*pad+d.mtu {
		return 0, io.ErrShortBuffer
	}
	n, err := d.f.Read(slab[pad : len(slab)-pad])
	if n == 0 {
		return 0, err
	}
	packets[0] = tun.ReadPacket{Offset: pad, Size: n}
	d.totals.sent.Add(uint64(n))
	d.countEcho(slab[pad:pad+n], false)
	d.countSubnet(slab[pad:pad+n], false)
	return 1, err
}

func (d *Device) Write(bufs [][]byte, offset int) (int, error) {
	for i, buf := range bufs {
		if offset < 0 || offset >= len(buf) || len(buf)-offset > d.mtu {
			return i, syscall.EINVAL
		}
		n, err := d.f.Write(buf[offset:])
		if err != nil {
			return i, err
		}
		if n != len(buf)-offset {
			return i, io.ErrShortWrite
		}
		d.totals.received.Add(uint64(n))
		d.countEcho(buf[offset:], true)
		d.countSubnet(buf[offset:], true)
	}
	return len(bufs), nil
}

func (d *Device) File() *os.File           { return d.f }
func (d *Device) Name() (string, error)    { return d.f.Name(), nil }
func (d *Device) MTU() (int, error)        { return d.mtu, nil }
func (d *Device) BatchSize() int           { return 1 }
func (d *Device) Events() <-chan tun.Event { return d.events }
func (d *Device) Close() error {
	d.closeOnce.Do(func() { d.closeErr = d.f.Close(); close(d.events) })
	return d.closeErr
}
