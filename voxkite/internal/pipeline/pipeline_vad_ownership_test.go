package pipeline

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
)

type ownershipVAD struct {
	block                                 string
	entered, release                      chan struct{}
	active, closes, feeds, flushes, polls atomic.Int32
	overlap                               atomic.Bool
}

func (v *ownershipVAD) NewSession(context.Context, vad.VADConfig) (vad.VADSession, error) {
	return v, nil
}
func (v *ownershipVAD) Capabilities() speech.VADCapabilities {
	return speech.VADCapabilities{NativeSegmentation: true, SampleRate: 16000}
}
func (v *ownershipVAD) Process(context.Context, []float32) ([]speech.VADFrame, error) {
	return nil, nil
}
func (v *ownershipVAD) step(name string) {
	v.active.Add(1)
	defer v.active.Add(-1)
	if v.block == name {
		close(v.entered)
		<-v.release
	}
}
func (v *ownershipVAD) Feed(context.Context, []float32) error {
	v.feeds.Add(1)
	v.step("feed")
	return nil
}
func (v *ownershipVAD) Flush(context.Context) error { v.flushes.Add(1); v.step("flush"); return nil }
func (v *ownershipVAD) NextSegment(ctx context.Context) (speech.VADSegment, error) {
	v.polls.Add(1)
	v.step("poll")
	if err := ctx.Err(); err != nil {
		return speech.VADSegment{}, err
	}
	return speech.VADSegment{}, vad.ErrNoSegment
}
func (v *ownershipVAD) Reset() error { return nil }
func (v *ownershipVAD) Close() error {
	if v.active.Load() != 0 {
		v.overlap.Store(true)
	}
	v.closes.Add(1)
	return nil
}
func awaitOwnership(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for VAD")
	}
}
func awaitOwnershipResult(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for operation")
		return nil
	}
}

func TestPipelineVADFeedOwnershipAfterCancellation(t *testing.T) {
	for _, stage := range []string{"feed", "poll"} {
		t.Run(stage, func(t *testing.T) {
			v := &ownershipVAD{block: stage, entered: make(chan struct{}), release: make(chan struct{})}
			r := newRig(t, rigOptions{tweak: func(o *Options) { o.VAD = v }})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(v.release) }) }
			t.Cleanup(release)
			ctx, cancel := context.WithCancel(context.Background())
			result := make(chan error, 1)
			go func() { result <- r.session.Feed(ctx, pcm(512, 1000)) }()
			awaitOwnership(t, v.entered)
			cancel()
			select {
			case err := <-result:
				t.Fatalf("claimed Feed returned before VAD completed: %v", err)
			case <-time.After(30 * time.Millisecond):
			}
			closeResult := make(chan error, 1)
			go func() { closeResult <- r.session.Close() }()
			select {
			case err := <-closeResult:
				t.Fatalf("Close returned while VAD active: %v", err)
			case <-time.After(30 * time.Millisecond):
			}
			if v.closes.Load() != 0 {
				t.Fatal("VAD closed while active")
			}
			release()
			if err := awaitOwnershipResult(t, result); err != nil {
				t.Fatalf("advanced Feed reported refusal: %v", err)
			}
			if err := awaitOwnershipResult(t, closeResult); err != nil {
				t.Fatal(err)
			}
			if v.feeds.Load() != 1 || v.polls.Load() != 1 || v.closes.Load() != 1 || v.overlap.Load() {
				t.Fatalf("feeds=%d polls=%d closes=%d overlap=%v", v.feeds.Load(), v.polls.Load(), v.closes.Load(), v.overlap.Load())
			}
			snap := r.budget.Snapshot()
			if snap.UsedBytes != 0 || snap.ActiveLeases != 0 {
				t.Fatalf("budget after close: %+v", snap)
			}
		})
	}
}
func TestPipelineVADFlushOwnership(t *testing.T) {
	for _, stage := range []string{"flush", "poll"} {
		for _, shutdown := range []string{"close", "cancel"} {
			t.Run(stage+"/"+shutdown, func(t *testing.T) {
				v := &ownershipVAD{block: stage, entered: make(chan struct{}), release: make(chan struct{})}
				r := newRig(t, rigOptions{tweak: func(o *Options) { o.VAD = v }})
				var releaseOnce sync.Once
				release := func() { releaseOnce.Do(func() { close(v.release) }) }
				t.Cleanup(release)
				ctx, cancel := context.WithCancel(context.Background())
				finished := make(chan error, 1)
				go func() { _, err := r.session.Finish(ctx); finished <- err }()
				awaitOwnership(t, v.entered)
				cancel()
				if err := awaitOwnershipResult(t, finished); err == nil {
					t.Fatal("Finish wait should observe canceled context")
				}
				stopped := make(chan error, 1)
				go func() {
					if shutdown == "close" {
						stopped <- r.session.Close()
					} else {
						stopped <- r.session.Cancel()
					}
				}()
				select {
				case err := <-stopped:
					t.Fatalf("shutdown returned while VAD active: %v", err)
				case <-time.After(30 * time.Millisecond):
				}
				if v.closes.Load() != 0 {
					t.Fatal("VAD closed while active")
				}
				release()
				if err := awaitOwnershipResult(t, stopped); err != nil {
					t.Fatal(err)
				}
				if err := r.session.Close(); err != nil {
					t.Fatal(err)
				}
				if v.flushes.Load() != 1 || v.polls.Load() != 1 || v.closes.Load() != 1 || v.overlap.Load() {
					t.Fatalf("flushes=%d polls=%d closes=%d overlap=%v", v.flushes.Load(), v.polls.Load(), v.closes.Load(), v.overlap.Load())
				}
				snap := r.budget.Snapshot()
				if snap.UsedBytes != 0 || snap.ActiveLeases != 0 {
					t.Fatalf("budget after close: %+v", snap)
				}
			})
		}
	}
}

func TestPipelineVADFinishWaitCancellationIsSoft(t *testing.T) {
	v := &ownershipVAD{block: "flush", entered: make(chan struct{}), release: make(chan struct{})}
	r := newRig(t, rigOptions{tweak: func(o *Options) { o.VAD = v }})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(v.release) }) }
	t.Cleanup(release)
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { _, err := r.session.Finish(ctx); first <- err }()
	awaitOwnership(t, v.entered)
	cancel()
	if err := awaitOwnershipResult(t, first); err == nil {
		t.Fatal("canceled wait returned nil")
	}
	release()
	if _, err := r.session.Finish(context.Background()); err != nil {
		t.Fatalf("soft cancellation failed the session: %v", err)
	}
	if err := r.session.Close(); err != nil {
		t.Fatal(err)
	}
	if v.flushes.Load() != 1 || v.polls.Load() != 1 || v.closes.Load() != 1 {
		t.Fatalf("flushes=%d polls=%d closes=%d", v.flushes.Load(), v.polls.Load(), v.closes.Load())
	}
	snap := r.budget.Snapshot()
	if snap.UsedBytes != 0 || snap.ActiveLeases != 0 {
		t.Fatalf("budget after close: %+v", snap)
	}
}
