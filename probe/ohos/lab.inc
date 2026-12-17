// Compiled exclusively for the optional, isolated USB device test.
package mobile

import (
	"crypto/rand"
	"os"
	"path/filepath"

	"tailscale.com/envknob"
)

func (c *Client) RunDeviceLab(n Network) {
	// Exercise a one-time signing key without changing any profile keys or
	// sending device information. Only continue after deleting this alias.
	if HardwareCheck() != "PASS HUKS" {
		c.mu.Lock()
		c.snap.Error, c.snap.State = "Temporary HUKS check failed", "Failed"
		c.mu.Unlock()
		c.Stop()
		close(c.done)
		return
	}
	// Never read or migrate the user's node store or use its Asset Store key.
	dir, err := os.MkdirTemp(filepath.Dir(n.Dir), "usb-lab-")
	if err != nil {
		c.stage("Failed")
		c.Stop()
		close(c.done)
		return
	}
	defer os.RemoveAll(dir)
	fixture, closeAll, err := exitFixture()
	if err != nil {
		c.stage("Failed")
		c.Stop()
		close(c.done)
		return
	}
	defer closeAll()
	n.exitTest = fixture
	envknob.Setenv("TS_DEBUG_ALWAYS_USE_DERP", "true")
	n.Dir = dir
	n.controlURL = "http://127.0.0.1:PORT_NUMBER"
	var key [32]byte
	defer clear(key[:])
	_, keyErr := rand.Read(key[:])
	n.keySource = func(bool) ([32]byte, error) {
		return key, keyErr
	}
	c.Run(n)
}
