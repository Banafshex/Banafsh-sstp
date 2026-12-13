package engine

import (
	"context"
	"errors"

	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/identity"
	"github.com/Banafshex/Banafsh-sstp/warp-core/internal/register"
)

// Registrar is the only part of device registration the engine needs. It is an
// interface so that the recovery rules (I9, I10) are unit-testable without an
// HTTP server.
type Registrar interface {
	// HasDevice reports whether a valid registration is already on disk.
	HasDevice() bool
	// Register obtains a fresh device and stores it.
	Register(ctx context.Context) error
}

// ClientRegistrar connects the engine to the real API.
type ClientRegistrar struct {
	Client   *register.Client
	Identity *identity.Identity
	Dir      string
}

// NewClientRegistrar wires a registrar over an existing client and identity.
func NewClientRegistrar(client *register.Client, id *identity.Identity, dir string) *ClientRegistrar {
	return &ClientRegistrar{Client: client, Identity: id, Dir: dir}
}

// HasDevice reports whether device.json exists.
func (r *ClientRegistrar) HasDevice() bool {
	if r == nil || r.Dir == "" {
		return false
	}
	return register.DeviceExists(r.Dir)
}

// Register performs one registration and persists the result.
func (r *ClientRegistrar) Register(ctx context.Context) error {
	if r == nil || r.Client == nil || r.Identity == nil {
		return errors.New("engine: registrar is not configured")
	}
	dev, err := r.Client.Register(ctx, r.Identity)
	if err != nil {
		return err
	}
	return register.SaveDevice(r.Dir, dev)
}
