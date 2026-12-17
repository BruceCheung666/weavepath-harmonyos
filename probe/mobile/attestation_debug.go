//go:build ohos && !harmony_release

package mobile

import (
	"crypto"
	"encoding/json"
	"slices"
)

// HardwareCheck uses a new disposable alias. Never accept arbitrary input,
// expose the key, enroll a device or contact any attestation server.
func HardwareCheck() string {
	k, err := createDeviceKey()
	if err != nil {
		return "create " + err.Error()
	}
	removed := false
	defer func() {
		if !removed {
			deviceKeys.remove(k.alias)
		}
	}()
	wire, err := json.Marshal(k)
	var copy platformSigner
	if err != nil || json.Unmarshal(wire, &copy) != nil || !copy.pub.Equal(k.pub) {
		return "restore"
	}
	if _, err := crypto.SignMessage(&copy, nil, []byte("WeavePath isolated HUKS self-test"), crypto.SHA256); err != nil {
		return "sign " + err.Error()
	}
	all, err := deviceKeys.aliases()
	if err != nil || !slices.Contains(all, k.alias) {
		return "listing"
	}
	if err := deviceKeys.remove(k.alias); err != nil {
		return "cleanup " + err.Error()
	}
	removed = true
	if _, err := loadDeviceKey(k.alias); err == nil {
		return "stale alias"
	}
	return "PASS HUKS"
}
