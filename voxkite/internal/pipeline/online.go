// The online pipeline recognises a live stream of audio with an
// incremental decoder. It does not use any VAD: the decoder itself decides
// where a segment starts and ends, and the engine only reports the results.
//
// The engine follows the same rules as the offline pipeline of pipeline.go:
// the calls of the provider run on the heavy lane of the scheduler, the bytes
// of the audio are accounted in the budget of the session and the finals are
// reported in the order of their segments.
package pipeline

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/session"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Defaults of the online pipeline. They are the Eco values of
// docs/SCHEDULER.md: the deadline of a decode grows with the length of the
// audio it decodes.
const (
	// onlineDecodeBase is the constant part of the decode deadline.
	onlineDecodeBase = 2 * time.Second
	// onlineDecodePerSecond is the coefficient of the decode deadline.
	onlineDecodePerSecond = 1500 * time.Millisecond
	// onlineDecodeMax caps the decode deadline.
	onlineDecodeMax = time.Minute
	// onlineCloseWait bounds the wait for the tasks that still run when
	// the engine is closed.
	onlineCloseWait = time.Second
)

// OnlineOptions configures the online pipeline of a session.
type OnlineOptions struct {
	// Scheduler executes the calls of the provider on the heavy lane. It
	// must not be nil.
	Scheduler *scheduler.Scheduler
	// ASR opens the incremental decoder of the session. It must not be nil.
	ASR asr.ASRModel
	// Processor applies the text post-processing policy. It may be nil: the
	// modes that need it then fall back to the raw text with a warning.
	// The raw mode never calls it.
	Processor *transcript.Processor
	// Language is the language hint handed to the decoder.
	Language string
	// DecodePriority is the priority of the stream tasks in the heavy lane.
	DecodePriority int
	// DecodeTimeout bounds the decoding of one chunk of audio. The zero
	// value selects the Eco defaults.
	DecodeTimeout config.AudioTimeout
}

// NewOnline builds the engine factory of an online session.
//
// The factory validates the options and the policy of the session and
// returns a factory that opens one incremental decoder per session. Every
// mode is supported: the text post-processing of the modes that need it is
// delegated to the processor of the options, exactly like the offline
// pipeline of pipeline.go does.
//
// It returns a *speech.Error carrying speech.CodeInvalidArgument when the
// options are not usable and speech.CodeModelNotReady when the model holds
// no decoder.
func NewOnline(opts OnlineOptions, cfg speech.SessionConfig) (session.EngineFactory, error) {
	if err := speech.ValidatePurposeMode(cfg.Purpose, cfg.Mode); err != nil {
		return nil, err
	}
	if opts.Scheduler == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "pipeline: the scheduler must not be nil")
	}
	if opts.ASR == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "pipeline: the ASR model must not be nil")
	}
	if nilASRModel(opts.ASR) {
		return nil, speech.NewError(speech.CodeModelNotReady, "pipeline: the ASR model is not ready")
	}
	if cfg.Format.Validate() != nil {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"pipeline: the session format %v is not usable", cfg.Format)
	}
	return func(ctx context.Context, sink session.Sink) (session.Engine, error) {
		stream, err := opts.ASR.NewStream(ctx, asr.DecodeOptions{Language: opts.Language})
		if err != nil {
			// The interface itself is nil: a caller must never reach a
			// decoder that was never opened.
			return nil, err
		}
		if nilASRStream(stream) {
			return nil, speech.NewError(speech.CodeModelNotReady,
				"pipeline: the ASR model did not open a decoder")
		}
		return newOnlineEngine(opts, cfg, sink, stream)
	}, nil
}

// nilASRModel reports whether model is nil or a nil pointer held in the
// interface.
func nilASRModel(model asr.ASRModel) bool {
	if model == nil {
		return true
	}
	return nilValue(reflect.ValueOf(model))
}

// nilASRStream reports whether stream is nil or a nil pointer held in the
// interface.
func nilASRStream(stream asr.ASRStream) bool {
	if stream == nil {
		return true
	}
	return nilValue(reflect.ValueOf(stream))
}

// onlineMode returns the effective mode of a session: an empty mode means
// the raw mode.
func onlineMode(mode speech.Mode) speech.Mode {
	if mode == "" {
		return speech.ModeRaw
	}
	return mode
}

