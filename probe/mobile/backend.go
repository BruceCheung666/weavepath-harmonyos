package mobile

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/BruceCheung666/weavepath-harmonyos/probe/tunfd"
	_ "tailscale.com/feature/posture"
	"tailscale.com/feature/taildrop"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/logpolicy"
	"tailscale.com/logtail"
	"tailscale.com/net/dnscache"
	"tailscale.com/net/netmon"
	"tailscale.com/net/netns"
	"tailscale.com/net/tsdial"
	"tailscale.com/tsd"
	"tailscale.com/types/logger"
	"tailscale.com/types/logid"
	"tailscale.com/wgengine"
	"tailscale.com/wgengine/netstack"
)

type Network struct {
	Bundle         string
	UserCADirs     []string
	testDownloads  string // temporary parent for in-package tests only
	PolicyRevision string
	testRoots      *x509.CertPool // in-package TLS fixtures only, never settable through the JSON bridge
	LoginOnly      bool
	controlURL     string           // set only by in-package local integration tests
	keySource      keySource        // tests can inject an ephemeral key
	exitTest       *exitTestNetwork // only populated by the isolated lab
	NetID          int
	Dir            string
	Name           string
	MTU            int
	IPs            []string
	Nameservers    []string
	Domains        string
	Options        Options
}
type Snapshot struct {
	Options         Options
	Support         *SupportStatus `json:",omitempty"`
	UserCAs         int            `json:",omitempty"`
	Login           Login
	Files           *DropState `json:",omitempty"`
	State           string
	Accounts        Accounts
	Local           *LocalDevice `json:",omitempty"`
	Action          ActionResult
	Ping            *PingState `json:",omitempty"`
	Storage         string
	Error           string
	URL             string
	IPs             []string
	Peers           []Peer
	Exit            ExitState
	ExitHost        ExitHostState
	SubnetHost      SubnetHostState
	HostTraffic     *ExitTraffic `json:",omitempty"`
	ExitTraffic     *ExitTraffic `json:",omitempty"`
	ExitSession     string
	ExitSerial      int64
	ExitError       string
	DeviceLab       bool `json:",omitempty"`
	Generation      int
	Config          *Config
	ConfigError     string
	MagicDNSEnabled bool
	EchoRequests    uint64 `json:",omitempty"`
	EchoReplies     uint64 `json:",omitempty"`
	SessionSeconds  uint64 `json:",omitempty"`
	TunSent         uint64 `json:",omitempty"`
	TunReceived     uint64 `json:",omitempty"`
	SubnetSent      uint64 `json:",omitempty"`
	SubnetReceived  uint64 `json:",omitempty"`
}
type Client struct {
	managed      Management
	readPolicy   func() (Management, error)
	login        loginBox
	filesChanged atomic.Bool
	options      Options // writes serialized by Run, protected by mu for snapshot and engine readers
	mu           sync.Mutex
	snap         Snapshot
	totals       *tunfd.Totals // guarded by mu, reset with the session identity
	firstAttach  time.Time
	devices      *multiTUN
	ctx          context.Context
	cancel       context.CancelFunc
	done         chan struct{}
	link         atomic.Pointer[Network]
	changed      chan struct{}
	exits        chan ExitRequest
	accounts     chan AccountRequest
	actions      chan ActionRequest
	editing      bool       // guarded by mu, defer route publication across EditPrefs
	nextExit     *ExitState // publish the new selection and VPN plan together
	host         exitHost
}

func New() *Client {
	return NewManaged(Management{})
}

