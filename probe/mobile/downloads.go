package mobile

import (
	"context"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"tailscale.com/atomicfile"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/feature/taildrop"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/tailcfg"
)

// The only public destination is HarmonyOS's picker-created Downloads folder
// for this product. Never accept a path, URI or subdirectory in a command.
const downloadBase = "/storage/Users/currentUser/Download"

var errPartialDownload = errors.New("unable to remove incomplete download")

var bundleRE = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*(?:\.[a-zA-Z][a-zA-Z0-9_]*)+$`)
var inlineRE = regexp.MustCompile(`(?i)^[a-f0-9]{32}\.(txt|url)$`)

func downloadsFor(n Network) string {
	if !bundleRE.MatchString(n.Bundle) || len(n.Bundle) > 128 {
		return ""
	}
	if n.testDownloads != "" {
		return filepath.Join(n.testDownloads, n.Bundle)
	}
	return filepath.Join(downloadBase, n.Bundle)
}

type dropPrefs struct {
	Enabled bool
	// Persist before the first public write. If we die in the middle,
	// leave the original alone and ask before creating another copy.
	Pending bool `json:",omitempty"`
	Recent  []tailcfg.StableNodeID
	// Taildrop keeps the original until explicit deletion. Track that exact
	// inbox entry to avoid exporting it on every reconnect.
	Saved  map[string]int64  `json:",omitempty"`
	Copies map[string]string `json:",omitempty"`
	Read   map[string]int64  `json:",omitempty"`
}

type DownloadName struct {
	Name string
	Copy string
}

type delivery struct {
	path    string
	id      ipn.ProfileID
	aead    cipher.AEAD
	dir     string
	prefs   dropPrefs
	lastJob int64
	active  *deliveryCopy
	issue   string
}

type deliveryCopy struct {
	file   apitype.WaitingFile
	saved  string
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

func (d *delivery) aad() []byte {
	return []byte("TNDROP\x01" + string(d.id))
}

func (d *delivery) load(lb *ipnlocal.LocalBackend) {
	id := lb.CurrentProfile().ID()
	if id == "" || d.id == id {
		return
	}
	if d.id != "" {
		d.reset()
	}
	d.id = id
	root, err := lb.ProfileMkdirAll(id)
	if err != nil || d.aead == nil {
		d.issue = "本账号不能保存文件偏好"
		return
	}
	d.path = filepath.Join(root, "drop-settings")
	d.restore()
}

func (d *delivery) restore() {
	data, err := os.ReadFile(d.path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err == nil && len(data) <= 4<<20 {
		buf, err := d.aead.Open(nil, nil, data, d.aad())
		if err == nil {
			defer clear(buf)
			var p dropPrefs
			if json.Unmarshal(buf, &p) == nil && len(p.Recent) <= 3 {
				d.prefs = p
				if p.Pending {
					d.issue = "上次保存可能中断，请在文件管理中检查下载目录。重试时会保留已有副本。"
				}
				return
			}
		}
	}
	d.issue = "文件偏好不可用，自动保存已暂停"
}

func (d *delivery) persist() bool {
	if d.path != "" && d.aead != nil {
		b, err := json.Marshal(d.prefs)
		defer clear(b)
		if err == nil && len(b)+d.aead.Overhead() <= 4<<20 {
			sealed := d.aead.Seal(nil, nil, b, d.aad())
			if atomicfile.WriteFile(d.path, sealed, 0600) == nil {
				return true
			}
		}
	}
	d.issue = "文件偏好未保存，请检查可用空间"
	return false
}

func (d *delivery) sent(j *FileProgress) {
	if j == nil || j.Action != "send-file" || !j.Finished || j.Error != "" ||
		j.Bytes != j.Size || j.ID == "" || d.lastJob == j.Serial {
		return
	}
	d.lastJob = j.Serial
	recent := []tailcfg.StableNodeID{j.ID}
	for _, old := range d.prefs.Recent {
		if old != j.ID && len(recent) < 3 {
			recent = append(recent, old)
		}
	}
	if !slices.Equal(recent, d.prefs.Recent) {
		d.prefs.Recent = recent
		d.persist()
	}
}

func (d *delivery) saved(file apitype.WaitingFile) bool {
	n, ok := d.prefs.Saved[file.Name]
	return ok && n == file.Size
}

func (d *delivery) forget(name string) {
	_, saved := d.prefs.Saved[name]
	_, read := d.prefs.Read[name]
	if saved || read {
		delete(d.prefs.Saved, name)
		delete(d.prefs.Copies, name)
		delete(d.prefs.Read, name)
		d.persist()
	}
}

// The revision guards a bulk acknowledgement against a file arriving
// between rendering the button and applying the command. The digest is
// scoped to the app, and is never included in notifications or logs.
func (d *delivery) unread(items []apitype.WaitingFile) ([]string, string) {
	names := make([]string, 0, len(items))
	h := sha256.New()
	for _, item := range items {
		if size, ok := d.prefs.Read[item.Name]; ok && size == item.Size {
			continue
		}
		names = append(names, item.Name)
		fmt.Fprintf(h, "%d:%s:%d\n", len(item.Name), item.Name, item.Size)
	}
	if len(names) == 0 {
		return names, ""
	}
	return names, hex.EncodeToString(h.Sum(nil)[:16])
}

func (d *delivery) markRead(items []apitype.WaitingFile, name, revision string) string {
	unread, current := d.unread(items)
	if current == "" || revision != current || (name != "" && !slices.Contains(unread, name)) {
		return "收件箱内容已变化，请重新确认"
	}
	old := d.prefs.Read
	next := make(map[string]int64, len(items))
	for _, item := range items {
		size, wasRead := old[item.Name]
		if name == "" || item.Name == name || (wasRead && size == item.Size) {
			next[item.Name] = item.Size
		}
	}
	d.prefs.Read = next
	if !d.persist() {
		d.prefs.Read = old
		return "未能保存已读状态，请稍后重试"
	}
	return ""
}

func (d *delivery) configure(on bool) string {
	if on {
		dir, err := openDownloadDir(d.dir)
		if err != nil {
			return "无法使用下载目录，请重新授权或逐个另存为"
		}
		dir.Close()
	}
	d.issue = ""
	if d.active == nil {
		d.prefs.Pending = false
	}
	d.stop()
	old := d.prefs.Enabled
	d.prefs.Enabled = on
	if !d.persist() {
		d.prefs.Enabled = old
		return d.issue
	}
	return ""
}

func (d *delivery) finish() {
	j := d.active
	j.cancel()
	d.active = nil
	if j.err == nil {
		d.prefs.Pending = false
		if d.prefs.Saved == nil {
			d.prefs.Saved = map[string]int64{}
		}
		d.prefs.Saved[j.file.Name] = j.file.Size
		if j.saved != "" && j.saved != j.file.Name {
			if d.prefs.Copies == nil {
				d.prefs.Copies = map[string]string{}
			}
			d.prefs.Copies[j.file.Name] = j.saved
		} else {
			delete(d.prefs.Copies, j.file.Name)
		}
		d.persist()
	} else if errors.Is(j.err, errPartialDownload) {
		d.issue = "保存中断，系统未能清理下载副本。请在文件管理中检查下载目录，原件仍在收件箱。"
	} else {
		d.prefs.Pending = false
		if d.persist() && !errors.Is(j.err, context.Canceled) {
			d.issue = "自动保存已暂停，原件仍在收件箱。请检查下载目录权限或剩余空间。"
		}
	}
}

func (d *delivery) stop() {
	if j := d.active; j != nil {
		j.cancel()
		<-j.done
		d.finish()
	}
}

func (d *delivery) reset() {
	d.stop()
	*d = delivery{aead: d.aead, dir: d.dir}
}

func (d *delivery) tick(ctx context.Context, ext *taildrop.Extension, view *DropState) {
	d.sent(view.Job)
	view.Unread, view.InboxRevision = d.unread(view.Inbox)
	if j := d.active; j != nil {
		select {
		case <-j.done:
			d.finish()
		default:
		}
	}
	view.Recent = d.prefs.Recent
	view.Automatic, view.SaveError = d.prefs.Enabled, d.issue
	for _, item := range view.Inbox {
		if d.saved(item) {
			view.Saved = append(view.Saved, item.Name)
			if name := d.prefs.Copies[item.Name]; name != "" && safeFilename(name) {
				view.Renamed = append(view.Renamed, DownloadName{Name: item.Name, Copy: name})
			}
			continue
		}
		// Inline text/URLs are treated as private messages, never as
		// launchable shortcuts on a public volume.
		if d.active != nil || !view.Automatic || d.issue != "" || !safeDownload(item) {
			continue
		}
		d.prefs.Pending = true
		if !d.persist() {
			d.prefs.Pending = false
			view.SaveError = d.issue
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, time.Hour)
		j := &deliveryCopy{file: item, done: make(chan struct{}), cancel: cancel}
		d.active = j
		dir := d.dir
		go func() {
			defer close(j.done)
			defer cancel()
			src, size, err := ext.OpenFile(item.Name)
			if err != nil {
				j.err = err
				return
			}
			defer src.Close()
			if size != item.Size {
				j.err = io.ErrUnexpectedEOF
				return
			}
			j.saved, j.err = exportDownload(ctx, dir, item, src)
		}()
	}
	view.Saving = d.active != nil
}

func safeDownload(item apitype.WaitingFile) bool {
	if item.Size < 0 || !safeFilename(item.Name) || strings.HasPrefix(item.Name, ".") || inlineRE.MatchString(item.Name) {
		return false
	}
	switch strings.ToLower(filepath.Ext(item.Name)) {
	case ".lnk", ".url", ".desktop", ".webloc":
		return false
	}
	return true
}

func openDownloadDir(dir string) (*os.Root, error) {
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return nil, os.ErrInvalid
	}
	return os.OpenRoot(dir)
}

func exportDownload(ctx context.Context, dir string, file apitype.WaitingFile, src io.Reader) (string, error) {
	if !safeDownload(file) {
		return "", os.ErrInvalid
	}
	root, err := openDownloadDir(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	ext := filepath.Ext(file.Name)
	stem := strings.TrimSuffix(file.Name, ext)
	for i := 0; i < 1000; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		name := file.Name
		if i > 0 {
			suffix := fmt.Sprintf(" (%d)%s", i, ext)
			for len(stem) > 0 && len(stem)+len(suffix) > 255 {
				_, n := utf8.DecodeLastRuneInString(stem)
				stem = stem[:len(stem)-n]
			}
			name = strings.TrimSpace(stem) + suffix
			if !safeFilename(name) {
				return "", os.ErrInvalid
			}
		}
		dst, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		original, err := dst.Stat()
		if err == nil {
			var n int64
			n, err = io.Copy(dst, &downloadReader{ctx, io.LimitReader(src, file.Size+1)})
			if err == nil && n != file.Size {
				err = io.ErrUnexpectedEOF
			}
			if err == nil {
				err = ctx.Err()
			}
			if err == nil {
				err = dst.Sync()
			}
		}
		// Some HarmonyOS Downloads providers allow create/write but deny
		// unlink. Clear incomplete contents through the original descriptor
		// before closing. Never reopen a pathname to truncate a replacement.
		if err != nil {
			_ = dst.Truncate(0)
		}
		if closeErr := dst.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			current, e := root.Lstat(name)
			if e == nil && original != nil && os.SameFile(original, current) {
				e = root.Remove(name)
			} else if !errors.Is(e, os.ErrNotExist) {
				e = errPartialDownload
			}
			if e != nil && !errors.Is(e, os.ErrNotExist) {
				err = errors.Join(err, errPartialDownload)
			}
			return "", err
		}
		return name, nil
	}
	return "", os.ErrExist
}

type downloadReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *downloadReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