// decodeTimeout returns the decode deadline configuration of the online
// pipeline. The zero value selects the Eco defaults.
func (o OnlineOptions) decodeTimeout() config.AudioTimeout {
	if o.DecodeTimeout == (config.AudioTimeout{}) {
		return config.AudioTimeout{
			Base:           config.Duration(onlineDecodeBase),
			PerAudioSecond: config.Duration(onlineDecodePerSecond),
			Max:            config.Duration(onlineDecodeMax),
		}
	}
	return o.DecodeTimeout
}

// onlineUnit is one chunk of audio that was admitted and waits for its
// result.
type onlineUnit struct {
	// seq is the position of the unit in the order of the admission. The
	// units are reported in the order of their sequence.
	seq int
	// finals are the closed segments the decoder returned for the unit.
	finals []asr.SegmentResult
	// partial is the provisional text of the segment that is still open,
	// when the decoder reports one.
	partial *asr.SegmentResult
	// done reports that the unit carries its final result.
	done bool
	// lease accounts for the bytes of the unit while it is queued. It is
	// handed over to the task that decodes the unit.
	lease  speech.BufferLease
	result session.ResultSlot
}

// onlineEvent is one result the engine reports on the sink.
type onlineEvent struct {
	// partial reports a provisional segment.
	partial bool
	// seg is the segment of the event.
	seg speech.Segment
}

// onlineEngine is the online pipeline of one session.
type onlineEngine struct {
	opts   OnlineOptions
	cfg    speech.SessionConfig
	sink   session.Sink
	stream asr.ASRStream
	// partials is the decoder when it reports provisional text. It is nil
	// when the decoder has no such ability or when the preview is off.
	partials asr.PartialStream
	// rate is the sample rate of the session timeline.
	rate int

	// ctx is the lifetime of the engine. It is canceled when the session
	// is canceled or closed.
	ctx    context.Context
	cancel context.CancelFunc

	// mu guards the fields below.
	mu sync.Mutex
	// units holds the admitted units that wait for their result.
	units map[int]*onlineUnit
	// nextEmit is the sequence of the next unit to report.
	nextEmit    int
	nextPublish int
	// nextSeq is the sequence of the next admitted unit.
	nextSeq int
	// nextSegmentID is the identifier of the next segment.
	nextSegmentID int
	// openSegmentID is the identifier of the segment that is still open.
	// It is zero when no segment is open.
	openSegmentID int
	// openPartials counts the provisional texts of the open segment.
	openPartials int
	// preview hands out the revisions of the provisional texts.
	preview previewState
	// committed holds the finals in the order of their segments.
	committed []speech.Segment
	// audioSamples is the number of samples that were admitted.
	audioSamples int64
	// flushing reports that the input ended.
	flushing bool
	// finalized reports that the transcript was handed to the session.
	finalized bool
	// completed reports that the transcript was sent.
	completed bool
	// canceled reports that the session was canceled.
	canceled bool
	// closed reports that the engine was closed.
	closed bool
	// failed reports that a provider call failed.
	failed bool
	// closeErr is the error of the last close of the decoder.
	closeErr error
	// handles holds the scheduler handles of the tasks of the session.
	handles         []scheduler.Handle
	closeOnce       sync.Once
	closeDone       chan struct{}
	submissionsDone chan struct{}
	submissions     int
	// emitting elects one sender while the state lock remains free.
	emitting bool
}

// newOnlineEngine creates the engine of an online session.
func newOnlineEngine(opts OnlineOptions, cfg speech.SessionConfig, sink session.Sink, stream asr.ASRStream) (session.Engine, error) {
	e := &onlineEngine{
		opts:            opts,
		cfg:             cfg,
		sink:            sink,
		stream:          stream,
		rate:            cfg.Format.SampleRate,
		units:           make(map[int]*onlineUnit),
		nextEmit:        1,
		nextPublish:     1,
		preview:         newPreviewState(cfg.Preview),
		closeDone:       make(chan struct{}),
		submissionsDone: make(chan struct{}),
	}
	if cfg.Preview {
		if partials, ok := stream.(asr.PartialStream); ok {
			e.partials = partials
		}
	}
	e.ctx, e.cancel = context.WithCancel(context.Background())
	return e, nil
}