func NewManaged(policy Management) *Client {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		managed: policy,
		snap:    Snapshot{State: "Initializing", ExitSession: rand.Text()}, devices: newTUNDevices(),
		ctx: ctx, cancel: cancel, done: make(chan struct{}), changed: make(chan struct{}, 1),
		exits:    make(chan ExitRequest, 1),
		accounts: make(chan AccountRequest, 1),
		actions:  make(chan ActionRequest, 1),
	}
	if policy.system {
		c.readPolicy = ReadManagement
	}
	c.rotateLoginLocked()
	return c
}
func (c *Client) JSON() string {
	c.mu.Lock()
	s := c.snap
	s.Options = c.options
	if c.totals != nil {
		s.TunSent, s.TunReceived = c.totals.Bytes()
		s.SessionSeconds = uint64(time.Since(c.firstAttach) / time.Second)
	}
	c.mu.Unlock()
	if s.ExitHost.Active {
		s.ExitTraffic = runTraffic(c.host.current.Load())
		if s.ExitTraffic == nil {
			s.ExitHost.Active, s.ExitHost.DNSReady = false, false
		}
	}
	if len(s.SubnetHost.Routes) > 0 {
		s.HostTraffic = runTraffic(c.host.subnets.Load())
		if s.HostTraffic == nil {
			s.SubnetHost.Routes = slices.Clone(s.SubnetHost.Routes)
			for i := range s.SubnetHost.Routes {
				s.SubnetHost.Routes[i].Active = false
			}
		}
	}
	if cur, _, _ := c.devices.acquire(); cur != nil {
		if d, ok := cur.dev.(*tunfd.Device); ok {
			s.EchoRequests, s.EchoReplies = d.IPv4EchoCounts()
			s.SubnetSent, s.SubnetReceived = d.SubnetBytes()
		}
		cur.wg.Done()
	}
	b, _ := json.Marshal(s)
	return string(b)
}
func (c *Client) stage(s string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.snap.State = s
	if s != "NeedsLogin" && !(c.snap.Login.Reauth && (s == "Running" || s == "Starting")) {
		c.clearBrowserLocked()
	}
	if s == "Running" {
		if !c.snap.Login.Reauth {
			c.snap.Error = ""
		}
		c.snap.Login.WithKey = false
	} else {
		c.snap.IPs, c.snap.Peers, c.snap.Local, c.snap.Ping = nil, nil, nil, nil
		c.snap.ExitHost.Active, c.snap.ExitHost.DNSReady = false, false
		c.snap.SubnetHost = SubnetHostState{}
		c.snap.Files = nil
	}
	c.expireBrowserLocked(time.Now())
}
func (c *Client) Stop()                 { c.cancel() }
func (c *Client) Done() <-chan struct{} { return c.done }

var ErrObsolete = errors.New("obsolete VPN configuration")

func (c *Client) Attach(generation, fd int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation != c.snap.Generation || c.snap.Config == nil || c.ctx.Err() != nil {
		return ErrObsolete
	}
	totals := c.totals
	if totals == nil {
		totals = new(tunfd.Totals)
	}
	d, err := totals.Open(fd, defaultMTU, c.snap.Config.Subnets)
	if err != nil {
		return err
	}
	if c.totals == nil {
		c.totals, c.firstAttach = totals, time.Now()
	}
	c.devices.add(d)
	c.host.attached.Store(true)
	return nil
}
func (c *Client) Detach() {
	c.host.attached.Store(false)
	c.host.pause()
	c.devices.Shutdown()
}

func (c *Client) updateSubnets(prefixes []string) error {
	if cur, _, _ := c.devices.acquire(); cur != nil {
		defer cur.wg.Done()
		if d, ok := cur.dev.(*tunfd.Device); ok {
			return d.SetSubnets(prefixes)
		}
	}
	return nil // Attach will read the latest filters.
}

func authURL(raw string) bool {
	return loginURL(raw, "")
}

func (n Network) interfaces() ([]netmon.Interface, error) {
	if n.NetID == 0 {
		return nil, nil // Temporarily offline.
	}
	if n.NetID < 0 || n.Name == "" || n.MTU <= 0 {
		return nil, errors.New("invalid physical network")
	}
	nic := netmon.Interface{Interface: &net.Interface{Index: 1, Name: n.Name, MTU: n.MTU, Flags: net.FlagUp | net.FlagRunning | net.FlagMulticast}, AltAddrs: []net.Addr{}}
	for _, s := range n.IPs {
		ip, network, err := net.ParseCIDR(s)
		if err == nil {
			network.IP = ip
			nic.AltAddrs = append(nic.AltAddrs, network)
		}
	}
	if len(nic.AltAddrs) == 0 {
		return nil, errors.New("physical interface has no IP")
	}
	return []netmon.Interface{nic}, nil
}

