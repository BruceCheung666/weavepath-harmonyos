package mobile

import (
	"net/http"

	"tailscale.com/client/local"
	_ "tailscale.com/feature/favorites"
	"tailscale.com/ipn/ipnauth"
	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/ipn/localapi"
	"tailscale.com/net/memnet"
	"tailscale.com/tsd"
	"tailscale.com/types/logger"
	"tailscale.com/types/logid"
)

// Use the same feature endpoints as the mobile clients. There is no TCP
// listener, filesystem socket, generic URL or raw response exposed to ArkTS.
// Each N-API operation is mapped to an explicit, typed method on local.Client.
func inProcessAPI(lb *ipnlocal.LocalBackend, sys *tsd.System, id logid.PublicID, logf logger.Logf) (*local.Client, func()) {
	h := localapi.NewHandler(localapi.HandlerConfig{
		Actor: ipnauth.Self, Backend: lb, Logf: logf, LogID: id, EventBus: sys.Bus.Get(),
	})
	h.PermitRead, h.PermitWrite = true, true
	listener := memnet.Listen("local-tailscaled.sock:80")
	server := &http.Server{Handler: h}
	go server.Serve(listener)
	return &local.Client{Dial: listener.Dial, OmitAuth: true}, func() {
		server.Close()
		listener.Close()
	}
}