// Segmentation returns the segmentation authority of the session.
//
// The online pipeline uses no VAD: the decoder cuts the stream itself, so
// the native segmentation is the only authority of the session.
func (e *onlineEngine) Segmentation() speech.Segmentation { return speech.SegmentationNative }

// Streaming returns the streaming behaviour of the session.
//
// The decoder delivers the segments of the stream while it runs, so the
// session streams for real.
func (e *onlineEngine) Streaming() speech.Streaming { return speech.StreamingTrue }

// Audio consumes one admitted chunk of audio.
//
// The call returns as soon as the chunk is decoded into samples, accounted
// in the budget and queued on the heavy lane. Every call of the provider
// runs later, in a task of the scheduler. An error means that the chunk was
// not consumed at all: the caller may send it again.
func (e *onlineEngine) Audio(ctx context.Context, chunk session.AudioChunk) error {
	if err := e.admit(); err != nil {
		return err
	}
	// The session reuses the buffer of the chunk after the call, so the
	// samples are copied before they are queued.
	buf, err := audio.DecodeFrame(speech.AudioFrame{
		Format:      chunk.Format,
		Data:        chunk.Data,
		StartSample: chunk.StartSample,
	})
	if err != nil {
		return err
	}
	if len(buf.Samples) == 0 {
		// A chunk without audio carries nothing to decode.
		return speech.NewError(speech.CodeInvalidArgument,
			"pipeline: the chunk of the session %q carries no audio", e.sink.SessionID())
	}
	bytes := int64(len(buf.Samples)) * 4
	lease, err := e.sink.Budget().Reserve(bytes, resource.CategoryPending)
	if err != nil {
		// The chunk is not consumed: the caller may send it again.
		return err
	}

	slot, err := reserveResult(e.sink, maxASRResultBytes)
	if err != nil {
		lease.Release()
		return err
	}
	e.mu.Lock()
	if e.canceled || e.closed {
		e.mu.Unlock()
		lease.Release()
		if slot != nil {
			slot.Release()
		}
		return speech.NewError(speech.CodeCanceled, "pipeline: the session %q was canceled", e.sink.SessionID())
	}
	e.nextSeq++
	unit := &onlineUnit{seq: e.nextSeq, lease: lease, result: slot}
	e.units[unit.seq] = unit
	e.audioSamples += int64(len(buf.Samples))
	e.submissions++
	e.mu.Unlock()
	defer e.finishSubmission()

	audioSeconds := float64(len(buf.Samples)) / float64(e.rate)
	handle, err := e.opts.Scheduler.Submit(e.ctx, scheduler.Task{
		ID:           fmt.Sprintf("%s#online-%d", e.sink.SessionID(), unit.seq),
		Lane:         scheduler.LaneHeavy,
		Priority:     e.opts.DecodePriority,
		SessionID:    e.sink.SessionID(),
		AudioSeconds: audioSeconds,
		Run: func(runCtx context.Context) error {
			return e.runUnit(runCtx, unit, buf, bytes, audioSeconds)
		},
	})
	if err != nil {
		e.mu.Lock()
		delete(e.units, unit.seq)
		e.nextSeq--
		e.audioSamples -= int64(len(buf.Samples))
		queued := unit.lease
		unit.lease = nil
		e.mu.Unlock()
		if queued != nil {
			queued.Release()
		}
		if slot != nil {
			slot.Release()
		}
		return err
	}
	e.mu.Lock()
	e.handles = append(e.handles, handle)
	e.mu.Unlock()
	if slot != nil {
		go e.watchQueuedUnit(handle, unit)
	}
	return nil
}

