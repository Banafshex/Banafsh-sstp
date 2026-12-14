//go:build android

package wireguard

import (
	"errors"
	"fmt"
	"syscall"

	"golang.zx2c4.com/wireguard/tun"
)

// OpenTunnelDevice takes ownership of a TUN descriptor the app established and
// wraps it as the device's data path.
//
// It is CreateUnmonitoredTUNFromFD and not CreateTUNFromFile on purpose: the
// descriptor comes from VpnService.establish(), so the interface already exists
// with its address, routes and MTU. CreateTUNFromFile would set the MTU again
// with an ioctl an app without CAP_NET_ADMIN may not issue, and it would open a
// netlink socket for route notifications this process never reads. The
// unmonitored variant does neither, and it is what wireguard-android itself
// calls (MIT, wireguard-go tun/tun_linux.go).
//
// The descriptor belongs to Go from here: the app has to detach it from its
// ParcelFileDescriptor first, or the same fd number is closed twice and some
// later socket inherits the number.
func OpenTunnelDevice(fd int) (tun.Device, error) {
	if fd < 0 {
		return nil, errors.New("wireguard: the tunnel descriptor is not a valid fd")
	}

	dev, _, err := tun.CreateUnmonitoredTUNFromFD(fd)
	if err != nil {
		// Nobody else can close it now: it was detached before the call, and
		// leaking a tun descriptor keeps the whole interface alive.
		_ = syscall.Close(fd)
		return nil, fmt.Errorf("wireguard: attaching to the tunnel: %w", err)
	}
	return dev, nil
}
