package pipeline

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/session"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

type logCapture struct {
	mu       sync.Mutex
	records  []slog.Record
	contexts []context.Context
}

func (h *logCapture) Enabled(context.Context, slog.Level) bool { return true }
func (h *logCapture) Handle(ctx context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	h.contexts = append(h.contexts, ctx)
	return nil
}
func (h *logCapture) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *logCapture) WithGroup(string) slog.Handler      { return h }
func (h *logCapture) snapshot() ([]slog.Record, []context.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]slog.Record(nil), h.records...), append([]context.Context(nil), h.contexts...)
}

type completionSink struct {
	*rtfSink
	done chan struct{}
}

func (s *completionSink) Complete(tr speech.Transcript) { s.rtfSink.Complete(tr); close(s.done) }

func TestAdaptiveTransitionLogging(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(map[bool]string{true: "logger", false: "nil"}[enabled], func(t *testing.T) {
			c := mock.NewFakeClock(time.Unix(0, 0))
			sched := observationScheduler(t, c)
			model := &rtfASR{fn: func(context.Context) error { c.Advance(time.Millisecond); return nil }}
			e := rtfEngine(t, sched, c, model, 1<<20)
			thresholds := observationAdaptive(c).Thresholds()
			thresholds.RecoverConsecutive = 1
			a := scheduler.NewAdaptive(thresholds, c)
			e.opts.Adaptive = a
			e.opts.MaxPendingSegments = defaultMaxPendingSegments
			capture := &logCapture{}
			if enabled {
				e.opts.AdaptiveLogger = slog.New(capture)
			}
			old := e.vad
			t.Cleanup(func() {
				if err := old.Close(); err != nil {
					t.Error(err)
				}
			})
			e.native = true
			e.vad = &scriptedNative{tail: []speech.VADSegment{{StartSample: 0, EndSample: 512, Speech: true}}}
			sink := &completionSink{rtfSink: e.sink.(*rtfSink), done: make(chan struct{})}
			e.sink = sink
			type key struct{}
			ctx := context.WithValue(context.Background(), key{}, "feed")
			f := pcm(512, 1000)
			chunk := session.AudioChunk{Format: f.Format, Data: f.Data}
			if err := e.Audio(ctx, chunk); err != nil {
				t.Fatal(err)
			}
			lease, err := sink.budget.Reserve(900000, resource.CategoryPending)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(lease.Release)
			for i := 0; i < 2; i++ {
				if err := e.Audio(ctx, chunk); speech.CodeOf(err) != speech.CodeBackpressure {
					t.Fatalf("rejection: %v", err)
				}
			}
			if a.State() != scheduler.StateOverloaded {
				t.Fatalf("state: %v", a.State())
			}
			records, _ := capture.snapshot()
			if enabled && len(records) != 1 {
				t.Fatalf("pressure logs: %d", len(records))
			}
			if !enabled && len(records) != 0 {
				t.Fatal("nil logger emitted")
			}
			lease.Release()
			c.Advance(time.Minute)
			if err := e.Flush(context.Background()); err != nil {
				t.Fatal(err)
			}
			select {
			case <-sink.done:
			case <-time.After(5 * time.Second):
				t.Fatal("decode did not finish")
			}
			if a.State() != scheduler.StateDegraded {
				t.Fatalf("recovery state: %v", a.State())
			}
			records, contexts := capture.snapshot()
			if !enabled {
				if len(records) != 0 {
					t.Fatal("nil logger emitted")
				}
				return
			}
			if len(records) != 2 {
				t.Fatalf("records: %d", len(records))
			}
			wants := []map[string]string{{"from": "NORMAL", "to": "OVERLOADED", "reason": "buffer_util"}, {"from": "OVERLOADED", "to": "DEGRADED", "reason": "recovery"}}
			for i, r := range records {
				attrs := map[string]string{}
				r.Attrs(func(a slog.Attr) bool { attrs[a.Key] = a.Value.String(); return true })
				if r.Level != slog.LevelInfo || r.Message != "adaptive state changed" || r.NumAttrs() != 3 || !reflect.DeepEqual(attrs, wants[i]) {
					t.Fatalf("record %d: %+v attrs=%v", i, r, attrs)
				}
			}
			if contexts[0].Value(key{}) != "feed" {
				t.Fatal("feed context not propagated")
			}
		})
	}
}

func TestAdaptiveFailedDecodeDoesNotLog(t *testing.T) {
	c := mock.NewFakeClock(time.Unix(0, 0))
	s := observationScheduler(t, c)
	decodeErr := errors.New("failed")
	e := rtfEngine(t, s, c, &rtfASR{fn: func(context.Context) error {
		c.Advance(time.Millisecond)
		return decodeErr
	}}, 1<<20)
	e.opts.Adaptive = observationAdaptive(c)
	capture := &logCapture{}
	e.opts.AdaptiveLogger = slog.New(capture)
	lease, err := e.sink.(*rtfSink).budget.Reserve(900000, resource.CategoryPending)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lease.Release)
	if _, err := e.decodeAudio(context.Background(), &segment{samples: make([]float32, 16000)}); !errors.Is(err, decodeErr) {
		t.Fatalf("expected ASR failure, got %v", err)
	}
	if state := e.opts.Adaptive.State(); state != scheduler.StateNormal {
		t.Fatalf("failed Decode changed adaptive state to %v", state)
	}
	records, _ := capture.snapshot()
	if len(records) != 0 {
		t.Fatalf("failure logs: %d", len(records))
	}
}
