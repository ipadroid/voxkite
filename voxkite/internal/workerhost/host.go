package workerhost

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Defaults of the host.
const (
	// DefaultStartupTimeout bounds the handshake of a connection. The
	// timeout does not include the lazy load of a model.
	DefaultStartupTimeout = 10 * time.Second
	// DefaultHeartbeatInterval is the period of the heartbeat of a
	// connection.
	DefaultHeartbeatInterval = 5 * time.Second
	// DefaultHeartbeatMisses is the number of missed heartbeats after
	// which the peer is considered unhealthy. The judgement belongs to the
	// supervisor (G14-1); the host only counts the misses.
	DefaultHeartbeatMisses = 3
	// DefaultMaxPending is the number of requests that may be in flight on
	// one connection at the same time.
	DefaultMaxPending = 64
	// DefaultModelTimeout bounds the lazy load of a model.
	DefaultModelTimeout = 60 * time.Second
	// DefaultMinorVersion is the minor version of the protocol that the
	// host speaks.
	DefaultMinorVersion = 0
	// DefaultServerVersion is the version that the host reports in the
	// acknowledgement of the handshake.
	DefaultServerVersion = "voxkite-worker/0.1"
)

// Options configures a Host.
type Options struct {
	// Runtime serves the commands of the peer. It is mandatory: the host
	// never constructs a runtime of its own and never loads a model.
	Runtime speech.Runtime
	// Clock is the time source of the host. A nil clock selects the real
	// time.
	Clock clock.Clock
	// Logger receives the structured logs of the host. A nil logger selects
	// the default logger of the log package.
	Logger *slog.Logger
	// Redactor removes the private local paths from the logs of the host.
	// A nil redactor selects a redactor for the home directory of the
	// current user.
	Redactor *Redactor
	// Transport is the name of the transport that carries the connection.
	// It is reported in the acknowledgement of the handshake.
	Transport string
	// Peer describes the peer of the connection. It is reported in the
	// acknowledgement of the handshake.
	Peer string
	// Capabilities are the capabilities that the host offers. The
	// acknowledgement of the handshake carries the capabilities that the
	// peer and the host have in common.
	Capabilities []string
	// Version is the version of the worker that the host reports in the
	// acknowledgement of the handshake.
	Version string
	// MinorVersion is the minor version of the protocol that the host
	// speaks.
	MinorVersion int
	// StartupTimeout bounds the handshake of a connection.
	StartupTimeout time.Duration
	// HeartbeatInterval is the period of the heartbeat of a connection.
	HeartbeatInterval time.Duration
	// HeartbeatMisses is the number of missed heartbeats that the host
	// counts before it reports the peer as unhealthy.
	HeartbeatMisses int
	// MaxPending is the number of requests that may be in flight on one
	// connection at the same time.
	MaxPending int
	// ModelTimeout bounds the lazy load of a model.
	ModelTimeout time.Duration
	// Generation is the generation of the worker. A generation of zero
	// means that the host adopts the generation of the handshake.
	Generation uint64
	// Metrics is the registry of the process level metrics of the worker.
	// The host reads the state of the adaptive slicing state machine from
	// it when the peer asks for the runtime metrics. A nil registry means
	// that the worker holds no state machine, and the answer of the
	// command omits the field of the state.
	Metrics *observability.Registry
}

// Host serves the IPC protocol of the worker.
//
// The host is safe for concurrent use: it may serve several connections at
// the same time, and every connection owns its own sessions and its own
// pending requests.
type Host struct {
	opts     Options
	clk      clock.Clock
	log      *slog.Logger
	redactor *Redactor

	// ingressMu guards PCM retained by all session routes on this host.
	ingressMu    sync.Mutex
	ingressBytes int

	// stats counts the events of the served connections.
	stats hostStats
}

// hostStats counts the events of the served connections.
type hostStats struct {
	connections     atomic.Int64
	rejected        atomic.Int64
	pending         atomic.Int64
	sessions        atomic.Int64
	stale           atomic.Int64
	heartbeats      atomic.Int64
	heartbeatMisses atomic.Int64
	commands        atomic.Int64
	control         atomic.Int64
	heavy           atomic.Int64
	audio           atomic.Int64
	unknownAudio    atomic.Int64
	peerFailures    atomic.Int64
	protocolFails   atomic.Int64
}

// Stats is a snapshot of the counters of a host.
type Stats struct {
	// Connections is the number of connections that were served.
	Connections int64
	// RejectedConnections is the number of connections that were refused
	// because of the credentials of the peer.
	RejectedConnections int64
	// Pending is the number of requests that are in flight.
	Pending int64
	// Sessions is the number of sessions that are open.
	Sessions int64
	// StaleFrames is the number of frames that were dropped because they
	// carried the generation of an older worker.
	StaleFrames int64
	// Heartbeats is the number of heartbeats that were answered.
	Heartbeats int64
	// HeartbeatMisses is the number of heartbeats that the peer missed.
	HeartbeatMisses int64
	// Commands is the number of commands that were received.
	Commands int64
	// ControlCommands is the number of control commands that were
	// received.
	ControlCommands int64
	// HeavyCommands is the number of commands that were handed to the
	// runtime.
	HeavyCommands int64
	// AudioFrames is the number of audio frames that were routed to a
	// session.
	AudioFrames int64
	// UnknownAudioFrames is the number of audio frames that named a
	// session that does not exist.
	UnknownAudioFrames int64
	// PeerFailures is the number of connections that were refused because
	// of the credentials of the peer.
	PeerFailures int64
	// ProtocolFailures is the number of connections that were refused
	// because of the handshake.
	ProtocolFailures int64
}

