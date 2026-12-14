module github.com/Banafshex/Banafsh-sstp/warp-core

go 1.23.1

// The reference WireGuard implementation (MIT): noise handshake, IPC
// configuration language and socket bind, the parts that must match the
// protocol byte for byte.
//
// gVisor (Apache-2.0) appears through tun/netstack, which is how the host and CI
// get a real data path without a kernel TUN or root. It is only compiled into
// builds that can use it (see tunnel_netstack.go / tunnel_android.go): the
// Android AAR gets its TUN file descriptor from the VpnService instead.
require (
	golang.zx2c4.com/wireguard v0.0.0-20250521234502-f333402bd9cb
	gvisor.dev/gvisor v0.0.0-20250503011706-39ed1f5ac29c
)

require (
	github.com/google/btree v1.1.2 // indirect
	golang.org/x/crypto v0.37.0 // indirect
	golang.org/x/net v0.39.0 // indirect
	golang.org/x/sys v0.32.0 // indirect
	golang.org/x/time v0.7.0 // indirect
)
