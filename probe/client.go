package main

import "C"
import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"sync"
	"unsafe"

	"github.com/BruceCheung666/weavepath-harmonyos/probe/mobile"
)

func main() {}

// Android's InlineShare filename convention, never an integrity check.
func inlineFileID(content []byte) string {
	if len(content) == 0 || len(content) > 64<<10 {
		return ""
	}
	h := md5.New()
	if _, err := h.Write(content); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

//export InlineFileID
func InlineFileID(content *C.uchar, size C.int) *C.char {
	if content == nil || size <= 0 || size > 64<<10 {
		return C.CString("")
	}
	return C.CString(inlineFileID(unsafe.Slice((*byte)(unsafe.Pointer(content)), int(size))))
}

var clientSlot struct {
	sync.Mutex
	current *mobile.Client
}

// routeIndex returns the one-based index of the most specific applied route,
// zero if unmatched and -1 if it cannot determine the answer. The UI process
// receives the actual route list from the VPN extension via the snapshot.
func routeIndex(raw string) int {
	var query struct {
		Address string
		Routes  []string
	}
	if json.Unmarshal([]byte(raw), &query) != nil {
		return -1
	}
	ip, err := netip.ParseAddr(query.Address)
	if err != nil || ip.Zone() != "" {
		return -1
	}
	best, bits := 0, -1
	for i, cidr := range query.Routes {
		p, err := netip.ParsePrefix(cidr)
		if err != nil || p.Bits() <= 1 {
			return -1
		}
		if p.Bits() > bits && p.Contains(ip.Unmap()) {
			best, bits = i+1, p.Bits()
		}
	}
	return best
}

//export RouteIndex
func RouteIndex(raw *C.char) C.int {
	return C.int(routeIndex(C.GoString(raw)))
}

//export Managed
func Managed() *C.char {
	m, err := mobile.ReadManagement()
	if err != nil {
		return C.CString(`{"Invalid":true}`)
	}
	return C.CString(m.PublicJSON())
}

//export ClientStart
func ClientStart(raw *C.char) C.int {
	var n mobile.Network
	if json.Unmarshal([]byte(C.GoString(raw)), &n) != nil || n.NetID <= 0 {
		return -1
	}
	clientSlot.Lock()
	defer clientSlot.Unlock()
	if old := clientSlot.current; old != nil {
		select {
		case <-old.Done():
		default:
			return -2
		}
	}
	m, err := mobile.ReadManagement()
	if err != nil {
		return -3
	}
	c := mobile.NewManaged(m)
	clientSlot.current = c
	go c.Run(n)
	return 0
}
func getClient() *mobile.Client {
	clientSlot.Lock()
	defer clientSlot.Unlock()
	return clientSlot.current
}

//export ClientNetwork
func ClientNetwork(raw *C.char) C.int {
	var n mobile.Network
	c := getClient()
	if c == nil || json.Unmarshal([]byte(C.GoString(raw)), &n) != nil || c.NetworkChanged(n) != nil {
		return -1
	}
	return 0
}

//export ClientExit
func ClientExit(raw *C.char) C.int {
	var req mobile.ExitRequest
	c := getClient()
	if c == nil || json.Unmarshal([]byte(C.GoString(raw)), &req) != nil || !c.RequestExit(req) {
		return -1
	}
	return 0
}

//export SealLogin
func SealLogin(raw, secret *C.char, n C.int) *C.char {
	var m struct {
		mobile.AccountRequest
		Public string
	}
	if secret == nil || n <= 0 || n > 2048 || json.Unmarshal([]byte(C.GoString(raw)), &m) != nil {
		return C.CString("")
	}
	key := unsafe.Slice((*byte)(unsafe.Pointer(secret)), int(n))
	return C.CString(mobile.SealLogin(m.AccountRequest, m.Public, key))
}

//export OpenLogin
func OpenLogin(raw *C.char) *C.char {
	var b mobile.BrowserLogin
	if json.Unmarshal([]byte(C.GoString(raw)), &b) != nil {
		return C.CString("")
	}
	return C.CString(mobile.OpenLogin(b))
}

//export ClientAccount
func ClientAccount(raw *C.char) C.int {
	var req mobile.AccountRequest
	c := getClient()
	if c == nil || json.Unmarshal([]byte(C.GoString(raw)), &req) != nil || !c.RequestAccount(req) {
		return -1
	}
	return 0
}

//export ClientAction
func ClientAction(raw *C.char) C.int {
	var req mobile.ActionRequest
	c := getClient()
	if c == nil || json.Unmarshal([]byte(C.GoString(raw)), &req) != nil || !c.RequestAction(req) {
		return -1
	}
	return 0
}

//export ClientSnapshot
func ClientSnapshot() *C.char {
	if c := getClient(); c != nil {
		return C.CString(c.JSON())
	}
	return C.CString(`{"State":"Stopped"}`)
}

//export ClientAttach
func ClientAttach(gen, fd C.int) C.int {
	if c := getClient(); c != nil {
		if err := c.Attach(int(gen), int(fd)); err == nil {
			return 0
		} else if errors.Is(err, mobile.ErrObsolete) {
			return 1
		}
	}
	return -1
}

//export ClientDetach
func ClientDetach() {
	if c := getClient(); c != nil {
		c.Detach()
	}
}

//export ClientStop
func ClientStop() {
	if c := getClient(); c != nil {
		c.Stop()
	}
}
