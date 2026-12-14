package wireguard

import "golang.zx2c4.com/wireguard/conn"

// ProtectSockets hands the descriptors of the UDP sockets the device is using to
// protect, and reports how many were accepted.
//
// This is what keeps the tunnel out of itself. The VpnService routes 0.0.0.0/0
// into the TUN, including the app's own packets, so the WireGuard socket must be
// exempt: on Android that is VpnService.protect(fd), and the fd has to come from
// the socket wireguard-go opened. The bind exposes it through
// conn.PeekLookAtSocketFd (conn/boundif_android.go), which is the documented
// reason that interface exists.
//
// The caller repeats this call: the device opens new sockets whenever the
// endpoint changes, so a single protect would only cover the first one.
func (s *Session) ProtectSockets(protect func(fd int32) bool) int {
	if s == nil || s.bind == nil || protect == nil {
		return 0
	}

	peek, ok := s.bind.(conn.PeekLookAtSocketFd)
	if !ok {
		return 0
	}

	protected := 0
	for _, peekFD := range []func() (int, error){peek.PeekLookAtSocketFd4, peek.PeekLookAtSocketFd6} {
		fd, found := safePeekFD(peekFD)
		if !found {
			continue
		}
		if protect(int32(fd)) {
			protected++
		}
	}
	return protected
}

// safePeekFD turns "there is no such socket yet" into a false, instead of a
// panic or an error the caller would have to interpret.
//
// conn/boundif_android.go dereferences the *net.UDPConn without a nil check, so
// asking a v4-only bind for its IPv6 fd panics inside the library. That is not a
// bug worth a crash in a phone: the socket is simply absent.
func safePeekFD(peek func() (int, error)) (fd int, found bool) {
	defer func() {
		if recover() != nil {
			fd, found = 0, false
		}
	}()

	fd, err := peek()
	if err != nil || fd < 0 {
		return 0, false
	}
	return fd, true
}
