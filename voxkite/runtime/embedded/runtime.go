package embedded

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/pipeline"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/session"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/tts"
	"github.com/ipadroid/voxkite/pkg/vad"
)

// Defaults of the runtime that are not part of the configuration.
const (
	// transcribeChunkSamples is the number of samples the WAV reader hands
	// to a session at a time. The reader never materializes a whole file:
	// the buffer of one chunk is the only audio the runtime holds besides
	// the segments of the pipeline.
	transcribeChunkSamples = 4096
	// closeSessionGrace is the time the runtime waits for the resources of a
	// session to come back before it gives up on it.
	closeSessionGrace = 5 * time.Second
	// closeSessionRetryDelay is the pause between two attempts to release
	// the resources of a session.
	closeSessionRetryDelay = 20 * time.Millisecond
	// schedulerCloseTimeout bounds the wait for the decodings that are
	// still running when the runtime is closed.
	schedulerCloseTimeout = 30 * time.Second
	// schedulerAgingInterval is the queue wait that adds one point of
	// effective priority to a task.
	schedulerAgingInterval = time.Second
	// schedulerMaxAgingBoost caps the aging bonus of a single task.
	schedulerMaxAgingBoost = 4
	// schedulerMaxControl is the number of control tasks that may run at the
	// same time.
	schedulerMaxControl = 16
)

// Runtime is the embedded implementation of speech.Runtime.
//
// It composes the injected providers, the model lifecycle manager, the
// scheduler and the session pipeline. The runtime is safe for concurrent use.
type Runtime struct {
	opts Options
	cfg  config.Config

	// mu guards the fields below.
	mu                sync.Mutex
	started           bool
	closed            bool
	openings          sync.WaitGroup
	inferences        sync.WaitGroup
	inferenceRequests int
	openingCtx        context.Context
	cancelOpenings    context.CancelFunc
	// sched is the scheduler of the runtime. It exists between Start and
	// Close.
	sched *scheduler.Scheduler
	// budget is the global audio budget of the runtime.
	budget         *resource.Budget
	residentBudget *resource.ResidentBudget
	// adaptive is shared by admission and all session pipelines.
	adaptive *scheduler.Adaptive
	// manager owns the loaded models.
	manager *model.Manager
	// processor applies the text post-processing policy.
	processor *transcript.Processor
	// sessions holds the sessions that were opened and not closed yet.
	sessionCount int
	sessions     map[string]*session.Session
	streams      map[*leasedStream]struct{}
	closeDone    chan struct{}
	closeErr     error

	// Load task IDs have their own sequence to preserve session numbering.
	seq     atomic.Uint64
	loadSeq atomic.Uint64
}

// The runtime implements the public runtime contract of the SDK.
var _ speech.Runtime = (*Runtime)(nil)

// New creates an embedded runtime.
//
// The options are validated and the defaults are applied, but nothing is
// started: the scheduler, the budget and the model manager are created by
// Start.
func New(opts Options) (*Runtime, error) {
	normalized, cfg, err := opts.normalize()
	if err != nil {
		return nil, err
	}
	return &Runtime{
		opts:     normalized,
		cfg:      cfg,
		sessions: make(map[string]*session.Session),
		streams:  make(map[*leasedStream]struct{}),
	}, nil
}

// Start prepares the runtime.
//
// It creates the scheduler, the audio budget and the model manager. Calling
// Start twice is a no-op. A closed runtime cannot be started again.
func (r *Runtime) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return speech.NewError(speech.CodeUnavailable, "embedded: the runtime is closed")
	}
	if r.started {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	var thresholds scheduler.AdaptiveThresholds
	if r.cfg.Adaptive.Enabled {
		var err error
		thresholds, err = scheduler.ThresholdsFromConfig(r.cfg.Adaptive)
		if err != nil {
			return err
		}
	}

	sched, err := scheduler.New(r.schedulerOptions())
	if err != nil {
		return err
	}
	budget, err := resource.NewBudget(*r.opts.Budget)
	if err != nil {
		_ = sched.Close(context.Background())
		return err
	}
	var loadGuard func(context.Context, speech.ModelSpec) (func(), error)
	if guarded, ok := r.opts.Resolver.(interface {
		guardLoad(context.Context, speech.ModelSpec) (func(), error)
	}); ok {
		loadGuard = guarded.guardLoad
	}
	var residentBudget *resource.ResidentBudget
	var manager *model.Manager
	if r.opts.ResidentMemory != nil {
		residentBudget, err = resource.NewResidentBudget(r.opts.ResidentMemory.LimitBytes)
		if err != nil {
			_ = sched.Close(context.Background())
			_ = budget.Close()
			return err
		}
		loadGuard = residentLoadGuard(loadGuard, residentBudget, r.opts.ResidentMemory.EstimateModel, func(ctx context.Context) (bool, error) { return manager.EvictIdle(ctx) })
	}
	manager, err = model.NewManager(model.ManagerOptions{
		LoadGuard:   loadGuard,
		RunLoad:     r.scheduleLoad(sched),
		Loader:      r.loader(),
		Clock:       r.opts.Clock,
		IdleTimeout: r.cfg.Resources.ModelIdleTimeout.Std(),
		LoadTimeout: r.cfg.Timeouts.ModelLoad.Max.Std(),
	})
	if err != nil {
		_ = sched.Close(context.Background())
		_ = budget.Close()
		if residentBudget != nil {
			_ = residentBudget.Close()
		}
		return err
	}
	processor, err := r.buildProcessor()
	if err != nil {
		_ = sched.Close(context.Background())
		_ = budget.Close()
		_ = manager.Close()
		if residentBudget != nil {
			_ = residentBudget.Close()
		}
		return err
	}

	var adaptive *scheduler.Adaptive
	if r.cfg.Adaptive.Enabled {
		adaptive = scheduler.NewAdaptiveWithMetrics(thresholds, r.opts.Clock, r.opts.AdaptiveMetrics)
	}

	r.sched = sched
	r.budget = budget
	r.residentBudget = residentBudget
	r.adaptive = adaptive
	r.manager = manager
	r.processor = processor
	r.openingCtx, r.cancelOpenings = context.WithCancel(context.Background())
	r.started = true
	return nil
}

