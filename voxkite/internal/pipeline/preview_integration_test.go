package pipeline

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/segmenter"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
	"github.com/ipadroid/voxkite/providers/mock"
)

type closingVAD struct{ vad.VADSession }

func (closingVAD) Close() error { return nil }

type prefixFixture struct {
	samples []float32
	start   int64
}

func (p *prefixFixture) Process(speech.VADFrame, []float32) ([]segmenter.Segment, error) {
	return nil, nil
}
func (p *prefixFixture) Flush() ([]segmenter.Segment, error) { return nil, nil }
func (p *prefixFixture) PreviewPrefix(n int) (int64, []float32) {
	if len(p.samples) > n {
		return p.start, p.samples[:n]
	}
	return p.start, p.samples
}

type previewSink struct {
	recordingSink
	budget  *resource.SessionBudget
	partial chan speech.Segment
}

func (s *previewSink) Budget() *resource.SessionBudget { return s.budget }

func (s *previewSink) Partial(seg speech.Segment) error {
	select {
	case s.partial <- seg:
	default:
	}
	return nil
}

func TestPipelinePreviewLifecycle(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	model := &previewModel{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
		close(entered)
		<-release
		return asr.SegmentResult{Text: "raw", Language: "zh"}, nil
	}}
	opts, budget, sb := previewRig(t, 1<<20, model)
	sink := &previewSink{budget: sb, partial: make(chan speech.Segment, 2)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prefix := &prefixFixture{samples: make([]float32, 8000), start: 7}
	e := &engine{opts: opts, cfg: speech.SessionConfig{Preview: true}, sink: sink, ctx: ctx, cancel: cancel, seg: prefix, vad: closingVAD{}, rate: 8000, base: 100, preview: newPreviewState(true)}
	e.startPreview()
	previewWait(t, entered)
	e.startPreview()
	done := make(chan struct{})
	go func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("closed before provider returned")
	case <-time.After(30 * time.Millisecond):
	}
	unblock()
	previewWait(t, done)
	select {
	case p := <-sink.partial:
		t.Fatalf("late partial: %+v", p)
	default:
	}
	if budget.Snapshot().UsedBytes != 0 {
		t.Fatal("preview budget leaked")
	}
}