// New creates a host.
//
// The runtime of the options is mandatory. The host never constructs a
// runtime and never loads a model: the caller injects the runtime that owns
// the providers and the models.
func New(opts Options) (*Host, error) {
	if opts.Runtime == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"workerhost: the host needs a runtime")
	}
	if opts.Clock == nil {
		opts.Clock = clock.New()
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Redactor == nil {
		opts.Redactor = NewRedactor("", nil)
	}
	if opts.MinorVersion < 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"workerhost: the minor version must not be negative")
	}
	if opts.StartupTimeout <= 0 {
		opts.StartupTimeout = DefaultStartupTimeout
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if opts.HeartbeatMisses <= 0 {
		opts.HeartbeatMisses = DefaultHeartbeatMisses
	}
	if opts.MaxPending <= 0 {
		opts.MaxPending = DefaultMaxPending
	}
	if opts.ModelTimeout <= 0 {
		opts.ModelTimeout = DefaultModelTimeout
	}
	capabilities := append([]string(nil), opts.Capabilities...)
	found := false
	for _, capability := range capabilities {
		if capability == protocol.AudioAdmission {
			found = true
		}
	}
	if !found {
		capabilities = append(capabilities, protocol.AudioAdmission)
	}
	opts.Capabilities = capabilities
	if opts.Version == "" {
		opts.Version = DefaultServerVersion
	}

	return &Host{
		opts:     opts,
		clk:      opts.Clock,
		log:      opts.Logger,
		redactor: opts.Redactor,
	}, nil
}

// Serve serves one connection of the peer.
//
// The credentials of the peer are checked before the handshake: a peer that
// belongs to another user is disconnected at once. The function returns when
// the connection ends: when the peer closed it, when the context was
// canceled or when the protocol failed.
//
// Every request of the peer that is still pending when the connection ends
// is terminated, and every session of the connection is closed.
func (h *Host) Serve(ctx context.Context, conn ipc.PeerConn) error {
	if conn == nil {
		return speech.NewError(speech.CodeInvalidArgument, "workerhost: the connection is missing")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	h.stats.connections.Add(1)

	if err := verifyPeer(conn); err != nil {
		h.stats.rejected.Add(1)
		h.stats.peerFailures.Add(1)
		h.log.Warn("connection refused",
			"code", speech.CodeOf(err),
			"reason", "the credentials of the peer are not acceptable")
		if closeErr := conn.Close(); closeErr != nil {
			h.log.Warn("the refused connection could not be closed",
				"code", speech.CodeOf(closeErr))
		}
		return err
	}

	r := newRouter(h, conn)
	err := r.serve(ctx)
	if err != nil {
		h.stats.protocolFails.Add(1)
	}
	return err
}

// ServeListener serves the connections of a listener.
//
// Every connection is served in its own goroutine. The function returns when
// the context is canceled or when the listener fails.
func (h *Host) ServeListener(ctx context.Context, listener ipc.Listener) error {
	if listener == nil {
		return speech.NewError(speech.CodeInvalidArgument, "workerhost: the listener is missing")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		conn, err := listener.Accept(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go func() {
			if err := h.Serve(ctx, conn); err != nil {
				h.log.Warn("the connection failed",
					"code", speech.CodeOf(err))
			}
		}()
	}
}

// Stats returns a snapshot of the counters of the host.
func (h *Host) Stats() Stats {
	return Stats{
		Connections:         h.stats.connections.Load(),
		RejectedConnections: h.stats.rejected.Load(),
		Pending:             h.stats.pending.Load(),
		Sessions:            h.stats.sessions.Load(),
		StaleFrames:         h.stats.stale.Load(),
		Heartbeats:          h.stats.heartbeats.Load(),
		HeartbeatMisses:     h.stats.heartbeatMisses.Load(),
		Commands:            h.stats.commands.Load(),
		ControlCommands:     h.stats.control.Load(),
		HeavyCommands:       h.stats.heavy.Load(),
		AudioFrames:         h.stats.audio.Load(),
		UnknownAudioFrames:  h.stats.unknownAudio.Load(),
		PeerFailures:        h.stats.peerFailures.Load(),
		ProtocolFailures:    h.stats.protocolFails.Load(),
	}
}

// Logger returns the logger of the host.
func (h *Host) Logger() *slog.Logger {
	return h.log
}

// Redactor returns the redactor of the host.
func (h *Host) Redactor() *Redactor {
	return h.redactor
}

// Capabilities returns the capabilities that the host offers.
func (h *Host) Capabilities() []string {
	return h.opts.Capabilities
}

// negotiateCapabilities returns the capabilities that the host and the peer
// have in common.
//
// The order of the capabilities of the host is kept, so the answer of the
// handshake is stable.
func negotiateCapabilities(offered, wanted []string) []string {
	// An admission-only offer extends the legacy empty offer, which accepted
	// all ordinary capabilities. An explicit ordinary list still filters them.
	ordinaryWanted := false
	for _, capability := range wanted {
		if capability != protocol.AudioAdmission {
			ordinaryWanted = true
			break
		}
	}
	common := make([]string, 0, len(offered))
	for _, capability := range offered {
		if capability == "synthetic" || (capability != protocol.AudioAdmission && !ordinaryWanted) {
			common = append(common, capability)
			continue
		}
		for _, want := range wanted {
			if capability == want {
				common = append(common, capability)
				break
			}
		}
	}
	return common
}

// negotiateMinor returns the minor version that the host and the peer
// speak.
//
// The host never speaks a minor version that the peer does not know, so the
// answer is the smaller of the two minor versions.
func negotiateMinor(offered, wanted int) int {
	if wanted < offered {
		return wanted
	}
	return offered
}