// Transcribe transcribes a complete WAV stream.
//
// The stream is parsed incrementally: the header is read once and the audio
// is handed to a session chunk by chunk. The whole file is never buffered.
//
// The audio must be a RIFF/WAVE stream with 16 bit PCM. The session runs at
// the sample rate of the file, and the detection provider must work at the
// same rate: there is no resampling between the session and the detection.
func (r *Runtime) Transcribe(ctx context.Context, req speech.TranscribeRequest) (transcript speech.Transcript, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.checkUsable(); err != nil {
		return speech.Transcript{}, err
	}
	if req.Audio == nil {
		return speech.Transcript{}, speech.NewError(speech.CodeInvalidArgument,
			"embedded: the transcription needs an audio stream")
	}
	if err := speech.ValidatePurposeMode(req.Purpose, req.Mode); err != nil {
		return speech.Transcript{}, err
	}

	reader, err := audio.NewWAVReader(req.Audio, r.opts.MaxAudioDuration)
	if err != nil {
		return speech.Transcript{}, err
	}
	info := reader.Info()
	format := speech.AudioFormat{
		Encoding:   speech.EncodingPCM16,
		SampleRate: info.SampleRate,
		Channels:   1,
	}
	if err := format.Validate(); err != nil {
		return speech.Transcript{}, err
	}

	sess, err := r.newSession(ctx, speech.SessionConfig{
		Model:          req.Model,
		Language:       req.Language,
		Mode:           req.Mode,
		Purpose:        req.Purpose,
		Format:         format,
		WordTimestamps: req.WordTimestamps,
	})
	if err != nil {
		return speech.Transcript{}, err
	}

	// Finish returns the transcript, but the private session still emits
	// events while feeding and finishing.
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for range sess.Events() {
		}
	}()
	defer func() {
		closeErr := r.closeSession(sess)
		<-drained
		if err == nil {
			err = closeErr
		} else if closeErr != nil {
			// Keep the primary status even when the original error is a
			// context error and cleanup returns a typed speech error.
			var primary *speech.Error
			if !errors.As(err, &primary) {
				err = speech.WrapError(speech.CodeOf(err), err, "embedded: transcription failed")
			}
			err = errors.Join(err, closeErr)
		}
	}()

	if err := r.feedWAV(ctx, sess, reader, format); err != nil {
		return speech.Transcript{}, err
	}
	return sess.Finish(ctx)
}

// NewSession opens a streaming session.
//
// The session runs at the format of the configuration. An empty format
// selects the canonical format of the SDK: 16 kHz mono PCM16.
func (r *Runtime) NewSession(ctx context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.checkUsable(); err != nil {
		return nil, err
	}
	sess, err := r.newSession(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		// The wrapper would carry a nil session: the interface would not
		// be nil itself and every call would dereference nothing.
		return nil, speech.NewError(speech.CodeInternal,
			"embedded: the runtime created no session")
	}
	return &trackedSession{Session: sess}, nil
}

// Synthesize converts text to speech.
//
// A runtime without a synthesis provider returns speech.ErrUnsupported: it
// never pretends that it can speak.
func (r *Runtime) Synthesize(ctx context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.checkUsable(); err != nil {
		return nil, err
	}
	if r.opts.TTS == nil {
		return nil, speech.NewError(speech.CodeUnsupported,
			"embedded: this runtime has no speech synthesis provider")
	}
	modelID := req.Model
	if modelID == "" {
		modelID = r.cfg.TTS.Model
	}
	if modelID == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"embedded: the synthesis request names no model")
	}
	r.mu.Lock()
	if r.closed || !r.started || r.sched == nil {
		r.mu.Unlock()
		return nil, speech.NewError(speech.CodeUnavailable, "embedded: the runtime is not started or is closed")
	}
	sched := r.sched
	lifetime, finish, err := r.beginInferenceLocked()
	r.mu.Unlock()
	if err != nil {
		return nil, err
	}
	defer finish()
	loadCtx, stopLoadWait := combineTaskContext(ctx, lifetime)
	m, lease, err := r.acquireTTS(loadCtx, modelID)
	stopLoadWait()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}

	// The task owns a produced stream until it publishes it here. The caller
	// either takes that stream or abandons the handoff under the same lock.
	var handoff struct {
		sync.Mutex
		stream    *leasedStream
		abandoned bool
	}
	h, err := sched.Submit(ctx, scheduler.Task{
		ID: fmt.Sprintf("tts-%d", r.seq.Add(1)), Lane: scheduler.LaneHeavy,
		Run: func(runCtx context.Context) error {
			combined, stop := combineTaskContext(ctx, runCtx)
			defer stop()
			if err := combined.Err(); err != nil {
				lease.Release()
				return err
			}
			release := lease.Release
			if opts := r.opts.ResidentMemory; opts != nil && opts.EstimateSynthesis != nil {
				size, err := opts.EstimateSynthesis(combined, lease.Spec(), req)
				if err == nil {
					err = combined.Err()
				}
				if err != nil {
					lease.Release()
					return err
				}
				workspace, err := r.residentBudget.Reserve(resource.ResidentEstimate{WorkspaceBytes: size})
				if err != nil {
					lease.Release()
					return err
				}
				release = func() { workspace.Release(); lease.Release() }
				if err := combined.Err(); err != nil {
					release()
					return err
				}
			}
			raw, err := m.Synthesize(combined, req)
			if err != nil {
				if !isNilModel(raw) {
					_ = raw.Close()
				}
				release()
				return err
			}
			if isNilModel(raw) {
				// The stream is a nil pointer behind the interface: it
				// cannot be read and it must not be handed to the caller.
				release()
				return speech.NewError(speech.CodeInternal, "embedded: synthesis returned a nil stream")
			}
			stream := newLeasedStream(raw, release, r)
			if err := combined.Err(); err != nil {
				stream.beginClose()
				<-stream.done
				return err
			}
			r.mu.Lock()
			if r.closed {
				r.mu.Unlock()
				stream.beginClose()
				<-stream.done
				return speech.NewError(speech.CodeUnavailable, "embedded: the runtime is closed")
			}
			r.streams[stream] = struct{}{}
			r.mu.Unlock()
			handoff.Lock()
			if handoff.abandoned {
				handoff.Unlock()
				stream.beginClose()
				<-stream.done
				return combined.Err()
			}
			handoff.stream = stream
			handoff.Unlock()
			return nil
		},
	})
	if err != nil {
		lease.Release()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	// The caller owns the lease until the task starts. The task then owns
	// it until native synthesis returns or transfers it to a stream.
	defer func() {
		if !h.Started() {
			lease.Release()
		}
	}()
	select {
	case <-h.Done():
	case <-ctx.Done():
		h.Cancel()
		// Do not wait for a provider that ignores cancellation. If it has
		// already published, take responsibility for closing its stream.
		handoff.Lock()
		handoff.abandoned = true
		stream := handoff.stream
		handoff.stream = nil
		handoff.Unlock()
		if stream != nil {
			_ = stream.Close()
		}
		return nil, ctx.Err()
	}
	handoff.Lock()
	stream := handoff.stream
	handoff.stream = nil
	handoff.Unlock()
	if err := ctx.Err(); err != nil {
		if stream != nil {
			_ = stream.Close()
		}
		return nil, err
	}
	if err := h.Err(); err != nil {
		if stream != nil {
			_ = stream.Close()
		}
		return nil, err
	}
	if stream == nil {
		return nil, speech.NewError(speech.CodeInternal, "embedded: synthesis returned no stream")
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		_ = stream.Close()
		return nil, speech.NewError(speech.CodeUnavailable, "embedded: the runtime is closed")
	}
	return stream, nil
}

