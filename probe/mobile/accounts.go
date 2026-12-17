package mobile

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnauth"
	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/tailcfg"
)

// Only this projection crosses the process boundary. In particular, never
// marshal a LoginProfile, Prefs or a StateStore key to the ArkTS process.
type Account struct {
	ID             ipn.ProfileID
	Login, Tailnet string
	Control        string `json:",omitempty"`
}

type Accounts struct {
	Current  ipn.ProfileID
	Profiles []Account
	Serial   int64
	Error    string
}

type AccountRequest struct {
	Session string
	Serial  int64
	From    ipn.ProfileID
	Action  string
	ID      ipn.ProfileID
	Control string `json:",omitempty"`
	Sealed  string `json:",omitempty"`
}

func (c *Client) refreshAccounts(lb *ipnlocal.LocalBackend) {
	current := lb.CurrentProfile().ID()
	var list []Account
	for _, p := range lb.ListProfiles() {
		if !p.Valid() || p.ID() == "" || !c.managed.acceptsControl(p.ControlURL()) {
			continue
		}
		login := p.UserProfile().LoginName()
		if login == "" {
			login = p.Name()
		}
		a := Account{ID: p.ID(), Login: login, Tailnet: p.NetworkProfile().DisplayNameOrDefault()}
		if origin := p.ControlURL(); validControl(origin) && !ipn.IsLoginServerSynonym(origin) {
			a.Control = origin
		}
		list = append(list, a)
	}
	c.mu.Lock()
	c.snap.Accounts.Current, c.snap.Accounts.Profiles = current, list
	c.mu.Unlock()
}

func (c *Client) startProfile(lb *ipnlocal.LocalBackend, lab, requested string, auth []byte) error {
	p := ipn.NewPrefs()
	p.Hostname = "harmonyos"
	p.WantRunning = true
	p.CorpDNS, p.RouteAll = c.options.AcceptDNS, c.options.AcceptRoutes
	// Restore only preferences belonging to the selected encrypted profile.
	prev := lb.Prefs()
	var saved string
	if lb.CurrentProfile().ID() != "" {
		if !prev.Valid() || requested != "" || len(auth) > 0 {
			return errors.New("cannot replace an existing identity")
		}
		saved = prev.ControlURL()
		if !c.managed.acceptsControl(saved) {
			return errPolicy
		}
	} else {
		if c.managed.view.Control != "" {
			if requested != "" && !c.managed.acceptsControl(requested) {
				return errPolicy
			}
			requested = c.managed.view.Control
		}
		if c.managed.auth != "" {
			if len(auth) != 0 || requested != c.managed.view.Control || lab != "" {
				return errPolicy
			}
			auth = []byte(c.managed.auth)
			defer clear(auth)
		}
	}
	control, err := profileControl(saved, requested, lab)
	if err != nil {
		return err
	}
	p.ControlURL = control
	if prev.Valid() {
		p.ShieldsUp = prev.ShieldsUp()
		for _, route := range prev.AdvertiseRoutes().All() {
			if publishable(route) {
				p.AdvertiseRoutes = append(p.AdvertiseRoutes, route)
			}
		}
		if prev.Hostname() != "" {
			p.Hostname = prev.Hostname()
		}
		if prev.ExitNodeID() != "" || prev.AutoExitNode().IsSet() {
			p.AutoExitNode = prev.AutoExitNode()
			p.ExitNodeID, p.ExitNodeAllowLANAccess = prev.ExitNodeID(), prev.ExitNodeAllowLANAccess()
		} else {
			// lb.Start replaces prefs. Preserve a paused selection without
			// ever re-enabling it or copying it to a new profile.
			if prior := prev.InternalExitNodePrior(); prior != "" {
				p.InternalExitNodePrior, p.ExitNodeAllowLANAccess = prior, prev.ExitNodeAllowLANAccess()
			}
			if prev.AdvertisesExitNode() {
				p.SetAdvertiseExitNode(true)
			}
		}
	}
	if m := c.managed.view; m.Active {
		if m.Hostname != "" {
			p.Hostname = m.Hostname
		}
		if m.Incoming != nil {
			p.ShieldsUp = !*m.Incoming
		}
		p.Tailnet = m.Tailnet
		if m.ExitNode != "" {
			p.SetAdvertiseExitNode(false)
			p.InternalExitNodePrior = ""
			p.ExitNodeID = tailcfg.StableNodeID(m.ExitNode)
			p.AutoExitNode = ""
			if m.ExitNode == "auto:any" {
				p.AutoExitNode = ipn.AnyExitNode
			}
		}
		if m.LAN != nil && (p.ExitNodeID != "" || p.InternalExitNodePrior != "") {
			p.ExitNodeAllowLANAccess = *m.LAN
		}
	}
	c.mu.Lock()
	if lab == "" {
		c.snap.Login.Control = control
	}
	c.snap.Login.WithKey = len(auth) > 0
	c.snap.Exit = c.managed.exitState(p.View(), nil)
	c.mu.Unlock()
	return lb.Start(ipn.Options{UpdatePrefs: p, AuthKey: string(auth)})
}

