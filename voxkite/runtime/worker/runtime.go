// This file implements the worker side of the public runtime contract.
//
// The runtime forwards the calls of the caller to a worker process over the
// framed IPC protocol of the wire contract. The worker owns the models: the
// runtime never loads a model, never unloads one and never replays audio.
//
// The audio of a session travels in the binary frames of the protocol. The
// frames carry the sequence number and the offset of the session, so the
// audio of a session has no gap. A frame of any length is admitted: the
// length of a frame is not a multiple of the window of the detection model
// (ADR 0001-P).
//
// The runtime closes a session that no longer admits audio. A RESOURCE_EXHAUSTED
// of a close means that the resources of the session are not back yet, because
// a decoding that was still running held its lease: the runtime waits for the
// lease and retries instead of treating the session as open (ADR 0001-O).
//
// This file is not a package comment; the package comment lives in doc.go.

package worker

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// The limits of the runtime.
const (
	// defaultHandshakeTimeout bounds the handshake of a worker. The model
	// load has its own deadline and is not part of it.
	defaultHandshakeTimeout = 10 * time.Second
	// workerSampleRate is the sample rate of the sessions of a worker. The
	// worker does not resample: a session runs at the rate of the detection
	// model (ADR 0001-O).
	workerSampleRate = 16000
	// transcribeChunkSamples is the number of samples that one frame of a
	// transcription carries. The chunk is a convenience, not a requirement:
	// a session accepts frames of any length.
	transcribeChunkSamples = 4096
	// feedRetryDelay is the pause between two attempts to send a frame that
	// the connection refused because its queue was full.
	feedRetryDelay = 20 * time.Millisecond
	// cancelTimeout bounds the cancel of a session.
	cancelTimeout = 5 * time.Second
	// closeSessionGrace is the time the runtime waits for the resources of a
	// session to come back before it gives up on it.
	closeSessionGrace = 5 * time.Second
	// closeSessionRetryDelay is the pause between two attempts to release
	// the resources of a session.
	closeSessionRetryDelay = 20 * time.Millisecond
)

// Connector establishes the framed connection to a worker.
//
// The connector is the seam between the runtime and the transport: the pipes
// of a worker process, a Unix domain socket and a named pipe all carry the
// same protocol. The runtime owns the connection and closes it when the
// runtime is closed.
type Connector interface {
	// Connect returns the connection to the worker. The runtime closes it.
	Connect(ctx context.Context) (io.ReadWriter, error)
}

// ConnectorFunc is a function that establishes the connection to a worker.
type ConnectorFunc func(ctx context.Context) (io.ReadWriter, error)

// Connect returns the connection to the worker.
func (f ConnectorFunc) Connect(ctx context.Context) (io.ReadWriter, error) { return f(ctx) }

// RuntimeOptions configures a Runtime.
type RuntimeOptions struct {
	audioAdmission bool
	// Connector establishes the framed connection to the worker. It is
	// required, unless Conn and Generation name a connection that is ready.
	Connector Connector
	// Conn is the framed connection to the worker. It is optional: when it
	// is set together with Generation, the runtime uses the connection as it
	// is.
	//
	// The owner of the connection already performed the handshake, so the
	// runtime sends no hello and wraps the connection no second time.
	//
	// The runtime does not close the connection: its owner does. A
	// connection that a supervisor owns dies with the worker, so the
	// runtime reports WORKER_LOST when the worker was lost.
	Conn *ipc.Conn
	// Generation is the generation of the connection. It fences the frames
	// of an older worker. It must be set together with Conn.
	Generation uint64
	// HandshakeTimeout bounds the handshake of the worker. A zero value
	// selects the default of ten seconds.
	HandshakeTimeout time.Duration
	// RequestTimeout bounds one request that carries no deadline of its
	// own. A zero value disables the watchdog.
	RequestTimeout time.Duration
	// MaxPending is the number of requests that may wait for a reply at the
	// same time. A zero value selects the default of 64.
	MaxPending int
	// EventBuffer is the capacity of the event channel of a session. A zero
	// value selects the default of 64 events.
	EventBuffer int
	// QueueFactor is the factor between the capacity of the event channel
	// of a session and the number of events that may wait in its queue. A
	// zero value selects the default of 4.
	QueueFactor int
	// MaxAudioDuration bounds the length of the audio a single
	// transcription accepts. A zero value accepts every length.
	MaxAudioDuration time.Duration
	// Clock is the time source of the runtime. A nil value selects the
	// clock of the time package.
	Clock clock.Clock
	// Logger receives the structured logs of the runtime. A nil value
	// discards them.
	Logger *slog.Logger
}

