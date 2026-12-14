package wireguard

import (
	"errors"
	"net/netip"
	"strconv"
	"strings"
)

// DefaultPeerPublicKey is Cloudflare's WARP edge key for the public endpoints.
//
// The WARP mesh answers a handshake from *any* client key pair: registration
// hands out this same key plus an account, it is not what makes the tunnel work.
// That is why a device whose registration API is blocked can still reach WARP
// with a locally generated identity and this key.
const DefaultPeerPublicKey = "bmXOC+F1FxEMF9dyiK2H5/1SUtzH0JuVo51h2wPfgyo="

const (
	// DefaultMTU is the WARP tunnel MTU. 1280 keeps every packet inside one
	// QUIC datagram once MASQUE carries the same traffic.
	DefaultMTU = 1280
	// DefaultKeepalive is what the official client sends; it keeps the edge's
	// NAT mapping warm without waking the radio every few seconds.
	DefaultKeepalive = 25
	// DefaultListenPort 0 asks the kernel for any free port: a probe must not
	// collide with a tunnel that is already up.
	DefaultListenPort = 0
)

// Params is everything one device needs to build a tunnel to any WARP endpoint.
type Params struct {
	// PrivateKey is our Curve25519 key in standard base64 (identity.json).
	PrivateKey string
	// PeerPublicKey is the WARP peer key from the registration response.
	PeerPublicKey string
	// MTU of the tunnel; 0 means DefaultMTU.
	MTU int
	// KeepaliveS is the persistent keepalive in seconds; 0 means DefaultKeepalive.
	KeepaliveS int
	// ListenPort pins the local UDP port; 0 means "any".
	ListenPort int
}

// Validate checks the two keys early. A bad key must fail here, with a message,
// rather than as a handshake that silently never returns.
func (p Params) Validate() error {
	if p.PrivateKey == "" {
		return errors.New("wireguard: private key is empty")
	}
	if p.PeerPublicKey == "" {
		return errors.New("wireguard: peer public key is empty")
	}
	if _, err := KeyHex(p.PrivateKey); err != nil {
		return err
	}
	if _, err := KeyHex(p.PeerPublicKey); err != nil {
		return err
	}
	if p.MTU != 0 && (p.MTU < 576 || p.MTU > 1500) {
		return errors.New("wireguard: mtu " + strconv.Itoa(p.MTU) + " is outside 576..1500")
	}
	if p.KeepaliveS < 0 || p.KeepaliveS > 600 {
		return errors.New("wireguard: keepalive must be between 0 and 600 seconds")
	}
	return nil
}

func (p Params) mtu() int {
	if p.MTU == 0 {
		return DefaultMTU
	}
	return p.MTU
}

func (p Params) keepalive() int {
	if p.KeepaliveS == 0 {
		return DefaultKeepalive
	}
	return p.KeepaliveS
}

// uapi builds the text configuration wireguard-go's IpcSet expects.
//
// The endpoint is the address we chose for this country — never the one from the
// registration response. That is the whole mechanism behind country selection:
// the identity stays, the endpoint moves.
func (p Params) uapi(endpoint netip.AddrPort) (string, error) {
	priv, err := KeyHex(p.PrivateKey)
	if err != nil {
		return "", err
	}
	pub, err := KeyHex(p.PeerPublicKey)
	if err != nil {
		return "", err
	}
	if !endpoint.IsValid() {
		return "", errors.New("wireguard: endpoint address is invalid")
	}

	var b strings.Builder
	b.WriteString("replace_peers=true\n")
	b.WriteString("private_key=")
	b.WriteString(priv)
	b.WriteString("\n")
	if p.ListenPort > 0 {
		b.WriteString("listen_port=")
		b.WriteString(strconv.Itoa(p.ListenPort))
		b.WriteString("\n")
	}
	// The peer block: one WARP peer, all traffic routed to it.
	b.WriteString("public_key=")
	b.WriteString(pub)
	b.WriteString("\n")
	b.WriteString("endpoint=")
	b.WriteString(endpoint.String())
	b.WriteString("\n")
	b.WriteString("persistent_keepalive_interval=")
	b.WriteString(strconv.Itoa(p.keepalive()))
	b.WriteString("\n")
	b.WriteString("allowed_ip=0.0.0.0/0\n")
	b.WriteString("allowed_ip=::/0\n")
	return b.String(), nil
}