// Flush ends the input and queues the last call of the decoder.
//
// The call returns as soon as the task is queued. The transcript is
// reported later, on the sink.
func (e *onlineEngine) Flush(ctx context.Context) error {
	e.mu.Lock()
	if e.canceled || e.closed {
		e.mu.Unlock()
		return speech.NewError(speech.CodeCanceled, "pipeline: the session %q was canceled", e.sink.SessionID())
	}
	if e.flushing {
		e.mu.Unlock()
		return nil
	}
	slot, err := reserveResult(e.sink, maxASRResultBytes)
	if err != nil {
		e.mu.Unlock()
		return err
	}
	e.flushing = true
	e.nextSeq++
	unit := &onlineUnit{seq: e.nextSeq, result: slot}
	e.units[unit.seq] = unit
	audioSeconds := float64(e.audioSamples) / float64(e.rate)
	e.submissions++
	e.mu.Unlock()
	defer e.finishSubmission()

	handle, err := e.opts.Scheduler.Submit(e.ctx, scheduler.Task{
		ID:           fmt.Sprintf("%s#online-%d", e.sink.SessionID(), unit.seq),
		Lane:         scheduler.LaneHeavy,
		Priority:     e.opts.DecodePriority,
		SessionID:    e.sink.SessionID(),
		AudioSeconds: audioSeconds,
		Run: func(runCtx context.Context) error {
			return e.runFinish(runCtx, unit, audioSeconds)
		},
	})
	if err != nil {
		e.mu.Lock()
		delete(e.units, unit.seq)
		e.failed = true
		e.mu.Unlock()
		if slot != nil {
			slot.Release()
		}
		return err
	}
	e.mu.Lock()
	e.handles = append(e.handles, handle)
	e.mu.Unlock()
	if slot != nil {
		go e.watchQueuedUnit(handle, unit)
	}
	return nil
}

// A task canceled or expired before Run must return its result reservation
// and queued audio; otherwise an admitted unit could never finish.
func (e *onlineEngine) watchQueuedUnit(handle scheduler.Handle, unit *onlineUnit) {
	<-handle.Done()
	if handle.Started() {
		return
	}
	err := handle.Err()
	if err == nil {
		return
	}
	e.mu.Lock()
	if e.canceled || e.units[unit.seq] != unit {
		e.mu.Unlock()
		return
	}
	delete(e.units, unit.seq)
	report := !e.failed && !e.finalized
	e.failed = true
	if unit.lease != nil {
		unit.lease.Release()
		unit.lease = nil
	}
	if unit.result != nil {
		unit.result.Release()
		unit.result = nil
	}
	e.mu.Unlock()
	if report {
		e.sink.Fail(err)
	}
}

// Cancel discards the pending work of the engine.
//
// The tasks that wait in the queue are canceled, the leases of the queued
// audio are released and the decoder is not called any more. No segment, no
// provisional text and no transcript is reported after the call.
func (e *onlineEngine) Cancel() {
	e.mu.Lock()
	if e.canceled {
		e.mu.Unlock()
		return
	}
	e.canceled = true
	e.finalized = true
	e.preview.cancel()
	handles := append([]scheduler.Handle(nil), e.handles...)
	leases := make([]speech.BufferLease, 0, len(e.units))
	for _, unit := range e.units {
		if unit.result != nil {
			unit.result.Release()
			unit.result = nil
		}
		if unit.lease != nil {
			leases = append(leases, unit.lease)
			unit.lease = nil
		}
	}
	e.units = make(map[int]*onlineUnit)
	e.mu.Unlock()

	for _, handle := range handles {
		handle.Cancel()
	}
	for _, lease := range leases {
		lease.Release()
	}
	e.cancel()
}

// Close releases the resources of the engine.
//
// The call is idempotent: the decoder is closed once, after all admitted
// tasks have exited. If the bounded wait expires, cleanup continues in the
// background; a later call reports the decoder close error once available.
func (e *onlineEngine) Close() error {
	e.closeOnce.Do(func() {
		e.mu.Lock()
		e.closed = true
		if e.submissions == 0 {
			close(e.submissionsDone)
		}
		e.mu.Unlock()
		e.Cancel()
		// Use one bounded wait; only a stalled session needs a cleanup goroutine.
		timer := time.NewTimer(onlineCloseWait)
		defer timer.Stop()
		select {
		case <-e.submissionsDone:
			e.mu.Lock()
			handles := append([]scheduler.Handle(nil), e.handles...)
			e.mu.Unlock()
			for i, handle := range handles {
				select {
				case <-handle.Done():
				case <-timer.C:
					go e.finishClose(handles[i:])
					return
				}
			}
			e.finishClose(nil)
		case <-timer.C:
			go func() {
				<-e.submissionsDone
				e.mu.Lock()
				handles := append([]scheduler.Handle(nil), e.handles...)
				e.mu.Unlock()
				e.finishClose(handles)
			}()
		}
	})
	select {
	case <-e.closeDone:
		e.mu.Lock()
		err := e.closeErr
		e.mu.Unlock()
		return err
	default:
		return nil
	}
}