// withDefaults returns a copy of o with the zero values replaced by the
// defaults of the runtime.
func (o RuntimeOptions) withDefaults() RuntimeOptions {
	if o.HandshakeTimeout <= 0 {
		o.HandshakeTimeout = defaultHandshakeTimeout
	}
	if o.MaxPending <= 0 {
		o.MaxPending = defaultClientMaxPending
	}
	if o.EventBuffer <= 0 {
		o.EventBuffer = defaultClientEventBuffer
	}
	if o.QueueFactor <= 0 {
		o.QueueFactor = defaultClientQueueFactor
	}
	if o.Clock == nil {
		o.Clock = clock.New()
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return o
}

// validate reports whether the options are usable.
func (o RuntimeOptions) validate() error {
	if o.Conn != nil || o.Generation != 0 {
		// The connection and the generation belong together: a connection
		// without a generation would fence no frame and a generation
		// without a connection would name no worker.
		if o.Conn == nil || o.Generation == 0 {
			return speech.NewError(speech.CodeInvalidArgument,
				"worker: the runtime needs the connection and the generation of the worker together")
		}
		if o.Connector != nil {
			return speech.NewError(speech.CodeInvalidArgument,
				"worker: the runtime takes either the connection of a worker or a connector, not both")
		}
		return nil
	}
	if o.Connector == nil {
		return speech.NewError(speech.CodeInvalidArgument,
			"worker: the runtime needs a connector to the worker")
	}
	return nil
}

// Runtime is the worker implementation of speech.Runtime.
//
// The runtime forwards the calls of the caller to a worker process over the
// framed IPC protocol. The runtime is safe for concurrent use.
type Runtime struct {
	opts RuntimeOptions
	clk  clock.Clock
	log  *slog.Logger

	// mu guards the fields below.
	mu sync.Mutex
	// started records that the runtime was started.
	started bool
	// closed records that the runtime was closed.
	closed bool
	// client is the client of the connection.
	client *Client
	// conn is the framed connection to the worker.
	conn *ipc.Conn
	// ownsConn records that the runtime owns the connection and closes it
	// when it is closed. A connection that another owner hands over belongs
	// to that owner: the runtime never closes it.
	ownsConn bool
	// generation is the generation of the connection. It fences the frames
	// of an older worker.
	generation uint64
	// sessions holds the sessions that were opened and not closed yet.
	sessions map[string]*workerSession
}

// The runtime implements the public runtime contract of the SDK.
var _ speech.Runtime = (*Runtime)(nil)

// NewRuntime creates a runtime that forwards to a worker.
//
// The options are checked and the zero values are replaced by the defaults.
// Nothing is connected: use Start for that.
func NewRuntime(opts RuntimeOptions) (*Runtime, error) {
	opts = opts.withDefaults()
	if err := opts.validate(); err != nil {
		return nil, err
	}
	return &Runtime{
		opts:     opts,
		clk:      opts.Clock,
		log:      opts.Logger,
		sessions: make(map[string]*workerSession),
	}, nil
}

// Start connects to the worker and performs the handshake.
//
// It is idempotent: a second call is a no-op. A closed runtime cannot be
// started again.
//
// A runtime that was given a connection of a worker starts without a
// handshake: the owner of the connection performed it already. The runtime
// sends no hello and wraps the connection no second time.
func (r *Runtime) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return speech.NewError(speech.CodeUnavailable, "worker: the runtime is closed")
	}
	if r.started {
		r.mu.Unlock()
		return nil
	}
	connector := r.opts.Connector
	borrowed := r.opts.Conn
	generation := r.opts.Generation
	r.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}

	conn := borrowed
	ownsConn := borrowed == nil
	if ownsConn {
		rw, err := connector.Connect(ctx)
		if err != nil {
			return speech.WrapError(speech.CodeUnavailable, err,
				"worker: cannot connect to the worker")
		}
		conn = ipc.NewConn(rw, defaultControlQueue)
	}

	if ownsConn {
		r.mu.Lock()
		r.generation++
		generation = r.generation
		r.mu.Unlock()
	}
	client := newClient(conn, ClientOptions{
		MaxPending:     r.opts.MaxPending,
		RequestTimeout: r.opts.RequestTimeout,
		EventBuffer:    r.opts.EventBuffer,
		QueueFactor:    r.opts.QueueFactor,
		Clock:          r.clk,
		Logger:         r.log,
	}, generation)
	admission := r.opts.audioAdmission
	if negotiated, ok := negotiatedAdmissions.Load(conn); ok && negotiated == generation {
		admission = true
	}
	client.mu.Lock()
	client.admission = admission
	if negotiated, ok := negotiatedRewrites.Load(conn); ok && negotiated == generation && generation != 0 {
		client.rewrite = true
	}
	if negotiated, ok := negotiatedEmbeddings.Load(conn); ok && negotiated == generation && generation != 0 {
		client.embedding = true
	}
	client.mu.Unlock()

	if ownsConn {
		if err := r.handshake(ctx, client, generation); err != nil {
			r.releaseClient(client, ownsConn)
			return err
		}
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		r.releaseClient(client, ownsConn)
		return speech.NewError(speech.CodeUnavailable, "worker: the runtime is closed")
	}
	r.client = client
	r.conn = conn
	r.ownsConn = ownsConn
	r.generation = generation
	r.started = true
	r.mu.Unlock()
	return nil
}

// releaseClient ends the client of the runtime.
//
// A client of a connection that the runtime owns closes the connection with
// it. A client of a connection that another owner handed over leaves the
// connection to that owner: only the requests of the client end.
func (r *Runtime) releaseClient(client *Client, ownsConn bool) {
	if client == nil {
		return
	}
	if !ownsConn {
		detachClient(client)
		return
	}
	if err := client.Close(); err != nil {
		r.log.Warn("worker: the client could not be closed",
			"code", string(speech.CodeOf(err)))
	}
}

