package embedded

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/llamacpp"
)

func TestDemoGenerationSharesHeavyLane(t *testing.T) {
	for _, tc := range []struct {
		action string
		want   speech.Code
	}{
		{"release", speech.CodeModelNotFound},
		{"cancel", speech.CodeCanceled},
		{"close", speech.CodeCanceled},
		{"timeout", speech.CodeDeadlineExceeded},
	} {
		t.Run(tc.action, func(t *testing.T) {
			rt := newTestRuntime(t, nil)
			hold, release := holdLoadTestSlot(t, rt)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			entered := make(chan struct{})
			var timeout time.Duration
			if tc.action == "timeout" {
				timeout = time.Second
			}
			g, err := llamacpp.NewDemoGenerator(llamacpp.DemoOptions{
				Schedule: rt.RunDemoGeneration,
				Timeout:  timeout,
				ResolveModel: func(context.Context, string) (string, error) {
					close(entered)
					return "", speech.ErrModelNotFound
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := g.Generate(ctx, "model-a", "hello")
				done <- err
			}()
			waitLoadTestQueue(t, rt.sched, 1, entered)
			if _, err := g.Generate(context.Background(), "model-a", "other"); speech.CodeOf(err) != speech.CodeBackpressure {
				t.Fatalf("second generation while queued: %v", err)
			}
			switch tc.action {
			case "close":
				if err := rt.Close(); err != nil {
					t.Fatal(err)
				}
			case "cancel":
				cancel()
			case "release":
				release()
				await(t, hold.Done())
			}
			if err := loadTestResult(t, done); speech.CodeOf(err) != tc.want {
				t.Fatalf("%s: %v", tc.action, err)
			}
			select {
			case <-entered:
				if tc.action != "release" {
					t.Fatal("canceled generation ran")
				}
			default:
				if tc.action == "release" {
					t.Fatal("generation did not resolve its model after release")
				}
			}
		})
	}
}

func TestDemoGenerationRetainsSlotUntilCallReturns(t *testing.T) {
	rt := newTestRuntime(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	done := make(chan error, 1)
	go func() {
		done <- rt.RunDemoGeneration(ctx, func(ctx context.Context) error {
			close(entered)
			<-ctx.Done()
			close(canceled)
			<-release
			return ctx.Err()
		})
	}()
	await(t, entered)
	cancel()
	await(t, canceled)
	select {
	case err := <-done:
		t.Fatalf("returned before generation finished: %v", err)
	default:
	}
	probe := scheduler.Task{ID: "after-demo", Lane: scheduler.LaneHeavy, IdleOnly: true, Run: func(context.Context) error { return nil }}
	if _, err := rt.sched.Submit(context.Background(), probe); speech.CodeOf(err) != speech.CodeBackpressure {
		t.Fatalf("released slot before generation finished: %v", err)
	}
	unblock()
	if err := loadTestResult(t, done); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("canceled generation: %v", err)
	}
	if err := rt.RunDemoGeneration(context.Background(), probe.Run); err != nil {
		t.Fatalf("next generation: %v", err)
	}
}
