//go:build ohos && !harmony_release

package main

import "C"

import "github.com/BruceCheung666/weavepath-harmonyos/probe/mobile"

//export HarmonyHardwareCheck
func HarmonyHardwareCheck() *C.char {
	return C.CString(mobile.HardwareCheck())
}
