package mobile

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/feature/taildrop"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
)

type DropState struct {
	Recent            []tailcfg.StableNodeID
	Automatic, Saving bool
	Saved             []string
	Renamed           []DownloadName `json:",omitempty"`
	SaveError         string
	Enabled           bool
	Inbox             []apitype.WaitingFile
	Unread            []string
	InboxRevision     string `json:",omitempty"`
	Error             string
	Receiving         int32
	ReceivedBytes     int64         `json:",omitempty"`
	ReceivingSize     int64         `json:",omitempty"`
	Job               *FileProgress `json:",omitempty"`
}

// Only the Harmony overlay exposes the manager's current active set. A
// delayed Notify might be for another profile, a completed file or a
// transfer that was cancelled with no final event. Never cache its paths.
type incomingSource interface {
	HarmonyIncoming() []ipn.PartialFile
}

func (s *DropState) incoming(active []ipn.PartialFile) {
	const limit = 1<<53 - 1 // exact ArkTS number
	s.Receiving, s.ReceivedBytes, s.ReceivingSize = 0, 0, 0
	var copied, expected int64
	known := true
	for _, file := range active {
		if file.Done {
			continue
		}
		s.Receiving++
		if file.Received < 0 || file.Received > limit-copied {
			known = false
			continue
		}
		copied += file.Received
		if file.DeclaredSize <= 0 || file.DeclaredSize < file.Received || file.DeclaredSize > limit-expected {
			known = false
			continue
		}
		expected += file.DeclaredSize
	}
	s.ReceivedBytes = copied
	if known {
		s.ReceivingSize = expected
	}
}

type FileProgress struct {
	Action      string
	Serial      int64
	ID          tailcfg.StableNodeID
	Name, Token string
	Size, Bytes int64
	Finished    bool
	Error       string
}

var fileToken = regexp.MustCompile("^[a-f0-9]{32}$")

func safeFilename(s string) bool {
	if !utf8.ValidString(s) || len(s) > 255 || !filepath.IsLocal(s) || filepath.Base(s) != s || s == "." ||
		strings.TrimSpace(s) != s || strings.ContainsAny(s, "/\\:*\"<>|") || strings.HasSuffix(s, ".partial") || strings.HasSuffix(s, ".deleted") {
		return false
	}
	for _, r := range s {
		if !unicode.IsGraphic(r) {
			return false
		}
	}
	return true
}

func fileRequest(req ActionRequest, s Snapshot) bool {
	if s.Files == nil {
		return false
	}
	if req.Action == "read-inbox" {
		return !req.Enabled && req.ID == "" && req.Old == "" && req.Size == 0 &&
			fileToken.MatchString(req.Token) && req.Token == s.Files.InboxRevision &&
			len(s.Files.Unread) != 0 && (req.Value == "" || slices.Contains(s.Files.Unread, req.Value))
	}
	if req.Action == "cancel-file" {
		return s.Files.Job != nil && !s.Files.Job.Finished && s.Files.Job.Token == req.Token
	}
	if s.Files.Job != nil && !s.Files.Job.Finished || !safeFilename(req.Value) || req.Size < 0 || req.Size > 1<<53-1 {
		return false
	}
	if req.Action == "send-file" {
		return s.Files.Enabled && fileToken.MatchString(req.Token) && req.ID != "" &&
			slices.ContainsFunc(s.Peers, func(p Peer) bool { return p.ID == req.ID && p.CanSend })
	}
	if req.ID != "" || req.Action == "save-file" && !fileToken.MatchString(req.Token) {
		return false
	}
	return slices.ContainsFunc(s.Files.Inbox, func(f apitype.WaitingFile) bool { return f.Name == req.Value && f.Size == req.Size })
}

// The UI and VPN run in separate processes. Only random tokens name staging
// files, and each session has its own directory. No URI or path is accepted
// from a peer or through the command interface.
type transfers struct {
	delivery    delivery
	root        string
	dir         string
	ext         *taildrop.Extension
	job         *fileJob
	inbox       []apitype.WaitingFile
	status      string
	next        time.Time
	targets     map[tailcfg.StableNodeID]bool
	nextTargets time.Time
}

