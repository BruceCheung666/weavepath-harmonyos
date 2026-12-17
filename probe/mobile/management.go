package mobile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"tailscale.com/ipn"
	"tailscale.com/util/syspolicy/pkey"
	"tailscale.com/util/syspolicy/policyclient"
	"tailscale.com/util/syspolicy/ptype"
)

// The only input is a system-provisioned HEM application configuration.
// There is no Intent, arbitrary file picker, runtime URL or USB import path.
type enterpriseFile struct {
	HardwareAttestation       bool
	PostureChecking           string
	DeviceSerialNumber        string
	OnboardingFlow            string
	ManagedByOrganizationName string
	ManagedByCaption          string
	ManagedByURL              string
	LoginURL                  string
	Hostname                  string
	Tailnet                   string
	AuthKey                   string
	AutoLogin                 bool `json:"AuthKey.ConnectAutomatically"`
	ForceEnabled              bool
	KeyExpirationNotice       string
	UseTailscaleDNSSettings   string
	UseTailscaleSubnets       string
	AllowIncomingConnections  string
	ExitNodeID                string
	ExitNodeAllowLANAccess    string
	AllowedSuggestedExitNodes []string
	HiddenNetworkDevices      []string
	ExcludedPackageNames      string
	IncludedPackageNames      string
	ExitNodesPicker           string
	RunExitNode               string
	ManageTailnetLock         string
	TestMenu                  string
}

// The bridge publishes this allowlist, never the original JSON or AuthKey.
type managementView struct {
	Hardware, HideIntro                          bool
	Posture                                      *bool
	Active                                       bool
	Revision                                     string
	Organization, Caption, Support               string
	Control, Tailnet, Hostname, ExitNode         string
	ForceEnabled, HasKey, AutoLogin              bool
	DNS, Routes, Incoming, LAN                   *bool
	HidePicker, HideHosting, HideLock, HideTests bool
	Include, Exclude                             []string
	NoticeMS                                     int64
}

// Immutable for the lifetime of one backend. Avoid global policy registration
// so restarts and test backends cannot inherit other installations' policies.
type Management struct {
	policyclient.NoPolicyClient
	system          bool
	view            managementView
	auth            string
	serial          string
	allowed, hidden []string
}

