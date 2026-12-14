package segmenter

import (
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func previewConfig() Config {
	return Config{SampleRate: 10, MinSpeech: 200 * time.Millisecond, SilenceEnd: 400 * time.Millisecond, PreRoll: 200 * time.Millisecond, MaxSegment: time.Second, CutSearchWindow: 100 * time.Millisecond, CutWindow: 100 * time.Millisecond}
}
func previewFeed(t *testing.T, s *Segmenter, speechOn bool, values ...float32) []Segment {
	t.Helper()
	out, err := s.Process(speech.VADFrame{StartSample: s.Stats().Accepted, NumSamples: len(values), Speech: speechOn}, values)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func expectPreview(t *testing.T, s *Segmenter, max int, start int64, want []float32) {
	t.Helper()
	gotStart, got := s.PreviewPrefix(max)
	if gotStart != start || !reflect.DeepEqual(got, want) || cap(got) != len(got) {
		t.Fatalf("preview = %d %v (cap %d), want %d %v", gotStart, got, cap(got), start, want)
	}
	if len(got) > 0 && &got[0] != &s.buf.samples[int(start-s.buf.start)] {
		t.Fatal("preview copied buffer")
	}
}
func TestPreviewPrefixLifecycle(t *testing.T) {
	s, err := New(previewConfig())
	if err != nil {
		t.Fatal(err)
	}
	expectPreview(t, s, 10, 0, nil)
	previewFeed(t, s, false, 1, 2, 3)
	expectPreview(t, s, 10, 0, nil)
	previewFeed(t, s, true, 4)
	expectPreview(t, s, 10, 0, nil)
	previewFeed(t, s, true, 5, 6)
	expectPreview(t, s, 3, 1, []float32{2, 3, 4})
	expectPreview(t, s, math.MaxInt, 1, []float32{2, 3, 4, 5, 6})
	expectPreview(t, s, 0, 0, nil)
	expectPreview(t, s, -1, 0, nil)
	previewFeed(t, s, false, 7, 8)
	expectPreview(t, s, math.MaxInt, 1, []float32{2, 3, 4, 5, 6})
	previewFeed(t, s, false, 9, 10)
	expectPreview(t, s, 10, 0, nil)
	previewFeed(t, s, true, 11, 12)
	if _, err = s.Flush(); err != nil {
		t.Fatal(err)
	}
	expectPreview(t, s, 10, 0, nil)
	s.Reset()
	expectPreview(t, s, 10, 0, nil)
}
func TestPreviewAfterForcedCut(t *testing.T) {
	s, err := New(previewConfig())
	if err != nil {
		t.Fatal(err)
	}
	out := previewFeed(t, s, true, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15)
	if len(out) == 0 || !out[0].ForcedCut {
		t.Fatalf("missing forced cut: %v", out)
	}
	start, got := s.PreviewPrefix(math.MaxInt)
	if start != out[len(out)-1].EndSample || len(got) == 0 || got[0] != float32(start+1) || cap(got) != len(got) {
		t.Fatalf("start %d samples %v cuts %v", start, got, out)
	}
}
func TestPreviewNoConfirmedSamplesAfterForcedSilenceCut(t *testing.T) {
	cfg := previewConfig()
	cfg.SilenceEnd = 2 * time.Second
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	previewFeed(t, s, true, 1, 2)
	out := previewFeed(t, s, false, 3, 4, 5, 6, 7, 8, 9, 10)
	if len(out) == 0 || !out[0].ForcedCut {
		t.Fatalf("missing forced cut: %v", out)
	}
	expectPreview(t, s, 10, 0, nil)
}

func TestPreviewDoesNotChangeResults(t *testing.T) {
	run := func(read bool) ([]Segment, Stats) {
		s, err := New(previewConfig())
		if err != nil {
			t.Fatal(err)
		}
		var all []Segment
		for _, f := range []struct {
			on bool
			v  []float32
		}{{false, []float32{1, 2, 3}}, {true, []float32{4, 5, 6}}, {false, []float32{7, 8}}, {true, []float32{9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}}, {false, []float32{21, 22, 23, 24}}} {
			all = append(all, previewFeed(t, s, f.on, f.v...)...)
			if read {
				s.PreviewPrefix(4)
				s.PreviewPrefix(math.MaxInt)
			}
		}
		out, err := s.Flush()
		if err != nil {
			t.Fatal(err)
		}
		return append(all, out...), s.Stats()
	}
	a, as := run(false)
	b, bs := run(true)
	if !reflect.DeepEqual(a, b) || as != bs {
		t.Fatalf("results differ: %v %v / %v %v", a, as, b, bs)
	}
}
func TestAdaptivePreviewGate(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		c, err := NewAdaptiveController(AdaptiveConfig{Base: previewConfig(), Preview: enabled})
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Process(speech.VADFrame{NumSamples: 2, Speech: true}, []float32{1, 2})
		if err != nil {
			t.Fatal(err)
		}
		for _, state := range []scheduler.AdaptiveState{scheduler.StateNormal, scheduler.StateDegraded, scheduler.StateOverloaded, scheduler.StateNormal} {
			c.SetState(state)
			start, got := c.PreviewPrefix(10)
			if enabled && state == scheduler.StateNormal {
				if start != 0 || !reflect.DeepEqual(got, []float32{1, 2}) {
					t.Fatalf("enabled preview: %d %v", start, got)
				}
			} else if start != 0 || got != nil {
				t.Fatalf("disabled preview: %d %v", start, got)
			}
		}
	}
}