// handshake performs the hello and hello_ack exchange of the worker.
//
// A worker that speaks another protocol major is refused.
func (r *Runtime) handshake(ctx context.Context, client *Client, generation uint64) error {
	nonce, err := randomNonce()
	if err != nil {
		return err
	}
	env, err := protocol.NewEnvelope(protocol.CmdHello, protocol.HelloPayload{
		ProtocolMajor: protocol.Version,
		ProtocolMinor: 0,
		Nonce:         nonce,
		Transport:     "stdio",
		Capabilities:  []string{protocol.AudioAdmission, protocol.CmdTextRewrite, protocol.EmbeddingV1},
	})
	if err != nil {
		return err
	}
	env.RequestID = client.NextRequestID()
	env.Generation = generation

	ctx, cancel := context.WithTimeout(ctx, r.opts.HandshakeTimeout)
	defer cancel()

	reply, err := client.Call(ctx, env)
	if err != nil {
		return err
	}
	if reply.Type != protocol.CmdHelloAck {
		return speech.NewError(speech.CodeInternal,
			"worker: the worker answered the hello with %q", reply.Type)
	}
	var payload protocol.HelloAckPayload
	if err := reply.DecodePayload(&payload); err != nil {
		return speech.WrapError(speech.CodeInvalidArgument, err,
			"worker: the hello_ack of the worker is malformed")
	}
	if payload.ProtocolMajor != protocol.Version {
		return speech.NewError(speech.CodeUnsupported,
			"worker: the worker speaks the protocol major %d, want %d",
			payload.ProtocolMajor, protocol.Version)
	}
	client.mu.Lock()
	for _, cap := range payload.Capabilities {
		if cap == protocol.AudioAdmission {
			client.admission = true
		}
		if cap == protocol.CmdTextRewrite && generation != 0 {
			client.rewrite = true
		}
		if cap == protocol.EmbeddingV1 && generation != 0 {
			client.embedding = true
		}
	}
	client.mu.Unlock()
	return nil
}

// Transcribe transcribes a complete WAV stream.
//
// The stream is parsed incrementally: the header is read once and the audio
// is handed to a session of the worker frame by frame. The whole file is
// never buffered.
//
// The worker does not resample: the stream must run at the rate of the
// sessions of the worker.
func (r *Runtime) Transcribe(ctx context.Context, req speech.TranscribeRequest) (speech.Transcript, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.checkUsable(); err != nil {
		return speech.Transcript{}, err
	}
	if req.Audio == nil {
		return speech.Transcript{}, speech.NewError(speech.CodeInvalidArgument,
			"worker: the transcription needs an audio stream")
	}
	if err := speech.ValidatePurposeMode(req.Purpose, req.Mode); err != nil {
		return speech.Transcript{}, err
	}
	if err := validateTranscribeWords(req); err != nil {
		return speech.Transcript{}, err
	}

	reader, err := audio.NewWAVReader(req.Audio, r.opts.MaxAudioDuration)
	if err != nil {
		return speech.Transcript{}, err
	}
	info := reader.Info()
	if info.SampleRate != workerSampleRate {
		return speech.Transcript{}, speech.NewError(speech.CodeInvalidArgument,
			"worker: the worker transcribes at %d Hz, the stream runs at %d Hz",
			workerSampleRate, info.SampleRate)
	}
	format := speech.AudioFormat{
		Encoding:   speech.EncodingPCM16,
		SampleRate: info.SampleRate,
		Channels:   1,
	}

	sess, err := r.createSession(ctx, protocol.CmdTranscribeBegin, protocol.SessionCreatePayload{
		Model:          req.Model,
		Language:       req.Language,
		Mode:           req.Mode,
		Purpose:        req.Purpose,
		Audio:          &format,
		WordTimestamps: req.WordTimestamps,
	}, format)
	if err != nil {
		return speech.Transcript{}, err
	}

	if err := r.feedStream(ctx, sess, reader, format); err != nil {
		// The session is released even when the stream failed: the
		// failure of the release is logged, the failure of the stream is
		// the one the caller sees.
		if cancelErr := sess.Cancel(); cancelErr != nil {
			r.log.Warn("worker: the session could not be cancelled",
				"code", string(speech.CodeOf(cancelErr)))
		}
		if closeErr := sess.Close(); closeErr != nil {
			r.log.Warn("worker: the session could not be released",
				"code", string(speech.CodeOf(closeErr)))
		}
		return speech.Transcript{}, err
	}
	transcript, err := sess.Finish(ctx)
	closeErr := sess.Close()
	if err != nil {
		return speech.Transcript{}, err
	}
	if closeErr != nil {
		return transcript, closeErr
	}
	return transcript, nil
}

// validateTranscribeWords rejects a word timeline request the worker cannot
// serve. The word timeline is an offline raw English feature of the model
// with measured token timestamps.
func validateTranscribeWords(req speech.TranscribeRequest) error {
	if !req.WordTimestamps {
		return nil
	}
	mode := req.Mode
	if mode == "" {
		mode = speech.ModeRaw
	}
	purpose := req.Purpose
	if purpose == "" {
		purpose = speech.PurposeGeneral
	}
	if mode != speech.ModeRaw || purpose != speech.PurposeGeneral {
		return speech.NewError(speech.CodeUnsupported,
			"worker: word timestamps require mode=raw and purpose=general")
	}
	if req.Model != speech.WordTimestampModel {
		return speech.NewError(speech.CodeUnsupported,
			"worker: the model does not support word timestamps")
	}
	if req.Language != "" && req.Language != "auto" && req.Language != "en" {
		return speech.NewError(speech.CodeUnsupported,
			"worker: word timestamps do not support language %q", req.Language)
	}
	return nil
}