// Capabilities reports what the runtime can do.
//
// The model capabilities are the ones the providers declare. They describe
// the model families, not the availability of the native runtime: only the
// Load call of a provider decides whether a model can be used.
func (r *Runtime) Capabilities(ctx context.Context) (speech.Capabilities, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.checkUsable(); err != nil {
		return speech.Capabilities{}, err
	}
	models := []speech.ModelCapabilities{r.opts.ASR.Capabilities()}
	if r.opts.OnlineASR != nil {
		models = append(models, r.opts.OnlineASR.Capabilities())
	}
	vadCaps := r.opts.VAD.Capabilities()
	models = append(models, speech.ModelCapabilities{
		ID:          r.opts.VADModelID,
		Task:        "vad",
		Streaming:   speech.StreamingOffline,
		SampleRates: []int{vadCaps.SampleRate},
		Devices:     []string{"cpu"},
		Timestamps:  speech.TimestampsNone,
	})
	if r.opts.TTS != nil {
		base := r.opts.TTS.Capabilities()
		models = append(models, base)
		// Both v1.1 releases use the same voices and sample rate. Advertise
		// the optional weights only when installed and allowed by the catalog.
		if base.ID == "kokoro-int8-multi-lang-v1_1" {
			if c, ok := r.opts.Resolver.(interface{ kokoroVariants() []string }); ok {
				for _, id := range c.kokoroVariants() {
					if id != base.ID {
						variant := base
						variant.ID = id
						models = append(models, variant)
					}
				}
			}
		}
	}
	return speech.Capabilities{
		Mode:          "embedded",
		Models:        models,
		VAD:           vadCaps,
		MaxSessions:   r.cfg.Resources.MaxSessions,
		MaxAudioBytes: r.opts.Budget.TotalBytes,
	}, nil
}

// Close stops the runtime.
//
// It closes the open sessions, unloads the models, stops the scheduler and
// releases the audio budget. It is idempotent and a closed runtime must not
// be reused.
func (r *Runtime) Close() (result error) {
	r.mu.Lock()
	if r.closed {
		done := r.closeDone
		r.mu.Unlock()
		if done == nil {
			return nil
		}
		timer := time.NewTimer(streamCloseTimeout)
		defer timer.Stop()
		select {
		case <-done:
			r.mu.Lock()
			err := r.closeErr
			r.mu.Unlock()
			return err
		case <-timer.C:
			return speech.WrapError(speech.CodeDeadlineExceeded, context.DeadlineExceeded, "embedded: deferred model close is still pending")
		}
	}
	r.closed = true
	done := make(chan struct{})
	r.closeDone = done
	deferred := false
	defer func() {
		if !deferred {
			r.mu.Lock()
			r.closeErr = result
			close(done)
			r.mu.Unlock()
		}
	}()
	if r.cancelOpenings != nil {
		r.cancelOpenings()
	}
	started := r.started
	sessions := make([]*session.Session, 0, len(r.sessions))
	for _, s := range r.sessions {
		sessions = append(sessions, s)
	}
	r.sessions = make(map[string]*session.Session)
	streams := make([]*leasedStream, 0, len(r.streams))
	for stream := range r.streams {
		stream.beginClose()
		streams = append(streams, stream)
	}
	r.streams = make(map[*leasedStream]struct{})
	sched := r.sched
	budget := r.budget
	manager := r.manager
	residentBudget := r.residentBudget
	var problems []error
	if residentBudget != nil {
		// Close admission now. Active reservations are settled by model cleanup.
		if err := residentBudget.Close(); err != nil && speech.CodeOf(err) != speech.CodeModelNotReady {
			problems = append(problems, err)
		}
	}
	r.sched = nil
	r.budget = nil
	r.adaptive = nil
	r.manager = nil
	r.started = false
	r.mu.Unlock()

	if !started {
		return nil
	}
	r.openings.Wait()

	for _, s := range sessions {
		_ = r.closeSession(s)
	}
	// The scheduler is closed before the models. A decoding that is still
	// running holds the model, and a model must not be closed while a
	// native call is in flight. The embedded runtime can only wait for the
	// call to return; it never forces it.
	schedulerStopped := true
	if sched != nil {
		ctx, cancel := context.WithTimeout(context.Background(), schedulerCloseTimeout)
		err := sched.Close(ctx)
		cancel()
		if err != nil {
			schedulerStopped = false
			problems = append(problems, err)
		}
	}
	if budget != nil {
		r.waitForLeases(budget)
	}
	// Recheck settlement after draining. Session.Close retains engine errors,
	// while a temporary budget error disappears once the leases return.
	for _, s := range sessions {
		if err := r.closeSession(s); err != nil {
			problems = append(problems, err)
		}
	}

	if budget != nil {
		if err := budget.Close(); err != nil {
			problems = append(problems, err)
		}
	}
	finishShutdown := func() error {
		streamErrors := append([]error(nil), problems...)
		if !schedulerStopped {
			streamErrors = append(streamErrors, sched.Close(context.Background()))
		}
		r.inferences.Wait()
		for _, stream := range streams {
			<-stream.done
			if stream.err != nil {
				streamErrors = append(streamErrors, stream.err)
			}
		}
		if manager != nil {
			err := manager.Close()
			streamErrors = append(streamErrors, err)
			if err == nil && residentBudget != nil {
				streamErrors = append(streamErrors, residentBudget.Close())
			}
		}
		return errors.Join(streamErrors...)
	}
	timer := time.NewTimer(streamCloseTimeout)
	defer timer.Stop()
	finishLater := func() {
		deferred = true
		go func() {
			err := finishShutdown()
			r.mu.Lock()
			r.closeErr = err
			close(done)
			r.mu.Unlock()
		}()
	}
	if !schedulerStopped {
		finishLater()
		return errors.Join(problems...)
	}
	for _, stream := range streams {
		select {
		case <-stream.done:
		case <-timer.C:
			finishLater()
			return errors.Join(speech.WrapError(speech.CodeDeadlineExceeded,
				context.DeadlineExceeded, "embedded: stream close is still pending"), errors.Join(problems...))
		}
	}
	return finishShutdown()
}

