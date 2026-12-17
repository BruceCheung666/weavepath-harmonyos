package mobile

import (
	"cmp"
	"context"
	"math"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/feature/favorites/pintype"
	"tailscale.com/health"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/tailcfg/nodecap"
	"tailscale.com/tsconst"
)

// Device actions never take an IP, socket address, URL or LocalAPI path.
// Resolve stable IDs again in the active netmap just before acting on them.
type ActionRequest struct {
	Session string
	Serial  int64
	Action  string
	ID      tailcfg.StableNodeID
	Enabled bool
	Value   string
	Old     string
	Token   string
	Size    int64
	Options *NetworkEdit `json:",omitempty"`
}

type ActionResult struct {
	Serial int64
	Error  string
}

type PingState struct {
	ID           tailcfg.StableNodeID
	Serial       int64
	Running      bool
	Path, Region string
	Times        []float64  // milliseconds, -1 for a missing reply
	Paths        []PingPath // aligned with Times. Missing replies have no path.
}

type PingPath struct {
	Path, Region string
}

// Keep only the route type and DERP code. In particular, a peer's public
// address, relay endpoint, and the backend error must not go in the UI file.
func (s *PingState) record(res *ipnstate.PingResult, err error) {
	ms := -1.0
	var hop PingPath
	if err == nil && res != nil && res.Err == "" && res.LatencySeconds >= 0 && !math.IsInf(res.LatencySeconds*10000, 0) {
		ms = math.Round(res.LatencySeconds*10000) / 10
		hop.Path = pathName(res.Endpoint, res.PeerRelay, res.DERPRegionCode)
		if hop.Path == "" && res.DERPRegionID != 0 {
			hop.Path = "derp"
		}
		if hop.Path == "derp" {
			hop.Region = strings.ToUpper(res.DERPRegionCode)
		}
		s.Path, s.Region = hop.Path, hop.Region
	}
	s.Times = append(s.Times, ms)
	s.Paths = append(s.Paths, hop)
}

type LocalDevice struct {
	Node          Peer
	Hostname      string
	Version       string
	ShieldsUp     bool
	TailnetOwner  bool `json:",omitempty"`
	Tailnet       string
	DNSSuffix     string
	Health        []string
	HealthHigh    []string    `json:",omitempty"`
	HealthImpacts []string    `json:",omitempty"`
	DNS           *DNSDetails `json:",omitempty"`
	Lock          *LockStatus `json:",omitempty"`
}

// TailnetLockStatus includes all visible and filtered peers and signed
// updates. The mobile view needs just two local public keys and the verdicts.
type LockStatus struct {
	Enabled, Signed, Trusted bool
	Node, Public             string
	Filtered                 int
}

func lockView(st *ipnstate.TailnetLockStatus) *LockStatus {
	if st == nil {
		return nil
	}
	v := &LockStatus{Enabled: st.Enabled, Signed: st.NodeKeySigned, Filtered: len(st.FilteredPeers)}
	if st.NodeKey != nil && !st.NodeKey.IsZero() {
		v.Node = st.NodeKey.String()
	}
	if !st.PublicKey.IsZero() {
		v.Public = st.PublicKey.CLIString()
		v.Trusted = slices.ContainsFunc(st.TrustedKeys, func(k ipnstate.TKAKey) bool {
			return k.Key.Equal(st.PublicKey)
		})
	}
	return v
}

// Never forward backend logs, arbitrary health arguments, auth URLs or
// control-provided action URLs through the persisted snapshot.
var codeRE = regexp.MustCompile("^[a-z][a-z0-9-]{0,60}$")

func localDevice(st *ipnstate.Status, p ipn.PrefsView, h *health.State) *LocalDevice {
	if st.Self == nil {
		return nil
	}
	d := &LocalDevice{Node: describePeer(st, st.Self), Version: st.Version}
	d.Node.OS = "HarmonyOS"
	// Mirror the Android switcher's role-specific help. No operation is
	// authorized by this hint. Never infer ownership from users or peers.
	d.TailnetOwner = st.Self.CapMap.Contains(nodecap.Owner)
	if p.Valid() {
		d.Hostname, d.ShieldsUp = p.Hostname(), p.ShieldsUp()
	}
	if t := st.CurrentTailnet; t != nil {
		d.Tailnet, d.DNSSuffix = t.Name, t.MagicDNSSuffix
	}
	if h == nil {
		return d
	}
	// Match Android HealthNotifier's dependency filtering. In particular, a
	// network failure must not generate one notification for every failed DERP.
	if _, warming := h.Warnings[tsconst.HealthWarnableWarmingUp]; warming {
		d.Health = []string{tsconst.HealthWarnableWarmingUp}
		return d
	}
	for code, warning := range h.Warnings {
		if code == tsconst.HealthWarnableIsUsingUnstableVersion || code == tsconst.HealthWarnableWantRunningFalse {
			continue
		}
		if slices.ContainsFunc(warning.DependsOn, func(dep health.WarnableCode) bool {
			_, failed := h.Warnings[dep]
			return failed
		}) {
			continue
		}
		s := string(code)
		if !codeRE.MatchString(s) {
			s = "other"
		}
		d.Health = append(d.Health, s)
		if warning.Severity == health.SeverityHigh {
			d.HealthHigh = append(d.HealthHigh, s)
		}
		if warning.ImpactsConnectivity {
			d.HealthImpacts = append(d.HealthImpacts, s)
		}
	}
	slices.Sort(d.Health)
	d.Health = slices.Compact(d.Health)
	slices.Sort(d.HealthHigh)
	d.HealthHigh = slices.Compact(d.HealthHigh)
	slices.Sort(d.HealthImpacts)
	d.HealthImpacts = slices.Compact(d.HealthImpacts)
	return d
}