// NewSession opens a streaming session on the worker.
//
// The session runs at the format of the configuration. An empty format
// selects the canonical format of the SDK: 16 kHz mono PCM16, which is the
// only format a worker accepts.
func (r *Runtime) NewSession(ctx context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.checkUsable(); err != nil {
		return nil, err
	}
	if err := speech.ValidatePurposeMode(cfg.Purpose, cfg.Mode); err != nil {
		return nil, err
	}
	if cfg.WordTimestamps {
		return nil, speech.NewError(speech.CodeUnsupported,
			"worker: word timestamps are only supported for file transcription")
	}
	if cfg.Streaming == speech.StreamingTrue {
		return nil, speech.NewError(speech.CodeUnsupported,
			"worker: incremental decoding is not supported")
	}
	format := cfg.Format
	if format == (speech.AudioFormat{}) {
		format = speech.FormatPCM16Mono16k
	}
	if err := format.Validate(); err != nil {
		return nil, err
	}
	if err := validateWorkerFormat(format); err != nil {
		return nil, err
	}
	sess, err := r.createSession(ctx, protocol.CmdSessionCreate, protocol.SessionCreatePayload{
		Model:        cfg.Model,
		Language:     cfg.Language,
		Mode:         cfg.Mode,
		Purpose:      cfg.Purpose,
		Audio:        &format,
		Segmentation: cfg.Segmentation,
		Preview:      cfg.Preview,
	}, format)
	if err != nil {
		// The session is nil here. The interface must be nil as well: a
		// session that holds a nil pointer is not nil itself, and the
		// caller would dereference it.
		return nil, err
	}
	return sess, nil
}

// Synthesize converts text to speech.
//
// A worker without a synthesis provider answers UNSUPPORTED: it never pretends
// that it can speak.
func (r *Runtime) Synthesize(ctx context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.checkUsable(); err != nil {
		return nil, err
	}
	return nil, speech.NewError(speech.CodeUnsupported,
		"worker: the worker has no speech synthesis provider")
}

// Capabilities reports what the worker can do.
//
// The mode of the report is "worker": the caller talks to a worker, even
// though the worker itself runs an embedded runtime.
func (r *Runtime) Capabilities(ctx context.Context) (speech.Capabilities, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.checkUsable(); err != nil {
		return speech.Capabilities{}, err
	}
	env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		return speech.Capabilities{}, err
	}
	reply, err := r.call(ctx, env)
	if err != nil {
		return speech.Capabilities{}, err
	}
	var payload protocol.ResponsePayload
	if err := reply.DecodePayload(&payload); err != nil {
		return speech.Capabilities{}, speech.WrapError(speech.CodeInvalidArgument, err,
			"worker: the capability report of the worker is malformed")
	}
	var caps speech.Capabilities
	if len(payload.Result) > 0 {
		if err := json.Unmarshal(payload.Result, &caps); err != nil {
			return speech.Capabilities{}, speech.WrapError(speech.CodeInvalidArgument, err,
				"worker: the capability report of the worker is malformed")
		}
	}
	// Current Worker session.create cannot carry the true streaming selector.
	caps.Models = slices.DeleteFunc(caps.Models, func(model speech.ModelCapabilities) bool {
		return model.Streaming == speech.StreamingTrue
	})
	caps.Mode = "worker"
	return caps, nil
}

// LoadModel asks the worker to load a model from its own catalog.
func (r *Runtime) LoadModel(ctx context.Context, modelID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if modelID == "" {
		return speech.NewError(speech.CodeInvalidArgument, "worker: the load names no model")
	}
	env, err := protocol.NewEnvelope(protocol.CmdModelLoad, protocol.ModelRef{Model: modelID})
	if err != nil {
		return err
	}
	reply, err := r.call(ctx, env)
	if err != nil {
		return err
	}
	var response protocol.ResponsePayload
	if err := reply.DecodePayload(&response); err != nil {
		return err
	}
	var status protocol.ModelStatusPayload
	if err := json.Unmarshal(response.Result, &status); err != nil || status.Model != modelID || status.State != "READY" {
		return speech.NewError(speech.CodeModelNotReady, "worker: the load did not report the requested model ready")
	}
	return nil
}

// UnloadModel asks the worker to unload a model.
//
// The command belongs to the control channel of the worker. The worker does
// not manage the models of the caller: the command answers UNSUPPORTED until
// the worker implements the optional model interfaces (ADR 0001-S). The
// runtime never pretends that a model was unloaded.
func (r *Runtime) UnloadModel(ctx context.Context, modelID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.checkUsable(); err != nil {
		return err
	}
	if modelID == "" {
		return speech.NewError(speech.CodeInvalidArgument,
			"worker: the unload names no model")
	}
	env, err := protocol.NewEnvelope(protocol.CmdModelUnload, protocol.ModelRef{Model: modelID})
	if err != nil {
		return err
	}
	_, err = r.call(ctx, env)
	return err
}