func validAccountRequest(req AccountRequest, s Snapshot) bool {
	a := s.Accounts
	if req.Session == "" || req.Session != s.ExitSession || req.Serial <= a.Serial || req.From != a.Current {
		return false
	}
	if req.Action != "add" && (req.Control != "" || req.Sealed != "") {
		return false
	}
	switch req.Action {
	case "reauth":
		return !s.DeviceLab && !s.Login.WithKey && req.ID == a.Current &&
			(s.State == "NeedsLogin" || s.State == "Running" && req.ID != "" && !s.Login.Reauth)
	case "add":
		return req.ID == "" && (!s.DeviceLab || req.Control == "") && validControl(req.Control) &&
			(s.State == "Running" || s.State == "SignedOut" || s.State == "ChooseLogin" || s.State == "NeedsLogin")
	case "logout":
		return req.ID != "" && req.ID == a.Current && s.State == "Running"
	case "switch", "remove":
		return (s.State == "Running" || s.State == "SignedOut" || s.State == "NeedsLogin" || s.State == "NeedsMachineAuth") &&
			req.ID != "" && req.ID != a.Current && slices.ContainsFunc(a.Profiles, func(p Account) bool { return p.ID == req.ID })
	}
	return false
}

func (req AccountRequest) switchesIdentity() bool {
	return req.Action != "remove" && req.Action != "reauth"
}

func (c *Client) RequestAccount(req AccountRequest) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if req.Action == "add" && ((req.Control != "" && !c.managed.acceptsControl(req.Control)) ||
		(c.managed.auth != "" && (req.Sealed != "" || req.Control != c.managed.view.Control))) {
		return false
	}
	if c.ctx.Err() != nil || c.editing || len(c.exits) != 0 || !validAccountRequest(req, c.snap) ||
		(req.switchesIdentity() && c.host.attached.Load()) || req.Action == "reauth" && c.managed.auth != "" {
		return false
	}
	key, ok := c.login.open(req)
	clear(key)
	if !ok {
		return false
	}
	select {
	case c.accounts <- req:
		return true
	default:
		return false
	}
}

