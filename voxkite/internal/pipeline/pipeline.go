package pipeline

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/segmenter"
	"github.com/ipadroid/voxkite/internal/session"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
)

// Defaults of the pipeline. They are the Eco values of docs/SCHEDULER.md.
const (
	// defaultMaxPendingSegments is the number of segments a session may
	// have in flight.
	defaultMaxPendingSegments = 2
	// defaultDecodeBase is the constant part of the decode deadline.
	defaultDecodeBase = 2 * time.Second
	// defaultDecodePerSecond is the coefficient of the decode deadline.
	defaultDecodePerSecond = 1500 * time.Millisecond
	// defaultDecodeMax caps the decode deadline.
	defaultDecodeMax = time.Minute
	// defaultDrainBase is the constant part of the drain deadline.
	defaultDrainBase = 2 * time.Second
	// defaultDrainPerSecond is the coefficient of the drain deadline.
	defaultDrainPerSecond = 1500 * time.Millisecond
	// defaultDrainMax caps the drain deadline.
	defaultDrainMax = 15 * time.Minute
	// defaultRingSeconds is the size of the ring of the native
	// segmentation when the configuration does not bound the segment.
	defaultRingSeconds = 30
)

// Options configures the pipeline of a session.
type Options struct {
	// Scheduler executes the decodes on the heavy lane. It must not be nil.
	Scheduler *scheduler.Scheduler
	// Adaptive observes scheduler and budget pressure when non-nil and rejects
	// new audio while overloaded. Callers may share it across sessions.
	Adaptive *scheduler.Adaptive
	// AdaptiveLogger records adaptive state changes when non-nil.
	AdaptiveLogger *slog.Logger
	// ASR decodes the closed segments. It must not be nil.
	ASR asr.ASRModel
	// VAD produces the closed segments. It must not be nil.
	VAD vad.VADModel
	// VADConfig holds the thresholds and the durations of the detection.
	VADConfig config.VADConfig
	// Processor applies the text post-processing policy. It may be nil: the
	// modes that need it then fall back to the raw text with a warning.
	Processor *transcript.Processor
	// Language is the language hint handed to the decoder.
	Language string
	// MaxPendingSegments is the number of segments a session may have in
	// flight. Zero selects the default of two.
	MaxPendingSegments int
	// DecodePriority is the priority of the decode tasks in the heavy lane.
	DecodePriority int
	// DecodeTimeout bounds the decoding of one segment. The zero value
	// selects the Eco defaults.
	DecodeTimeout config.AudioTimeout
	// FinishDrainTimeout bounds the drain of the admitted work on Finish.
	// The zero value selects the Eco defaults.
	FinishDrainTimeout config.AudioTimeout
}

// New builds the engine factory of a session.
//
// The factory validates the options and the policy of the session, creates
// the detection session and returns the engine. It returns a *speech.Error
// carrying speech.CodeInvalidArgument when the options are not usable and
// speech.CodeAssessmentPolicy when an assessment session asks for a mode
// other than raw.
func New(opts Options, cfg speech.SessionConfig) (session.EngineFactory, error) {
	if err := speech.ValidatePurposeMode(cfg.Purpose, cfg.Mode); err != nil {
		return nil, err
	}
	if err := validateWordRequest(cfg); err != nil {
		return nil, err
	}
	if opts.Scheduler == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "pipeline: the scheduler must not be nil")
	}
	if opts.ASR == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "pipeline: the ASR model must not be nil")
	}
	if opts.VAD == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "pipeline: the VAD model must not be nil")
	}
	if cfg.Format.Validate() != nil {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"pipeline: the session format %v is not usable", cfg.Format)
	}
	if opts.MaxPendingSegments <= 0 {
		opts.MaxPendingSegments = defaultMaxPendingSegments
	}
	return func(ctx context.Context, sink session.Sink) (session.Engine, error) {
		return newEngine(ctx, opts, cfg, sink)
	}, nil
}

// segment is one closed speech segment that waits for its transcript.
type segment struct {
	// id is the identifier of the segment. It starts at one and increases
	// monotonically.
	id int
	// start and end are the offsets of the segment on the session
	// timeline.
	start int64
	end   int64
	// samples holds the mono float32 audio of the segment.
	samples []float32
	// lease accounts for the bytes of the segment while it is queued.
	lease speech.BufferLease
	// handle is the scheduler handle of the decoding task.
	handle  scheduler.Handle
	result  session.ResultSlot
	running bool
}

// decoded is the result of a decoding that waits for its turn to be
// committed.
type decoded struct {
	seg *segment
	res asr.SegmentResult
}

type customSegmenter interface {
	Process(speech.VADFrame, []float32) ([]segmenter.Segment, error)
	Flush() ([]segmenter.Segment, error)
}

type admittedSegmenter struct{ *segmenter.AdaptiveController }