// CloseDone signals that the stream has actually been closed.
func (e *onlineEngine) CloseDone() <-chan struct{} { return e.closeDone }

func (e *onlineEngine) finishSubmission() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.submissions--
	if e.closed && e.submissions == 0 {
		close(e.submissionsDone)
	}
}

func (e *onlineEngine) finishClose(handles []scheduler.Handle) {
	for _, handle := range handles {
		<-handle.Done()
	}
	err := e.stream.Close()
	e.mu.Lock()
	e.closeErr = err
	e.mu.Unlock()
	close(e.closeDone)
}

// admit reports whether the engine still accepts audio.
func (e *onlineEngine) admit() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.canceled || e.closed {
		return speech.NewError(speech.CodeCanceled, "pipeline: the session %q was canceled", e.sink.SessionID())
	}
	if e.flushing {
		return speech.NewError(speech.CodeInvalidArgument,
			"pipeline: the input of the session %q is closed", e.sink.SessionID())
	}
	return nil
}

// onlineDeadline reports expiry independently of a provider that ignores context.
// The scheduler task and its leases remain live until the provider returns.
func (e *onlineEngine) onlineDeadline(runCtx context.Context, audioSeconds float64) (context.Context, func(bool) error, func()) {
	ctx, cancel := context.WithTimeout(runCtx, scheduler.DecodeDeadline(e.opts.decodeTimeout(), audioSeconds))
	stopEngine := context.AfterFunc(e.ctx, cancel)
	var mu sync.Mutex
	finished := false
	deadlineErr := speech.NewError(speech.CodeDeadlineExceeded, "pipeline: decode deadline exceeded")
	check := func(done bool) error {
		mu.Lock()
		defer mu.Unlock()
		if finished {
			return nil
		}
		err := ctx.Err()
		if engineErr := e.ctx.Err(); engineErr != nil {
			err = engineErr
		}
		if err == context.DeadlineExceeded && runCtx.Err() == nil && e.ctx.Err() == nil {
			e.fail(deadlineErr)
			err = deadlineErr
		}
		if done {
			finished = true
		}
		return err
	}
	stopDeadline := context.AfterFunc(ctx, func() { _ = check(false) })
	cleanup := func() { _ = check(true); stopDeadline(); stopEngine(); cancel() }
	return ctx, check, cleanup
}

// runUnit feeds one chunk of audio to the decoder and collects its results.
// It runs in a task of the heavy lane.
func (e *onlineEngine) runUnit(runCtx context.Context, unit *onlineUnit, buf speech.AudioBuffer, bytes int64, audioSeconds float64) error {
	e.mu.Lock()
	queued := unit.lease
	unit.lease = nil
	e.mu.Unlock()
	if queued == nil {
		// The unit was canceled before it ran: its bytes were already
		// released.
		return speech.NewError(speech.CodeCanceled, "pipeline: the session %q was canceled", e.sink.SessionID())
	}
	defer func() {
		if queued != nil {
			queued.Release()
		}
	}()

	inFlight, err := e.sink.Budget().ReserveInFlight(bytes)
	if err != nil {
		return e.fail(err)
	}
	defer inFlight.Release()

	ctx, check, cleanup := e.onlineDeadline(runCtx, audioSeconds)
	defer cleanup()

	if err := check(false); err != nil {
		return err
	}
	err = e.stream.Feed(ctx, buf)
	if ctxErr := check(false); ctxErr != nil {
		return ctxErr
	}
	if err != nil {
		return e.fail(err)
	}
	finals, err := e.stream.DecodeAvailable(ctx)
	if ctxErr := check(false); ctxErr != nil {
		return ctxErr
	}
	if err != nil {
		return e.fail(err)
	}
	var resultBudget asrResultBudget
	if err := resultBudget.add(finals); err != nil {
		return e.fail(err)
	}
	var partial *asr.SegmentResult
	if e.partials != nil {
		result, err := e.partials.Partial(ctx)
		if ctxErr := check(false); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			return e.fail(err)
		}
		if err := resultBudget.add([]asr.SegmentResult{result}); err != nil {
			return e.fail(err)
		}
		if strings.TrimSpace(result.Text) != "" {
			partial = &result
		}
	}

	if err := check(true); err != nil {
		return err
	}
	e.mu.Lock()
	if e.canceled || e.failed {
		e.mu.Unlock()
		return speech.NewError(speech.CodeCanceled, "pipeline: the session %q was canceled", e.sink.SessionID())
	}
	unit.finals = finals
	unit.partial = partial
	if unit.result != nil {
		unit.lease = queued
		queued = nil
	}
	unit.done = true
	e.mu.Unlock()
	e.emit()
	return nil
}

