package tunfd

import (
	"errors"
	"io"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/tailscale/wireguard-go/tun"
)

func TestIPv4EchoCounts(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fds[0])
	defer syscall.Close(fds[1])
	d, err := Open(fds[0], 1280)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	b := make([]byte, 28)
	b[0], b[3], b[9], b[20] = 0x45, 28, 1, 8
	if _, err := d.Write([][]byte{b}, 0); err != nil {
		t.Fatal(err)
	}
	if req, rep := d.IPv4EchoCounts(); req != 1 || rep != 0 {
		t.Fatal(req, rep)
	}
	b[20] = 0
	if _, err := syscall.Write(fds[1], b); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Read(make([]byte, 2048), make([]tun.ReadPacket, 1)); err != nil {
		t.Fatal(err)
	}
	d.countEcho(b, true) // wrong direction
	d.countEcho(b[:16], false)
	b[9] = 17
	d.countEcho(b, false)
	if req, rep := d.IPv4EchoCounts(); req != 1 || rep != 1 {
		t.Fatal(req, rep)
	}
}

func TestLifecycle(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fds[0])
	defer syscall.Close(fds[1])
	d, err := Open(fds[0], 1280)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if <-d.Events() != tun.EventUp {
		t.Fatal("missing up event")
	}
	if n, err := d.Write([][]byte{{42, 1, 2}, {42}}, 1); n != 1 || err == nil {
		t.Fatal(n, err)
	}
	buf := make([]byte, 2048)
	if n, err := syscall.Read(fds[1], buf); err != nil || n != 2 || buf[0] != 1 || buf[1] != 2 {
		t.Fatal(n, err)
	}
	if _, err := d.Read(buf, nil); !errors.Is(err, io.ErrShortBuffer) {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() { _, err := d.Read(buf, make([]tun.ReadPacket, 1)); stopped <- err }()
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-stopped:
		if !errors.Is(err, os.ErrClosed) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("reader stuck")
	}
	if _, ok := <-d.Events(); ok {
		t.Fatal("events left open")
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := syscall.Write(fds[0], []byte{1}); err != nil {
		t.Fatal("borrowed fd closed", err)
	}
}

func TestSubnetByteCounts(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fds[0])
	defer syscall.Close(fds[1])
	device, err := OpenForSubnets(fds[0], 1280, []string{"198.51.100.0/24", "2001:db8:44::/64"})
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	// Count only the remote side of each packet. The TUN write offset
	// is padding and must not contribute to the byte counter.
	v4 := make([]byte, 28)
	v4[0] = 0x45
	copy(v4[16:], []byte{198, 51, 100, 42})
	if _, err := syscall.Write(fds[1], v4); err != nil {
		t.Fatal(err)
	}
	if _, err := device.Read(make([]byte, 2048), make([]tun.ReadPacket, 1)); err != nil {
		t.Fatal(err)
	}
	v6 := make([]byte, 48)
	v6[0] = 0x60
	copy(v6[8:], []byte{0x20, 0x01, 0x0d, 0xb8, 0, 0x44})
	if _, err := device.Write([][]byte{append([]byte{0, 0}, v6...)}, 2); err != nil {
		t.Fatal(err)
	}
	device.countSubnet(v4, true)
	device.countSubnet(v6, false)
	device.countSubnet(v4[:13], true)
	device.countSubnet(v6[:33], true)
	if sent, received := device.Bytes(); sent != uint64(len(v4)) || received != uint64(len(v6)) {
		t.Fatalf("TUN counters include padding: %d / %d", sent, received)
	}
	if sent, received := device.SubnetBytes(); sent != uint64(len(v4)) || received != uint64(len(v6)) {
		t.Errorf("subnet bytes sent=%d received=%d", sent, received)
	}
}
