//go:build android

package wireguard

import (
	"errors"
	"net/netip"
)

// netstackOpener is deliberately absent from the Android build: the AAR must not
// carry gVisor, and it does not need to. There the data path is the kernel TUN
// the VpnService established, so the app passes its own TunnelOpener (fd plus a
// dialer) instead of relying on this default.
func netstackOpener(localAddrs, dnsServers []netip.Addr, mtu int) (Tunnel, error) {
	return Tunnel{}, errors.New("wireguard: the Android build has no built-in data path; supply a TunnelOpener")
}