// ModelStatus asks the worker for the residency of a model.
//
// The worker does not manage the models of the caller: the command answers
// UNSUPPORTED until the worker implements the optional model interfaces
// (ADR 0001-S).
func (r *Runtime) ModelStatus(ctx context.Context, modelID string) (protocol.ModelStatusPayload, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.checkUsable(); err != nil {
		return protocol.ModelStatusPayload{}, err
	}
	if modelID == "" {
		return protocol.ModelStatusPayload{}, speech.NewError(speech.CodeInvalidArgument,
			"worker: the status names no model")
	}
	env, err := protocol.NewEnvelope(protocol.CmdModelStatus, protocol.ModelRef{Model: modelID})
	if err != nil {
		return protocol.ModelStatusPayload{}, err
	}
	reply, err := r.call(ctx, env)
	if err != nil {
		return protocol.ModelStatusPayload{}, err
	}
	var payload protocol.ResponsePayload
	if err := reply.DecodePayload(&payload); err != nil {
		return protocol.ModelStatusPayload{}, speech.WrapError(speech.CodeInvalidArgument, err,
			"worker: the model status of the worker is malformed")
	}
	var status protocol.ModelStatusPayload
	if len(payload.Result) > 0 {
		if err := json.Unmarshal(payload.Result, &status); err != nil {
			return protocol.ModelStatusPayload{}, speech.WrapError(speech.CodeInvalidArgument, err,
				"worker: the model status of the worker is malformed")
		}
	}
	return status, nil
}

// Close stops the runtime.
//
// It ends the requests that wait for a reply, releases the sessions and
// closes the connection. It is idempotent and a closed runtime must not be
// reused.
//
// A runtime that borrows the connection of a worker leaves the connection to
// its owner: the owner closes it, so the runtime closes no connection that it
// does not own.
func (r *Runtime) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	client := r.client
	conn := r.conn
	ownsConn := r.ownsConn
	sessions := make([]*workerSession, 0, len(r.sessions))
	for _, s := range r.sessions {
		sessions = append(sessions, s)
	}
	r.sessions = make(map[string]*workerSession)
	r.client = nil
	r.conn = nil
	r.started = false
	r.mu.Unlock()

	var problems []error
	for _, s := range sessions {
		if err := s.Close(); err != nil {
			problems = append(problems, err)
		}
	}
	if client != nil {
		if ownsConn {
			if err := client.Close(); err != nil {
				problems = append(problems, err)
			}
		} else {
			// The connection belongs to its owner: the requests of the
			// client end, the connection stays open.
			detachClient(client)
		}
	}
	if conn != nil && ownsConn {
		if err := conn.Close(); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

// detachClient ends the requests of a client whose connection belongs to
// another owner.
//
// The client of a borrowed connection must not close the connection: the
// owner of the connection closes it. The helper ends the requests that wait
// for a reply and the streams of the sessions. The reader of the connection
// ends when the owner closes the connection.
//
// The helper lives in this file because the client is out of the scope of
// this task.
func detachClient(c *Client) {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.cancel()
	cause := speech.NewError(speech.CodeCanceled,
		"worker: the runtime was closed before the request was answered")
	c.failAll(cause)
	c.finishSinks(cause)
}

// createSession opens a session on the worker.
//
// The command is answered with the created event of the session, so the id of
// the session and its properties come with the answer.
func (r *Runtime) createSession(ctx context.Context, typ string, payload protocol.SessionCreatePayload, format speech.AudioFormat) (*workerSession, error) {
	env, err := protocol.NewEnvelope(typ, payload)
	if err != nil {
		return nil, err
	}
	reply, err := r.call(ctx, env)
	if err != nil {
		return nil, err
	}
	if reply.Type != string(speech.EventSessionCreated) {
		return nil, speech.NewError(speech.CodeInternal,
			"worker: the worker answered the %q with %q", typ, reply.Type)
	}
	var created speech.SessionCreatedPayload
	if err := reply.DecodePayload(&created); err != nil {
		return nil, speech.WrapError(speech.CodeInvalidArgument, err,
			"worker: the created event of the worker is malformed")
	}
	if reply.SessionID == "" {
		return nil, speech.NewError(speech.CodeInternal,
			"worker: the worker created a session without an id")
	}
	uuid, ok := parseSessionUUID(reply.SessionID)
	if !ok {
		return nil, speech.NewError(speech.CodeInternal,
			"worker: the worker created a session with an illegal id")
	}

	sess := &workerSession{
		rt:       r,
		client:   r.currentClient(),
		id:       reply.SessionID,
		uuid:     uuid,
		format:   format,
		state:    speech.StateActive,
		seq:      1,
		done:     make(chan struct{}),
		feedGate: make(chan struct{}, 1),
		abort:    make(chan struct{}),
	}
	sess.sub = sess.client.Subscribe(reply.SessionID)

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		sess.sub.Close()
		return nil, speech.NewError(speech.CodeUnavailable, "worker: the runtime is closed")
	}
	r.sessions[reply.SessionID] = sess
	r.mu.Unlock()
	return sess, nil
}

// call sends a command to the worker and waits for its reply.
//
// The command carries the generation of the connection, so the frames of an
// older worker never mix into this connection.
func (r *Runtime) call(ctx context.Context, env protocol.Envelope) (protocol.Envelope, error) {
	client, generation, err := r.ready()
	if err != nil {
		return protocol.Envelope{}, err
	}
	env.RequestID = client.NextRequestID()
	env.Generation = generation
	return client.Call(ctx, env)
}

