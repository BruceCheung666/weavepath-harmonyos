package netstack

import (
	"net/netip"
	"time"
)

// HarmonyReleaseUDP balances wrapUDPProtocolHandler's addSubnetAddress for
// nonlocal UDP endpoints intercepted via GetUDPHandlerForFlow. The ordinary
// forwardUDP path is skipped entirely when the custom hook takes ownership.
func (ns *Impl) HarmonyReleaseUDP(dst netip.Addr) {
	if !dst.IsLoopback() && !ns.isLocalIP(dst) {
		ns.removeSubnetAddress(dst)
	}
}

// HarmonyDrain is used exclusively when shutting down the entire client.
// Impl.Close disables the link before aborting endpoints. Abort them first
// while WireGuard can still send TCP resets for cached PeerAPI connections.
func (ns *Impl) HarmonyDrain() {
	eps := ns.ipstack.RegisteredEndpoints()
	for _, ep := range eps {
		ep.Abort()
	}
	if len(eps) != 0 {
		time.Sleep(100 * time.Millisecond)
	}
}
