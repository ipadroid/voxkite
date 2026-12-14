package pipeline

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type previewModel struct {
	asr.ASRModel
	fn func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error)
}

func (m *previewModel) Decode(c context.Context, b speech.AudioBuffer, o asr.DecodeOptions) (asr.SegmentResult, error) {
	return m.fn(c, b, o)
}
func previewRig(t *testing.T, limit int64, m *previewModel) (Options, *resource.Budget, *resource.SessionBudget) {
	t.Helper()
	return previewRigWithEvents(t, limit, m, nil)
}

func previewRigWithEvents(t *testing.T, limit int64, m *previewModel, onEvent func(scheduler.Event)) (Options, *resource.Budget, *resource.SessionBudget) {
	t.Helper()
	s, e := scheduler.New(scheduler.Options{HeavySlots: 1, MaxHeavyQueue: 8, MaxLightQueue: 8, AgingInterval: time.Second, OnEvent: onEvent})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if e := s.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	b, e := resource.NewBudget(resource.Options{TotalBytes: limit, MaxSessionBytes: limit, ProviderCopyFactor: 1})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := b.Close(); e != nil {
			t.Error(e)
		}
	})
	sb, e := b.Session("session")
	if e != nil {
		t.Fatal(e)
	}
	return Options{Scheduler: s, ASR: m, Language: "zh"}, b, sb
}

