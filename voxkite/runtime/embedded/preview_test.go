package embedded

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

func TestPreviewNativeRejectedAndCleaned(t *testing.T) {
	for _, mode := range []string{"native", "auto"} {
		t.Run(mode, func(t *testing.T) {
			closeErr := errors.New("vad close sentinel")
			rt := newTestRuntime(t, func(o *Options) {
				o.Config.VAD.Segmentation = mode
				o.VAD = mock.NewVADProvider(mock.VADOptions{Mode: mock.VADNative, CloseError: closeErr})
			})
			_, err := rt.NewSession(context.Background(), speech.SessionConfig{Preview: true})
			if speech.CodeOf(err) != speech.CodeUnsupported || !errors.Is(err, closeErr) {
				t.Fatalf("error = %v, want UNSUPPORTED and close error", err)
			}
			for _, id := range []string{mockASRModelID, mockVADModelID} {
				if n := rt.manager.Status(id).RefCount; n != 0 {
					t.Fatalf("%s refcount = %d", id, n)
				}
			}
			b, err := rt.budget.Session("sess-1")
			if err != nil {
				t.Fatal(err)
			}
			lease, err := b.Reserve(1, resource.CategoryRing)
			if lease != nil {
				lease.Release()
			}
			if speech.CodeOf(err) != speech.CodeCanceled {
				t.Fatalf("reserve after rejection = %v", err)
			}
			s, err := rt.NewSession(context.Background(), speech.SessionConfig{})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); !errors.Is(err, closeErr) {
				t.Fatalf("default native session Close = %v, want VAD close error", err)
			}
		})
	}
}

func TestPreviewCustomSession(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		preview    bool
	}{{"custom", "custom", true}, {"auto", "auto", true}, {"default-off", "custom", false}} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newTestRuntime(t, func(o *Options) {
				o.Config.VAD.Segmentation = tc.mode
				o.VAD = mock.NewVADProvider(mock.VADOptions{Mode: mock.VADFrameProbability, Script: []bool{true}})
				o.ASR = mock.NewASRProvider(mock.ASROptions{TextFunc: func(b speech.AudioBuffer, _ int) string {
					if len(b.Samples) == 16000 {
						return "preview"
					}
					return "final"
				}})
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			s, err := rt.NewSession(ctx, speech.SessionConfig{Preview: tc.preview, Mode: speech.ModeRaw})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			if err := s.Feed(ctx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: make([]byte, 35*512*2)}); err != nil {
				t.Fatal(err)
			}
			var partial speech.Segment
			if tc.preview {
				for partial.Text == "" {
					select {
					case ev, ok := <-s.Events():
						if !ok {
							t.Fatal("events closed")
						}
						if ev.Type == speech.EventTranscriptPartial {
							partial = ev.Payload.(speech.Segment)
						}
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
				}
				if partial.Text != "preview" || partial.SegmentID != 1 || partial.Revision != 1 || partial.StartSample != 0 || partial.EndSample != 16000 {
					t.Fatalf("partial = %+v", partial)
				}
			}
			tr, err := s.Finish(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(tr.Segments) != 1 || tr.RawText != "final" || tr.Segments[0].SegmentID != 1 ||
				tr.Segments[0].StartSample != 0 || tr.Segments[0].EndSample != 35*512 {
				t.Fatalf("transcript = %+v", tr)
			}
			for ev := range s.Events() {
				if ev.Type == speech.EventTranscriptPartial {
					t.Fatalf("unexpected partial: %+v", ev)
				}
			}
		})
	}
}