type fileJob struct {
	progress FileProgress // immutable after the worker starts
	count    atomic.Int64
	cancel   context.CancelFunc
	done     chan struct{}
	result   string // only read after done is closed
}

func (j *fileJob) snapshot() *FileProgress {
	if j == nil {
		return nil
	}
	view := j.progress
	select {
	case <-j.done:
		view.Finished = true
		view.Error = j.result
	default:
	}
	view.Bytes = j.count.Load()
	return &view
}

func (f *transfers) stop() {
	if j := f.job; j != nil {
		j.cancel()
		<-j.done
		if j.progress.Action == "save-file" {
			os.Remove(filepath.Join(f.dir, "save-"+j.progress.Token))
		}
		f.job = nil
	}
}

func (f *transfers) reset() {
	f.delivery.sent(f.job.snapshot())
	f.delivery.reset()
	f.stop()
	if f.dir != "" {
		os.RemoveAll(f.dir)
	}
	f.dir, f.inbox, f.status, f.next = "", nil, "", time.Time{}
	f.targets, f.nextTargets = nil, time.Time{}
}

// TaildropTargetOffline alone is not evidence of permission: upstream
// checks availability before ownership and peer capabilities. Ask the same
// FileTargets API as Android and keep only IDs for disabled, visible rows.
// Live sends always revalidate CanSend, never this display-only cache.
func (f *transfers) markOffline(peers []Peer, files *DropState) {
	if files == nil || !files.Enabled || f.ext == nil {
		f.targets, f.nextTargets = nil, time.Time{}
		return
	}
	if !slices.ContainsFunc(peers, func(p Peer) bool { return !p.Online && !p.Expired && !p.Mullvad }) {
		return
	}
	if now := time.Now(); !now.Before(f.nextTargets) {
		f.targets = nil
		f.nextTargets = now.Add(10 * time.Second)
		if targets, err := f.ext.FileTargets(); err == nil {
			f.targets = targetIDs(targets)
		}
	}
	for i, p := range peers {
		peers[i].OfflineTarget = !p.Online && !p.Expired && !p.Mullvad && f.targets[p.ID]
	}
}

func targetIDs(targets []*apitype.FileTarget) map[tailcfg.StableNodeID]bool {
	ids := make(map[tailcfg.StableNodeID]bool, len(targets))
	for _, target := range targets {
		if target != nil && target.Node != nil && target.Node.StableID != "" && target.PeerAPIURL != "" {
			ids[target.Node.StableID] = true
		}
	}
	return ids
}

func (f *transfers) view(c *Client, st *ipnstate.Status) *DropState {
	if f.ext == nil || st.Self == nil {
		return nil
	}
	if f.dir == "" {
		dir := filepath.Join(f.root, c.session())
		if os.MkdirAll(dir, 0700) != nil {
			return &DropState{Error: "无法创建传输目录"}
		}
		f.dir = dir
	}
	// Notification-triggered reads plus a bounded fallback for dropped
	// events. No idle polling of every individual file on every UI tick.
	if c.filesChanged.Swap(false) || time.Now().After(f.next) {
		f.next = time.Now().Add(30 * time.Second)
		if inbox, err := f.ext.WaitingFiles(); err != nil {
			f.inbox, f.status = nil, "暂时无法读取收件箱"
			f.next = time.Now().Add(3 * time.Second)
		} else {
			f.inbox, f.status = inbox, ""
		}
	}
	view := &DropState{Enabled: st.Self.CapMap.Contains(tailcfg.CapabilityFileSharing), Inbox: f.inbox,
		Error: f.status, Job: f.job.snapshot()}
	if live, ok := any(f.ext).(incomingSource); ok {
		view.incoming(live.HarmonyIncoming())
	}
	f.delivery.tick(c.ctx, f.ext, view)
	return view
}

type progressReader struct {
	ctx   context.Context
	src   io.Reader
	count *atomic.Int64
}

func (r progressReader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.src.Read(buf)
	r.count.Add(int64(n))
	return n, err
}