// validateWordTimestamps rejects an explicit word timeline that the runtime
// cannot serve: only the offline English raw model with token timestamps is
// supported, and no post-processing may alter the text the times belong to.
func (r *Runtime) validateWordTimestamps(cfg speech.SessionConfig) error {
	if !cfg.WordTimestamps {
		return nil
	}
	mode := cfg.Mode
	if mode == "" {
		mode = speech.ModeRaw
	}
	purpose := cfg.Purpose
	if purpose == "" {
		purpose = speech.PurposeGeneral
	}
	if mode != speech.ModeRaw || purpose != speech.PurposeGeneral {
		return speech.NewError(speech.CodeUnsupported,
			"embedded: word timestamps require mode=raw and purpose=general")
	}
	if cfg.Streaming == speech.StreamingTrue {
		return speech.NewError(speech.CodeUnsupported,
			"embedded: word timestamps require offline decoding")
	}
	if cfg.Model != speech.WordTimestampModel {
		return speech.NewError(speech.CodeUnsupported,
			"embedded: the model does not support word timestamps")
	}
	if cfg.Language != "" && cfg.Language != "auto" && cfg.Language != "en" {
		return speech.NewError(speech.CodeUnsupported,
			"embedded: word timestamps do not support language %q", cfg.Language)
	}
	var caps speech.ModelCapabilities
	if resolver, ok := r.opts.ASR.(asr.ModelCapabilityResolver); ok {
		c, err := resolver.CapabilitiesFor(cfg.Model)
		if err != nil {
			return err
		}
		caps = c
	} else {
		caps = r.opts.ASR.Capabilities()
	}
	if caps.Streaming == speech.StreamingTrue || caps.Timestamps != speech.TimestampsToken {
		return speech.NewError(speech.CodeUnsupported,
			"embedded: the model does not support word timestamps")
	}
	return nil
}