// The LocalAPI owns the profile-specific store and deletes it with the
// profile. The cache below is only accessed on the backend event loop.
type deviceActions struct {
	support   supportSession
	lock      *LockStatus
	lockUntil time.Time
	files     transfers
	api       *local.Client
	profile   ipn.ProfileID
	pins      pintype.Set
	cancel    context.CancelFunc
	finished  chan struct{}
}

func (a *deviceActions) reset() {
	a.support.stop()
	a.lock = nil
	a.files.reset()
	a.stopPing()
	a.profile, a.pins = "", pintype.Set{}
}

func (a *deviceActions) load(ctx context.Context, id ipn.ProfileID) bool {
	if id == "" {
		return false
	}
	if a.profile == id {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	pins, err := a.api.GetPins(ctx)
	if err != nil {
		return false
	}
	a.profile, a.pins = id, pins
	return true
}

func (a *deviceActions) mark(ctx context.Context, id ipn.ProfileID, peers []Peer) {
	if !a.load(ctx, id) {
		return
	}
	rank := make(map[tailcfg.StableNodeID]int, len(a.pins.Devices))
	for i, p := range a.pins.Devices {
		rank[p.ID] = i + 1
	}
	for i := range peers {
		peers[i].Favorite = rank[peers[i].ID] > 0
	}
	slices.SortStableFunc(peers, func(x, y Peer) int {
		return cmp.Compare(cmp.Or(rank[x.ID], math.MaxInt), cmp.Or(rank[y.ID], math.MaxInt))
	})
}

func (a *deviceActions) favorite(ctx context.Context, id ipn.ProfileID, req ActionRequest) string {
	if !a.load(ctx, id) {
		return "无法读取本账号的收藏"
	}
	pins := slices.DeleteFunc(slices.Clone(a.pins.Devices), func(p pintype.Device) bool { return p.ID == req.ID })
	if req.Enabled {
		pins = append(pins, pintype.Device{ID: req.ID})
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	next, err := a.api.SetPins(ctx, pintype.SetRequest{DevicesSet: true, Pins: pintype.Set{Devices: pins}})
	if err != nil {
		a.profile = ""
		return "无法保存收藏，请重试"
	}
	a.pins = next
	return ""
}

func (a *deviceActions) stopPing() {
	if a.cancel != nil {
		a.cancel()
		<-a.finished
		a.cancel = nil
	}
}

var hostnameRE = regexp.MustCompile("^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$")

func validAction(req ActionRequest, s Snapshot) bool {
	if s.State != "Running" || req.Session == "" || req.Session != s.ExitSession || req.Serial <= s.Action.Serial || s.Accounts.Current == "" {
		return false
	}
	if req.Action == "network-options" {
		return req.Options != nil && req.Options.AcceptDNS != nil && req.Options.AcceptRoutes != nil &&
			req.ID == "" && !req.Enabled && req.Value == "" && req.Old == "" && req.Token == "" && req.Size == 0
	}
	if req.Options != nil {
		return false
	}
	switch req.Action {
	case "diagnostics", "bug-report":
		return s.Support != nil && !s.DeviceLab && req.ID == "" && req.Value == "" && req.Old == "" &&
			req.Token == "" && req.Size == 0 && (req.Action == "diagnostics" ||
			(!req.Enabled && !s.Support.Sending && s.Support.Until > 0))
	case "downloads":
		return s.Files != nil && req.ID == "" && req.Value == "" && req.Old == "" && req.Token == "" && req.Size == 0
	case "lock-status":
		return req.ID == "" && req.Value == "" && !req.Enabled
	case "send-file", "save-file", "delete-file", "cancel-file", "read-inbox":
		return fileRequest(req, s)
	case "publish-route", "withdraw-route":
		return req.ID == "" && len(req.Value) <= 64 && len(req.Old) <= 64 && (req.Old != "" || req.Value != "")
	case "rename":
		return req.ID == "" && hostnameRE.MatchString(req.Value)
	case "shields":
		return req.ID == ""
	case "stop-ping":
		return s.Ping != nil && s.Ping.ID == req.ID
	case "ping", "favorite":
		return req.ID != "" && slices.ContainsFunc(s.Peers, func(p Peer) bool { return p.ID == req.ID && (req.Action != "ping" || p.Online && !p.Expired) })
	}
	return false
}

func (c *Client) RequestAction(req ActionRequest) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.managed.view
	if (m.HideLock && req.Action == "lock-status") || (m.Incoming != nil && req.Action == "shields") ||
		(m.Hostname != "" && req.Action == "rename") {
		return false
	}
	if c.ctx.Err() != nil || c.editing || len(c.accounts) != 0 || !validAction(req, c.snap) {
		return false
	}
	if req.Options != nil {
		want := req.Options.values()
		if c.managed.options(want) != want {
			return false
		}
		req.Options = want.edit()
	}
	select {
	case c.actions <- req:
		return true
	default:
		return false
	}
}

func (a *deviceActions) apply(c *Client, lb *ipnlocal.LocalBackend, vf *VPNFacade, req ActionRequest) string {
	c.mu.Lock()
	valid := validAction(req, c.snap)
	c.mu.Unlock()
	if !valid || lb.State() != ipn.Running {
		return "连接已变化，请重试"
	}
	switch req.Action {
	case "network-options":
		return c.editOptions(lb, vf, req.Options.values())
	case "diagnostics", "bug-report":
		p := lb.Prefs()
		if !p.Valid() || !supportAllowed(p.ControlURL(), c.managed.view.Active, false) {
			return "当前账号不支持远程诊断"
		}
		return a.support.change(time.Now(), req.Action, req.Enabled)
	case "downloads":
		return a.files.delivery.configure(req.Enabled)
	case "lock-status":
		a.lock = lockView(lb.TailnetLockStatus())
		if a.lock == nil {
			return "无法读取 Tailnet Lock 状态"
		}
		a.lockUntil = time.Now().Add(time.Minute)
		return ""
	case "send-file", "save-file", "delete-file", "cancel-file", "read-inbox":
		return a.files.apply(c, lb, a.api, req)
	case "publish-route", "withdraw-route":
		return c.editSubnet(lb, req)
	case "rename":
		updated, err := lb.EditPrefs(&ipn.MaskedPrefs{Prefs: ipn.Prefs{Hostname: req.Value}, HostnameSet: true})
		if err != nil || !updated.Valid() || updated.Hostname() != req.Value {
			return "未能更新本机名称，请检查网络策略"
		}
		return ""
	case "shields":
		updated, err := lb.EditPrefs(&ipn.MaskedPrefs{Prefs: ipn.Prefs{ShieldsUp: req.Enabled}, ShieldsUpSet: true})
		if err != nil || !updated.Valid() || updated.ShieldsUp() != req.Enabled {
			return "未能更新入站连接设置"
		}
		return ""
	case "stop-ping":
		a.stopPing()
		c.mu.Lock()
		c.snap.Ping = nil
		c.mu.Unlock()
		return ""
	}
	for _, p := range listedPeers(lb.Status()) {
		if p.ID != req.ID {
			continue
		}
		if req.Action == "favorite" {
			return a.favorite(c.ctx, lb.CurrentProfile().ID(), req)
		}
		if !p.Online || p.Expired {
			break
		}
		ip, err := netip.ParseAddr(cmp.Or(p.IPv4, p.IPv6))
		if err != nil {
			break
		}
		a.stopPing()
		ctx, cancel := context.WithCancel(c.ctx)
		a.cancel, a.finished = cancel, make(chan struct{})
		go func() {
			defer close(a.finished)
			c.ping(ctx, lb, req, ip)
		}()
		return ""
	}
	return "设备已离线或不在当前网络中"
}

func pathName(endpoint, peerRelay, region string) string {
	switch {
	case peerRelay != "":
		return "peer-relay"
	case endpoint != "":
		return "direct"
	case region != "":
		return "derp"
	default:
		return ""
	}
}

func (c *Client) ping(ctx context.Context, lb *ipnlocal.LocalBackend, req ActionRequest, ip netip.Addr) {
	// Sample at most ten times like Android. Only one probe can be in
	// flight. Cancellation on switch is joined before changing identity.
	state := PingState{ID: req.ID, Serial: req.Serial, Running: true}
	publish := func() bool {
		copy := state
		copy.Times = slices.Clone(state.Times)
		copy.Paths = slices.Clone(state.Paths)
		c.mu.Lock()
		defer c.mu.Unlock()
		if ctx.Err() != nil || c.snap.ExitSession != req.Session || c.snap.State != "Running" {
			return false
		}
		c.snap.Ping = &copy
		return true
	}
	if !publish() {
		return
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for range 10 {
		peer, ok := lb.PeerForIP(ip)
		if !ok || peer.IsSelf || !peer.Route.IsSingleIP() || peer.Node.StableID() != req.ID || peer.Node.Expired() {
			break
		}
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		res, err := lb.Ping(probe, ip, tailcfg.PingDisco, 0)
		cancel()
		state.record(res, err)
		if len(state.Times) == 10 || !publish() {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
	state.Running = false
	publish()
}
