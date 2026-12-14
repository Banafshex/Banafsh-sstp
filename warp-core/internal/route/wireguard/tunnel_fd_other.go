//go:build !android

package wireguard

import (
	"errors"

	"golang.zx2c4.com/wireguard/tun"
)

// OpenTunnelDevice exists on every platform so that package mobile builds in the
// host tests, but a TUN file descriptor only exists where a VpnService made one.
// The host data path is the netstack (tunnel_netstack.go), which owns its own
// device.
func OpenTunnelDevice(fd int) (tun.Device, error) {
	return nil, errors.New("wireguard: opening a TUN descriptor is only possible on Android")
}