func TestPipelinePreviewBoundedAndSegmentIDs(t *testing.T) {
	calls := make(chan speech.AudioBuffer, 4)
	model := &previewModel{fn: func(_ context.Context, b speech.AudioBuffer, _ asr.DecodeOptions) (asr.SegmentResult, error) {
		calls <- b
		return asr.SegmentResult{Text: " raw ", Language: "zh"}, nil
	}}
	opts, _, sb := previewRig(t, 1<<20, model)
	sink := &previewSink{budget: sb, partial: make(chan speech.Segment, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &prefixFixture{samples: make([]float32, 7999), start: 7}
	e := &engine{opts: opts, cfg: speech.SessionConfig{Preview: true}, sink: sink, ctx: ctx, cancel: cancel, seg: p, rate: 8000, base: 100, preview: newPreviewState(true)}
	e.startPreview()
	select {
	case <-calls:
		t.Fatal("short prefix decoded")
	default:
	}
	p.samples = make([]float32, 9000)
	e.startPreview()
	var first speech.Segment
	select {
	case first = <-sink.partial:
	case <-time.After(3 * time.Second):
		t.Fatal("no partial")
	}
	if first.SegmentID != 1 || first.Revision != 1 || first.StartSample != 107 || first.EndSample != 8107 || first.Text != " raw " || first.Language != "zh" {
		t.Fatalf("partial: %+v", first)
	}
	e.startPreview()
	seg := e.newSegment(107, 9100, nil)
	if seg.id != first.SegmentID || seg.start != first.StartSample {
		t.Fatalf("final mismatch: %+v", seg)
	}
	p.start = 9000
	e.startPreview()
	select {
	case second := <-sink.partial:
		if second.SegmentID != 2 || second.StartSample != 9100 || second.Revision != 1 {
			t.Fatalf("second: %+v", second)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no second partial")
	}
	if len(calls) != 2 {
		t.Fatalf("calls=%d", len(calls))
	}
	e.Cancel()
	e.waitPreview()
}

func TestPipelinePreviewOptInAndFailure(t *testing.T) {
	for _, mode := range []string{"disabled", "native", "failure"} {
		t.Run(mode, func(t *testing.T) {
			calls := make(chan struct{}, 2)
			model := &previewModel{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
				calls <- struct{}{}
				return asr.SegmentResult{}, context.DeadlineExceeded
			}}
			opts, _, sb := previewRig(t, 1<<20, model)
			sink := &previewSink{budget: sb, partial: make(chan speech.Segment, 2)}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			e := &engine{opts: opts, cfg: speech.SessionConfig{Preview: mode != "disabled"}, native: mode == "native", sink: sink, ctx: ctx, cancel: cancel, seg: &prefixFixture{samples: make([]float32, 8000)}, rate: 8000, preview: newPreviewState(true)}
			e.startPreview()
			if mode == "failure" {
				select {
				case <-calls:
				case <-time.After(3 * time.Second):
					t.Fatal("no decode")
				}
				e.waitPreview()
				e.startPreview()
				select {
				case <-sink.partial:
					t.Fatal("failed decode published")
				default:
				}
			} else {
				select {
				case <-calls:
					t.Fatal("unexpected decode")
				default:
				}
			}
			e.Cancel()
			e.waitPreview()
		})
	}
}

func TestPipelinePreviewRealSegmentation(t *testing.T) {
	decoded := make(chan struct{}, 4)
	model := &previewModel{fn: func(_ context.Context, b speech.AudioBuffer, _ asr.DecodeOptions) (asr.SegmentResult, error) {
		decoded <- struct{}{}
		if len(b.Samples) == 16000 {
			return asr.SegmentResult{Text: "preview", Language: "en"}, nil
		}
		return asr.SegmentResult{Text: "final", Language: "en"}, nil
	}}
	r := newRig(t, rigOptions{cfg: speech.SessionConfig{Preview: true}, vad: mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(40, 20)}, tweak: func(o *Options) { o.ASR = model }})
	if err := r.session.Feed(context.Background(), pcm(35*windowSamples, 1000)); err != nil {
		t.Fatal(err)
	}
	previewWait(t, decoded)
	deadline := time.After(3 * time.Second)
	var partial speech.Segment
	for partial.Text == "" {
		for _, ev := range r.collected() {
			if ev.Type == speech.EventTranscriptPartial {
				partial = ev.Payload.(speech.Segment)
			}
		}
		if partial.Text != "" {
			break
		}
		select {
		case <-deadline:
			t.Fatal("partial missing")
		case <-time.After(time.Millisecond):
		}
	}
	if err := r.session.Feed(context.Background(), pcm(25*windowSamples, 1000)); err != nil {
		t.Fatal(err)
	}
	tr, err := r.session.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r.waitDone(t)
	if len(tr.Segments) != 1 || tr.RawText != "final" || partial.Text != "preview" || partial.SegmentID != tr.Segments[0].SegmentID || partial.StartSample != tr.Segments[0].StartSample || partial.EndSample-partial.StartSample != 16000 || partial.Revision != 1 {
		t.Fatalf("partial=%+v final=%+v", partial, tr)
	}
}

func TestPipelineFinishAfterSkippedPreview(t *testing.T) {
	for _, scenario := range []string{"busy", "decode-failure"} {
		t.Run(scenario, func(t *testing.T) {
			var previews, finals atomic.Int32
			attempted := make(chan struct{}, 1)
			model := &previewModel{fn: func(_ context.Context, b speech.AudioBuffer, _ asr.DecodeOptions) (asr.SegmentResult, error) {
				if len(b.Samples) == 16000 {
					if previews.Add(1) == 1 {
						attempted <- struct{}{}
					}
					return asr.SegmentResult{}, errors.New("preview decode failed")
				}
				finals.Add(1)
				return asr.SegmentResult{Text: "final", Language: "en"}, nil
			}}
			r := newRig(t, rigOptions{
				cfg:   speech.SessionConfig{Preview: true},
				vad:   mock.VADOptions{Mode: mock.VADFrameProbability, Script: speechScript(40, 20)},
				tweak: func(o *Options) { o.ASR = model },
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if scenario == "busy" {
				occupied, release := make(chan struct{}), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(release) })
				defer unblock()
				h, err := r.scheduler.Submit(ctx, scheduler.Task{
					ID: "occupied", Lane: scheduler.LaneHeavy, Run: func(ctx context.Context) error {
						close(occupied)
						select {
						case <-release:
							return nil
						case <-ctx.Done():
							return ctx.Err()
						}
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				previewWait(t, occupied)
				if err := r.session.Feed(ctx, pcm(35*windowSamples, 1000)); err != nil {
					t.Fatal(err)
				}
				if stats := r.scheduler.Stats(); stats.Rejected != 1 || stats.HeavyQueued != 0 {
					t.Fatalf("preview was not rejected on the busy lane: %+v", stats)
				}
				unblock()
				previewWait(t, h.Done())
			} else {
				if err := r.session.Feed(ctx, pcm(35*windowSamples, 1000)); err != nil {
					t.Fatal(err)
				}
				previewWait(t, attempted)
			}

			if err := r.session.Feed(ctx, pcm(25*windowSamples, 1000)); err != nil {
				t.Fatal(err)
			}
			result, err := r.session.Finish(ctx)
			if err != nil {
				t.Fatal(err)
			}
			r.waitDone(t)
			if result.RawText != "final" || len(result.Segments) != 1 || finals.Load() != 1 {
				t.Fatalf("final=%+v final decodes=%d", result, finals.Load())
			}
			if scenario == "busy" && previews.Load() != 0 || scenario == "decode-failure" && previews.Load() != 1 {
				t.Fatalf("preview decodes=%d", previews.Load())
			}
			for _, event := range r.collected() {
				if event.Type == speech.EventTranscriptPartial || event.Type == speech.EventError {
					t.Fatalf("unexpected event %s", event.Type)
				}
			}
		})
	}
}

func TestPipelinePreviewAdaptiveGate(t *testing.T) {
	thresholds, err := scheduler.ThresholdsFromConfig(config.Default().Adaptive)
	if err != nil {
		t.Fatal(err)
	}
	adaptive := scheduler.NewAdaptive(thresholds, clock.New())
	state, _ := adaptive.ObservePressure(0, 0, 1)
	if state == scheduler.StateNormal {
		t.Fatal("pressure did not change adaptive state")
	}
	model := &previewModel{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
		t.Error("non-normal decode")
		return asr.SegmentResult{}, nil
	}}
	opts, _, sb := previewRig(t, 1<<20, model)
	opts.Adaptive = adaptive
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e := &engine{opts: opts, cfg: speech.SessionConfig{Preview: true}, sink: &previewSink{budget: sb, partial: make(chan speech.Segment, 1)}, ctx: ctx, cancel: cancel, seg: &prefixFixture{samples: make([]float32, 8000)}, rate: 8000, preview: newPreviewState(true)}
	e.startPreview()
	if e.previewJob != nil {
		t.Fatal("non-normal task submitted")
	}
	e.Cancel()
}

func TestPipelinePreviewDropsClosedSegment(t *testing.T) {
	for _, how := range []string{"segment", "flush", "cancel"} {
		t.Run(how, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			model := &previewModel{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
				close(entered)
				<-release
				return asr.SegmentResult{Text: "late"}, nil
			}}
			opts, b, sb := previewRig(t, 1<<20, model)
			sink := &previewSink{budget: sb, partial: make(chan speech.Segment, 1)}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			e := &engine{opts: opts, cfg: speech.SessionConfig{Preview: true}, sink: sink, ctx: ctx, cancel: cancel, seg: &prefixFixture{samples: make([]float32, 8000)}, rate: 8000, preview: newPreviewState(true)}
			e.startPreview()
			previewWait(t, entered)
			switch how {
			case "segment":
				e.newSegment(0, 8000, nil)
			case "flush":
				e.stopPreview()
			case "cancel":
				e.Cancel()
			}
			unblock()
			e.waitPreview()
			select {
			case got := <-sink.partial:
				t.Fatalf("late partial %+v", got)
			default:
			}
			if b.Snapshot().UsedBytes != 0 {
				t.Fatal("budget leaked")
			}
			e.Cancel()
		})
	}
}