// feedStream hands the samples of a WAV stream to a session.
//
// The audio is read in bounded chunks: the reader never materializes a whole
// file. A chunk that the connection refused because its queue was full is
// sent again: the frame was not admitted, so the audio has no gap.
func (r *Runtime) feedStream(ctx context.Context, sess *workerSession, reader *audio.WAVReader, format speech.AudioFormat) error {
	samples := make([]float32, transcribeChunkSamples)
	raw := make([]byte, 0, transcribeChunkSamples*2)
	var startSample int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := reader.ReadMono(samples)
		if n > 0 {
			pcm, convErr := audio.Float32ToPCM16(samples[:n], raw[:0])
			if convErr != nil {
				return convErr
			}
			if feedErr := r.feedChunk(ctx, sess, format, pcm, startSample); feedErr != nil {
				return feedErr
			}
			startSample += int64(n)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// feedChunk hands one chunk of audio to a session.
//
// A chunk that the connection refused because its queue was full is sent
// again after a short pause.
func (r *Runtime) feedChunk(ctx context.Context, sess *workerSession, format speech.AudioFormat, pcm []byte, startSample int64) error {
	for {
		err := sess.Feed(ctx, speech.AudioFrame{
			Format:      format,
			Data:        pcm,
			StartSample: startSample,
		})
		if err == nil {
			return nil
		}
		var typed *speech.Error
		if speech.CodeOf(err) != speech.CodeBackpressure || !errors.As(err, &typed) || !typed.Retryable {
			return err
		}
		if waitErr := r.clk.Sleep(ctx, feedRetryDelay); waitErr != nil {
			return waitErr
		}
	}
}

// removeSession forgets a session that was released.
func (r *Runtime) removeSession(id string) {
	r.mu.Lock()
	delete(r.sessions, id)
	r.mu.Unlock()
}

// currentClient returns the client of the connection.
func (r *Runtime) currentClient() *Client {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.client
}

// ready returns the client of the connection and its generation.
func (r *Runtime) ready() (*Client, uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, 0, speech.NewError(speech.CodeUnavailable, "worker: the runtime is closed")
	}
	if !r.started || r.client == nil {
		return nil, 0, speech.NewError(speech.CodeUnavailable, "worker: the runtime is not started")
	}
	return r.client, r.generation, nil
}

// currentGeneration returns the generation of the connection of the runtime.
//
// The generation is guarded by the lock of the runtime: a reader that reads
// the field without the lock races with the handover of a new worker.
func (r *Runtime) currentGeneration() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.generation
}

// checkUsable reports whether the runtime accepts requests.
func (r *Runtime) checkUsable() error {
	_, _, err := r.ready()
	return err
}

// validateWorkerFormat reports whether a worker accepts the format.
//
// The audio of the wire format is PCM16 little endian in one channel, and a
// worker does not resample: the session runs at the rate of the detection
// model (ADR 0001-O).
func validateWorkerFormat(format speech.AudioFormat) error {
	if format.Encoding != speech.EncodingPCM16 {
		return speech.NewError(speech.CodeInvalidArgument,
			"worker: the audio of a session must be PCM16 little endian")
	}
	if format.Channels != 1 {
		return speech.NewError(speech.CodeInvalidArgument,
			"worker: the audio of a session must have one channel")
	}
	if format.SampleRate != workerSampleRate {
		return speech.NewError(speech.CodeInvalidArgument,
			"worker: the audio of a session must run at %d Hz", workerSampleRate)
	}
	return nil
}

// parseSessionUUID parses the canonical text form of a session id.
//
// The form is the 8-4-4-4-12 hexadecimal form that the wire contract
// freezes. Upper and lower case hex digits are accepted.
func parseSessionUUID(s string) ([16]byte, bool) {
	var id [16]byte
	if len(s) != 36 {
		return id, false
	}
	if s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return id, false
	}
	clean := s[0:8] + s[9:13] + s[14:18] + s[19:23] + s[24:36]
	raw, err := hex.DecodeString(clean)
	if err != nil {
		return id, false
	}
	copy(id[:], raw)
	return id, true
}

// The session implements the public session contract of the SDK.
var _ speech.Session = (*workerSession)(nil)

// workerSession is the client side of one session of a worker.
type workerSession struct {
	rt     *Runtime
	client *Client
	id     string
	uuid   [16]byte
	format speech.AudioFormat
	sub    *Subscription

	feedGate    chan struct{}
	abort       chan struct{}
	abortOnce   sync.Once
	releaseOnce sync.Once
	releaseErr  error
	// mu guards the fields below.
	mu sync.Mutex
	// state is the state of the session.
	state speech.SessionState
	// seq is the sequence number of the next audio frame. It starts at 1.
	seq uint64
	// startSample is the offset of the first sample of the next audio
	// frame.
	startSample uint64
	// finishing records that the finish command was sent.
	finishing bool
	// finished records that the outcome of the session is known.
	finished bool
	// transcript is the transcript of the finished session.
	transcript speech.Transcript
	// err holds the error that ended the session.
	err error
	// done is closed when the outcome of the session is known.
	done chan struct{}
	// closed records that the session was released.
	closed    bool
	sealed    bool
	canceling bool
	uncertain bool
}