// newSession opens a session and registers it with the runtime.
func (r *Runtime) newSession(ctx context.Context, cfg speech.SessionConfig) (*session.Session, error) {
	if err := speech.ValidatePurposeMode(cfg.Purpose, cfg.Mode); err != nil {
		return nil, err
	}
	format := cfg.Format
	if format == (speech.AudioFormat{}) {
		format = speech.FormatPCM16Mono16k
	}
	if err := format.Validate(); err != nil {
		return nil, err
	}
	cfg.Format = format
	if cfg.Model == "" {
		cfg.Model = r.cfg.ASR.Model
	}
	if cfg.Language == "" {
		cfg.Language = r.cfg.ASR.Language
	}
	if err := r.validateWordTimestamps(cfg); err != nil {
		return nil, err
	}
	if cfg.Streaming == speech.StreamingTrue {
		// The incremental decoder is the only segmentation authority of
		// an incremental session: it cuts the stream itself.
		cfg.Segmentation = speech.SegmentationNative
	} else if cfg.Segmentation == "" {
		cfg.Segmentation = segmentationOf(r.cfg.VAD.Segmentation)
	}

	r.mu.Lock()
	if r.closed || !r.started {
		r.mu.Unlock()
		return nil, speech.NewError(speech.CodeUnavailable, "embedded: the runtime is not available")
	}
	if r.sessionCount >= r.cfg.Resources.MaxSessions {
		r.mu.Unlock()
		return nil, speech.NewError(speech.CodeResourceExhausted, "embedded: session limit reached")
	}
	r.sessionCount++
	r.openings.Add(1)
	openingCtx := r.openingCtx
	id := ""
	released := false
	releaseSlot := func() {
		r.mu.Lock()
		if !released {
			released = true
			r.sessionCount--
			delete(r.sessions, id)
		}
		r.mu.Unlock()
	}
	sched := r.sched
	budget := r.budget
	adaptive := r.adaptive
	processor := r.processor
	r.mu.Unlock()
	defer r.openings.Done()
	ctx, cancelOpening := context.WithCancel(ctx)
	stop := context.AfterFunc(openingCtx, cancelOpening)
	defer func() { stop(); cancelOpening() }()
	owned := false
	defer func() {
		if !owned {
			releaseSlot()
		}
	}()
	if sched == nil || budget == nil {
		return nil, speech.NewError(speech.CodeUnavailable, "embedded: the runtime is not started")
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if adaptive != nil {
		state, transitions := adaptive.ObserveAdmission(sched.SnapshotAdaptiveLoad(), budget.GlobalUtilization())
		if r.opts.AdaptiveLogger != nil {
			for _, transition := range transitions {
				r.opts.AdaptiveLogger.InfoContext(ctx, "adaptive state changed", "from", transition.From.String(), "to", transition.To.String(), "reason", transition.Reason)
			}
		}
		if state == scheduler.StateOverloaded {
			return nil, speech.NewError(speech.CodeBackpressure, "embedded: adaptive capacity is overloaded")
		}
	}

	wrapped, release, err := r.engineFactory(ctx, cfg, sched, adaptive, processor)
	if err != nil {
		return nil, err
	}

	id = fmt.Sprintf("sess-%d", r.seq.Add(1))
	sessionBudget, err := budget.Session(id)
	if err != nil {
		release()
		return nil, err
	}
	sess, err := session.New(ctx, session.Options{
		ID:                  id,
		Config:              cfg,
		Budget:              sessionBudget,
		Engine:              wrapped,
		SlowConsumerTimeout: r.cfg.Resources.SlowConsumerTimeout.Std(),
		MaxSessionDuration:  r.cfg.Resources.MaxSessionDuration.Std(),
		SessionIdleTimeout:  r.cfg.Resources.SessionIdleTimeout.Std(),
		Clock:               r.opts.Clock,
		OnReleased:          func() { release(); releaseSlot() },
	})
	if err != nil {
		release()
		return nil, errors.Join(err, sessionBudget.Release())
	}

	owned = true
	r.mu.Lock()
	if r.closed || ctx.Err() != nil {
		r.mu.Unlock()
		closeErr := sess.Close()
		if ctx.Err() != nil {
			return nil, errors.Join(ctx.Err(), closeErr)
		}
		return nil, errors.Join(speech.NewError(speech.CodeUnavailable, "embedded: the runtime is closed"), closeErr)
	}
	if !released {
		r.sessions[id] = sess
	}
	r.mu.Unlock()
	return sess, nil
}

// engineFactory builds the engine factory of a session and the function
// that releases the models the session holds.
//
// The offline pipeline and the online pipeline need different models: the
// offline pipeline needs the recognition model and the detection model, the
// online pipeline needs the incremental recognition model only. The
// selection follows the streaming behaviour of the configuration.
func (r *Runtime) engineFactory(ctx context.Context, cfg speech.SessionConfig, sched *scheduler.Scheduler, adaptive *scheduler.Adaptive, processor *transcript.Processor) (session.EngineFactory, func(), error) {
	if cfg.Streaming == speech.StreamingTrue {
		return r.onlineFactory(ctx, cfg, sched, processor)
	}
	asrModel, asrLease, err := r.acquireASRWithLanguage(ctx, cfg.Model, cfg.Language)
	if err != nil {
		return nil, nil, err
	}
	vadModel, vadLease, err := r.acquireVAD(ctx, r.opts.VADModelID)
	if err != nil {
		asrLease.Release()
		return nil, nil, err
	}

	if opts := r.opts.ResidentMemory; opts != nil && opts.EstimateVADSession != nil {
		vadModel = &residentVADModel{VADModel: vadModel, lease: vadLease, budget: r.residentBudget, estimate: opts.EstimateVADSession}
	}

	pipeOpts := pipeline.Options{
		Scheduler:          sched,
		Adaptive:           adaptive,
		AdaptiveLogger:     r.opts.AdaptiveLogger,
		ASR:                asrModel,
		VAD:                vadModel,
		VADConfig:          r.cfg.VAD,
		Processor:          processor,
		Language:           cfg.Language,
		MaxPendingSegments: r.cfg.Resources.MaxSessionPendingSegments,
		DecodeTimeout:      r.cfg.Timeouts.Decode,
		FinishDrainTimeout: r.cfg.Timeouts.FinishDrain,
	}
	factory, err := pipeline.New(pipeOpts, cfg)
	if err != nil {
		asrLease.Release()
		vadLease.Release()
		return nil, nil, err
	}
	release := func() {
		asrLease.Release()
		vadLease.Release()
	}
	wrapped := func(ctx context.Context, sink session.Sink) (session.Engine, error) {
		engine, err := factory(ctx, sink)
		if err != nil {
			return nil, err
		}
		if cfg.Preview && engine.Segmentation() != speech.SegmentationCustom {
			return nil, errors.Join(speech.NewError(speech.CodeUnsupported, "embedded: preview requires custom segmentation"), engine.Close())
		}
		return engine, nil
	}
	return wrapped, release, nil
}

// onlineFactory builds the engine factory of an incremental session.
//
// The session needs the incremental recognition model only: the decoder
// cuts the stream itself, so no detection model is loaded. A runtime
// without a provider of incremental decoders refuses the session with
// UNSUPPORTED; the offline sessions are not affected.
//
// The online pipeline reports its provisional texts itself, so the preview
// of the session needs no custom segmentation.
func (r *Runtime) onlineFactory(ctx context.Context, cfg speech.SessionConfig, sched *scheduler.Scheduler, processor *transcript.Processor) (session.EngineFactory, func(), error) {
	if r.opts.OnlineASR == nil {
		return nil, nil, speech.NewError(speech.CodeUnsupported,
			"embedded: this runtime has no provider of incremental decoders")
	}
	asrModel, asrLease, err := r.acquireOnlineASR(ctx, cfg.Model)
	if err != nil {
		return nil, nil, err
	}
	onlineOpts := pipeline.OnlineOptions{
		Scheduler:     sched,
		ASR:           asrModel,
		Processor:     processor,
		Language:      cfg.Language,
		DecodeTimeout: r.cfg.Timeouts.Decode,
	}
	factory, err := pipeline.NewOnline(onlineOpts, cfg)
	if err != nil {
		asrLease.Release()
		return nil, nil, err
	}
	release := func() {
		asrLease.Release()
	}
	wrapped := func(ctx context.Context, sink session.Sink) (session.Engine, error) {
		engine, err := factory(ctx, sink)
		if err != nil {
			return nil, err
		}
		return engine, nil
	}
	return wrapped, release, nil
}

// feedWAV hands the samples of a WAV stream to a session.
//
// The audio is read in bounded chunks: the reader never materializes a whole
// file and the session copies every chunk before Feed returns.
//
// The chunk size is a multiple of the window of the detection provider, so
// that the detection stays in step with the chunk boundaries. A session
// accepts frames of any size, the alignment only avoids keeping the tail of
// a chunk buffered for the next detection frame.
func (r *Runtime) feedWAV(ctx context.Context, sess *session.Session, reader *audio.WAVReader, format speech.AudioFormat) error {
	chunk := r.chunkSamples()
	samples := make([]float32, chunk)
	raw := make([]byte, 0, chunk*2)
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
			raw = pcm
			feedErr := sess.Feed(ctx, speech.AudioFrame{
				Format:      format,
				Data:        raw,
				StartSample: startSample,
			})
			if feedErr != nil {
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

// chunkSamples returns the number of samples of one chunk.
//
// The value is a multiple of the window of the detection provider, so that
// the detection stays in step with the chunk boundaries. A session accepts
// frames of any size, the alignment only avoids buffering a tail.
func (r *Runtime) chunkSamples() int {
	window := r.opts.VAD.Capabilities().WindowSamples
	if window <= 0 {
		return transcribeChunkSamples
	}
	chunk := transcribeChunkSamples
	if rest := chunk % window; rest != 0 {
		chunk += window - rest
	}
	return chunk
}

// closeSession closes a session and reports cleanup failures.
func (r *Runtime) closeSession(sess *session.Session) error {
	if sess == nil {
		return nil
	}
	return sess.Close()
}

// waitForLeases waits until the audio budget holds no lease any more.
//
// A decoding that was still running when its session was closed holds its
// lease until it returns (ADR 0001-O). The runtime waits for it before it
// closes the budget, so that the budget does not refuse its own close.
//
// The wait is bounded: a lease that does not come back is reported by the
// close of the budget.
func (r *Runtime) waitForLeases(budget *resource.Budget) {
	if budget == nil {
		return
	}
	deadline := time.Now().Add(closeSessionGrace)
	for budget.Snapshot().ActiveLeases > 0 {
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(closeSessionRetryDelay)
	}
}

// checkUsable reports whether the runtime accepts requests.
func (r *Runtime) checkUsable() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return speech.NewError(speech.CodeUnavailable, "embedded: the runtime is closed")
	}
	if !r.started {
		return speech.NewError(speech.CodeUnavailable, "embedded: the runtime is not started")
	}
	return nil
}

// schedulerOptions builds the options of the scheduler of the runtime.
func (r *Runtime) schedulerOptions() scheduler.Options {
	queue := r.cfg.Timeouts.QueueWait
	return scheduler.Options{
		HeavySlots:       1,
		LightSlots:       1,
		MaxHeavyQueue:    r.cfg.Resources.MaxPendingSegments,
		MaxLightQueue:    r.cfg.Resources.MaxPendingSegments,
		MaxControl:       schedulerMaxControl,
		AgingInterval:    schedulerAgingInterval,
		MaxAgingBoost:    schedulerMaxAgingBoost,
		Clock:            r.opts.Clock,
		OnEvent:          r.opts.SchedulerEvent,
		QueueWaitTimeout: queueWaitTimeout(queue),
	}
}

// queueWaitTimeout computes the deadline of a task that waits in the heavy
// queue.
func queueWaitTimeout(queue config.QueueWaitTimeout) func(float64) time.Duration {
	base := queue.Base.Std()
	perSecond := queue.PerAheadAudioSecond.Std()
	max := queue.Max.Std()
	return func(ahead float64) time.Duration {
		if ahead < 0 {
			ahead = 0
		}
		deadline := base + time.Duration(ahead*float64(perSecond))
		if max > 0 && deadline > max {
			deadline = max
		}
		return deadline
	}
}

// buildProcessor builds the text post-processing pipeline of the runtime.
//
// The normalizer is always available: the fast rules are deterministic and
// offline. The rewriter is optional: a runtime without one degrades the
// modes that need it to the raw text and says so in the warnings.
func (r *Runtime) buildProcessor() (*transcript.Processor, error) {
	var vocabulary *transcript.Vocabulary
	if terms := r.cfg.Text.Vocabulary; len(terms) > 0 {
		entries := make([]transcript.Term, 0, len(terms))
		for _, term := range terms {
			entries = append(entries, transcript.Term{Source: term, Target: term})
		}
		built, conflicts, err := transcript.NewVocabularyChecked(entries)
		if err != nil {
			return nil, err
		}
		if len(conflicts) > 0 {
			return nil, speech.NewError(speech.CodeInvalidArgument,
				"embedded: the vocabulary holds %d conflicting terms", len(conflicts))
		}
		vocabulary = built
	}
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{
		Vocabulary:         vocabulary,
		Scope:              transcript.GlobalScope,
		CollapseWhitespace: true,
		RemoveFillers:      false,
	})
	if err != nil {
		return nil, err
	}
	proc, err := transcript.NewProcessorWithProtection(normalizer, r.opts.Rewriter, transcript.RewriteProtection(r.cfg.Text.Cleanup.Protection))
	if err != nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "embedded: %v", err)
	}
	return proc, nil
}