// Only the backend event loop mutates profiles. For an identity change
// ArkTS has already destroyed the system TUN. Force a fresh generation even
// when the two networks happen to have identical IP and DNS plans.
func (c *Client) applyAccount(lb *ipnlocal.LocalBackend, vf *VPNFacade, control string, req AccountRequest) (changed, loggedOut bool, err error) {
	current := lb.CurrentProfile().ID()
	c.mu.Lock()
	if !validAccountRequest(req, c.snap) || req.From != current || (req.switchesIdentity() && c.host.attached.Load()) {
		if req.Session == c.snap.ExitSession && req.Serial > c.snap.Accounts.Serial {
			c.snap.Accounts.Serial, c.snap.Accounts.Error = req.Serial, "账号状态已变化，请重试"
		}
		c.mu.Unlock()
		return false, false, nil
	}
	if req.Action == "reauth" {
		// The running profile and TUN stay intact until control explicitly
		// invalidates the old key. Do not copy its state to a new profile.
		c.snap.Login.Reauth = c.snap.State == "Running"
		c.snap.Login.Expires = time.Now().Add(loginLifetime).UnixMilli()
		c.snap.URL, c.snap.Error = "", ""
		c.mu.Unlock()
		err := lb.StartLoginInteractive(c.ctx)
		c.mu.Lock()
		c.snap.Accounts.Serial, c.snap.Accounts.Error = req.Serial, ""
		if err != nil {
			c.clearBrowserLocked()
			c.snap.Accounts.Error = "无法开始重新认证，请检查连接"
		}
		c.mu.Unlock()
		return false, false, nil
	}
	if req.Action == "remove" {
		c.mu.Unlock()
		err := lb.DeleteProfile(req.ID)
		c.refreshAccounts(lb)
		c.mu.Lock()
		c.snap.Accounts.Serial, c.snap.Accounts.Error = req.Serial, ""
		if err != nil {
			c.snap.Accounts.Error = "无法移除本机保存的账号"
		}
		c.mu.Unlock()
		return false, false, nil
	}
	key, ok := c.login.open(req)
	if !ok {
		c.snap.Accounts.Serial, c.snap.Accounts.Error = req.Serial, "登录请求已过期"
		c.mu.Unlock()
		return false, false, nil
	}
	defer clear(key)
	choosing := c.snap.State == "ChooseLogin"
	c.editing, c.nextExit = true, nil
	c.totals, c.firstAttach = nil, time.Time{}
	c.snap = Snapshot{State: "Switching", Storage: c.snap.Storage, DeviceLab: c.snap.DeviceLab, UserCAs: c.snap.UserCAs,
		Generation: c.snap.Generation + 1, ExitSession: rand.Text()}
	c.rotateLoginLocked()
	c.mu.Unlock()
	c.host.pause()

	switch req.Action {
	case "logout":
		ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
		defer cancel()
		if err := lb.Logout(ctx, ipnauth.Self); err != nil || lb.CurrentProfile().ID() != "" {
			return false, false, errors.New("退出未完成，请重新连接后核对账号")
		}
		// Logout bypasses LocalBackend.DeleteProfile, so clean up the same
		// profile-owned favorites and inbox once logout has succeeded.
		name := string(current)
		if root := lb.TailscaleVarRoot(); root != "" && filepath.IsLocal(name) && name != "." && !strings.ContainsAny(name, "/\\") {
			if err := os.RemoveAll(filepath.Join(root, ipnlocal.ProfileDataDir, name)); err != nil {
				return false, true, errors.New("已退出，清理原账号的本地文件失败")
			}
		}
		loggedOut = true
	case "add", "switch":
		// As in Android's UserSwitcherDataSource, quiesce the old node
		// before changing profile. Never copy its exit or login credentials.
		if current != "" && !choosing {
			if _, err := lb.EditPrefs(&ipn.MaskedPrefs{WantRunningSet: true}); err != nil {
				return false, false, errors.New("无法暂停当前账号")
			}
		}
		if req.Action == "add" {
			err = lb.NewProfile()
		} else {
			err = lb.SwitchProfile(req.ID)
		}
		if err != nil || lb.CurrentProfile().ID() != req.ID {
			return false, false, errors.New("无法切换账号，请重新连接")
		}
		if err := c.startProfile(lb, control, req.Control, key); err != nil {
			return false, false, errors.New("无法启动所选账号")
		}
	}
	c.refreshAccounts(lb)
	c.mu.Lock()
	c.editing = false
	c.snap.Accounts.Serial = req.Serial
	c.mu.Unlock()
	if !loggedOut {
		_ = vf.ReconfigureVPN()
	}
	return true, loggedOut, nil
}