// runFinish flushes the decoder and collects the last segment. It runs in a
// task of the heavy lane.
func (e *onlineEngine) runFinish(runCtx context.Context, unit *onlineUnit, audioSeconds float64) error {
	// A session without audio reserves nothing: the budget refuses a
	// reservation of zero bytes.
	if bytes := int64(audioSeconds * float64(e.rate) * 4); bytes > 0 {
		inFlight, err := e.sink.Budget().ReserveInFlight(bytes)
		if err != nil {
			return e.fail(err)
		}
		defer inFlight.Release()
	}

	ctx, check, cleanup := e.onlineDeadline(runCtx, audioSeconds)
	defer cleanup()

	if err := check(false); err != nil {
		return err
	}
	result, err := e.stream.Finish(ctx)
	if ctxErr := check(true); ctxErr != nil {
		return ctxErr
	}
	if err != nil {
		return e.fail(err)
	}

	var resultBudget asrResultBudget
	if err := resultBudget.add([]asr.SegmentResult{result}); err != nil {
		return e.fail(err)
	}
	e.mu.Lock()
	if e.canceled || e.failed {
		e.mu.Unlock()
		return speech.NewError(speech.CodeCanceled, "pipeline: the session %q was canceled", e.sink.SessionID())
	}
	unit.finals = []asr.SegmentResult{result}
	unit.done = true
	e.mu.Unlock()
	e.emit()
	return nil
}

// fail reports a fatal error of the provider on the sink and returns it.
//
// A canceled session never fails: the cancellation is not an error of the
// provider.
func (e *onlineEngine) fail(err error) error {
	e.mu.Lock()
	terminal := e.canceled || e.failed || e.finalized
	if !terminal {
		e.failed = true
	}
	e.mu.Unlock()
	if terminal {
		return err
	}
	e.sink.Fail(err)
	return err
}

// emit reports the results that are ready.
//
// The units are reported in the order of their admission: a unit that is
// ready waits for the units before it, so that the finals of a session are
// always reported in the order of their segments.
func (e *onlineEngine) emit() {
	if _, weighted := e.sink.(interface {
		ReserveResultBytes(int) (session.ResultSlot, error)
	}); weighted {
		e.emitReserved()
		return
	}
	if _, ok := e.sink.(interface {
		ReserveResult() (session.ResultSlot, error)
	}); ok {
		e.emitReserved()
		return
	}
	e.mu.Lock()
	if e.emitting || e.canceled || e.failed {
		e.mu.Unlock()
		return
	}
	e.emitting = true
	e.mu.Unlock()
	for {
		e.mu.Lock()
		if e.canceled || e.failed {
			e.emitting = false
			e.mu.Unlock()
			return
		}
		var events []onlineEvent
		progressed := false
		for {
			unit, ok := e.units[e.nextEmit]
			if !ok || !unit.done {
				break
			}
			delete(e.units, e.nextEmit)
			e.nextEmit++
			progressed = true
			events = append(events, e.allocateLocked(unit)...)
		}
		complete := false
		var committed []speech.Segment
		if e.flushing && !e.completed && len(e.units) == 0 {
			e.completed = true
			e.finalized = true
			committed = append(committed, e.committed...)
			complete = true
		}
		if !progressed && !complete {
			e.emitting = false
			e.mu.Unlock()
			return
		}
		e.mu.Unlock()
		for _, event := range events {
			if event.partial {
				_ = e.sink.Partial(event.seg)
				continue
			}
			if err := e.sink.Segment(event.seg); err != nil {
				e.mu.Lock()
				e.emitting = false
				e.mu.Unlock()
				return
			}
		}
		if complete {
			e.complete(committed)
			e.mu.Lock()
			e.emitting = false
			e.mu.Unlock()
			return
		}
	}
}

