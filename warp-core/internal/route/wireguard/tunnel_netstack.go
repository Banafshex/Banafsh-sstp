//go:build !android

package wireguard

import (
	"fmt"
	"net/netip"

	"golang.zx2c4.com/wireguard/tun/netstack"
)

// netstackOpener builds the host data path: a gVisor netstack that plays the
// role the kernel TUN plays on a phone.
//
// It is the reason this package can prove a tunnel end to end without a
// VpnService, a root shell or a second machine: CreateNetTUN returns a
// tun.Device for wireguard-go and a dialer that sends real TCP/UDP through it.
//
// The build tag keeps gVisor out of the Android AAR: there the app owns a real
// TUN file descriptor and supplies its own TunnelOpener.
func netstackOpener(localAddrs, dnsServers []netip.Addr, mtu int) (Tunnel, error) {
	if mtu <= 0 {
		mtu = DefaultMTU
	}
	if len(localAddrs) == 0 {
		return Tunnel{}, fmt.Errorf("wireguard: netstack needs at least one inside address")
	}

	dev, network, err := netstack.CreateNetTUN(localAddrs, dnsServers, mtu)
	if err != nil {
		return Tunnel{}, fmt.Errorf("wireguard: netstack: %w", err)
	}

	return Tunnel{
		Device: dev,
		Dial:   network.DialContext,
	}, nil
}
