package embedded

import (
	"context"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/scheduler"
)

func TestSchedulerEventInjectionTracksActualExecution(t *testing.T) {
	events := make(chan scheduler.Event, 20)
	r := newTestRuntime(t, func(o *Options) { o.SchedulerEvent = func(e scheduler.Event) { events <- e } })
	release := make(chan struct{})
	started := make(chan struct{})
	h, err := r.sched.Submit(context.Background(), scheduler.Task{ID: "running", Lane: scheduler.LaneHeavy, Run: func(context.Context) error { close(started); <-release; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	queued, err := r.sched.Submit(context.Background(), scheduler.Task{ID: "queued", Lane: scheduler.LaneHeavy, Run: func(context.Context) error { t.Error("queued task ran"); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	queued.Cancel()
	h.Cancel()
	lightDone := make(chan struct{})
	_, err = r.sched.Submit(context.Background(), scheduler.Task{ID: "heartbeat", Lane: scheduler.LaneControl, Run: func(context.Context) error { close(lightDone); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-lightDone:
	case <-time.After(2 * time.Second):
		t.Fatal("control lane blocked by heavy task")
	}
	gotStart := false
	for len(events) > 0 {
		e := <-events
		if e.TaskID == "running" && e.Type == scheduler.EventStarted {
			gotStart = true
		}
		if e.TaskID == "running" && e.Type == scheduler.EventFinished {
			t.Fatal("cancellation reported a finish before return")
		}
	}
	if !gotStart {
		t.Fatal("missing start event")
	}
	close(release)
	deadline := time.After(2 * time.Second)
	gotFinish := false
	for !gotFinish {
		select {
		case e := <-events:
			if e.TaskID == "queued" && (e.Type == scheduler.EventStarted || e.Type == scheduler.EventFinished) {
				t.Fatal("queued task reported execution")
			}

			if e.TaskID == "running" && e.Type == scheduler.EventFinished {
				gotFinish = true
			}
		case <-deadline:
			t.Fatal("missing actual finish event")
		}
	}
}
