package segmenter

import (
	"reflect"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestLongConfirmedFrames(t *testing.T) {
	for _, prefix := range []int{0, 60, 160} {
		t.Run(map[int]string{0: "single frame", 60: "existing speech", 160: "previous forced segment"}[prefix], func(t *testing.T) {
			type callback struct {
				started bool
				sample  int64
			}
			var calls []callback
			cfg := Config{SampleRate: 100, MinSpeech: 100 * time.Millisecond, SilenceEnd: time.Second, MaxSegment: time.Second, CutSearchWindow: 20 * time.Millisecond, CutWindow: 10 * time.Millisecond}
			cfg.OnSpeech = func(started bool, sample int64) { calls = append(calls, callback{started, sample}) }
			s, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			audio := make([]float32, 17+prefix+375)
			for i := range audio {
				audio[i] = float32((i%37)+1) / 40
			}
			process := func(start, end int, voiced bool) []Segment {
				t.Helper()
				out, err := s.Process(speech.VADFrame{StartSample: int64(start), NumSamples: end - start, Speech: voiced}, audio[start:end])
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			if out := process(0, 17, false); len(out) != 0 {
				t.Fatalf("silence emitted %d", len(out))
			}
			var segments []Segment
			if prefix > 0 {
				segments = append(segments, process(17, 17+prefix, true)...)
			}
			segments = append(segments, process(17+prefix, len(audio), true)...)
			before := s.Stats()
			if len(segments) < 3 || before.Buffered >= 100 {
				t.Fatalf("forced segments=%d, stats=%+v", len(segments), before)
			}
			if before.Accepted != int64(len(audio)) || before.DroppedSilence != 17 || before.DroppedShort != 0 || before.Emitted+before.Buffered != int64(len(audio)-17) || before.Segments != len(segments) {
				t.Fatalf("stats before flush: %+v", before)
			}
			if !reflect.DeepEqual(calls, []callback{{true, 17}}) {
				t.Fatalf("callbacks before flush: %+v", calls)
			}
			forced := len(segments)
			tail, err := s.Flush()
			if err != nil {
				t.Fatal(err)
			}
			if len(tail) != 1 {
				t.Fatalf("tail count=%d", len(tail))
			}
			segments = append(segments, tail...)
			var joined []float32
			offset := int64(17)
			for i, seg := range segments {
				if seg.ID != i+1 || seg.StartSample != offset || seg.EndSample <= offset || seg.EndSample-offset > 100 || seg.ForcedCut != (i < forced) {
					t.Fatalf("segment %d: %+v", i, seg)
				}
				if !reflect.DeepEqual(seg.Samples, audio[seg.StartSample:seg.EndSample]) {
					t.Fatalf("segment %d PCM mismatch", i)
				}
				joined = append(joined, seg.Samples...)
				offset = seg.EndSample
			}
			if offset != int64(len(audio)) || !reflect.DeepEqual(joined, audio[17:]) {
				t.Fatal("PCM conservation failed")
			}
			if got := s.Stats(); got != (Stats{Accepted: int64(len(audio)), Emitted: int64(len(audio) - 17), DroppedSilence: 17, Segments: len(segments)}) {
				t.Fatalf("final stats: %+v", got)
			}
			if !reflect.DeepEqual(calls, []callback{{true, 17}, {false, int64(len(audio))}}) {
				t.Fatalf("callbacks: %+v", calls)
			}
		})
	}
}

func TestMaxSegmentRoundsToZero(t *testing.T) {
	cfg := Config{SampleRate: 100, MinSpeech: time.Millisecond, SilenceEnd: time.Second, MaxSegment: time.Nanosecond}
	if err := cfg.Validate(); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("Validate: %v", err)
	}
	if _, err := New(cfg); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("New: %v", err)
	}
}