// netmon's interface getter is process-wide and must not be replaced while
// the monitor is running. This extension owns one LocalBackend at a time.
var activeLink atomic.Pointer[Network]
var registerNetwork = sync.OnceFunc(func() {
	netmon.RegisterInterfaceGetter(func() ([]netmon.Interface, error) {
		return activeLink.Load().interfaces()
	})
	dnscache.Get().Forward.PreferGo = false
})

func useLink(n Network) {
	n.Dir, n.controlURL, n.keySource, n.exitTest, n.testRoots = "", "", nil, nil, nil
	bindNetwork(n.NetID)
	activeLink.Store(&n)
}

// NetworkChanged coalesces bursts without blocking the ArkTS event loop.
// Only Run updates the binding and notifies the engine, in that order.
func (c *Client) NetworkChanged(n Network) error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if _, err := n.interfaces(); err != nil {
		return err
	}
	n.IPs = slices.Clone(n.IPs)
	n.Nameservers = slices.Clone(n.Nameservers)
	c.link.Store(&n)
	select {
	case c.changed <- struct{}{}:
	default:
	}
	return nil
}

func (c *Client) Run(n Network) {
	n.Options = c.managed.options(n.Options)
	c.mu.Lock()
	c.options = n.Options
	c.mu.Unlock()
	defer close(c.done)
	defer c.cancel()
	defer c.devices.Close()
	err := c.run(n)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.snap.URL = ""
	c.login = loginBox{}
	c.snap.Login = Login{}
	c.snap.IPs, c.snap.Peers, c.snap.Local, c.snap.Ping = nil, nil, nil, nil
	c.snap.ExitHost = ExitHostState{}
	c.snap.SubnetHost = SubnetHostState{}
	c.snap.Files = nil
	c.snap.Support = nil
	c.totals, c.firstAttach = nil, time.Time{}
	if errors.Is(err, errPolicyChanged) || errors.Is(err, errPolicy) {
		// Retire the entire command session and any prior network metadata.
		c.snap = Snapshot{State: "Failed", Error: err.Error()}
		return
	}
	if err != nil && c.ctx.Err() == nil {
		c.snap.Error = c.snap.State + ": " + err.Error()
		c.snap.State = "Failed"
	} else {
		c.snap.State = "Stopped"
	}
}

