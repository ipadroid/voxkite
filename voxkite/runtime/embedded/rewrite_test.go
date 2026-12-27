package embedded

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type processRewriter struct {
	calls   atomic.Int32
	entered chan struct{}
	release chan struct{}
	fail    bool
}

func (r *processRewriter) Rewrite(_ context.Context, req rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	r.calls.Add(1)
	if r.entered != nil {
		close(r.entered)
		<-r.release
	}
	if r.fail {
		return rewrite.RewriteResult{}, errors.New("failure")
	}
	return rewrite.RewriteResult{Text: req.Text}, nil
}
func processInput() transcript.Input {
	return transcript.Input{Text: "hello world", Mode: speech.ModeRewrite}
}
func TestProcessValidationAndResults(t *testing.T) {
	rw := &processRewriter{}
	rt := newTestRuntime(t, func(o *Options) { o.Rewriter = rw })
	for _, tc := range []struct {
		in   transcript.Input
		code speech.Code
	}{
		{transcript.Input{Mode: speech.ModeRaw}, speech.CodeInvalidArgument},
		{transcript.Input{Mode: speech.ModeFast}, speech.CodeInvalidArgument},
		{transcript.Input{Mode: speech.ModeSmart, Purpose: speech.PurposeAssessment}, speech.CodeAssessmentPolicy},
		{transcript.Input{Mode: speech.ModeSmart, Purpose: "other"}, speech.CodeInvalidArgument},
		{transcript.Input{Mode: speech.ModeSmart, Style: "other"}, speech.CodeInvalidArgument},
	} {
		_, err := rt.Process(context.Background(), tc.in)
		if speech.CodeOf(err) != tc.code {
			t.Fatalf("input %+v: %v", tc.in, err)
		}
	}
	if rw.calls.Load() != 0 {
		t.Fatal("invalid input called rewriter")
	}
	got, err := rt.Process(context.Background(), processInput())
	if err != nil || got.Raw != "hello world" || got.Selected != "hello world" || got.Rewritten == "" {
		t.Fatalf("result %+v, %v", got, err)
	}
	rw.fail = true
	got, err = rt.Process(context.Background(), processInput())
	if err != nil || got.Selected != got.Raw || !strings.Contains(strings.Join(got.Warnings, " "), "rewriter failed") {
		t.Fatalf("fallback %+v, %v", got, err)
	}
}
func TestProcessLifecycle(t *testing.T) {
	rt := newTestRuntime(t, nil)
	unstarted, err := New(rt.opts)
	if err != nil {
		t.Fatal(err)
	}
	_, err = unstarted.Process(context.Background(), processInput())
	if speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("unstarted: %v", err)
	}
	_, err = rt.Process(context.Background(), processInput())
	if speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatal(err)
	}
	if err = rt.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = rt.Process(context.Background(), processInput())
	if speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatal(err)
	}
}
func TestProcessQueueAndCancellation(t *testing.T) {
	rw := &processRewriter{entered: make(chan struct{}), release: make(chan struct{})}
	rt := newTestRuntime(t, func(o *Options) { o.Rewriter = rw })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := rt.Process(ctx, processInput()); done <- err }()
	<-rw.entered
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("running cancellation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not return")
	}
	if rt.sched.Stats().HeavyRunning != 1 {
		t.Fatal("running task released heavy slot early")
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan error, 1)
	go func() { _, err := rt.Process(ctx2, processInput()); done2 <- err }()
	deadline := time.Now().Add(time.Second)
	for rt.sched.Stats().HeavyQueued == 0 && time.Now().Before(deadline) {
		runtime.Gosched()
	}
	if rt.sched.Stats().HeavyQueued == 0 {
		t.Fatal("not queued")
	}
	cancel2()
	if err := <-done2; !errors.Is(err, context.Canceled) {
		t.Fatalf("queued cancellation: %v", err)
	}
	close(rw.release)
	h, err := rt.sched.Submit(context.Background(), scheduler.Task{ID: "probe-rewrite", Lane: scheduler.LaneHeavy, Run: func(context.Context) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	<-h.Done()
	if rw.calls.Load() != 1 {
		t.Fatalf("calls %d", rw.calls.Load())
	}
}

type staticTextRewriter struct {
	output string
}

func (r staticTextRewriter) Rewrite(_ context.Context, _ rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	return rewrite.RewriteResult{Text: r.output}, nil
}

func TestRuntimeProtectionPolicy(t *testing.T) {
	input := "这个方案挺好的，就是有点贵，咱们再看看吧。"
	output := "这个方案不错，但有点贵，咱们再看看。"

	t.Run("default strict rejects balanced pair", func(t *testing.T) {
		rt := newTestRuntime(t, func(o *Options) {
			o.Rewriter = staticTextRewriter{output: output}
		})
		got, err := rt.Process(context.Background(), transcript.Input{Text: input, Mode: speech.ModeSmart})
		if err != nil {
			t.Fatalf("Process: %v", err)
		}
		if got.Selected != input || got.Rewritten != "" {
			t.Fatalf("default strict accepted rewrite: %+v", got)
		}
	})

	t.Run("balanced accepts paired equivalent and still rejects negation flip", func(t *testing.T) {
		rt := newTestRuntime(t, func(o *Options) {
			o.Config.Text.Cleanup.Protection = "balanced"
			o.Rewriter = staticTextRewriter{output: output}
		})
		got, err := rt.Process(context.Background(), transcript.Input{Text: input, Mode: speech.ModeSmart})
		if err != nil {
			t.Fatalf("Process: %v", err)
		}
		if got.Selected != output || got.Rewritten != output {
			t.Fatalf("balanced rejected equivalent rewrite: %+v", got)
		}

		rtFlip := newTestRuntime(t, func(o *Options) {
			o.Config.Text.Cleanup.Protection = "balanced"
			o.Rewriter = staticTextRewriter{output: "这个能用"}
		})
		gotFlip, err := rtFlip.Process(context.Background(), transcript.Input{Text: "这个不能用", Mode: speech.ModeSmart})
		if err != nil {
			t.Fatalf("Process flip: %v", err)
		}
		if gotFlip.Selected != "这个不能用" || gotFlip.Rewritten != "" {
			t.Fatalf("balanced accepted negation flip: %+v", gotFlip)
		}
	})

	t.Run("off accepts changed content and still rejects format and thinking", func(t *testing.T) {
		rt := newTestRuntime(t, func(o *Options) {
			o.Config.Text.Cleanup.Protection = "off"
			o.Rewriter = staticTextRewriter{output: "端口是 8081，能用了"}
		})
		got, err := rt.Process(context.Background(), transcript.Input{Text: "端口是 8080，不能用", Mode: speech.ModeSmart})
		if err != nil {
			t.Fatalf("Process: %v", err)
		}
		if got.Selected != "端口是 8081，能用了" || got.Rewritten != "端口是 8081，能用了" {
			t.Fatalf("off rejected content-changing rewrite: %+v", got)
		}

		rtFormat := newTestRuntime(t, func(o *Options) {
			o.Config.Text.Cleanup.Protection = "off"
			o.Rewriter = staticTextRewriter{output: "Sure, 端口是 8081"}
		})
		gotFormat, err := rtFormat.Process(context.Background(), transcript.Input{Text: "端口是 8080", Mode: speech.ModeSmart})
		if err != nil {
			t.Fatalf("Process format: %v", err)
		}
		if gotFormat.Selected != "端口是 8080" || gotFormat.Rewritten != "" {
			t.Fatalf("off accepted format violation: %+v", gotFormat)
		}

		rtThink := newTestRuntime(t, func(o *Options) {
			o.Config.Text.Cleanup.Protection = "off"
			o.Rewriter = staticTextRewriter{output: "<think>想</think>端口是 8081"}
		})
		gotThink, err := rtThink.Process(context.Background(), transcript.Input{Text: "端口是 8080", Mode: speech.ModeRewrite})
		if err != nil {
			t.Fatalf("Process thinking: %v", err)
		}
		if gotThink.Selected != "端口是 8080" || gotThink.Rewritten != "" {
			t.Fatalf("off accepted thinking fragment: %+v", gotThink)
		}
	})

	t.Run("invalid protection rejected on New", func(t *testing.T) {
		base := newTestRuntime(t, nil)
		opts := base.opts
		cfg := *opts.Config
		cfg.Text.Cleanup.Protection = "invalid"
		opts.Config = &cfg
		if _, err := New(opts); err == nil {
			t.Fatal("New succeeded with invalid protection, want error")
		}
	})
}
