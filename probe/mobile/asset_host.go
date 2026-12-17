//go:build !ohos

package mobile

import "errors"

// A host test injects an ephemeral in-memory key. No plaintext fallback.
func platformKey(bool) ([32]byte, error) {
	return [32]byte{}, errors.New("HarmonyOS Asset Store unavailable")
}