func (a admittedSegmenter) Process(f speech.VADFrame, samples []float32) ([]segmenter.Segment, error) {
	return a.ProcessAdmitted(f, samples)
}

// engine is the pipeline of one session.
type engine struct {
	decodeClock clock.Clock
	opts        Options
	cfg         speech.SessionConfig
	sink        session.Sink
	syncSink    session.Sink // used only by the actor during segmentation

	// ctx is the lifetime of the engine. It is canceled when the session
	// is canceled.
	ctx    context.Context
	cancel context.CancelFunc

	// vad is the detection session of the pipeline.
	vad vad.VADSession
	// seg is the segmenter of the custom segmentation. It is nil in the
	// native mode.
	seg         customSegmenter
	adaptiveSeg *segmenter.AdaptiveController
	// native reports whether the VAD provider segments natively.
	native bool
	// rate is the sample rate of the session timeline.
	rate int
	// ring keeps the tail of the audio for the native segmentation.
	ring *sampleRing
	// Native drain state is only accessed by the session actor.
	nativeEnd    int64
	nativeEndSet bool
	nativeErr    error
	// tailCapacity bounds the samples the custom segmentation keeps for a
	// detection frame that starts in an earlier chunk.
	tailCapacity int

	// mu guards the fields below.
	mu         sync.Mutex
	preview    previewState
	previewJob *previewJob
	// base is the offset of the first sample handed to the detection
	// session on the session timeline.
	base int64
	// baseSet reports whether the base was recorded.
	baseSet bool
	// customTail holds the samples of the earlier chunks that no detection
	// frame covered yet, and customTailStart the offset of its first sample
	// on the timeline of the detection session.
	customTail      []float32
	customTailStart int64
	// nextID is the identifier of the next segment.
	nextID int
	// nextCommit is the identifier of the next segment to commit.
	nextCommit int
	// inflight holds the segments that were submitted for decoding.
	inflight map[int]*segment
	// pending holds the decoding results that wait for their turn.
	pending map[int]*decoded
	// committed holds the finals in the order of their segments.
	committed []speech.Segment
	// committedWords holds the word timeline of the committed finals in the
	// order of their segments. It is only populated when requested.
	committedWords     []speech.Word
	committedWordBytes int
	// wordOverflow records that the aggregated word timeline exceeded its
	// bounds; the session fails instead of truncating it.
	wordOverflow bool
	// outstanding is the number of segments that were submitted but not
	// committed yet.
	outstanding int
	// delivering elects one async result owner without holding a lock while
	// waiting for the actor to handle finals.
	delivering bool
	// flushing reports that the input ended.
	flushing bool
	// finalized reports that the transcript was handed to the session.
	finalized bool
	// canceled reports that the session was canceled.
	canceled bool
	// timer bounds the drain of the admitted work.
	timer *time.Timer
}

// newEngine creates the engine of a session.
func newEngine(ctx context.Context, opts Options, cfg speech.SessionConfig, sink session.Sink) (session.Engine, error) {
	vadCfg := vad.VADConfig{
		EnterThreshold: float32(opts.VADConfig.EnterThreshold),
		ExitThreshold:  float32(opts.VADConfig.ExitThreshold),
		MinSpeech:      opts.VADConfig.MinSpeech.Std(),
		SilenceEnd:     opts.VADConfig.SilenceEnd.Std(),
		PreRoll:        opts.VADConfig.PreRoll.Std(),
		MaxSegment:     opts.VADConfig.MaxSegment.Std(),
	}
	vadSession, err := opts.VAD.NewSession(ctx, vadCfg)
	if err != nil {
		return nil, err
	}
	caps := vadSession.Capabilities()

	segmentation, err := resolveSegmentation(cfg.Segmentation, caps)
	if err != nil {
		_ = vadSession.Close()
		return nil, err
	}
	if caps.SampleRate != cfg.Format.SampleRate {
		_ = vadSession.Close()
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"pipeline: the detection works at %d Hz but the session runs at %d Hz",
			caps.SampleRate, cfg.Format.SampleRate)
	}

	e := &engine{
		decodeClock: clock.New(),
		opts:        opts,
		cfg:         cfg,
		sink:        sink,
		vad:         vadSession,
		native:      segmentation == speech.SegmentationNative,
		rate:        cfg.Format.SampleRate,
		inflight:    make(map[int]*segment),
		pending:     make(map[int]*decoded),
		nextCommit:  1,
		preview:     newPreviewState(cfg.Preview && segmentation == speech.SegmentationCustom),
	}
	e.ctx, e.cancel = context.WithCancel(context.Background())

	if !e.native {
		segCfg := segmenter.ConfigFromVAD(opts.VADConfig, caps.SampleRate, caps.WindowSamples)
		if err := segCfg.Validate(); err != nil {
			_ = vadSession.Close()
			return nil, err
		}
		segCfg.OnSpeech = func(started bool, sample int64) {
			sink := e.syncSink
			if sink == nil {
				sink = e.sink
			}
			sink.Speech(started, e.baseOffset()+sample)
		}
		if opts.Adaptive != nil {
			controller, err := segmenter.NewAdaptiveController(segmenter.AdaptiveConfig{
				Base:       segCfg,
				Preview:    cfg.Preview,
				MaxBacklog: max(segCfg.MaxSegment, segCfg.SilenceEnd),
			})
			if err != nil {
				_ = vadSession.Close()
				return nil, err
			}
			e.adaptiveSeg = controller
			e.seg = admittedSegmenter{controller}
		} else {
			seg, err := segmenter.New(segCfg)
			if err != nil {
				_ = vadSession.Close()
				return nil, err
			}
			e.seg = seg
		}
	}

	capacity := int(opts.VADConfig.MaxSegment.Std().Seconds()*float64(caps.SampleRate)) +
		int(opts.VADConfig.SilenceEnd.Std().Seconds()*float64(caps.SampleRate))
	if capacity < defaultRingSeconds*caps.SampleRate {
		capacity = defaultRingSeconds * caps.SampleRate
	}
	e.ring = newSampleRing(capacity)
	e.tailCapacity = capacity
	return e, nil
}