// Feed admits a frame.
//
// A successful return means that the frame was admitted and copied: the
// caller may reuse the buffer. ErrAudioAdmissionUnknown indicates that the
// worker may have consumed the frame and the session cannot be replayed.
//
// A frame of any length is admitted. The length of a frame is not a multiple
// of the window of the detection model (ADR 0001-P).
func (s *workerSession) Feed(ctx context.Context, frame speech.AudioFrame) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return contextError(ctx.Err())
	}
	if err := frame.Format.Validate(); err != nil {
		return err
	}
	if frame.Format != s.format {
		return speech.NewError(speech.CodeInvalidArgument,
			"worker: the frame format %v does not match the session format %v", frame.Format, s.format)
	}
	if bytesPerFrame := s.format.BytesPerFrame(); len(frame.Data)%bytesPerFrame != 0 {
		return speech.NewError(speech.CodeInvalidArgument,
			"worker: the frame holds %d bytes, which is not a whole number of frames", len(frame.Data))
	}

	select {
	case s.feedGate <- struct{}{}:
	case <-ctx.Done():
		return contextError(ctx.Err())
	case <-s.abort:
		return speech.NewError(speech.CodeCanceled, "worker: session closed")
	}
	defer func() { <-s.feedGate }()
	if err := ctx.Err(); err != nil {
		return contextError(err)
	}
	s.mu.Lock()
	if s.closed || s.sealed || s.state.Terminal() || s.finishing {
		s.mu.Unlock()
		return speech.NewError(speech.CodeCanceled, "worker: session no longer admits audio")
	}
	if len(frame.Data) == 0 {
		s.mu.Unlock()
		return nil
	}
	audioFrame := ipc.AudioFrame{SessionID: s.uuid, Seq: s.seq, StartSample: s.startSample, PCM: frame.Data}
	s.mu.Unlock()
	s.client.mu.Lock()
	admission := s.client.admission
	var pending *pendingAdmission
	if admission {
		pending = &pendingAdmission{seq: audioFrame.Seq, start: audioFrame.StartSample, end: audioFrame.StartSample + uint64(len(frame.Data)/2), reply: make(chan admissionResult, 2)}
		s.client.admissions[s.id] = pending
	}
	s.client.mu.Unlock()
	if admission {
		defer func() {
			s.client.mu.Lock()
			if s.client.admissions[s.id] == pending {
				delete(s.client.admissions, s.id)
			}
			s.client.mu.Unlock()
		}()
	}
	if err := s.client.SendAudio(audioFrame); err != nil {
		return err
	}
	if admission {
		for {
			var received admissionResult
			interrupted := false
			select {
			case received = <-pending.reply:
			case <-ctx.Done():
				interrupted = true
			case <-s.abort:
				interrupted = true
			case <-s.client.Done():
				interrupted = true
			}
			if interrupted {
				s.client.mu.Lock()
				select {
				case received = <-pending.reply:
					interrupted = false
				default:
					delete(s.client.admissions, s.id)
				}
				s.client.mu.Unlock()
			}
			if !interrupted {
				if received.terminal {
					err := &speech.Error{Code: speech.CodeWorkerLost, Message: "worker: audio admission outcome unknown", Cause: speech.ErrAudioAdmissionUnknown}
					s.mu.Lock()
					s.sealed = true
					s.mu.Unlock()
					s.recordTerminal(received.envelope)
					s.abortOnce.Do(func() { close(s.abort) })
					return err
				}
				result := received.payload
				if result.Error != nil {
					if result.AcceptedSamples != audioFrame.StartSample {
						continue
					}
					return &speech.Error{Code: result.Error.Code, Message: result.Error.Message, Retryable: result.Error.Retryable}
				}
				if result.AcceptedSamples != audioFrame.StartSample+uint64(len(frame.Data)/2) {
					continue
				}
				s.mu.Lock()
				s.seq++
				s.startSample = result.AcceptedSamples
				s.mu.Unlock()
				return nil
			}
			err := &speech.Error{Code: speech.CodeWorkerLost, Message: "worker: audio admission outcome unknown", Retryable: false, Cause: speech.ErrAudioAdmissionUnknown}
			s.mu.Lock()
			s.sealed = true
			canceling := s.canceling
			s.uncertain = !canceling
			s.mu.Unlock()
			if !canceling {
				s.setOutcome(speech.Transcript{}, err)
			}
			s.abortOnce.Do(func() { close(s.abort) })
			go func() { _ = s.Close() }()
			return err
		}
	}
	s.mu.Lock()
	s.seq++
	s.startSample += uint64(len(frame.Data) / 2)
	s.mu.Unlock()
	return nil
}

// Events returns the channel of the session events.
//
// The channel is closed after the terminal event. The consumer must keep
// reading it.
func (s *workerSession) Events() <-chan speech.Event { return s.sub.Events() }

// Finish stops the admission, flushes the session and waits for its drain.
//
// It returns the final transcript of the session. Calling it again returns
// the same result. A context that expires stops the wait; it does not cancel
// the session.
func (s *workerSession) Finish(ctx context.Context) (speech.Transcript, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.finished {
		transcript, err := s.transcript, s.err
		s.mu.Unlock()
		return transcript, err
	}
	start := !s.finishing
	s.finishing = true
	s.mu.Unlock()

	if start {
		go s.runFinish()
	}

	select {
	case <-s.done:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.transcript, s.err
	case <-ctx.Done():
		return speech.Transcript{}, contextError(ctx.Err())
	}
}

