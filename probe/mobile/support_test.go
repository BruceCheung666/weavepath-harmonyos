//go:build !ohos && !ts_omit_logtail

package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/logtail"
	"tailscale.com/tsnet"
	"tailscale.com/types/logger"
	"tailscale.com/types/logid"
)

type testLogTransport func(*http.Request) (*http.Response, error)

func (f testLogTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func awaitReport(t *testing.T, r *supportSession, at time.Time) *SupportStatus {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		s := r.update(t.Context(), at, true, Snapshot{})
		if !s.Sending {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("support worker stalled")
	return nil
}

func TestRemoteDiagnostics(t *testing.T) {
	id, err := logid.NewPrivateID()
	if err != nil {
		t.Fatal(err)
	}
	// The actual LocalAPI generates the marker. Only our typed summary can
	// reach the loopback TLS collector. No default transport is ever used.
	l := startLab(t)
	api, closeAPI := inProcessAPI(tsnet.TestHooks.LocalBackend(l.router), l.router.Sys(), id.Public(), logger.Discard)
	defer closeAPI()
	var status atomic.Int32
	status.Store(200)
	payload := make(chan string, 8)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 8192))
		payload <- string(raw)
		w.Header().Set("Location", "https://must-not-follow.example.test/")
		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	var calls atomic.Int32
	r := supportSession{id: id, marker: api.BugReport, newTransport: func() http.RoundTripper {
		calls.Add(1)
		return testLogTransport(func(req *http.Request) (*http.Response, error) {
			if req.Method != "POST" || req.URL.Scheme != "https" || req.URL.Host != logtail.DefaultHost ||
				req.URL.Path != "/c/"+logtail.CollectionNode+"/"+id.String() || req.URL.RawQuery != "" {
				t.Error("unexpected destination or redirected upload")
				return nil, errors.New("bad endpoint")
			}
			local := req.Clone(req.Context())
			local.URL.Host, local.Host = u.Host, u.Host
			return srv.Client().Transport.RoundTrip(local)
		})
	}}
	defer r.stop()
	now := time.Now()
	snap := Snapshot{State: "Running", ExitSession: "confidential", Error: "confidential", URL: "confidential",
		IPs: []string{"100.98.76.54"}, Local: &LocalDevice{Hostname: "confidential", Health: []string{"confidential"}},
		Peers: []Peer{{Name: "confidential"}}, Exit: ExitState{ID: "confidential"}, MagicDNSEnabled: true}
	if s := r.update(t.Context(), now, true, snap); s == nil || s.Until != 0 || calls.Load() != 0 || r.change(now, "bug-report", false) == "" {
		t.Fatal("not opt-in")
	}
	if r.change(now, "diagnostics", true) != "" || r.change(now, "diagnostics", true) == "" {
		t.Fatal("enable")
	}
	s := r.update(t.Context(), now, true, snap)
	if !s.Sending || r.change(now, "bug-report", false) == "" {
		t.Fatal("overlapping uploads allowed")
	}
	s = awaitReport(t, &r, now)
	if s.Uploaded != 1 || s.Until != now.Add(supportDuration).UnixMilli() || s.Report != "" || s.Error != "" {
		t.Fatal("first upload failed")
	}
	body := <-payload
	var data []map[string]any
	if strings.Contains(body, "confidential") || strings.Contains(body, "100.98") || strings.Contains(body, id.String()) ||
		json.Unmarshal([]byte(body), &data) != nil || len(data) != 1 || len(data[0]) != 7 ||
		data[0]["warnings"] != float64(1) || data[0]["magic_dns"] != true || data[0]["using_exit"] != true {
		t.Fatal("unexpected fields in diagnostic summary")
	}
	r.update(t.Context(), now.Add(59*time.Second), true, snap)
	if calls.Load() != 1 || r.change(now.Add(59*time.Second), "bug-report", false) != "" {
		t.Fatal("excess upload or rejected marker")
	}
	s = awaitReport(t, &r, now.Add(59*time.Second))
	if s.Uploaded != 2 || !reportPattern.MatchString(s.Report) || !strings.HasPrefix(s.Report, "BUG-"+id.Public().String()+"-") {
		t.Fatal("upstream marker not acknowledged")
	}
	body = <-payload
	if !strings.Contains(body, s.Report) || strings.Contains(body, "hostinfo") || strings.Contains(body, "nodekey") {
		t.Fatal("unexpected bug report payload")
	}
	status.Store(307)
	if r.change(now.Add(time.Minute), "bug-report", false) != "" {
		t.Fatal("marker")
	}
	s = awaitReport(t, &r, now.Add(time.Minute))
	if s.Report != "" || s.Error == "" || s.Uploaded != 2 || calls.Load() != 3 {
		t.Fatal("followed redirect or showed unacknowledged report")
	}
	<-payload
	s = r.update(t.Context(), now.Add(supportDuration), true, snap)
	if !reflect.DeepEqual(*s, SupportStatus{}) || calls.Load() != 3 {
		t.Fatal("timer did not disarm")
	}
}

