package embedded

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestRuntimeOnlineFinishDeadlineRetainsModelUntilReturn(t *testing.T) {
	stream := &drainOnlineStream{entered: make(chan struct{}), release: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(stream.release) }) }
	rt := newTestRuntime(t, func(o *Options) {
		o.Resolver = onlineTestResolver()
		o.OnlineASR = &drainOnlineProvider{ASRProvider: onlineMockProvider(), stream: stream}
		o.Config.Timeouts.Decode = config.AudioTimeout{Base: config.Duration(60 * time.Millisecond), Max: config.Duration(60 * time.Millisecond)}
	})
	defer release()
	s, err := rt.NewSession(context.Background(), speech.SessionConfig{Model: mockOnlineASRModelID, Streaming: speech.StreamingTrue})
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan struct{})
	go func() { _, _ = s.Finish(context.Background()); close(finished) }()
	select {
	case <-stream.entered:
	case <-time.After(time.Second):
		t.Fatal("finish did not start")
	}
	events := make(chan []speech.Event, 1)
	go func() {
		var all []speech.Event
		for ev := range s.Events() {
			all = append(all, ev)
		}
		events <- all
	}()
	var all []speech.Event
	select {
	case all = <-events:
	case <-time.After(time.Second):
		t.Fatal("actor did not terminate")
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("Finish did not return")
	}
	terminals := 0
	for _, ev := range all {
		if p, ok := ev.Payload.(speech.ErrorPayload); ok && p.Terminal {
			terminals++
			if p.Error.Code != speech.CodeDeadlineExceeded {
				t.Fatalf("terminal: %v", p.Error)
			}
		}
	}
	if terminals != 1 {
		t.Fatalf("terminal count %d, events %v", terminals, all)
	}
	if stream.closes.Load() != 0 || rt.manager.Status(mockOnlineASRModelID).RefCount != 1 {
		t.Fatal("stream or model released while blocked")
	}
	release()
	deadline := time.After(3 * time.Second)
	for rt.manager.Status(mockOnlineASRModelID).RefCount != 0 {
		select {
		case <-deadline:
			t.Fatal("model lease not released")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if stream.closes.Load() != 1 {
		t.Fatalf("close count %d", stream.closes.Load())
	}
}
