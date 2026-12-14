package pipeline

import (
	"context"
	"errors"
	"testing"

	"github.com/ipadroid/voxkite/internal/session"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/speech"
)

var errReservation = errors.New("reservation refused")

type weightedTestSink struct {
	session.Sink
	weights []int
	legacy  int
}

func (s *weightedTestSink) ReserveResultBytes(n int) (session.ResultSlot, error) {
	s.weights = append(s.weights, n)
	return nil, errReservation
}
func (s *weightedTestSink) ReserveResult() (session.ResultSlot, error) { s.legacy++; return nil, nil }

func TestWeightedOfflineReservationsRejectBeforeScheduling(t *testing.T) {
	rig := newRewriteRig(t, rigOptions{})
	e := rig.engine.(*engine)
	sink := &weightedTestSink{Sink: rig.sink}
	e.sink = sink
	seg := &segment{samples: make([]float32, 100)}
	if err := e.submit(seg); !errors.Is(err, errReservation) {
		t.Fatalf("submit error = %v", err)
	}
	if rig.sink.budget.Used() != 0 || seg.lease != nil || e.outstanding != 0 {
		t.Fatal("rejected decode retained audio or was scheduled")
	}
	if len(sink.weights) != 1 || sink.weights[0] != 64*1024 || sink.legacy != 0 {
		t.Fatalf("reservations = %v, legacy = %d", sink.weights, sink.legacy)
	}
	e.rewrite(speech.Transcript{SelectedText: "raw"}, "raw", speech.ModeRewrite, transcript.Input{}, rig.sink)
	if len(sink.weights) != 2 || sink.weights[1] != 8<<20 || sink.legacy != 0 {
		t.Fatalf("reservations = %v, legacy = %d", sink.weights, sink.legacy)
	}
	got := rig.sink.transcripts()
	if len(got) != 1 || got[0].SelectedText != "raw" || len(got[0].Warnings) == 0 {
		t.Fatalf("rewrite fallback = %+v", got)
	}
}

func TestWeightedOnlineReservationsRejectBeforeAdvancing(t *testing.T) {
	stream := &onlineFakeStream{}
	rig := newOnlineRig(t, onlineRigOptions{stream: stream})
	e := rig.engine.(*onlineEngine)
	sink := &weightedTestSink{Sink: e.sink}
	e.sink = sink
	if err := e.Audio(context.Background(), onlineChunk(100)); !errors.Is(err, errReservation) {
		t.Fatalf("audio error = %v", err)
	}
	if err := e.Flush(context.Background()); !errors.Is(err, errReservation) {
		t.Fatalf("flush error = %v", err)
	}
	if e.nextSeq != 0 || e.audioSamples != 0 || e.flushing || stream.feedCount() != 0 || rig.sessionBudget.Used() != 0 {
		t.Fatal("rejected audio or flush advanced state")
	}
	if len(sink.weights) != 2 || sink.weights[0] != 64*1024 || sink.weights[1] != 64*1024 || sink.legacy != 0 {
		t.Fatalf("reservations = %v, legacy = %d", sink.weights, sink.legacy)
	}
}

func TestWeightedOnlineRewriteFallsBack(t *testing.T) {
	rig := newOnlineRig(t, onlineRigOptions{stream: &onlineFakeStream{}})
	e := rig.engine.(*onlineEngine)
	original := e.sink.(*onlineSink)
	sink := &weightedTestSink{Sink: original}
	e.sink = sink
	e.rewrite(speech.Transcript{SelectedText: "raw"}, "raw", speech.ModeRewrite, transcript.Input{})
	if len(sink.weights) != 1 || sink.weights[0] != 8<<20 || sink.legacy != 0 {
		t.Fatalf("reservations = %v, legacy = %d", sink.weights, sink.legacy)
	}
	original.mu.Lock()
	defer original.mu.Unlock()
	if len(original.completes) != 1 || original.completes[0].SelectedText != "raw" || len(original.completes[0].Warnings) == 0 {
		t.Fatalf("rewrite fallback = %+v", original.completes)
	}
}

func TestLegacyResultReservation(t *testing.T) {
	sink := &reservingOnlineSink{onlineSink: &onlineSink{}, batches: make(chan func(session.Sink), 1)}
	slot, err := reserveResult(sink, 8<<20)
	if err != nil || slot == nil {
		t.Fatalf("legacy reservation = %v, %v", slot, err)
	}
	slot.Release()
}
