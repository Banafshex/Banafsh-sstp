//go:build !awg

package config

// AWGBuilt reports whether this binary was compiled with the AmneziaWG
// obfuscation strategy (-tags awg). It is off by default: the extra code is
// only useful on networks that punish plain WireGuard handshakes.
const AWGBuilt = false