func (c *Client) run(n Network) error {
	if c.managed.view.Revision != n.PolicyRevision || (n.controlURL != "" && c.managed.view.Active) {
		return errPolicy
	}
	if err := c.checkManagement(); err != nil {
		return err
	}
	logf := func(format string, args ...any) {
		// Keep URLs, node state and keys out of logs.
		line := strings.ToLower(fmt.Sprintf(format, args...))
		for _, cause := range []string{"certificate signed by unknown authority", "tls handshake timeout", "connection refused", "network is unreachable", "no such host", "physical bind", "no dns", "i/o timeout", "permission denied", "no network", "connection reset by peer", "context deadline exceeded"} {
			if strings.Contains(line, cause) {
				c.mu.Lock()
				if c.snap.URL == "" && c.snap.State != "Running" {
					c.snap.Error = cause
				}
				c.mu.Unlock()
				break
			}
		}
	}
	c.stage("Storage")
	if !filepath.IsAbs(n.Dir) {
		return errors.New("private directory required")
	}
	if err := os.MkdirAll(n.Dir, 0700); err != nil {
		return err
	}
	for key, value := range map[string]string{"HOME": n.Dir, "STATE_DIRECTORY": n.Dir, "XDG_CONFIG_HOME": filepath.Join(n.Dir, "config"), "XDG_CACHE_HOME": filepath.Join(n.Dir, "cache"), "TMPDIR": filepath.Join(n.Dir, "tmp")} {
		if err := os.MkdirAll(value, 0700); err != nil {
			return err
		}
		if err := os.Setenv(key, value); err != nil {
			return err
		}
	}
	key := n.keySource
	if key == nil {
		key = platformKey
	}
	st, mode, err := openNodeStore(filepath.Join(n.Dir, "client.state"), key)
	if err != nil {
		return err
	}
	if c.managed.view.Hardware && deviceKeys == nil {
		return errHardware
	}
	if c.managed.view.Hardware || st.hasDeviceKeys() {
		defer st.collectDeviceKeys()
	}
	roots, userCAs, err := clientRoots(n)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.snap.Storage = mode
	c.snap.UserCAs = userCAs
	c.snap.DeviceLab = n.controlURL != ""
	c.mu.Unlock()
	sys := tsd.NewSystem()
	sys.ExtraRootCAs = roots
	if c.managed.view.Active {
		sys.PolicyClient.Set(c.managed)
	}
	sys.Set(st)
	id, err := logid.NewPrivateID()
	if err != nil {
		return err
	}
	c.stage("Network")
	if n.NetID <= 0 {
		return errors.New("no default network")
	}
	if _, err := n.interfaces(); err != nil {
		return err
	}
	useLink(n)
	registerNetwork()
	mon, err := netmon.New(sys.Bus.Get(), logf)
	if err != nil {
		return err
	}
	defer mon.Close()
	c.stage("WireGuard")
	dialer := new(tsdial.Dialer)
	vf := c.vpnFacade()
	eng, err := wgengine.NewUserspaceEngine(logf, wgengine.Config{
		Tun: c.devices, Router: vf, DNS: vf, ReconfigureVPN: vf.ReconfigureVPN, ExtraRootCAs: sys.ExtraRootCAs,
		Dialer: dialer, SetSubsystem: sys.Set, NetMon: mon, HealthTracker: sys.HealthTracker.Get(), Metrics: sys.UserMetricsRegistry(), EventBus: sys.Bus.Get(),
	})
	if err != nil {
		return err
	}
	defer eng.Close()
	sys.Set(eng)
	c.stage("Netstack")
	ns, err := netstack.Create(logf, sys.Tun.Get(), eng, sys.MagicSock.Get(), dialer, sys.DNSManager.Get(), sys.ProxyMapper())
	if err != nil {
		return err
	}
	sys.Set(ns)
	sys.NetstackRouter.Set(true)
	// Like Android, leave local addresses to the OS and let gVisor process
	// traffic forwarded for other nodes. These flags are fixed before Start.
	ns.ProcessSubnets = true
	if n.controlURL != "" && n.exitTest == nil {
		n.exitTest = &exitTestNetwork{} // no external forwarding in test builds
	}
	c.host.install(ns, sys.Tun.Get(), netns.FromDialer(logf, mon, &net.Dialer{Timeout: 12 * time.Second}), n.exitTest)
	sys.Tun.Get().Start()
	c.stage("Backend")
	lb, err := ipnlocal.NewLocalBackend(logf, id.Public(), sys, 0)
	if err != nil {
		ns.Close()
		return err
	}
	defer lb.Shutdown()
	ownerChanged := make(chan struct{})
	watchOwner(lb, sync.OnceFunc(func() { close(ownerChanged) }))
	if c.managed.view.Hardware {
		lb.SetHardwareAttested()
	}
	defer ns.Close()
	defer drainNetstack(ns)
	defer c.host.pause()
	installExitDNS(sys.DNSManager.Get().Resolver(), &c.host)
	// As in tsnet with a real TUN, connect the backend's own PeerAPI
	// requests (including exit DNS) directly through WireGuard. The system
	// may still be replacing its VPN while DNS is already being queried.
	// Only replies to locally registered gVisor sockets bypass the OS TUN.
	ns.CheckLocalTransportEndpoints = true
	dialer.UseNetstackForIP = func(ip netip.Addr) bool {
		_, ok := lb.PeerForIP(ip)
		return ok
	}
	dialer.NetstackDialTCP = func(ctx context.Context, dst netip.AddrPort) (net.Conn, error) {
		conn, err := ns.DialContextTCP(ctx, dst)
		if err != nil {
			return nil, err
		}
		return conn, nil
	}
	dialer.NetstackDialUDP = func(ctx context.Context, dst netip.AddrPort) (net.Conn, error) {
		conn, err := ns.DialContextUDP(ctx, dst)
		if err != nil {
			return nil, err
		}
		return conn, nil
	}
	// Register once. Single-label expansion consults the active preference
	// on each lookup, including after a live DNS change or account switch.
	installShortNames(lb, sys.DNSManager.Get().Resolver())
	lb.SetVarRoot(n.Dir)
	if err := ns.Start(lb); err != nil {
		return err
	}
	c.stage("Starting")
	chooseLogin := n.LoginOnly
	if current := lb.CurrentProfile(); current.Valid() && current.ID() != "" &&
		!c.managed.acceptsControl(current.ControlURL()) {
		chooseLogin = true
	}
	if !chooseLogin {
		if err := c.startProfile(lb, n.controlURL, "", nil); err != nil {
			return errors.New("无法启动账号，请检查登录服务器或本机状态")
		}
	}
	ready := make(chan struct{})
	go lb.WatchNotifications(c.ctx, 0, func() { close(ready) }, func(note *ipn.Notify) bool {
		if note.FilesWaiting != nil || note.IncomingFiles != nil {
			c.filesChanged.Store(true)
		}
		if note.BrowseToURL != nil || note.ErrMessage != nil || note.LoginFinished != nil {
			// A queued notification may refer to an account that has already
			// been switched out. Only accept control's currently active URL.
			var activeURL string
			if note.BrowseToURL != nil {
				activeURL = lb.Status().AuthURL
			}
			c.mu.Lock()
			if note.LoginFinished != nil {
				c.clearBrowserLocked()
			} else if c.snap.State == "NeedsLogin" || c.snap.Login.Reauth {
				if activeURL != "" && *note.BrowseToURL == activeURL {
					now := time.Now()
					b := BrowserLogin{Session: c.snap.ExitSession, Control: c.snap.Login.Control, URL: *note.BrowseToURL}
					if sealed := b.seal(st.aead, now); sealed != "" {
						c.snap.URL, c.snap.Error = sealed, ""
						c.snap.Login.Expires = now.Truncate(time.Second).Add(loginLifetime).UnixMilli()
					} else {
						c.snap.URL, c.snap.Error = "", "登录链接与当前服务器不符"
					}
				} else if note.ErrMessage != nil && c.snap.Login.WithKey {
					c.snap.Error = "密钥登录未完成，请核对服务器和授权密钥"
				}
			}
			c.mu.Unlock()
		}
		return true
	})
	select {
	case <-ready:
	case <-c.ctx.Done():
		return nil
	}
	api, closeAPI := inProcessAPI(lb, sys, id.Public(), logf)
	defer closeAPI()
	ext, _ := ipnlocal.GetExt[*taildrop.Extension](lb)
	transferRoot := filepath.Join(n.Dir, "file-transfer")
	// No other backend may own this directory. Clean only temporary
	// copies left by a previous interrupted UI or extension.
	if err := os.RemoveAll(transferRoot); err != nil {
		// Unavailable staging storage must not prevent ordinary VPN use.
		ext = nil
	}
	actions := deviceActions{api: api, files: transfers{root: transferRoot, ext: ext,
		delivery: delivery{aead: st.aead, dir: downloadsFor(n)}}}
	actions.support = supportSession{id: id, marker: api.BugReport, newTransport: func() http.RoundTripper {
		return logpolicy.NewLogtailTransport(logtail.DefaultHost, mon, sys.HealthTracker.Get(), logger.Discard)
	}}
	defer actions.reset()
	var ack ActionResult
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	nextPolicyCheck := time.Now().Add(10 * time.Second)
	var requested bool
	signedOut := chooseLogin || lb.CurrentProfile().ID() == "" && len(lb.ListProfiles()) != 0
	for {
		state := lb.State()
		if chooseLogin {
			c.stage("ChooseLogin")
		} else if signedOut {
			c.stage("SignedOut")
		} else {
			c.stage(state.String())
		}
		c.refreshAccounts(lb)
		if state != ipn.Running {
			actions.support.stop()
			c.mu.Lock()
			c.snap.Support = nil
			c.mu.Unlock()
			actions.stopPing()
			actions.lock = nil
			c.host.pause()
		}
		if !signedOut && state == ipn.NeedsLogin && !requested {
			requested = true
			if err := lb.StartLoginInteractive(c.ctx); err != nil {
				return errors.New("无法开始登录，请重试")
			}
		}
		if !signedOut && state == ipn.Running {
			requested = false
			status := lb.Status()
			var ips []string
			for _, a := range status.TailscaleIPs {
				ips = append(ips, a.String())
			}
			peers := c.managed.peers(status)
			prefs := lb.Prefs()
			actions.mark(c.ctx, lb.CurrentProfile().ID(), peers)
			device := localDevice(status, prefs, sys.HealthTracker.Get().CurrentState())
			if device != nil {
				device.DNS = dnsDetails(lb.NetMapNoPeers())
				if time.Now().Before(actions.lockUntil) {
					device.Lock = actions.lock
				}
			}
			exit := c.managed.exitState(prefs, status)
			actions.files.delivery.load(lb)
			files := actions.files.view(c, status)
			actions.files.markOffline(peers, files)
			host := c.host.refresh(c.ctx, lb, prefs)
			published := c.host.refreshSubnets(c.ctx, lb, prefs)
			allowDiagnostics := prefs.Valid() && lb.CurrentProfile().ID() != "" && activeLink.Load().NetID > 0 &&
				supportAllowed(prefs.ControlURL(), c.managed.view.Active, n.controlURL != "")
			diagnostics := actions.support.update(c.ctx, time.Now(), allowDiagnostics, Snapshot{
				Local: device, Exit: exit, ExitHost: host, Files: files,
				MagicDNSEnabled: status.CurrentTailnet != nil && status.CurrentTailnet.MagicDNSEnabled,
			})
			c.mu.Lock()
			c.snap.Support = diagnostics
			c.snap.IPs = ips
			c.snap.Peers = peers
			c.snap.Local, c.snap.Action, c.snap.Files = device, ack, files
			c.snap.Exit = exit
			c.snap.ExitHost = host
			c.snap.SubnetHost = published
			c.snap.MagicDNSEnabled = status.CurrentTailnet != nil && status.CurrentTailnet.MagicDNSEnabled
			c.mu.Unlock()
		}
		select {
		case <-c.ctx.Done():
			return nil
		case <-ownerChanged:
			return errors.New("账号归属已变化。已停止连接，请通过其他登录方式添加账号")
		case <-ticker.C:
			if !time.Now().Before(nextPolicyCheck) {
				if err := c.checkManagement(); err != nil {
					return err
				}
				nextPolicyCheck = time.Now().Add(10 * time.Second)
			}
		case req := <-c.exits:
			if err := c.checkManagement(); err != nil {
				return err
			}
			c.applyExit(lb, vf, req)
		case req := <-c.actions:
			if err := c.checkManagement(); err != nil {
				return err
			}
			if req.Session == c.session() && req.Serial > ack.Serial {
				ack = ActionResult{Serial: req.Serial, Error: actions.apply(c, lb, vf, req)}
			}
		case req := <-c.accounts:
			if err := c.checkManagement(); err != nil {
				return err
			}
			if req.switchesIdentity() {
				actions.reset()
			}
			if changed, loggedOut, err := c.applyAccount(lb, vf, n.controlURL, req); err != nil {
				return err
			} else if changed {
				chooseLogin = false
				signedOut, requested = loggedOut, false
				ack = ActionResult{}
			}
		case <-c.changed:
			if err := c.checkManagement(); err != nil {
				return err
			}
			if next := c.link.Swap(nil); next != nil {
				prev := activeLink.Load()
				if next.NetID == 0 {
					actions.support.stop()
					// Keep the last base DNS during a temporary loss, as Android does.
					next.Nameservers, next.Domains = prev.Nameservers, prev.Domains
				}
				c.host.pause()
				useLink(*next)
				mon.InjectEvent()
				// A DNS-only update does not necessarily trigger a major link change.
				if next.NetID != 0 && c.options.AcceptDNS {
					if err := sys.DNSManager.Get().RecompileDNSConfig(); err == nil {
						// SetDNS caches the OS plan. Publish a successful DNS-only change.
						_ = vf.ReconfigureVPN()
					}
				}
				// Reconnecting to a WLAN can change only the OHOS netId.
				// netmon cannot see this case through the IP list alone.
				if next.NetID > 0 && prev.NetID != next.NetID &&
					prev.Name == next.Name && slices.Equal(prev.IPs, next.IPs) {
					sys.MagicSock.Get().Rebind()
				}
			}
		}
	}
}

func (c *Client) session() string { c.mu.Lock(); defer c.mu.Unlock(); return c.snap.ExitSession }