// loader returns the model loader of the runtime.
//
// The default loader dispatches on the task of the model. It never guesses:
// a model without a task is refused with INVALID_ARGUMENT.
func (r *Runtime) loader() model.Loader {
	if r.opts.Loader != nil {
		return func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
			m, err := r.opts.Loader(ctx, spec)
			if err == nil && spec.Options[TaskOptionKey] == TaskEmbedding && isNilModel(m) {
				return nil, speech.NewError(speech.CodeUnavailable, "embedded: embedding loader returned no model")
			}
			return m, err
		}
	}
	return func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
		switch spec.Options[TaskOptionKey] {
		case TaskASR:
			m, err := r.opts.ASR.Load(ctx, spec)
			if err != nil {
				return nil, err
			}
			return m, nil
		case TaskASROnline:
			if r.opts.OnlineASR == nil {
				return nil, speech.NewError(speech.CodeUnsupported,
					"embedded: this runtime has no provider of incremental decoders")
			}
			m, err := r.opts.OnlineASR.Load(ctx, spec)
			if err != nil {
				return nil, err
			}
			return m, nil
		case TaskVAD:
			m, err := r.opts.VAD.Load(ctx, spec)
			if err != nil {
				return nil, err
			}
			return m, nil
		case TaskTTS:
			if r.opts.TTS == nil {
				return nil, speech.NewError(speech.CodeUnsupported,
					"embedded: this runtime has no speech synthesis provider")
			}
			m, err := r.opts.TTS.Load(ctx, spec)
			if err != nil {
				return nil, err
			}
			return m, nil
		case TaskEmbedding:
			if isNilModel(r.opts.EmbeddingProvider) {
				return nil, speech.NewError(speech.CodeUnsupported, "embedded: this runtime has no embedding provider")
			}
			m, err := r.opts.EmbeddingProvider.Load(ctx, spec)
			if err != nil {
				return nil, err
			}
			if isNilModel(m) {
				return nil, speech.NewError(speech.CodeUnavailable, "embedded: embedding provider returned no model")
			}
			return m, nil
		case TaskPunctuation:
			if isNilModel(r.opts.Punctuation) {
				return nil, speech.NewError(speech.CodeUnsupported, "embedded: this runtime has no punctuation provider")
			}
			m, err := r.opts.Punctuation.Load(ctx, spec)
			if err != nil {
				return nil, err
			}
			if isNilModel(m) {
				return nil, speech.NewError(speech.CodeUnavailable, "embedded: punctuation provider returned no model")
			}
			return m, nil
		default:
			return nil, speech.NewError(speech.CodeInvalidArgument,
				"embedded: the model %q has no task", spec.ID)
		}
	}
}

// acquire loads a model and returns its lease.
func (r *Runtime) acquire(ctx context.Context, modelID, task string) (*model.Lease, error) {
	r.mu.Lock()
	manager := r.manager
	r.mu.Unlock()
	return r.acquireWith(ctx, manager, modelID, task)
}