// resolveSegmentation resolves the segmentation authority of a session.
//
// An empty or "auto" segmentation follows the order of docs/ASR-VAD.md: the
// per-frame probability selects the custom segmentation, the native
// segmentation of the provider comes second and the per-frame speech flag
// selects the custom segmentation again. A provider that offers none of them
// is refused with UNSUPPORTED: there is no silent fallback.
func resolveSegmentation(requested speech.Segmentation, caps speech.VADCapabilities) (speech.Segmentation, error) {
	switch requested {
	case speech.SegmentationNative:
		if !caps.NativeSegmentation {
			return "", speech.NewError(speech.CodeUnsupported,
				"pipeline: the detection provider does not segment natively")
		}
		return speech.SegmentationNative, nil
	case speech.SegmentationCustom:
		if !caps.FrameProbability && !caps.SpeechDetection {
			return "", speech.NewError(speech.CodeUnsupported,
				"pipeline: the detection provider does not report per-frame decisions")
		}
		return speech.SegmentationCustom, nil
	case "", speech.Segmentation("auto"):
		switch {
		case caps.FrameProbability:
			return speech.SegmentationCustom, nil
		case caps.NativeSegmentation:
			return speech.SegmentationNative, nil
		case caps.SpeechDetection:
			return speech.SegmentationCustom, nil
		default:
			return "", speech.NewError(speech.CodeUnsupported,
				"pipeline: the detection provider cannot segment the audio")
		}
	default:
		return "", speech.NewError(speech.CodeInvalidArgument,
			"pipeline: unknown segmentation %q", requested)
	}
}

// Segmentation returns the segmentation authority of the session.
func (e *engine) Segmentation() speech.Segmentation {
	if e.native {
		return speech.SegmentationNative
	}
	return speech.SegmentationCustom
}

// Streaming returns the streaming behaviour of the session.
//
// The pipeline delivers the result of every segment as soon as it is
// decoded, so an offline model behaves like a simulated streaming one.
func (e *engine) Streaming() speech.Streaming { return speech.StreamingSimulated }

// Audio consumes one admitted chunk of audio.
func (e *engine) Audio(ctx context.Context, chunk session.AudioChunk) error {
	if e.isCanceled() {
		return speech.NewError(speech.CodeCanceled, "pipeline: the session was canceled")
	}
	buf, err := audio.DecodeFrame(speech.AudioFrame{
		Format:      chunk.Format,
		Data:        chunk.Data,
		StartSample: chunk.StartSample,
	})
	if err != nil {
		return err
	}
	if e.inFlight() >= e.opts.MaxPendingSegments {
		// The chunk is not consumed: the caller may send it again.
		return speech.NewError(speech.CodeBackpressure,
			"pipeline: the session %q already has %d segments in flight",
			e.sink.SessionID(), e.inFlight())
	}
	if e.opts.Adaptive != nil {
		load := e.opts.Scheduler.SnapshotAdaptiveLoad()
		state, transitions := e.opts.Adaptive.ObserveAdmission(load, e.sink.Budget().GlobalUtilization())
		e.logAdaptiveTransitions(ctx, transitions)
		if state != scheduler.StateNormal {
			e.stopPreview()
		}
		if state == scheduler.StateOverloaded {
			return speech.NewError(speech.CodeBackpressure, "pipeline: adaptive capacity is overloaded")
		}
		if e.adaptiveSeg != nil {
			e.adaptiveSeg.SetState(state)
		}
	}
	e.setBase(chunk.StartSample)
	e.syncSink = session.OperationSink(ctx, e.sink)
	defer func() { e.syncSink = nil }()
	segments, err := e.segment(ctx, buf)
	if err != nil {
		return &session.CommittedError{Err: err}
	}
	for _, seg := range segments {
		if err := e.submit(seg); err != nil {
			return &session.CommittedError{Err: err}
		}
	}
	e.startPreview()
	return nil
}