// emitReserved publishes completed units in sequence to their pre-reserved
// inbox slots. The actor consumes each batch and returns the audio lease.
func (e *onlineEngine) emitReserved() {
	e.mu.Lock()
	if e.emitting || e.canceled || e.failed {
		e.mu.Unlock()
		return
	}
	e.emitting = true
	for {
		if e.canceled || e.failed {
			e.emitting = false
			e.mu.Unlock()
			return
		}
		unit, ok := e.units[e.nextPublish]
		if !ok || !unit.done {
			e.emitting = false
			e.mu.Unlock()
			return
		}
		e.nextPublish++
		slot := unit.result
		e.mu.Unlock()
		err := slot.Publish(func(sink session.Sink) { e.consumeUnit(unit, sink) })
		if err != nil {
			e.mu.Lock()
			e.emitting = false
			e.mu.Unlock()
			return
		}
		e.mu.Lock()
	}
}

func (e *onlineEngine) consumeUnit(unit *onlineUnit, sink session.Sink) {
	e.mu.Lock()
	if e.canceled || e.failed {
		e.mu.Unlock()
		return
	}
	delete(e.units, unit.seq)
	e.nextEmit++
	events := e.allocateLocked(unit)
	lease := unit.lease
	unit.lease = nil
	unit.result = nil
	var committed []speech.Segment
	complete := e.flushing && !e.completed && len(e.units) == 0
	if complete {
		e.completed = true
		e.finalized = true
		committed = append(committed, e.committed...)
	}
	e.mu.Unlock()
	for _, event := range events {
		if event.partial {
			_ = sink.Partial(event.seg)
		} else {
			_ = sink.Segment(event.seg)
		}
	}
	if lease != nil {
		lease.Release()
	}
	if complete {
		e.completeWithSink(committed, sink)
	}
}

// allocateLocked turns the results of one unit into the events of the sink.
// The caller holds the lock of the engine.
//
// The finals of the unit close the segments that the decoder closed. A
// segment that was reported as a provisional text keeps its identifier: its
// final is the revision that follows its last provisional text. A segment
// without a transcript is dropped, but it keeps its identifier: the
// identifiers of the finals stay strictly increasing.
func (e *onlineEngine) allocateLocked(unit *onlineUnit) []onlineEvent {
	var events []onlineEvent
	for _, result := range unit.finals {
		id := 0
		revision := 1
		if e.openSegmentID != 0 {
			id = e.openSegmentID
			if e.openPartials > 0 {
				revision = e.openPartials + 1
			}
			e.openSegmentID = 0
			e.openPartials = 0
			e.preview.end(id)
		} else {
			e.nextSegmentID++
			id = e.nextSegmentID
		}
		if strings.TrimSpace(result.Text) == "" {
			// A segment without a transcript is dropped: an empty
			// result must never appear as a segment of the transcript.
			continue
		}
		segment := speech.Segment{
			SegmentID:   id,
			Revision:    revision,
			StartSample: result.StartSample,
			EndSample:   result.EndSample,
			Text:        result.Text,
			Language:    result.Language,
		}
		e.committed = append(e.committed, segment)
		events = append(events, onlineEvent{seg: segment})
	}
	if unit.partial == nil {
		return events
	}
	if e.openSegmentID == 0 {
		e.nextSegmentID++
		e.openSegmentID = e.nextSegmentID
		e.openPartials = 0
		e.preview.begin(e.openSegmentID)
	}
	revision, ok := e.preview.next(e.openSegmentID)
	if !ok {
		return events
	}
	e.openPartials++
	events = append(events, onlineEvent{
		partial: true,
		seg: speech.Segment{
			SegmentID:   e.openSegmentID,
			Revision:    revision,
			StartSample: unit.partial.StartSample,
			EndSample:   unit.partial.EndSample,
			Text:        unit.partial.Text,
			Language:    unit.partial.Language,
		},
	})
	return events
}

