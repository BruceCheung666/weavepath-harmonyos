//go:build harmony_emulator && !harmony_release

// This source is injected only into the ephemeral emulator QA binary.
package mobile

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BruceCheung666/weavepath-harmonyos/probe/internal/labpacket"
	"tailscale.com/atomicfile"
	"tailscale.com/envknob"
)

func EmulatorQA(n *Network) (Management, error) {
	if n.Bundle != "pub.cld.weavepath.uitest" || !strings.HasSuffix(n.Dir, "/files/qa-node") || filepath.Clean(n.Dir) != n.Dir {
		return Management{}, errPolicy
	}
	certData, err := base64.StdEncoding.DecodeString("QA_LOOPBACK_CERTIFICATE")
	if err != nil {
		return Management{}, errPolicy
	}
	cert, err := x509.ParseCertificate(certData)
	if err != nil || cert.VerifyHostname("127.0.0.1") != nil {
		return Management{}, errPolicy
	}
	n.testRoots = x509.NewCertPool()
	n.testRoots.AddCert(cert)
	sys, err := x509.SystemCertPool()
	if err != nil || sys == nil || len(sys.Subjects()) == 0 || n.UserCADirs != nil {
		return Management{}, errCertStore
	}
	_ = os.WriteFile(filepath.Join(filepath.Dir(n.Dir), "qa-roots"), []byte(fmt.Sprint(len(sys.Subjects()))), 0600)
	envknob.Setenv("TS_DEBUG_ALWAYS_USE_DERP", "true")
	n.exitTest = &exitTestNetwork{}
	policy, err := parseManagement([]byte(`{"LoginURL":"https://127.0.0.1:QA_HTTPS_PORT","HardwareAttestation":true}`))
	n.PolicyRevision = policy.view.Revision
	return policy, err
}

func (c *Client) EmulatorAttach(gen int) error {
	dir := os.Getenv("STATE_DIRECTORY")
	var s Snapshot
	if !strings.HasSuffix(dir, "/files/qa-node") || json.Unmarshal([]byte(c.JSON()), &s) != nil ||
		s.State != "Running" || s.Config == nil || len(s.Config.Subnets) != 2 || !s.MagicDNSEnabled ||
		len(s.Peers) != 1 || (s.Storage != "created" && s.Storage != "opened") {
		return errPolicy
	}
	app, err := labpacket.Attach(gen, c.Attach)
	if err != nil {
		return err
	}
	go func() {
		defer app.Close()
		report := func(phase string) {
			_ = atomicfile.WriteFile(filepath.Join(dir, "qa-tun"), fmt.Appendf(nil, "%s %d %s", s.Storage, gen, phase), 0600)
		}
		outcome := checkEmulatorPackets(app, s, 0)
		if outcome == "PASS" {
			// Exercise the exported NAPI function from ArkTS. Observe each
			// state before allowing the next update, so coalescing cannot
			// turn the simulated loss and recovery into a no-op.
			old := activeLink.Load()
			report("DOWN")
			if !c.emulatorLink(0) {
				report("loss-timeout")
				return
			}
			report("UP")
			if !c.emulatorLink(old.NetID) {
				report("resume-timeout")
				return
			}
			if next := activeLink.Load(); next == old || next.Name != "qa0" ||
				len(next.Nameservers) != 1 || next.Nameservers[0] != "192.0.2.54" {
				report("stale-link")
				return
			}
			outcome = checkEmulatorPackets(app, s, 4)
		}
		report(outcome)
	}()
	return nil
}

func (c *Client) emulatorLink(want int) bool {
	end := time.Now().Add(6 * time.Second)
	for time.Now().Before(end) && c.ctx.Err() == nil {
		if n := activeLink.Load(); n != nil && n.NetID == want {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
}

func checkEmulatorPackets(app *os.File, s Snapshot, offset uint16) string {
	router, err := netip.ParseAddr(s.Peers[0].IPv4)
	if err != nil || labpacket.CheckDNS(app, s.IPs, "qa-receiver.harmony.test.", router, 1) != nil {
		return "peer"
	}
	if labpacket.CheckDNS(app, s.IPs, "qa-receiver.", router, 2) != nil {
		return "short"
	}
	if labpacket.CheckDNS(app, s.IPs, "web.harmony.test.", netip.MustParseAddr("198.51.100.42"), 3) != nil {
		return "web"
	}
	port := uint16(8081) + offset
	if s.Storage == "opened" {
		port++
	}
	ips := []string{"198.51.100.42", "2001:db8:44::42"}
	if s.Config.Exit {
		port += 2
		ips = []string{"203.0.113.42", "2001:db8:55::42"}
		if s.Exit.ID == "" || labpacket.CheckDNS(app, s.IPs, "egress.harmony.test.", netip.MustParseAddr(ips[0]), 4) != nil {
			return "egress"
		}
	}
	for i, ip := range ips {
		id := fmt.Sprintf("%d-%d", port, i)
		target := netip.AddrPortFrom(netip.MustParseAddr(ip), port)
		reply, err := labpacket.Exchange(app, s.IPs, port+25000+uint16(i), target, []byte("qa-"+id))
		if err != nil || string(reply) != "ack-"+id {
			return "route-" + id
		}
	}
	return "PASS"
}
