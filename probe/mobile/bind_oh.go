//go:build ohos

package mobile

/*
#cgo LDFLAGS: -lnet_connection
#include <network/netmanager/net_connection.h>
static int bindPhysical(int fd, int id) {
 NetConn_NetHandle h = {.netId=id};
 return OH_NetConn_BindSocket(fd,&h);
}
*/
import "C"
import (
	"fmt"
	"tailscale.com/net/netns"
)

func bindNetwork(id int) {
	netns.SetAndroidBindToNetworkFunc(func(fd int) error {
		if id <= 0 {
			return fmt.Errorf("no network")
		}
		if rc := C.bindPhysical(C.int(fd), C.int(id)); rc != 0 {
			return fmt.Errorf("physical bind %d", rc)
		}
		return nil
	})
}