// acquireWith loads a model through the given manager and returns its
// lease. A nil manager means that the runtime holds no manager for that
// family of models.
func (r *Runtime) acquireWith(ctx context.Context, manager *model.Manager, modelID, task string) (*model.Lease, error) {
	return r.acquireWithLanguage(ctx, manager, modelID, task, "")
}

func (r *Runtime) acquireWithLanguage(ctx context.Context, manager *model.Manager, modelID, task, language string) (*model.Lease, error) {
	if modelID == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"embedded: no model was named")
	}
	if manager == nil {
		return nil, speech.NewError(speech.CodeUnavailable, "embedded: the runtime is not started")
	}
	var spec speech.ModelSpec
	var declared, digest string
	var err error
	if resolver, ok := r.opts.Resolver.(interface {
		resolveIdentity(context.Context, string) (speech.ModelSpec, string, string, error)
	}); ok {
		spec, declared, digest, err = resolver.resolveIdentity(ctx, modelID)
	} else {
		spec, err = r.opts.Resolver.Resolve(ctx, modelID)
	}
	if err != nil {
		return nil, err
	}
	if declared == "" {
		declared = spec.Options[TaskOptionKey]
	}
	family := func(value string) string {
		if value == TaskASROnline {
			return TaskASR
		}
		return value
	}
	if declared == TaskASR && task == TaskASROnline && spec.Options["asr_family"] != "" {
		return nil, speech.NewError(speech.CodeUnsupported, "embedded: model %q is offline only", modelID)
	}
	if declared == TaskASROnline && task == TaskASR {
		return nil, speech.NewError(speech.CodeUnsupported, "embedded: model %q requires true streaming", modelID)
	}
	if declared != "" && family(declared) != family(task) {
		return nil, speech.NewError(speech.CodeInvalidArgument, "embedded: model %q does not support task %q", modelID, task)
	}
	provider := "custom-loader"
	if r.opts.Loader == nil {
		switch task {
		case TaskASR:
			provider = r.opts.ASR.Name()
		case TaskASROnline:
			provider = r.opts.OnlineASR.Name()
		case TaskVAD:
			provider = r.opts.VAD.Name()
		case TaskTTS:
			provider = r.opts.TTS.Name()
		case TaskEmbedding:
			if isNilModel(r.opts.EmbeddingProvider) {
				return nil, speech.NewError(speech.CodeUnsupported, "embedded: this runtime has no embedding provider")
			}
			provider = r.opts.EmbeddingProvider.Name()
		case TaskPunctuation:
			if isNilModel(r.opts.Punctuation) {
				return nil, speech.NewError(speech.CodeUnsupported, "embedded: this runtime has no punctuation provider")
			}
			provider = r.opts.Punctuation.Name()
		}
	}
	spec.Options = withTask(spec.Options, task)
	if task == TaskASR && provider == "sherpa" && spec.ID == "sensevoice-int8" {
		// SenseVoice binds the recognition language when it creates the
		// recognizer. Include it in the managed load identity and use the
		// same default for explicit preloads and sessions.
		language = cmp.Or(language, r.cfg.ASR.Language, spec.Options["language"], "auto")
		// Bound the language variants before allocating a lifecycle entry
		// or reserving resident memory for a load.
		if !slices.Contains(r.opts.ASR.Capabilities().Languages, language) {
			return nil, speech.NewError(speech.CodeUnsupported, "embedded: SenseVoice does not support language %q", language)
		}
		spec.Options["language"] = language
	}
	identity := model.LoadIdentity{Task: task, Provider: provider, ArtifactSHA256: digest}
	return manager.AcquireWithIdentity(ctx, spec, identity)
}

// acquireASR loads the recognition model.
func (r *Runtime) acquireASR(ctx context.Context, modelID string) (asr.ASRModel, *model.Lease, error) {
	return r.acquireASRWithLanguage(ctx, modelID, "")
}

func (r *Runtime) acquireASRWithLanguage(ctx context.Context, modelID, language string) (asr.ASRModel, *model.Lease, error) {
	r.mu.Lock()
	manager := r.manager
	r.mu.Unlock()
	lease, err := r.acquireWithLanguage(ctx, manager, modelID, TaskASR, language)
	if err != nil {
		return nil, nil, err
	}
	loaded := lease.Model()
	if loaded == nil {
		// The provider loaded no model at all: the model of the catalog
		// exists, but nothing that could recognise audio.
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeModelNotFound,
			"embedded: the model %q was not loaded", modelID)
	}
	m, ok := loaded.(asr.ASRModel)
	if !ok {
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeInternal,
			"embedded: the model %q is not a recognition model", modelID)
	}
	if isNilModel(m) {
		// The provider handed a model whose pointer is nil. The lease is
		// given back and the model never reaches the pipeline.
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeModelNotReady,
			"embedded: the model %q is not ready", modelID)
	}
	if opts := r.opts.ResidentMemory; opts != nil && opts.EstimateASRDecode != nil {
		m = &residentASRModel{ASRModel: m, lease: lease, budget: r.residentBudget, estimate: opts.EstimateASRDecode}
	}
	return m, lease, nil
}

// acquireOnlineASR loads the incremental recognition model.
//
// The online model is loaded through the provider of Options.OnlineASR and
// through the shared manager: it never shares its residency
// with the offline model that carries the same identifier.
func (r *Runtime) acquireOnlineASR(ctx context.Context, modelID string) (asr.ASRModel, *model.Lease, error) {
	if r.opts.OnlineASR == nil {
		return nil, nil, speech.NewError(speech.CodeUnsupported,
			"embedded: this runtime has no provider of incremental decoders")
	}
	lease, err := r.acquire(ctx, modelID, TaskASROnline)
	if err != nil {
		return nil, nil, err
	}
	loaded := lease.Model()
	if loaded == nil {
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeModelNotFound,
			"embedded: the model %q was not loaded", modelID)
	}
	m, ok := loaded.(asr.ASRModel)
	if !ok {
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeInternal,
			"embedded: the model %q is not a recognition model", modelID)
	}
	if isNilModel(m) {
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeModelNotReady,
			"embedded: the model %q is not ready", modelID)
	}
	if opts := r.opts.ResidentMemory; opts != nil && opts.EstimateOnlineASRStream != nil {
		m = &residentOnlineASRModel{ASRModel: m, lease: lease, budget: r.residentBudget, estimate: opts.EstimateOnlineASRStream}
	}
	return m, lease, nil
}

