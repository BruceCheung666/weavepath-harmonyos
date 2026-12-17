package mobile

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"tailscale.com/envknob"
	"tailscale.com/feature/buildfeatures"
	"tailscale.com/ipn"
	"tailscale.com/logtail"
	"tailscale.com/types/logid"
)

const supportDuration = 15 * time.Minute

type SupportStatus struct {
	Until    int64
	Sending  bool
	Uploaded int
	Report   string `json:",omitempty"`
	Error    string `json:",omitempty"`
}

// Use the Android backend's log collection and LocalAPI report marker.
// No raw logf format, arbitrary note, netmap, IP, hostname, path, user
// input, key or error string can be included in this data structure.
type supportEntry struct {
	Text          string `json:"text"`
	Warnings      int    `json:"warnings"`
	MagicDNS      bool   `json:"magic_dns"`
	UsingExit     bool   `json:"using_exit"`
	ProvidingExit bool   `json:"providing_exit"`
	Taildrop      bool   `json:"taildrop"`
}

func sample(s Snapshot) supportEntry {
	entry := supportEntry{Text: "WeavePath HarmonyOS connection sample", MagicDNS: s.MagicDNSEnabled,
		UsingExit: s.Exit.ID != "", ProvidingExit: s.ExitHost.Active, Taildrop: s.Files != nil && s.Files.Enabled}
	if s.Local != nil {
		entry.Warnings = len(s.Local.Health)
	}
	return entry
}

type supportResult struct {
	report string
	ok     bool
}

// Only the backend event loop owns the session. The one in-flight worker
// gets an immutable entry and a dedicated one-way result channel. Abandoning
// that channel and cancelling the context also handles late completions.
type supportSession struct {
	id           logid.PrivateID
	newTransport func() http.RoundTripper
	marker       func(context.Context, string) (string, error)
	until, next  time.Time
	status       SupportStatus
	cancel       context.CancelFunc
	result       <-chan supportResult
	requested    bool
}

func supportAllowed(control string, managed bool, lab bool) bool {
	return !managed && !lab && !envknob.NoLogsNoSupport() && buildfeatures.HasLogTail && buildfeatures.HasDebug &&
		ipn.IsLoginServerSynonym(control)
}

func (r *supportSession) stop() {
	if r.cancel != nil {
		r.cancel()
	}
	r.until, r.next = time.Time{}, time.Time{}
	r.result, r.cancel, r.requested = nil, nil, false
	r.status = SupportStatus{}
}

func (r *supportSession) change(now time.Time, command string, enabled bool) string {
	switch command {
	case "diagnostics":
		if !enabled {
			r.stop()
			return ""
		}
		if !r.until.IsZero() {
			return "本次诊断已开启"
		}
		r.until = now.Add(supportDuration)
		r.status = SupportStatus{Until: r.until.UnixMilli()}
	case "bug-report":
		if !now.Before(r.until) || r.result != nil || r.requested {
			return "请先开启诊断并等待上次上传结束"
		}
		r.requested = true
		r.status.Report = ""
	default:
		return "无效的诊断请求"
	}
	return ""
}

var reportPattern = regexp.MustCompile(`^BUG-[0-9a-f]{64}-[0-9]{14}Z-[0-9a-f]{16,32}$`)

func (r *supportSession) update(ctx context.Context, now time.Time, allowed bool, s Snapshot) *SupportStatus {
	if !allowed || ctx.Err() != nil {
		r.stop()
		return nil
	}
	if !now.Before(r.until) {
		r.stop()
		return &SupportStatus{}
	}
	select {
	case completed := <-r.result:
		r.cancel()
		r.cancel, r.result = nil, nil
		r.status.Sending = false
		if completed.ok {
			r.status.Uploaded++
			r.status.Error = ""
			if completed.report != "" {
				r.status.Report = completed.report
			}
		} else {
			r.status.Error = "本次诊断未送达。请检查网络后重试。"
		}
	default:
	}
	if r.result == nil && (r.requested || !now.Before(r.next)) {
		r.next = now.Add(time.Minute)
		r.status.Sending = true
		mark := r.requested
		r.requested = false
		result := make(chan supportResult, 1)
		work, cancel := context.WithTimeout(ctx, min(10*time.Second, r.until.Sub(now)))
		r.cancel, r.result = cancel, result
		// In particular, do not capture the original snapshot in the goroutine.
		entry, id, transport, marker := sample(s), r.id, r.newTransport, r.marker
		go func() {
			var report string
			if mark {
				var err error
				report, err = marker(work, "")
				if err != nil || !reportPattern.MatchString(report) ||
					!strings.HasPrefix(report, "BUG-"+id.Public().String()+"-") {
					result <- supportResult{}
					return
				}
				entry.Text = fmt.Sprintf("user bugreport: %s", report)
			}
			if work.Err() != nil {
				result <- supportResult{}
				return
			}
			httpc := &http.Client{Transport: transport(), CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}}
			defer httpc.CloseIdleConnections()
			// One bounded POST. No filch spool, automatic retries or background
			// logger. The host and collection are fixed by the Go client.
			config := logtail.Config{Collection: logtail.CollectionNode, PrivateID: id, HTTPC: httpc, Stderr: io.Discard}
			batch := []logtail.LogEntry[supportEntry]{{Value: entry}}
			n, err := logtail.UploadLogs(work, config, slices.Values(batch))
			result <- supportResult{ok: err == nil && n == 1 && work.Err() == nil, report: report}
		}()
	}
	status := r.status
	return &status
}