// segment turns a chunk of audio into closed segments.
func (e *engine) segment(ctx context.Context, buf speech.AudioBuffer) ([]*segment, error) {
	if e.native {
		return e.segmentNative(ctx, buf)
	}
	return e.segmentCustom(ctx, buf)
}

// segmentCustom cuts the audio with the custom segmenter.
//
// The detection session reports its frames on its own timeline and may report
// a frame that starts in an earlier chunk: the samples of the earlier chunks
// that no frame covered yet stay available, so the chunks a caller feeds may
// have any length.
func (e *engine) segmentCustom(ctx context.Context, buf speech.AudioBuffer) ([]*segment, error) {
	frames, err := e.vad.Process(ctx, buf.Samples)
	if err != nil {
		return nil, err
	}
	// chunkOffset is the offset of the chunk on the timeline of the
	// detection session.
	chunkOffset := buf.StartSample - e.baseOffset()
	window, start := e.customWindow(buf.Samples, chunkOffset)

	var out []*segment
	// covered is the offset of the first sample no frame referred to yet.
	covered := start
	for _, frame := range frames {
		from := frame.StartSample - start
		if from < 0 || from+int64(frame.NumSamples) > int64(len(window)) {
			return nil, speech.NewError(speech.CodeInternal,
				"pipeline: the detection frame %d..%d is no longer buffered",
				frame.StartSample, frame.StartSample+int64(frame.NumSamples))
		}
		samples := window[from : from+int64(frame.NumSamples)]
		closed, err := e.seg.Process(frame, samples)
		if err != nil {
			return nil, err
		}
		for _, seg := range closed {
			out = append(out, e.newSegment(e.baseOffset()+seg.StartSample, e.baseOffset()+seg.EndSample, seg.Samples))
		}
		if end := frame.StartSample + int64(frame.NumSamples); end > covered {
			covered = end
		}
	}
	e.keepCustomTail(window, start, covered)
	return out, nil
}

// customWindow returns the samples a detection frame may refer to: the tail
// of the earlier chunks followed by the samples of this chunk. It also
// returns the offset of the first sample on the timeline of the detection
// session.
//
// A gap between the chunks drops the tail: the samples that are no longer
// buffered cannot be recovered.
func (e *engine) customWindow(samples []float32, chunkOffset int64) ([]float32, int64) {
	e.mu.Lock()
	tail, tailStart := e.customTail, e.customTailStart
	e.mu.Unlock()
	if len(tail) > 0 && tailStart+int64(len(tail)) != chunkOffset {
		tail = nil
	}
	window := make([]float32, 0, len(tail)+len(samples))
	window = append(window, tail...)
	window = append(window, samples...)
	return window, chunkOffset - int64(len(tail))
}

// keepCustomTail keeps the samples of window that no detection frame covered
// yet, so that a frame of a later chunk can still reach them. The tail never
// grows beyond the capacity of the ring.
func (e *engine) keepCustomTail(window []float32, start, covered int64) {
	from := covered - start
	if from < 0 {
		from = 0
	}
	if from > int64(len(window)) {
		from = int64(len(window))
	}
	tail := window[from:]
	tailStart := start + from
	if len(tail) > e.tailCapacity {
		drop := len(tail) - e.tailCapacity
		tail = tail[drop:]
		tailStart += int64(drop)
	}
	e.mu.Lock()
	e.customTail, e.customTailStart = tail, tailStart
	e.mu.Unlock()
}

// segmentNative takes the closed segments of a native detection provider.
func (e *engine) segmentNative(ctx context.Context, buf speech.AudioBuffer) ([]*segment, error) {
	if e.nativeErr != nil {
		return nil, e.nativeErr
	}
	e.ring.push(buf.Samples, buf.StartSample)
	if err := e.vad.Feed(ctx, buf.Samples); err != nil {
		return nil, err
	}
	segments, err := e.drainNative(ctx)
	// Once Feed succeeds, the provider has advanced. Preserve a drain
	// failure so a retry or Finish cannot conceal discarded speech.
	e.nativeErr = err
	return segments, err
}

