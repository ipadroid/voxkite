//go:build !windows

package ipc

import (
	"context"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// NamedPipeTransportOptions configures a NamedPipeTransport.
type NamedPipeTransportOptions struct {
	// PipeName is the name of the named pipe. An empty name selects a
	// generated name.
	PipeName string
}

// NamedPipeTransport carries worker traffic over a Windows named pipe.
//
// The transport only works on Windows. On every other platform the
// constructor fails with UNSUPPORTED, so a caller can select the transport
// on every platform without a build tag of its own.
type NamedPipeTransport struct {
	pipeName string
}

// NewNamedPipeTransport always fails on a platform without named pipes.
//
// The failure is a *speech.Error with code UNSUPPORTED.
func NewNamedPipeTransport(opts NamedPipeTransportOptions) (*NamedPipeTransport, error) {
	return nil, speech.NewError(speech.CodeUnsupported,
		"named pipes are only available on Windows")
}

// PipeName returns the name of the named pipe.
func (t *NamedPipeTransport) PipeName() string {
	return t.pipeName
}

// Listen always fails on a platform without named pipes.
func (t *NamedPipeTransport) Listen(ctx context.Context) (Listener, error) {
	return nil, speech.NewError(speech.CodeUnsupported,
		"named pipes are only available on Windows")
}

// Dial always fails on a platform without named pipes.
func (t *NamedPipeTransport) Dial(ctx context.Context) (PeerConn, error) {
	return nil, speech.NewError(speech.CodeUnsupported,
		"named pipes are only available on Windows")
}
