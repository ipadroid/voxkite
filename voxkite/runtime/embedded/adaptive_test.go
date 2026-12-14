package embedded

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

func TestAdaptiveRuntimeAdmission(t *testing.T) {
	clk := mock.NewFakeClock(time.Unix(0, 0))
	rt := newTestRuntime(t, func(o *Options) { o.Config.Adaptive.Enabled = true; o.Clock = clk })
	lease, err := rt.budget.Reserve(rt.opts.Budget.TotalBytes*9/10, resource.CategoryRing)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := rt.NewSession(canceled, speech.SessionConfig{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
	lease.Release()
	s, err := rt.NewSession(context.Background(), speech.SessionConfig{})
	if err != nil {
		t.Fatalf("canceled request changed state: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	lease, err = rt.budget.Reserve(rt.opts.Budget.TotalBytes*9/10, resource.CategoryRing)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	before := rt.seq.Load()
	check := func(err error) {
		t.Helper()
		if speech.CodeOf(err) != speech.CodeBackpressure || !speech.Retryable(err) {
			t.Fatalf("expected retryable backpressure: %v", err)
		}
	}
	refused, err := rt.NewSession(context.Background(), speech.SessionConfig{})
	check(err)
	if refused != nil {
		t.Fatal("rejected admission returned a session")
	}
	_, err = rt.Transcribe(context.Background(), speech.TranscribeRequest{Audio: bytes.NewReader(speechWAV(t, 16000))})
	check(err)
	if rt.seq.Load() != before || len(rt.sessions) != 0 {
		t.Fatalf("admission created session: seq=%d sessions=%d", rt.seq.Load(), len(rt.sessions))
	}
	lease.Release()
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err = rt.NewSession(context.Background(), speech.SessionConfig{})
	check(err)
	clk.Advance(rt.cfg.Adaptive.MinDwell.Std())
	s, err = rt.NewSession(context.Background(), speech.SessionConfig{})
	if err != nil {
		t.Fatalf("idle recovery: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAdaptiveRejectsBeforeModelLoad(t *testing.T) {
	rt := newTestRuntime(t, func(o *Options) { o.Config.Adaptive.Enabled = true })
	lease, err := rt.budget.Reserve(rt.opts.Budget.TotalBytes*9/10, resource.CategoryRing)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	_, err = rt.NewSession(context.Background(), speech.SessionConfig{})
	if speech.CodeOf(err) != speech.CodeBackpressure {
		t.Fatalf("admission: %v", err)
	}
	_, err = rt.Transcribe(context.Background(), speech.TranscribeRequest{Audio: bytes.NewReader(speechWAV(t, 16000))})
	if speech.CodeOf(err) != speech.CodeBackpressure || !speech.Retryable(err) {
		t.Fatalf("transcribe: %v", err)
	}
	status, err := rt.ModelStatus(nil, mockASRModelID)
	if err != nil || status.State != model.StateAbsent || rt.seq.Load() != 0 || len(rt.sessions) != 0 {
		t.Fatalf("unexpected load/session: %+v %v", status, err)
	}
}

func TestAdaptiveDisabledAndSharedFeed(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "disabled", true: "enabled"}[enabled], func(t *testing.T) {
			rt := newTestRuntime(t, func(o *Options) { o.Config.Adaptive.Enabled = enabled })
			s, err := rt.NewSession(context.Background(), speech.SessionConfig{})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			lease, err := rt.budget.Reserve(rt.opts.Budget.TotalBytes*9/10, resource.CategoryRing)
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Release()
			err = s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: make([]byte, 1024)})
			if enabled {
				if speech.CodeOf(err) != speech.CodeBackpressure || !speech.Retryable(err) {
					t.Fatalf("feed: %v", err)
				}
				lease.Release()
				_, err = rt.NewSession(context.Background(), speech.SessionConfig{})
				if speech.CodeOf(err) != speech.CodeBackpressure {
					t.Fatalf("shared admission: %v", err)
				}
			} else {
				if err != nil {
					t.Fatalf("disabled feed: %v", err)
				}
				s2, err := rt.NewSession(context.Background(), speech.SessionConfig{})
				if err != nil {
					t.Fatalf("disabled admission: %v", err)
				}
				if err := s2.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestAdaptiveInvalidStartDoesNotPublish(t *testing.T) {
	rt, err := New(Options{Config: testConfig(), ASR: mock.NewASRProvider(mock.ASROptions{}), VAD: mock.NewVADProvider(mock.VADOptions{}), Resolver: testResolver(), VADModelID: mockVADModelID})
	if err != nil {
		t.Fatal(err)
	}
	rt.cfg.Adaptive.Enabled = true
	rt.cfg.Adaptive.RTFRecover = rt.cfg.Adaptive.RTFDegraded
	if err := rt.Start(context.Background()); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("invalid start: %v", err)
	}
	if rt.started || rt.sched != nil || rt.budget != nil || rt.adaptive != nil || rt.manager != nil {
		t.Fatal("failed start published resources")
	}
	rt.cfg.Adaptive.RTFRecover = 0.1
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("retry start: %v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if rt.adaptive != nil {
		t.Fatal("close retained adaptive")
	}
}
