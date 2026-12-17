//go:build !ohos

package mobile

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/BruceCheung666/weavepath-harmonyos/probe/internal/labpacket"
	"tailscale.com/net/tsaddr"
	"tailscale.com/types/dnstype"
)

func waitForPlan(t *testing.T, c *Client, want string, ok func(Snapshot) bool) Snapshot {
	t.Helper()
	var state Snapshot
	end := time.Now().Add(12 * time.Second)
	for time.Now().Before(end) {
		state = Snapshot{}
		if err := json.Unmarshal([]byte(c.JSON()), &state); err != nil {
			t.Fatal(err)
		}
		if state.State == "Failed" || state.ConfigError != "" {
			break
		}
		if state.State == "Running" && state.Config != nil && ok(state) {
			return state
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("waiting for %s: state=%s error=%q configError=%q plan=%+v", want, state.State, state.Error, state.ConfigError, state.Config)
	return Snapshot{}
}

// Stand in for VpnConnection.create with a raw datagram TUN, leaving the
// packet, DNS, routing and encryption code identical to the device build.
func attachLabTUN(t *testing.T, c *Client, generation int) *os.File {
	t.Helper()
	app, err := labpacket.Attach(generation, c.Attach)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	return app
}

func checkLabDNS(t *testing.T, app *os.File, state Snapshot, host string, want netip.Addr, id uint16) {
	t.Helper()
	if err := labpacket.CheckDNS(app, state.IPs, host, want, id); err != nil {
		t.Fatalf("%s: %v", host, err)
	}
	t.Logf("verified DNS answer for %s", host)
}

func checkLabSubnet(t *testing.T, l *lab, app *os.File, state Snapshot, address string, port uint16) {
	t.Helper()
	target := netip.AddrPortFrom(netip.MustParseAddr(address), 8081)
	ln, err := l.router.Listen("udp", target.String())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	request := []byte("from-harmony-tun")
	response := []byte("from-subnet-router")
	done := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(8 * time.Second))
		var buf [64]byte
		n, err := c.Read(buf[:])
		if err == nil && !bytes.Equal(buf[:n], request) {
			err = errors.New("incorrect datagram at router")
		}
		if err == nil {
			_, err = c.Write(response)
		}
		done <- err
	}()
	reply, err := labpacket.Exchange(app, state.IPs, port, target, request)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(reply, response) {
		t.Fatalf("unexpected subnet reply %q", reply)
	}
	t.Logf("verified WireGuard round trip via %v", target)
}

func TestLocalMagicDNSAndSubnets(t *testing.T) {
	for _, k := range []string{"HOME", "STATE_DIRECTORY", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "TMPDIR"} {
		t.Setenv(k, os.Getenv(k))
	}
	n := Network{NetID: 1, Name: "lab0", IPs: []string{"192.0.2.20/24"}, MTU: 1500,
		Options: Options{AcceptDNS: true, AcceptRoutes: true}, Dir: t.TempDir()}
	useLink(n)
	registerNetwork()
	l := startLab(t)
	n.controlURL = l.ctrl.HTTPTestServer.URL
	n.keySource = func(bool) ([32]byte, error) { return [32]byte{42}, nil }
	c := New()
	go c.Run(n)
	t.Cleanup(func() {
		c.Stop()
		select {
		case <-c.Done():
		case <-time.After(10 * time.Second):
			t.Error("timeout shutting down client")
		}
	})
	both := func(s Snapshot) bool {
		return s.MagicDNSEnabled && len(s.IPs) == 2 && len(s.Config.Subnets) == 2 &&
			slices.Contains(s.Config.Nameservers, tsaddr.TailscaleServiceIP().String()) && slices.Contains(s.Config.SearchDomains, labDomain)
	}
	noBase := func(s Snapshot) bool {
		return len(s.Config.Nameservers) == 0 && len(s.Config.SearchDomains) == 0 && len(s.Config.Subnets) == 2
	}
	waitForPlan(t, c, "subnets at startup without upstream DNS", noBase)
	explicit := labDNS()
	explicit.Resolvers = []*dnstype.Resolver{{Addr: "192.0.2.55"}}
	l.ctrl.SetDNSConfig(explicit)
	waitForPlan(t, c, "tailnet-supplied resolver without physical DNS", both)
	l.ctrl.SetDNSConfig(labDNS())
	waitForPlan(t, c, "withdrawal of explicit resolver", noBase)
	t.Log("verified startup without base DNS, explicit resolver and resolver withdrawal")
	n.Nameservers = []string{"192.0.2.53"}
	if err := c.NetworkChanged(n); err != nil {
		t.Fatal(err)
	}
	state := waitForPlan(t, c, "dual-stack subnets and MagicDNS", both)
	app := attachLabTUN(t, c, state.Generation)
	checkLabDNS(t, app, state, "lab-router."+labDomain+".", l.routerIP, 1)
	if shortNamesSupported {
		checkLabDNS(t, app, state, "lab-router.", l.routerIP, 2)
	}
	checkLabDNS(t, app, state, "web."+labDomain+".", netip.MustParseAddr(labIPv4), 3)
	checkLabSubnet(t, l, app, state, labIPv4, 31420)
	checkLabSubnet(t, l, app, state, labIPv6, 31421)
	traffic := waitForPlan(t, c, "bidirectional TUN counters", func(s Snapshot) bool {
		return s.SubnetSent > 0 && s.SubnetReceived > 0 && s.TunSent > s.SubnetSent && s.TunReceived > s.SubnetReceived
	})
	l.ctrl.SetSubnetRoutes(l.key, nil)
	withdrawn := waitForPlan(t, c, "route withdrawal", func(s Snapshot) bool {
		return s.Generation > state.Generation && len(s.Config.Subnets) == 0 && len(s.Config.Nameservers) > 0
	})
	c.Detach()
	if err := c.Attach(state.Generation, -1); !errors.Is(err, ErrObsolete) {
		t.Fatal("accepted obsolete plan after withdrawal")
	}
	app = attachLabTUN(t, c, withdrawn.Generation)
	checkLabDNS(t, app, withdrawn, "lab-router."+labDomain+".", l.routerIP, 4)
	waitForPlan(t, c, "session totals survive TUN replacement", func(s Snapshot) bool {
		return s.TunSent > traffic.TunSent && s.TunReceived > traffic.TunReceived &&
			s.SessionSeconds >= traffic.SessionSeconds && s.SubnetSent == 0 && s.SubnetReceived == 0
	})
	l.ctrl.SetSubnetRoutes(l.key, l.routes)
	restored := waitForPlan(t, c, "route restoration", both)
	if restored.Generation <= withdrawn.Generation {
		t.Fatal("stale route generation")
	}
	n.Nameservers = nil
	if err := c.NetworkChanged(n); err != nil {
		t.Fatal(err)
	}
	waitForPlan(t, c, "loss of upstream DNS", noBase)
	n.Nameservers = []string{"192.0.2.54"}
	n.Domains = "uplink.test"
	if err := c.NetworkChanged(n); err != nil {
		t.Fatal(err)
	}
	waitForPlan(t, c, "replacement DNS", func(s Snapshot) bool { return both(s) && slices.Contains(s.Config.SearchDomains, "uplink.test") })
	t.Log("verified route withdrawal, re-addition and DNS-only uplink changes")
}