// Cancel discards the uncommitted audio and the pending results.
//
// It is idempotent: a session that already reached a terminal state is left
// alone.
func (s *workerSession) Cancel() error {
	s.mu.Lock()
	if s.closed || s.state.Terminal() {
		s.mu.Unlock()
		return nil
	}
	s.canceling = true
	s.sealed = true
	s.mu.Unlock()
	s.abortOnce.Do(func() { close(s.abort) })

	err := s.releaseOnceBounded()
	if err != nil {
		s.setOutcome(speech.Transcript{}, err)
		return err
	}
	s.setOutcome(speech.Transcript{}, speech.NewError(speech.CodeCanceled,
		"worker: the session %q was canceled", s.id))
	return nil
}

// Close cancels an unfinished session and releases its resources.
//
// It is idempotent.
//
// A RESOURCE_EXHAUSTED of the close means that the resources of the session
// are not back yet, because a decoding that was still running held its
// lease. The session is closed in that case as well: the runtime waits for
// the lease and retries instead of treating the session as open (ADR
// 0001-O).
func (s *workerSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.abortOnce.Do(func() { close(s.abort) })
	finished := s.finished
	uncertain := s.uncertain
	s.mu.Unlock()

	var err error
	if !finished || uncertain {
		err = s.releaseOnceBounded()
		// The session is closed, even when the worker answered with
		// RESOURCE_EXHAUSTED: the resources of the session are not back
		// yet, the session itself is over (ADR 0001-O).
		s.setOutcome(speech.Transcript{}, speech.NewError(speech.CodeCanceled,
			"worker: the session %q was closed", s.id))
	}
	s.sub.Close()
	s.rt.removeSession(s.id)
	return err
}

func (s *workerSession) releaseOnceBounded() error {
	s.releaseOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), cancelTimeout)
		defer cancel()
		s.releaseErr = s.releaseSession(ctx)
	})
	return s.releaseErr
}

// releaseSession asks the worker to drop the work of the session.
//
// A RESOURCE_EXHAUSTED means that the resources of the session are not back
// yet: the runtime waits for them and retries (ADR 0001-O).
func (s *workerSession) releaseSession(ctx context.Context) error {
	deadline := time.Now().Add(closeSessionGrace)
	for {
		err := s.client.CancelSession(ctx, s.id)
		if speech.CodeOf(err) != speech.CodeResourceExhausted {
			return err
		}
		if time.Now().After(deadline) {
			return err
		}
		if waitErr := s.rt.clk.Sleep(ctx, closeSessionRetryDelay); waitErr != nil {
			return waitErr
		}
	}
}

// runFinish sends the finish command and waits for the answer of the worker.
//
// The command is not bound to the context of the caller: a context that
// expires stops the wait of the caller, it does not cancel the session.
func (s *workerSession) runFinish() {
	select {
	case s.feedGate <- struct{}{}:
		defer func() { <-s.feedGate }()
	case <-s.abort:
		return
	}
	s.mu.Lock()
	finished := s.finished || s.sealed
	s.mu.Unlock()
	if finished {
		return
	}
	env, err := protocol.NewEnvelope(protocol.CmdSessionFinish, nil)
	if err != nil {
		s.setOutcome(speech.Transcript{}, err)
		return
	}
	env.RequestID = s.client.NextRequestID()
	env.SessionID = s.id
	s.rt.mu.Lock()
	env.Generation = s.rt.generation
	s.rt.mu.Unlock()

	reply, err := s.client.Call(context.Background(), env)
	if err != nil {
		s.setOutcome(speech.Transcript{}, err)
		return
	}
	if reply.Type != string(speech.EventSessionCompleted) {
		s.setOutcome(speech.Transcript{}, speech.NewError(speech.CodeInternal,
			"worker: the worker answered the finish with %q", reply.Type))
		return
	}
	var transcript speech.Transcript
	if err := reply.DecodePayload(&transcript); err != nil {
		s.setOutcome(speech.Transcript{}, speech.WrapError(speech.CodeInvalidArgument, err,
			"worker: the completed event of the worker is malformed"))
		return
	}
	s.setOutcome(transcript, nil)
}

// setOutcome records the outcome of the session.
//
// The outcome is recorded once: a second answer of the worker never replaces
// the first one.
func (s *workerSession) setOutcome(transcript speech.Transcript, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished {
		return
	}
	s.finished = true
	s.transcript = transcript
	s.err = err
	switch {
	case err == nil:
		s.state = speech.StateCompleted
	case speech.CodeOf(err) == speech.CodeCanceled:
		s.state = speech.StateCanceled
	default:
		s.state = speech.StateFailed
	}
	close(s.done)
}

func (s *workerSession) recordTerminal(env protocol.Envelope) {
	switch env.Type {
	case string(speech.EventSessionCompleted):
		var transcript speech.Transcript
		if err := env.DecodePayload(&transcript); err != nil {
			s.setOutcome(speech.Transcript{}, err)
			return
		}
		s.setOutcome(transcript, nil)
	case string(speech.EventSessionCanceled):
		s.setOutcome(speech.Transcript{}, speech.NewError(speech.CodeCanceled, "worker: session canceled"))
	case string(speech.EventError):
		var payload speech.ErrorPayload
		if err := env.DecodePayload(&payload); err != nil {
			s.setOutcome(speech.Transcript{}, err)
			return
		}
		s.setOutcome(speech.Transcript{}, &speech.Error{Code: payload.Error.Code, Message: payload.Error.Message, Retryable: payload.Error.Retryable})
	}
}