func TestPreviewCanceledBeforeCopy(t *testing.T) {
	o, b, s := previewRig(t, 11, &previewModel{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	job, err := submitPreview(ctx, o, s, "canceled", "session", previewAudio())
	if job != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("job=%v error=%v, want canceled before reservation", job, err)
	}
	if snap := b.Snapshot(); snap.UsedBytes != 0 || snap.Rejected != 0 {
		t.Fatalf("canceled preview tried to reserve memory: %+v", snap)
	}
}

func TestPreviewCancelWhileQueued(t *testing.T) {
	workerPaused := make(chan struct{})
	resumeWorker := make(chan struct{})
	resume := sync.OnceFunc(func() { close(resumeWorker) })
	defer resume()
	m := &previewModel{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
		t.Error("canceled queued preview called the provider")
		return asr.SegmentResult{}, nil
	}}
	o, b, s := previewRigWithEvents(t, 1000, m, func(event scheduler.Event) {
		if event.Type == scheduler.EventFinished && event.TaskID == "barrier" {
			// Pause the worker after it releases the heavy slot so the
			// preview can be admitted and canceled before it starts.
			close(workerPaused)
			<-resumeWorker
		}
	})
	_, err := o.Scheduler.Submit(context.Background(), scheduler.Task{
		ID: "barrier", Lane: scheduler.LaneHeavy, Run: func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	previewWait(t, workerPaused)
	job, err := submitPreview(context.Background(), o, s, "queued", "session", previewAudio())
	if err != nil {
		t.Fatal(err)
	}
	if stats := o.Scheduler.Stats(); stats.HeavyRunning != 0 || stats.HeavyQueued != 1 {
		t.Fatalf("preview did not remain queued: %+v", stats)
	}
	if snap := b.Snapshot(); snap.UsedBytes != 12 || snap.ByCategory[resource.CategoryPending] != 12 {
		t.Fatalf("preview did not reserve its queued copy: %+v", snap)
	}
	job.Cancel()
	previewWait(t, job.Done())
	result, err := job.Result()
	if !errors.Is(err, speech.ErrCanceled) || result != (asr.SegmentResult{}) {
		t.Fatalf("queued cancellation: result=%+v err=%v", result, err)
	}
	if snap := b.Snapshot(); snap.UsedBytes != 0 {
		t.Fatalf("queued cancellation retained the copy: %+v", snap)
	}
}
func previewAudio() speech.AudioBuffer {
	return speech.AudioBuffer{Format: speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: 8000, Channels: 1}, Samples: []float32{.1, .2, .3}, StartSample: 42}
}
func previewWait(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out")
	}
}
func TestPreviewInvalidAndLimit(t *testing.T) {
	m := &previewModel{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
		return asr.SegmentResult{}, nil
	}}
	o, b, s := previewRig(t, 100000, m)
	cases := []speech.AudioBuffer{previewAudio(), previewAudio(), previewAudio(), previewAudio(), previewAudio(), previewAudio()}
	cases[0].Samples = nil
	cases[1].Samples = make([]float32, 8001)
	cases[2].StartSample = -1
	cases[3].StartSample = math.MaxInt64
	cases[4].Format.Channels = 2
	cases[5].Format.Encoding = speech.EncodingPCM16
	for _, a := range cases {
		if j, e := submitPreview(context.Background(), o, s, "bad", "session", a); e == nil || j != nil {
			t.Fatalf("accepted invalid input: %+v", a.Format)
		}
		if b.Snapshot().UsedBytes != 0 {
			t.Fatal("invalid input reserved bytes")
		}
	}
	a := previewAudio()
	a.Samples = make([]float32, 8000)
	j, e := submitPreview(context.Background(), o, s, "limit", "session", a)
	if e != nil {
		t.Fatal(e)
	}
	previewWait(t, j.Done())
	if _, e = j.Result(); e != nil {
		t.Fatal(e)
	}
}
func TestPreviewCopyAndCancel(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	got := make(chan speech.AudioBuffer, 1)
	lang := make(chan string, 1)
	m := &previewModel{fn: func(_ context.Context, b speech.AudioBuffer, o asr.DecodeOptions) (asr.SegmentResult, error) {
		close(entered)
		<-release
		got <- b
		lang <- o.Language
		return asr.SegmentResult{Text: "late"}, nil
	}}
	o, b, s := previewRig(t, 1000, m)
	a := previewAudio()
	j, e := submitPreview(context.Background(), o, s, "p", "session", a)
	if e != nil {
		t.Fatal(e)
	}
	previewWait(t, entered)
	for i := range a.Samples {
		a.Samples[i] = 0
	}
	j.Cancel()
	j.Cancel()
	snap := b.Snapshot()
	if snap.ByCategory[resource.CategoryPending] != 12 || snap.ByCategory[resource.CategoryInFlight] != 12 || snap.ByCategory[resource.CategoryProviderCopy] != 12 {
		t.Fatalf("reservation: %+v", snap)
	}
	select {
	case <-j.Done():
		t.Fatal("finished before provider returned")
	default:
	}
	unblock()
	previewWait(t, j.Done())
	buf := <-got
	if !reflect.DeepEqual(buf.Samples, []float32{.1, .2, .3}) || buf.StartSample != 42 || <-lang != "zh" {
		t.Fatalf("incorrect provider input: %+v", buf)
	}
	res, e := j.Result()
	if e == nil || res.Text != "" {
		t.Fatalf("late result: %+v %v", res, e)
	}
	if b.Snapshot().UsedBytes != 0 {
		t.Fatal("leaked budget")
	}
}
func TestPreviewBusyAndFailure(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	failure := errors.New("decode failed")
	m := &previewModel{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
		close(entered)
		<-release
		return asr.SegmentResult{Text: "discard"}, failure
	}}
	o, b, s := previewRig(t, 1000, m)
	j, e := submitPreview(context.Background(), o, s, "first", "session", previewAudio())
	if e != nil {
		t.Fatal(e)
	}
	previewWait(t, entered)
	if rejected, err := submitPreview(context.Background(), o, s, "busy", "session", previewAudio()); rejected != nil || speech.CodeOf(err) != speech.CodeBackpressure {
		t.Fatalf("busy: job=%v error=%v, want BACKPRESSURE", rejected, err)
	}
	if snap := b.Snapshot(); snap.UsedBytes != 36 {
		t.Fatalf("busy preview retained bytes: %+v", snap)
	}
	unblock()
	previewWait(t, j.Done())
	r, e := j.Result()
	if !errors.Is(e, failure) || r.Text != "" {
		t.Fatalf("result %+v %v", r, e)
	}
	if b.Snapshot().UsedBytes != 0 {
		t.Fatal("leaked budget")
	}
}