// complete hands the transcript of the session to the sink.
//
// The raw mode never calls a processor and never reports a corrected text.
// Every other mode applies the text policy of the offline pipeline: the
// processor post-processes the raw text, the warnings describe the
// degradations and a corrected text is reported when the selected text
// differs from the raw text.
func (e *onlineEngine) complete(committed []speech.Segment) { e.completeWithSink(committed, e.sink) }
func (e *onlineEngine) completeWithSink(committed []speech.Segment, sink session.Sink) {
	mode := onlineMode(e.cfg.Mode)
	purpose := e.cfg.Purpose
	if purpose == "" {
		purpose = speech.PurposeGeneral
	}
	raw := transcript.Assemble(committed)
	result := speech.Transcript{
		RawText:      raw,
		SelectedText: raw,
		Mode:         mode,
		Purpose:      purpose,
		Segments:     committed,
		Warnings:     []string{},
	}
	if purpose == speech.PurposeAssessment || mode == speech.ModeRaw {
		// The raw mode and the assessment policy never call the
		// normalizer nor the rewriter, and never emit a corrected event.
		sink.Complete(result)
		return
	}
	if e.opts.Processor == nil {
		result.Warnings = append(result.Warnings, "no text processor is configured")
		sink.Complete(result)
		return
	}
	in := transcript.Input{
		Text:     raw,
		Mode:     mode,
		Purpose:  purpose,
		Language: e.opts.Language,
	}
	if !rewriteNeeded(mode, purpose) {
		// The fast mode never calls the language model: it stays inline
		// and never submits a task to the scheduler.
		processed, err := e.opts.Processor.Process(e.ctx, in)
		if err != nil {
			// A failed post-processing never invalidates a successful
			// recognition: the raw text stays the selected text.
			result.Warnings = append(result.Warnings,
				"post-processing failed: "+string(speech.CodeOf(err)))
			sink.Complete(result)
			return
		}
		sink.Complete(applyProcessed(sink, result, processed, raw, mode))
		return
	}
	// The smart and the rewrite modes need the language model: their whole
	// post-processing runs on the heavy lane of the scheduler.
	e.rewriteWithSink(result, raw, mode, in, sink)
}

// rewrite runs the text post-processing of the session on the heavy lane of
// the scheduler.
//
// The whole post-processing runs in one task of the heavy lane, at a
// priority below the decodes of the session. The pipeline waits for the
// result outside the lane: a task of the heavy lane that waited for
// another task of the same lane would deadlock the single heavy slot.
//
// A task that never runs leaves the raw text as the selected text and adds
// a warning: a successful recognition is never degraded into a failure.
func (e *onlineEngine) rewrite(result speech.Transcript, raw string, mode speech.Mode, in transcript.Input) {
	e.rewriteWithSink(result, raw, mode, in, e.sink)
}
func (e *onlineEngine) rewriteWithSink(result speech.Transcript, raw string, mode speech.Mode, in transcript.Input, sink session.Sink) {
	runner := newRewriteRunner(e.opts.Scheduler, e.sink.SessionID(), e.opts.DecodePriority)
	slot, reserveErr := reserveResult(e.sink, maxRewriteResultBytes)
	if reserveErr != nil {
		result.Warnings = append(result.Warnings, rewriteSubmitWarning(reserveErr))
		sink.Complete(result)
		return
	}
	job, err := runner.submit(e.ctx, e.opts.Processor, in)
	if err != nil {
		// The scheduler refused the task: the language model is never
		// called and the raw text stays the selected text.
		if slot != nil {
			slot.Release()
		}
		result.Warnings = append(result.Warnings, rewriteSubmitWarning(err))
		sink.Complete(result)
		return
	}
	go func() {
		outcome := runner.wait(e.ctx, job)
		if slot == nil {
			e.sink.Complete(finishScheduled(e.sink, result, outcome, raw, mode))
			return
		}
		if err := slot.Publish(func(target session.Sink) { target.Complete(finishScheduled(target, result, outcome, raw, mode)) }); err != nil {
			slot.Release()
		}
	}()
}