var _ policyclient.Client = Management{}
var managedID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
var managedBundle = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+$`)
var errPolicy = errors.New("企业配置无效，请联系管理员")
var errPolicyChanged = errors.New("企业配置已更新，请重新连接以应用新设置")

func ReadManagement() (Management, error) {
	m, err := readManagement(os.DirFS("/data/ecust"))
	// Watch even an initially unmanaged installation. HEM can enroll a
	// device after the VPN is already running.
	m.system = true
	return m, err
}

// The cross-process revision deliberately omits confidential fields. A
// native-only comparison also catches key rotation, changed posture data,
// hidden device classes and changes to the suggested exit allowlist.
func (c *Client) checkManagement() error {
	if c.readPolicy == nil {
		return nil
	}
	fresh, err := c.readPolicy()
	if err != nil {
		return errPolicy
	}
	if !reflect.DeepEqual(c.managed, fresh) {
		return errPolicyChanged
	}
	return nil
}

func readManagement(root fs.FS) (Management, error) {
	// The current-user file replaces the all-users file as a whole. Never
	// combine an enrollment key from one file with the endpoint in another.
	for _, name := range []string{"currentUser/weavepath.json", "forAll/weavepath.json"} {
		f, err := root.Open(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Management{}, errPolicy
		}
		if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
			f.Close()
			return Management{}, errPolicy
		}
		data, err := io.ReadAll(io.LimitReader(f, 65537))
		f.Close()
		if err != nil || len(data) > 65536 {
			return Management{}, errPolicy
		}
		defer clear(data)
		return parseManagement(data)
	}
	return Management{}, nil
}

// encoding/json otherwise accepts duplicate, case-folded and null fields,
// which can silently weaken a managed configuration.
func exactFields(data []byte) bool {
	typ := reflect.TypeFor[enterpriseFile]()
	remaining := make(map[string]bool, typ.NumField())
	for f := range typ.Fields() {
		name := f.Tag.Get("json")
		if name == "" {
			name = f.Name
		}
		remaining[name] = true
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	for d.More() {
		k, err := d.Token()
		s, ok := k.(string)
		if err != nil || !ok || !remaining[s] {
			return false
		}
		delete(remaining, s)
		var v json.RawMessage
		if d.Decode(&v) != nil || bytes.Equal(v, []byte("null")) {
			return false
		}
	}
	return true
}

func parseManagement(data []byte) (Management, error) {
	data = bytes.TrimSpace(data)
	if len(data) < 2 || data[0] != '{' || !json.Valid(data) || !exactFields(data) {
		return Management{}, errPolicy
	}
	var p enterpriseFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&p) != nil {
		return Management{}, errPolicy
	}
	for _, value := range []string{p.ManagedByOrganizationName, p.ManagedByCaption, p.ManagedByURL, p.Tailnet} {
		if len(value) > 512 || strings.IndexFunc(value, func(r rune) bool { return !unicode.IsGraphic(r) }) >= 0 {
			return Management{}, errPolicy
		}
	}
	if p.ManagedByURL != "" {
		u, err := url.Parse(p.ManagedByURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Contains(p.ManagedByURL, "\\") || !validControl("https://"+u.Host) {
			return Management{}, errPolicy
		}
	}
	if (p.DeviceSerialNumber != "" && !managedID.MatchString(p.DeviceSerialNumber)) ||
		!validControl(p.LoginURL) || (p.Hostname != "" && !hostnameRE.MatchString(p.Hostname)) ||
		(p.AuthKey != "" && !validAuth([]byte(p.AuthKey))) || p.AutoLogin && p.AuthKey == "" ||
		(p.ExitNodeID != "" && p.ExitNodeID != "auto:any" && !managedID.MatchString(p.ExitNodeID)) ||
		(p.ExcludedPackageNames != "" && p.IncludedPackageNames != "") {
		return Management{}, errPolicy
	}
	if p.Tailnet != "" {
		for _, n := range strings.Split(strings.TrimPrefix(strings.TrimPrefix(p.Tailnet, "required:"), "recommended:"), ",") {
			if !managedID.MatchString(n) {
				return Management{}, errPolicy
			}
		}
	}
	for _, name := range p.HiddenNetworkDevices {
		if name != "current-user" && name != "other-users" && name != "tagged-devices" {
			return Management{}, errPolicy
		}
	}
	for _, id := range p.AllowedSuggestedExitNodes {
		if !managedID.MatchString(id) {
			return Management{}, errPolicy
		}
	}
	v := managementView{Active: true, Hardware: p.HardwareAttestation, Organization: p.ManagedByOrganizationName, Caption: p.ManagedByCaption, Support: p.ManagedByURL,
		Control: p.LoginURL, Tailnet: p.Tailnet, Hostname: p.Hostname, ExitNode: p.ExitNodeID, ForceEnabled: p.ForceEnabled,
		HasKey: p.AuthKey != "", AutoLogin: p.AutoLogin, NoticeMS: 86400000}
	if p.KeyExpirationNotice != "" {
		d, err := time.ParseDuration(p.KeyExpirationNotice)
		if err != nil || d < 0 || d%time.Second != 0 {
			return Management{}, errPolicy
		}
		v.NoticeMS = d.Milliseconds()
	}
	for dest, mode := range map[**bool]string{&v.Posture: p.PostureChecking, &v.DNS: p.UseTailscaleDNSSettings, &v.Routes: p.UseTailscaleSubnets, &v.Incoming: p.AllowIncomingConnections, &v.LAN: p.ExitNodeAllowLANAccess} {
		switch mode {
		case "", "user-decides":
		case "always", "never":
			*dest = new(mode == "always")
		default:
			return Management{}, errPolicy
		}
	}
	for dest, mode := range map[*bool]string{&v.HideIntro: p.OnboardingFlow, &v.HidePicker: p.ExitNodesPicker, &v.HideHosting: p.RunExitNode, &v.HideLock: p.ManageTailnetLock, &v.HideTests: p.TestMenu} {
		if mode != "" && mode != "show" && mode != "hide" {
			return Management{}, errPolicy
		}
		*dest = mode == "hide"
	}
	for dest, raw := range map[*[]string]string{&v.Include: p.IncludedPackageNames, &v.Exclude: p.ExcludedPackageNames} {
		if raw == "" {
			continue
		}
		for _, name := range strings.Split(raw, ",") {
			name = strings.TrimSpace(name)
			if len(name) > 128 || !managedBundle.MatchString(name) || slices.Contains(*dest, name) || len(*dest) >= 256 {
				return Management{}, errPolicy
			}
			*dest = append(*dest, name)
		}
	}
	// Bind app rules read by ArkTS to the values loaded by the native
	// backend, without exposing even a digest of the enrollment secret.
	public, _ := json.Marshal(v)
	sum := sha256.Sum256(public)
	v.Revision = hex.EncodeToString(sum[:])
	return Management{view: v, auth: p.AuthKey, serial: p.DeviceSerialNumber, allowed: p.AllowedSuggestedExitNodes, hidden: p.HiddenNetworkDevices}, nil
}

func (m Management) PublicJSON() string {
	if !m.view.Active {
		return "{}"
	}
	b, _ := json.Marshal(m.view)
	return string(b)
}

func (m Management) acceptsControl(value string) bool {
	if m.view.Control == "" {
		if m.view.Hardware || m.view.Posture != nil && *m.view.Posture {
			return value == "" || ipn.IsLoginServerSynonym(value)
		}
		return true
	}
	if value == "" {
		value = ipn.DefaultControlURL
	}
	return value == m.view.Control || (ipn.IsLoginServerSynonym(value) && ipn.IsLoginServerSynonym(m.view.Control))
}

func (m Management) options(o Options) Options {
	if m.view.DNS != nil {
		o.AcceptDNS = *m.view.DNS
	}
	if m.view.Routes != nil {
		o.AcceptRoutes = *m.view.Routes
	}
	return o
}

// Use the same typed preference/policy interface LocalBackend consumes on
// Android. Server selection and enrollment are handled separately before
// startup so a new policy can never redirect an existing node's credentials.
func (m Management) GetString(k pkey.Key, def string) (string, error) {
	switch k {
	case pkey.DeviceSerialNumber:
		if m.view.Posture != nil && *m.view.Posture {
			return m.serial, nil
		}
	case pkey.Hostname:
		if m.view.Hostname != "" {
			return m.view.Hostname, nil
		}
	case pkey.Tailnet:
		if m.view.Tailnet != "" {
			return m.view.Tailnet, nil
		}
	case pkey.ExitNodeID:
		if m.view.ExitNode != "" {
			return m.view.ExitNode, nil
		}
	}
	return def, nil
}

func (m Management) GetBoolean(k pkey.Key, def bool) (bool, error) {
	if k == pkey.HardwareAttestation && m.view.Active {
		return m.view.Hardware, nil
	}
	return def, nil
}

func (m Management) GetStringArray(k pkey.Key, def []string) ([]string, error) {
	if k == pkey.AllowedSuggestedExitNodes && m.allowed != nil {
		return slices.Clone(m.allowed), nil
	}
	if k == pkey.HiddenNetworkDevices && m.hidden != nil {
		return slices.Clone(m.hidden), nil
	}
	return def, nil
}

func (m Management) GetPreferenceOption(k pkey.Key, def ptype.PreferenceOption) (ptype.PreferenceOption, error) {
	var v *bool
	switch k {
	case pkey.PostureChecking:
		v = m.view.Posture
	case pkey.EnableIncomingConnections:
		v = m.view.Incoming
	case pkey.EnableTailscaleDNS:
		v = m.view.DNS
	case pkey.EnableTailscaleSubnets:
		v = m.view.Routes
	case pkey.ExitNodeAllowLANAccess:
		v = m.view.LAN
	}
	if v == nil {
		return def, nil
	}
	if *v {
		return ptype.AlwaysByPolicy, nil
	}
	return ptype.NeverByPolicy, nil
}

func (m Management) HasAnyOf(keys ...pkey.Key) (bool, error) {
	for _, k := range keys {
		if k == pkey.HardwareAttestation && m.view.Hardware {
			return true, nil
		}
		if v, _ := m.GetString(k, ""); v != "" {
			return true, nil
		}
		if v, _ := m.GetStringArray(k, nil); v != nil {
			return true, nil
		}
		if v, _ := m.GetPreferenceOption(k, ptype.ShowChoiceByPolicy); v != ptype.ShowChoiceByPolicy {
			return true, nil
		}
	}
	return false, nil
}