func TestPreviewBudgetRejection(t *testing.T) {
	calls := 0
	m := &previewModel{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
		calls++
		return asr.SegmentResult{}, nil
	}}
	o, b, s := previewRig(t, 11, m)
	if _, err := submitPreview(context.Background(), o, s, "pending", "session", previewAudio()); err == nil {
		t.Fatal("pending reservation accepted")
	}
	if calls != 0 || b.Snapshot().UsedBytes != 0 {
		t.Fatal("rejected reservation had side effects")
	}
	o2, b2, s2 := previewRig(t, 30, m)
	j, err := submitPreview(context.Background(), o2, s2, "flight", "session", previewAudio())
	if err != nil {
		t.Fatal(err)
	}
	previewWait(t, j.Done())
	if _, err = j.Result(); err == nil || calls != 0 || b2.Snapshot().UsedBytes != 0 {
		t.Fatal("in-flight rejection not handled")
	}
}
func TestPreviewQueueDeadline(t *testing.T) {
	calls := 0
	s, err := scheduler.New(scheduler.Options{HeavySlots: 1, MaxHeavyQueue: 8, MaxLightQueue: 8, AgingInterval: time.Second, QueueWaitTimeout: func(float64) time.Duration { return 0 }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	b, err := resource.NewBudget(resource.Options{TotalBytes: 1000, MaxSessionBytes: 1000, ProviderCopyFactor: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := b.Close(); err != nil {
			t.Error(err)
		}
	})
	sb, err := b.Session("s")
	if err != nil {
		t.Fatal(err)
	}
	m := &previewModel{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
		calls++
		return asr.SegmentResult{}, nil
	}}
	j, err := submitPreview(context.Background(), Options{Scheduler: s, ASR: m}, sb, "deadline", "s", previewAudio())
	if err != nil {
		t.Fatal(err)
	}
	previewWait(t, j.Done())
	if _, err = j.Result(); err == nil || calls != 0 || b.Snapshot().UsedBytes != 0 {
		t.Fatal("queue deadline failed")
	}
}
func TestPreviewParentAndSchedulerCancel(t *testing.T) {
	for _, mode := range []string{"parent", "scheduler"} {
		t.Run(mode, func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			m := &previewModel{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
				close(entered)
				<-release
				return asr.SegmentResult{Text: "late"}, nil
			}}
			o, b, s := previewRig(t, 1000, m)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			j, err := submitPreview(ctx, o, s, "cancel", "session", previewAudio())
			if err != nil {
				t.Fatal(err)
			}
			previewWait(t, entered)
			if mode == "parent" {
				cancel()
			} else {
				closeCtx, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
				defer stop()
				if err = o.Scheduler.Close(closeCtx); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("close: %v", err)
				}
			}
			if b.Snapshot().UsedBytes != 36 {
				t.Fatal("released while provider running")
			}
			select {
			case <-j.Done():
				t.Fatal("early completion")
			default:
			}
			unblock()
			previewWait(t, j.Done())
			r, err := j.Result()
			if err == nil || r.Text != "" || b.Snapshot().UsedBytes != 0 {
				t.Fatalf("result %+v %v", r, err)
			}
		})
	}
}

func TestPreviewSuccess(t *testing.T) {
	m := &previewModel{fn: func(_ context.Context, b speech.AudioBuffer, o asr.DecodeOptions) (asr.SegmentResult, error) {
		if b.StartSample != 42 || o.Language != "zh" {
			return asr.SegmentResult{}, errors.New("wrong input")
		}
		return asr.SegmentResult{Text: "preview"}, nil
	}}
	o, b, s := previewRig(t, 1000, m)
	j, err := submitPreview(context.Background(), o, s, "success", "session", previewAudio())
	if err != nil {
		t.Fatal(err)
	}
	previewWait(t, j.Done())
	r, err := j.Result()
	if err != nil || r.Text != "preview" || b.Snapshot().UsedBytes != 0 {
		t.Fatalf("result %+v %v", r, err)
	}
}

func TestPreviewRejectsOversizeResultBeforeRetention(t *testing.T) {
	m := &previewModel{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
		return asr.SegmentResult{Text: strings.Repeat("a", maxASRResultBytes), Language: "en"}, nil
	}}
	o, b, s := previewRig(t, 1000, m)
	j, err := submitPreview(context.Background(), o, s, "oversize", "session", previewAudio())
	if err != nil {
		t.Fatal(err)
	}
	previewWait(t, j.Done())
	result, err := j.Result()
	if speech.CodeOf(err) != speech.CodeResourceExhausted || result != (asr.SegmentResult{}) {
		t.Fatalf("oversize preview retained %d bytes, error %v", len(result.Text), err)
	}
	if used := b.Snapshot().UsedBytes; used != 0 {
		t.Fatalf("preview still holds %d audio bytes", used)
	}
}
