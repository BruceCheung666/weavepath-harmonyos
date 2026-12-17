//go:build !harmony_release

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/BruceCheung666/weavepath-harmonyos/probe/tunfd"
	"github.com/tailscale/wireguard-go/tun"
)

// echoOne consumes at most one packet. The deadline bounds cancellation
// latency and leaves time to poll the test UDP socket between reads.
func echoOne(d *tunfd.Device, slab []byte, token []byte, port int, stats *string) (read, written int, err error) {
	if err = d.File().SetDeadline(time.Now().Add(40 * time.Millisecond)); err != nil {
		return
	}
	var packet [1]tun.ReadPacket
	n, err := d.Read(slab, packet[:])
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return 0, 0, nil
	}
	if err != nil || n == 0 {
		return 0, 0, err
	}
	p := packet[0]
	raw := slab[p.Offset : p.Offset+p.Size]
	if stats != nil && len(*stats) < 128 && len(raw) > 0 {
		*stats += fmt.Sprintf(" v%d/%d", raw[0]>>4, len(raw))
		if len(raw) >= 20 && raw[0]>>4 == 4 {
			*stats += fmt.Sprintf("/p%d", raw[9])
		}
		if at := bytes.Index(raw, token); at >= 0 {
			*stats += fmt.Sprintf("/echo@%d", at)
		}
	}
	response := reply(raw, token, port)
	if response == nil {
		return 1, 0, nil
	}
	written, err = d.Write([][]byte{response}, 0)
	return 1, written, err
}
