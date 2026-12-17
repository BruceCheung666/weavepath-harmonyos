//go:build !harmony_release

package main

import "C"
import (
	"bytes"
	"reflect"
	"runtime"

	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/types/key"
	"tailscale.com/wgengine"
)

// Retain the actual engine and backend entry points without creating a node,
// starting network services or reading any persistent credentials.
func checkCore() string {
	for _, ctor := range []any{wgengine.NewUserspaceEngine, ipnlocal.NewLocalBackend} {
		if runtime.FuncForPC(reflect.ValueOf(ctor).Pointer()) == nil {
			return "FAIL link"
		}
	}
	a, b := key.NewNode(), key.NewNode()
	msg := []byte("WeavePath")
	box := a.SealTo(b.Public(), msg)
	plain, ok := b.OpenFrom(a.Public(), box)
	if !ok || !bytes.Equal(plain, msg) {
		return "FAIL node box"
	}
	box[len(box)-1] ^= 1
	if _, ok := b.OpenFrom(a.Public(), box); ok {
		return "FAIL tamper"
	}
	return "PASS wgengine ipnlocal node_box"
}

//export HarmonyCore
func HarmonyCore() *C.char { return C.CString(checkCore()) }