// The local handler rechecks FileTargets and sends through PeerAPI using
// the shared Tailscale transport. The extension never dials a UI-supplied URL.
func (f *transfers) send(ctx context.Context, j *fileJob, api *local.Client, root *os.Root) string {
	p := j.progress
	base := "send-" + p.Token
	defer root.Remove(base)
	info, err := root.Lstat(base)
	if err != nil || !info.Mode().IsRegular() || info.Size() != p.Size {
		return "发送文件已变化，请重新选择"
	}
	src, err := root.Open(base)
	if err != nil {
		return "无法打开待发送文件"
	}
	defer src.Close()
	if err := api.PushFile(ctx, p.ID, p.Size, p.Name, progressReader{ctx, src, &j.count}); err != nil {
		return "对方未确认接收，请检查设备、文件名及 Taildrop 权限"
	}
	if j.count.Load() != p.Size {
		return "发送未完成，请检查文件"
	}
	return ""
}

// Leave the inbox intact even on success. Only a separate user-confirmed
// delete operation removes the original. Never expose a partial export.
func (f *transfers) save(ctx context.Context, j *fileJob, root *os.Root) string {
	p := j.progress
	src, size, err := f.ext.OpenFile(p.Name)
	if err != nil {
		return "无法读取收件箱中的文件"
	}
	defer src.Close()
	if size != p.Size {
		return "文件已变化，请重试"
	}
	base := "save-" + p.Token
	dst, err := root.OpenFile(base, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "无法创建临时文件"
	}
	n, err := io.Copy(dst, progressReader{ctx, src, &j.count})
	closeErr := dst.Close()
	if err != nil || closeErr != nil || n != size || ctx.Err() != nil {
		root.Remove(base)
		return "准备文件失败，请确认可用空间"
	}
	return ""
}

func (f *transfers) apply(c *Client, lb *ipnlocal.LocalBackend, api *local.Client, req ActionRequest) string {
	if f.ext == nil || f.dir == "" {
		return "文件传输尚未就绪"
	}
	if req.Action == "cancel-file" {
		if f.job == nil || req.Token != f.job.progress.Token {
			return "任务已变化"
		}
		f.job.cancel()
		return ""
	}
	if req.Action == "read-inbox" {
		// Check the actual inbox, not only the most recent UI snapshot.
		items, err := f.ext.WaitingFiles()
		if err != nil {
			return "无法读取收件箱，请稍后重试"
		}
		f.next = time.Time{}
		return f.delivery.markRead(items, req.Value, req.Token)
	}
	if req.Action == "delete-file" {
		list, err := f.ext.WaitingFiles()
		if err != nil || !slices.ContainsFunc(list, func(item apitype.WaitingFile) bool { return item.Name == req.Value && item.Size == req.Size }) {
			return "文件已变化，请重新选择"
		}
		if j := f.delivery.active; j != nil && j.file.Name == req.Value {
			f.delivery.stop()
		}
		if err := f.ext.DeleteFile(req.Value); err != nil {
			return "删除失败，请刷新后重试"
		}
		f.delivery.forget(req.Value)
		if f.job != nil && f.job.progress.Name == req.Value && f.job.progress.Action == "save-file" {
			f.stop()
		}
		f.next = time.Time{}
		return ""
	}
	if req.Action == "send-file" && !slices.ContainsFunc(listedPeers(lb.Status()), func(p Peer) bool { return p.ID == req.ID && p.CanSend }) {
		return "当前目标不允许接收文件"
	}
	root, err := os.OpenRoot(f.dir)
	if err != nil {
		return "无法访问传输目录"
	}
	f.stop()
	ctx, cancel := context.WithTimeout(c.ctx, time.Hour)
	j := &fileJob{progress: FileProgress{Action: req.Action, Serial: req.Serial, ID: req.ID, Name: req.Value, Size: req.Size, Token: req.Token}, cancel: cancel, done: make(chan struct{})}
	f.job = j
	go func() {
		defer close(j.done)
		defer cancel()
		defer root.Close()
		if req.Action == "send-file" {
			j.result = f.send(ctx, j, api, root)
		} else {
			j.result = f.save(ctx, j, root)
		}
		if j.result != "" && errors.Is(ctx.Err(), context.Canceled) {
			j.result = "传输已取消"
		}
		if j.result != "" && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			j.result = "传输超时"
		}
	}()
	return ""
}
