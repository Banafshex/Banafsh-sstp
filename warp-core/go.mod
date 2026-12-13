module github.com/Banafshex/Banafsh-sstp/warp-core

go 1.23.1

// The one external dependency: the reference WireGuard implementation (MIT).
// wireguard-go is used for its noise handshake, its IPC configuration language
// and its socket bind — the parts that must match the protocol byte for byte.
// gvisor only enters the build when tun/netstack is imported (F3b-2), never in
// the Android AAR.
require golang.zx2c4.com/wireguard v0.0.0-20250521234502-f333402bd9cb

require (
	golang.org/x/crypto v0.37.0 // indirect
	golang.org/x/net v0.39.0 // indirect
	golang.org/x/sys v0.32.0 // indirect
	golang.org/x/time v0.7.0 // indirect
)