// Flush ends the input and starts the drain of the admitted work.
func (e *engine) Flush(ctx context.Context) error {
	if e.isCanceled() {
		return speech.NewError(speech.CodeCanceled, "pipeline: the session was canceled")
	}
	e.stopPreview()
	e.syncSink = session.OperationSink(ctx, e.sink)
	defer func() { e.syncSink = nil }()
	// Finish cancellation stops the caller's wait, not the actor-owned flush.
	// Preserve operation effects while allowing the VAD to finish and drain.
	segments, err := e.flushSegments(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	for _, seg := range segments {
		if err := e.submit(seg); err != nil {
			return err
		}
	}
	e.mu.Lock()
	e.flushing = true
	e.mu.Unlock()
	e.startDrainTimer()
	e.maybeFinalize(session.OperationSink(ctx, e.sink))
	return nil
}

// flushSegments closes the segmentation and returns the trailing segments.
func (e *engine) flushSegments(ctx context.Context) ([]*segment, error) {
	if e.native {
		if e.nativeErr != nil {
			return nil, e.nativeErr
		}
		if err := e.vad.Flush(ctx); err != nil {
			return nil, err
		}
		return e.drainNative(ctx)
	}
	closed, err := e.seg.Flush()
	if err != nil {
		return nil, err
	}
	var out []*segment
	for _, seg := range closed {
		out = append(out, e.newSegment(e.baseOffset()+seg.StartSample, e.baseOffset()+seg.EndSample, seg.Samples))
	}
	return out, nil
}

// submit queues the decoding of a segment on the heavy lane.
func (e *engine) submit(seg *segment) error {
	bytes := int64(len(seg.samples)) * 4
	lease, err := e.sink.Budget().Reserve(bytes, resource.CategoryPending)
	if err != nil {
		return err
	}
	seg.lease = lease
	seg.result, err = reserveResult(e.sink, maxASRResultBytes)
	if err != nil {
		lease.Release()
		seg.lease = nil
		return err
	}

	e.mu.Lock()
	e.inflight[seg.id] = seg
	e.outstanding++
	e.mu.Unlock()

	handle, err := e.opts.Scheduler.Submit(e.ctx, scheduler.Task{
		ID:           fmt.Sprintf("%s#%d", e.sink.SessionID(), seg.id),
		Lane:         scheduler.LaneHeavy,
		Priority:     e.opts.DecodePriority,
		SessionID:    e.sink.SessionID(),
		AudioSeconds: float64(len(seg.samples)) / float64(e.rate),
		Run: func(runCtx context.Context) error {
			return e.decode(runCtx, seg)
		},
	})
	if err != nil {
		e.mu.Lock()
		delete(e.inflight, seg.id)
		e.outstanding--
		// The lease is released under the lock for the same reason as in
		// commit: the session must not observe that every segment was
		// committed while it still holds the bytes of that segment.
		lease.Release()
		seg.lease = nil
		if seg.result != nil {
			seg.result.Release()
			seg.result = nil
		}
		e.mu.Unlock()
		return err
	}
	e.mu.Lock()
	seg.handle = handle
	reserved := seg.result != nil
	e.mu.Unlock()
	if reserved {
		go e.watchQueuedSegment(handle, seg)
	}
	return nil
}

// A scheduler can discard a queued task without calling Run. Its reservation
// is released and the already-admitted audio fails the session in that case.
func (e *engine) watchQueuedSegment(handle scheduler.Handle, seg *segment) {
	<-handle.Done()
	if handle.Started() {
		return
	}
	err := handle.Err()
	if err == nil {
		return
	}
	e.mu.Lock()
	if e.canceled || e.inflight[seg.id] != seg {
		e.mu.Unlock()
		return
	}
	delete(e.inflight, seg.id)
	e.outstanding--
	if seg.lease != nil {
		seg.lease.Release()
		seg.lease = nil
	}
	if seg.result != nil {
		seg.result.Release()
		seg.result = nil
	}
	e.mu.Unlock()
	e.sink.Fail(err)
}

const maxASRResultBytes = 64 * 1024
const maxASRResults = 256

// asrResultBudget bounds one provider work unit before results are retained.
type asrResultBudget struct {
	count int
	words int
	bytes int
}

func (b *asrResultBudget) add(results []asr.SegmentResult) error {
	if len(results) > maxASRResults-b.count {
		return speech.NewError(speech.CodeResourceExhausted, "pipeline: ASR result limit exceeded")
	}
	for i := range results {
		result := &results[i]
		if len(result.Text) > maxASRResultBytes-b.bytes {
			return speech.NewError(speech.CodeResourceExhausted, "pipeline: ASR result limit exceeded")
		}
		b.bytes += len(result.Text)
		if len(result.Language) > maxASRResultBytes-b.bytes {
			return speech.NewError(speech.CodeResourceExhausted, "pipeline: ASR result limit exceeded")
		}
		b.bytes += len(result.Language)
		if result.Words != nil {
			if len(result.Words.Words) > speech.MaxTimedWords-b.words {
				return speech.NewError(speech.CodeResourceExhausted, "pipeline: ASR result limit exceeded")
			}
			for _, word := range result.Words.Words {
				if len(word.Word) > maxASRResultBytes-b.bytes {
					return speech.NewError(speech.CodeResourceExhausted, "pipeline: ASR result limit exceeded")
				}
				b.bytes += len(word.Word)
			}
			b.words += len(result.Words.Words)
		}
	}
	b.count += len(results)
	return nil
}

// decode recognises one segment. It runs in a scheduler task.
func (e *engine) decode(runCtx context.Context, seg *segment) error {
	e.mu.Lock()
	if e.canceled {
		e.mu.Unlock()
		return speech.NewError(speech.CodeCanceled, "pipeline: session canceled")
	}
	seg.running = true
	e.mu.Unlock()
	res, err := e.decodeAudio(runCtx, seg)
	e.mu.Lock()
	seg.running = false
	canceled := e.canceled
	if canceled {
		if seg.lease != nil {
			seg.lease.Release()
			seg.lease = nil
		}
		if seg.result != nil {
			seg.result.Release()
			seg.result = nil
		}
	}
	e.mu.Unlock()
	if canceled {
		return speech.NewError(speech.CodeCanceled, "pipeline: session canceled")
	}
	if err != nil {
		e.sink.Fail(err)
		return err
	}
	e.commit(seg, res)
	return nil
}

// decodeAudio recognises one segment and returns its result.
//
// The in-flight lease is released before the result is committed: the
// provider holds the audio only while it decodes it. The lease of the
// pending bytes is released by the commit.
func (e *engine) decodeAudio(runCtx context.Context, seg *segment) (asr.SegmentResult, error) {
	lease, err := e.sink.Budget().ReserveInFlight(int64(len(seg.samples)) * 4)
	if err != nil {
		return asr.SegmentResult{}, err
	}
	defer lease.Release()

	audioSeconds := float64(len(seg.samples)) / float64(e.rate)
	deadline := scheduler.DecodeDeadline(e.opts.decodeTimeout(), audioSeconds)
	ctx, cancel := context.WithTimeout(runCtx, deadline)
	defer cancel()
	stop := context.AfterFunc(e.ctx, cancel)
	defer stop()

	// The provider may ignore cancellation. Report the deadline independently,
	// while the scheduler task retains its leases until Decode actually returns.
	var deadlineMu sync.Mutex
	finished := false
	deadlineErr := speech.NewError(speech.CodeDeadlineExceeded, "pipeline: decode deadline exceeded")
	stopDeadline := context.AfterFunc(ctx, func() {
		deadlineMu.Lock()
		defer deadlineMu.Unlock()
		if !finished && ctx.Err() == context.DeadlineExceeded && runCtx.Err() == nil && e.ctx.Err() == nil {
			e.sink.Fail(deadlineErr)
		}
	})
	defer stopDeadline()

	buf := speech.AudioBuffer{
		Format: speech.AudioFormat{
			Encoding:   speech.EncodingFloat32,
			SampleRate: e.rate,
			Channels:   1,
		},
		Samples:     seg.samples,
		StartSample: seg.start,
	}
	decodeOpts := asr.DecodeOptions{Language: e.opts.Language, WordTimestamps: e.cfg.WordTimestamps}
	start := e.decodeClock.Now()
	res, err := e.opts.ASR.Decode(ctx, buf, decodeOpts)
	elapsed := e.decodeClock.Now().Sub(start)
	deadlineMu.Lock()
	finished = true
	ctxErr := ctx.Err()
	deadlineMu.Unlock()
	if ctxErr == context.DeadlineExceeded && runCtx.Err() == nil {
		return asr.SegmentResult{}, deadlineErr
	}
	if err == nil && ctxErr == nil && e.ctx.Err() == nil {
		if ewma, ok := e.opts.Scheduler.RecordDecodeRTF(elapsed, audioSeconds); ok && e.opts.Adaptive != nil {
			pending, age := e.opts.Scheduler.AdaptiveLoad()
			_, transitions := e.opts.Adaptive.Observe(scheduler.AdaptiveInput{
				RTFEWMA: ewma, PendingAudio: pending, QueueAge: age,
				BufferUtil: e.sink.Budget().GlobalUtilization(),
			})
			e.logAdaptiveTransitions(ctx, transitions)
		}
	}
	if err != nil {
		return asr.SegmentResult{}, err
	}
	var budget asrResultBudget
	if err := budget.add([]asr.SegmentResult{res}); err != nil {
		return asr.SegmentResult{}, err
	}
	if e.cfg.WordTimestamps {
		if err := validateDecodedWords(buf, res); err != nil {
			return asr.SegmentResult{}, err
		}
	}
	return res, nil
}

func (e *engine) logAdaptiveTransitions(ctx context.Context, transitions []scheduler.Transition) {
	if e.opts.AdaptiveLogger == nil {
		return
	}
	for _, transition := range transitions {
		e.opts.AdaptiveLogger.InfoContext(ctx, "adaptive state changed",
			"from", transition.From.String(), "to", transition.To.String(), "reason", transition.Reason)
	}
}

// commit stores the result of a decoding and commits the results that are
// ready. The finals of a session are always committed in the order of the
// segments.
func (e *engine) commit(seg *segment, res asr.SegmentResult) {
	e.mu.Lock()
	reserved := seg.result != nil
	e.mu.Unlock()
	if reserved {
		e.commitReserved(seg, res)
		return
	}
	e.mu.Lock()
	if e.canceled || e.finalized {
		e.mu.Unlock()
		return
	}
	e.pending[seg.id] = &decoded{seg: seg, res: res}
	if e.delivering {
		e.mu.Unlock()
		return
	}
	e.delivering = true
	e.mu.Unlock()

	for {
		e.mu.Lock()
		if e.canceled || e.finalized {
			e.delivering = false
			e.mu.Unlock()
			return
		}
		var ready []speech.Segment
		completed := 0
		for {
			d, ok := e.pending[e.nextCommit]
			if !ok {
				break
			}
			delete(e.pending, e.nextCommit)
			e.nextCommit++
			completed++
			delete(e.inflight, d.seg.id)
			if d.seg.lease != nil {
				d.seg.lease.Release()
				d.seg.lease = nil
			}
			if strings.TrimSpace(d.res.Text) == "" {
				continue
			}
			if e.cfg.WordTimestamps && d.res.Words != nil {
				if err := e.validateNextWordsLocked(d.res.Words.Words); err != nil {
					e.delivering = false
					e.mu.Unlock()
					e.sink.Fail(err)
					return
				}
			}
			committed := speech.Segment{SegmentID: d.seg.id, Revision: 1, StartSample: d.seg.start, EndSample: d.seg.end, Text: d.res.Text, Language: d.res.Language}
			e.committed = append(e.committed, committed)
			if d.res.Words != nil {
				e.appendWordsLocked(d.res.Words.Words)
			}
			ready = append(ready, committed)
		}
		if completed == 0 {
			e.delivering = false
			e.mu.Unlock()
			e.maybeFinalize(e.sink)
			return
		}
		e.mu.Unlock()
		// No engine lock is held while delivering or waiting on the actor.
		for _, item := range ready {
			if err := e.sink.Segment(item); err != nil {
				return
			}
		}

		e.mu.Lock()
		e.outstanding -= completed
		e.mu.Unlock()
	}
}

// commitReserved publishes each result through the slot reserved before its
// decode was submitted. The slot and audio lease remain held until the actor
// processes the batch. No heavy-lane task waits for the actor.
func (e *engine) commitReserved(seg *segment, res asr.SegmentResult) {
	e.mu.Lock()
	if e.canceled || e.finalized {
		e.mu.Unlock()
		return
	}
	e.pending[seg.id] = &decoded{seg: seg, res: res}
	if e.delivering {
		e.mu.Unlock()
		return
	}
	e.delivering = true
	for {
		d, ok := e.pending[e.nextCommit]
		if !ok {
			e.delivering = false
			e.mu.Unlock()
			return
		}
		delete(e.pending, e.nextCommit)
		e.nextCommit++
		var output *speech.Segment
		if strings.TrimSpace(d.res.Text) != "" {
			if e.cfg.WordTimestamps && d.res.Words != nil {
				if err := e.validateNextWordsLocked(d.res.Words.Words); err != nil {
					e.delivering = false
					e.mu.Unlock()
					e.sink.Fail(err)
					return
				}
			}
			item := speech.Segment{SegmentID: d.seg.id, Revision: 1, StartSample: d.seg.start, EndSample: d.seg.end, Text: d.res.Text, Language: d.res.Language}
			e.committed = append(e.committed, item)
			if d.res.Words != nil {
				e.appendWordsLocked(d.res.Words.Words)
			}
			output = &item
		}
		slot := d.seg.result
		e.mu.Unlock()
		err := slot.Publish(func(sink session.Sink) {
			if output != nil {
				_ = sink.Segment(*output)
			}
			e.mu.Lock()
			delete(e.inflight, d.seg.id)
			if d.seg.lease != nil {
				d.seg.lease.Release()
				d.seg.lease = nil
			}
			d.seg.result = nil
			e.outstanding--
			e.mu.Unlock()
			e.maybeFinalize(sink)
		})
		if err != nil {
			e.mu.Lock()
			e.delivering = false
			e.mu.Unlock()
			return
		}
		e.mu.Lock()
		if e.canceled || e.finalized {
			e.delivering = false
			e.mu.Unlock()
			return
		}
	}
}

// maybeFinalize hands the transcript to the session when the input ended and
// every admitted work was committed.
func (e *engine) maybeFinalize(sink session.Sink) {
	e.mu.Lock()
	if !e.flushing || e.outstanding > 0 || e.finalized || e.canceled {
		e.mu.Unlock()
		return
	}
	e.finalized = true
	committed := make([]speech.Segment, len(e.committed))
	copy(committed, e.committed)
	words := make([]speech.Word, len(e.committedWords))
	copy(words, e.committedWords)
	overflow := e.wordOverflow
	timer := e.timer
	e.timer = nil
	e.mu.Unlock()

	if timer != nil {
		timer.Stop()
	}
	if overflow {
		sink.Fail(speech.NewError(speech.CodeResourceExhausted,
			"pipeline: word timestamp payload exceeds limit"))
		return
	}
	e.finalize(committed, words, sink)
}

// finalize assembles the raw text and applies the text policy.
func (e *engine) finalize(committed []speech.Segment, words []speech.Word, sink session.Sink) {
	mode := e.cfg.Mode
	if mode == "" {
		mode = speech.ModeRaw
	}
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
	if e.cfg.WordTimestamps {
		result.Words = append([]speech.Word{}, words...)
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
	e.rewrite(result, raw, mode, in, sink)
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
func (e *engine) rewrite(result speech.Transcript, raw string, mode speech.Mode, in transcript.Input, sink session.Sink) {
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

// Cancel discards the pending work of the pipeline.
func (e *engine) Cancel() {
	e.mu.Lock()
	if e.canceled {
		e.mu.Unlock()
		return
	}
	e.canceled = true
	e.preview.cancel()
	if e.previewJob != nil {
		e.previewJob.Cancel()
	}
	e.finalized = true
	handles := make([]scheduler.Handle, 0, len(e.inflight))
	for _, seg := range e.inflight {
		if seg.handle != nil {
			handles = append(handles, seg.handle)
		}
	}
	leases := make([]speech.BufferLease, 0, len(e.inflight))
	for _, seg := range e.inflight {
		if !seg.running && seg.lease != nil {
			leases = append(leases, seg.lease)
			seg.lease = nil
		}
		if !seg.running && seg.result != nil {
			seg.result.Release()
			seg.result = nil
		}
	}
	e.inflight = make(map[int]*segment)
	e.pending = make(map[int]*decoded)
	e.committed = nil
	e.committedWords = nil
	e.committedWordBytes = 0
	e.wordOverflow = false
	timer := e.timer
	e.timer = nil
	e.mu.Unlock()

	for _, handle := range handles {
		handle.Cancel()
	}
	for _, lease := range leases {
		lease.Release()
	}
	if timer != nil {
		timer.Stop()
	}
	e.cancel()
}

// Close releases the resources of the pipeline.
func (e *engine) Close() error {
	e.Cancel()
	e.waitPreview()
	return e.vad.Close()
}

// startDrainTimer bounds the drain of the admitted work.
func (e *engine) startDrainTimer() {
	remaining := e.remainingAudio()
	deadline := scheduler.FinishDrainDeadline(e.opts.drainTimeout(), remaining)
	timer := time.AfterFunc(deadline, func() {
		e.mu.Lock()
		finalized := e.finalized
		canceled := e.canceled
		e.mu.Unlock()
		if finalized || canceled {
			return
		}
		e.sink.Fail(speech.NewError(speech.CodeDeadlineExceeded,
			"pipeline: the drain of the session %q timed out", e.sink.SessionID()))
	})
	e.mu.Lock()
	if e.timer != nil {
		e.timer.Stop()
	}
	e.timer = timer
	e.mu.Unlock()
}

// remainingAudio returns the number of seconds of audio that are not
// committed yet.
func (e *engine) remainingAudio() float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	var samples int64
	for _, seg := range e.inflight {
		samples += int64(len(seg.samples))
	}
	return float64(samples) / float64(e.rate)
}

// newSegment creates a segment with the next identifier.
func (e *engine) newSegment(start, end int64, samples []float32) *segment {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.nextID++
	e.preview.end(e.nextID)
	if e.previewJob != nil {
		e.previewJob.Cancel()
	}
	return &segment{id: e.nextID, start: start, end: end, samples: samples}
}

// inFlight returns the number of segments that were not committed yet.
func (e *engine) inFlight() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.outstanding
}

// isCanceled reports whether the pipeline was canceled.
func (e *engine) isCanceled() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.canceled
}

// baseOffset returns the offset of the first sample handed to the detection
// session.
func (e *engine) baseOffset() int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.base
}

// setBase records the offset of the first sample handed to the detection
// session.
func (e *engine) setBase(start int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.baseSet {
		e.base = start
		e.baseSet = true
	}
}

// decodeTimeout returns the decode deadline configuration.
func (o Options) decodeTimeout() config.AudioTimeout {
	if o.DecodeTimeout == (config.AudioTimeout{}) {
		return config.AudioTimeout{
			Base:           config.Duration(defaultDecodeBase),
			PerAudioSecond: config.Duration(defaultDecodePerSecond),
			Max:            config.Duration(defaultDecodeMax),
		}
	}
	return o.DecodeTimeout
}

// drainTimeout returns the drain deadline configuration.
func (o Options) drainTimeout() config.AudioTimeout {
	if o.FinishDrainTimeout == (config.AudioTimeout{}) {
		return config.AudioTimeout{
			Base:           config.Duration(defaultDrainBase),
			PerAudioSecond: config.Duration(defaultDrainPerSecond),
			Max:            config.Duration(defaultDrainMax),
		}
	}
	return o.FinishDrainTimeout
}