// acquireVAD loads the detection model.
func (r *Runtime) acquireVAD(ctx context.Context, modelID string) (vad.VADModel, *model.Lease, error) {
	lease, err := r.acquire(ctx, modelID, TaskVAD)
	if err != nil {
		return nil, nil, err
	}
	loaded := lease.Model()
	if loaded == nil {
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeModelNotFound,
			"embedded: the model %q was not loaded", modelID)
	}
	m, ok := loaded.(vad.VADModel)
	if !ok {
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeInternal,
			"embedded: the model %q is not a detection model", modelID)
	}
	if isNilModel(m) {
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeModelNotReady,
			"embedded: the model %q is not ready", modelID)
	}
	return m, lease, nil
}

// acquireTTS loads the synthesis model.
func (r *Runtime) acquireTTS(ctx context.Context, modelID string) (tts.TTSModel, *model.Lease, error) {
	lease, err := r.acquire(ctx, modelID, TaskTTS)
	if err != nil {
		return nil, nil, err
	}
	loaded := lease.Model()
	if loaded == nil {
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeModelNotFound,
			"embedded: the model %q was not loaded", modelID)
	}
	m, ok := loaded.(tts.TTSModel)
	if !ok {
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeInternal,
			"embedded: the model %q is not a synthesis model", modelID)
	}
	if isNilModel(m) {
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeModelNotReady,
			"embedded: the model %q is not ready", modelID)
	}
	return m, lease, nil
}

// acquirePunctuation loads the managed local punctuation model.
func (r *Runtime) acquirePunctuation(ctx context.Context, modelID string) (PunctuationModel, *model.Lease, error) {
	if modelID != speech.PunctuationModelID {
		return nil, nil, speech.NewError(speech.CodeModelNotFound,
			"embedded: unsupported punctuation model %q", modelID)
	}
	if r.opts.Loader == nil && isNilModel(r.opts.Punctuation) {
		return nil, nil, speech.NewError(speech.CodeUnsupported,
			"embedded: this runtime has no punctuation provider")
	}
	lease, err := r.acquire(ctx, modelID, TaskPunctuation)
	if err != nil {
		return nil, nil, err
	}
	loaded := lease.Model()
	if loaded == nil {
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeModelNotFound,
			"embedded: the model %q was not loaded", modelID)
	}
	m, ok := loaded.(PunctuationModel)
	if !ok {
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeInternal,
			"embedded: the model %q is not a punctuation model", modelID)
	}
	if isNilModel(m) {
		lease.Release()
		return nil, nil, speech.NewError(speech.CodeModelNotReady,
			"embedded: the model %q is not ready", modelID)
	}
	return m, lease, nil
}

// isNilModel reports whether the model behind an interface is missing.
//
// An interface that holds a nil pointer is not nil itself: the comparison
// against nil says otherwise. The runtime must look behind the interface, or
// it hands a model that dereferences to nothing to the pipeline.
func isNilModel(model any) bool {
	if model == nil {
		return true
	}
	v := reflect.ValueOf(model)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return v.IsNil()
	default:
		return false
	}
}

// withTask returns a copy of options that carries the task of the model.
func withTask(options map[string]string, task string) map[string]string {
	out := make(map[string]string, len(options)+1)
	for k, v := range options {
		out[k] = v
	}
	out[TaskOptionKey] = task
	return out
}

// segmentationOf maps the segmentation of the configuration onto the public
// enumeration. "auto" is the empty value: the pipeline resolves it from the
// capabilities of the detection provider.
func segmentationOf(value string) speech.Segmentation {
	switch value {
	case "native":
		return speech.SegmentationNative
	case "custom":
		return speech.SegmentationCustom
	default:
		return ""
	}
}

// trackedSession exposes a session through the runtime contract.
type trackedSession struct {
	*session.Session
}

func (s *trackedSession) Close() error {
	return s.Session.Close()
}

// leasedStream owns the provider stream and its model lease.
type leasedStream struct {
	stream      speech.AudioStream
	release     func()
	runtime     *Runtime
	format      speech.AudioFormat
	gate        chan struct{}
	closing     chan struct{}
	closeCtx    context.Context
	closeCancel context.CancelFunc
	done        chan struct{}
	mu          sync.Mutex
	closed      bool
	err         error
}

const streamCloseTimeout = time.Second

func newLeasedStream(stream speech.AudioStream, release func(), runtime *Runtime) *leasedStream {
	s := &leasedStream{stream: stream, release: release, runtime: runtime, format: stream.Format(), gate: make(chan struct{}, 1), closing: make(chan struct{}), done: make(chan struct{})}
	s.closeCtx, s.closeCancel = context.WithCancel(context.Background())
	s.gate <- struct{}{}
	return s
}

// ReadFrame serializes provider reads and rejects reads after close begins.
func (s *leasedStream) ReadFrame(ctx context.Context) (speech.AudioFrame, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ctx.Done():
		return speech.AudioFrame{}, ctx.Err()
	case <-s.closing:
		return speech.AudioFrame{}, io.EOF
	case <-s.gate:
	}
	defer func() { s.gate <- struct{}{} }()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return speech.AudioFrame{}, io.EOF
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return speech.AudioFrame{}, err
	}
	readCtx, cancel := context.WithCancel(ctx)
	stopClose := context.AfterFunc(s.closeCtx, cancel)
	s.mu.Unlock()
	defer func() { stopClose(); cancel() }()
	return s.stream.ReadFrame(readCtx)
}

// Format returns the format cached before the stream was published.
func (s *leasedStream) Format() speech.AudioFormat { return s.format }

func (s *leasedStream) beginClose() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.closing)
		s.closeCancel()
		go s.finishClose()
	}
	s.mu.Unlock()
}

// Close starts a single close and waits a bounded time for its actual result.
func (s *leasedStream) Close() error {
	s.beginClose()
	timer := time.NewTimer(streamCloseTimeout)
	defer timer.Stop()
	select {
	case <-s.done:
		return s.err
	case <-timer.C:
		return speech.WrapError(speech.CodeDeadlineExceeded, context.DeadlineExceeded, "embedded: stream close is still pending")
	}
}

func (s *leasedStream) finishClose() {
	<-s.gate
	s.err = s.stream.Close()
	s.release()
	if s.runtime != nil {
		s.runtime.mu.Lock()
		delete(s.runtime.streams, s)
		s.runtime.mu.Unlock()
	}
	close(s.done)
}