func TestDiagnosticScope(t *testing.T) {
	if !supportAllowed(ipn.DefaultControlURL, false, false) || supportAllowed("https://login.tailscale.com.other", false, false) ||
		supportAllowed("", false, false) || supportAllowed(ipn.DefaultControlURL, true, false) || supportAllowed(ipn.DefaultControlURL, false, true) {
		t.Fatal("unsupported server, management or test device")
	}
	state := Snapshot{State: "Running", ExitSession: "session", Accounts: Accounts{Current: "first"}}
	action := ActionRequest{Session: "session", Serial: 1, Action: "diagnostics", Enabled: true}
	if validAction(action, state) {
		t.Fatal("accepted prior to eligibility")
	}
	state.Support = &SupportStatus{}
	if !validAction(action, state) {
		t.Fatal("eligible diagnostics not available")
	}
	action.Value = "supplied note"
	if validAction(action, state) {
		t.Fatal("untrusted report content")
	}
	action.Value = ""
	state.DeviceLab = true
	if validAction(action, state) {
		t.Fatal("test package can transmit")
	}
	state.DeviceLab = false
	action.Action = "bug-report"
	action.Enabled = false
	if validAction(action, state) {
		t.Fatal("report before user opt-in")
	}
	state.Support.Until = 1
	if !validAction(action, state) {
		t.Fatal("report unavailable")
	}
}

func TestDiagnosticCancellation(t *testing.T) {
	for _, mode := range []string{"manual", "offline", "expiry", "profile"} {
		t.Run(mode, func(t *testing.T) {
			started, stopped := make(chan struct{}), make(chan struct{})
			var actions deviceActions
			r := &actions.support
			r.id, _ = logid.NewPrivateID()
			r.newTransport = func() http.RoundTripper {
				return testLogTransport(func(req *http.Request) (*http.Response, error) {
					close(started)
					<-req.Context().Done()
					close(stopped)
					return nil, req.Context().Err()
				})
			}
			now := time.Now()
			r.change(now, "diagnostics", true)
			r.update(t.Context(), now, true, Snapshot{})
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("no upload")
			}
			switch mode {
			case "manual":
				r.change(now, "diagnostics", false)
			case "offline":
				r.update(t.Context(), now, false, Snapshot{})
			case "expiry":
				r.update(t.Context(), now.Add(supportDuration), true, Snapshot{})
			case "profile":
				actions.reset()
			}
			select {
			case <-stopped:
			case <-time.After(2 * time.Second):
				t.Fatal("upload survived stop")
			}
			if s := r.update(t.Context(), now, true, Snapshot{}); !reflect.DeepEqual(*s, SupportStatus{}) {
				t.Fatal("old upload carried over")
			}
		})
	}
}

func TestDiagnosticMarkerRefused(t *testing.T) {
	id, _ := logid.NewPrivateID()
	r := supportSession{id: id, marker: func(context.Context, string) (string, error) {
		return "arbitrary backend text", nil
	}, newTransport: func() http.RoundTripper {
		t.Error("attempted to send arbitrary marker")
		return testLogTransport(func(*http.Request) (*http.Response, error) { return nil, errors.New("unexpected upload") })
	}}
	defer r.stop()
	now := time.Now()
	r.change(now, "diagnostics", true)
	r.change(now, "bug-report", false)
	if s := awaitReport(t, &r, now); s.Error == "" || s.Uploaded != 0 || s.Report != "" {
		t.Fatal("invalid marker succeeded")
	}
}
