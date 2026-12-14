package embedded

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type drainOnlineProvider struct {
	asr.ASRProvider
	stream *drainOnlineStream
}

func (p *drainOnlineProvider) Load(ctx context.Context, spec speech.ModelSpec) (asr.ASRModel, error) {
	m, err := p.ASRProvider.Load(ctx, spec)
	if err != nil {
		return nil, err
	}
	return &drainOnlineModel{ASRModel: m, stream: p.stream}, nil
}

type drainOnlineModel struct {
	asr.ASRModel
	stream *drainOnlineStream
}

func (m *drainOnlineModel) NewStream(context.Context, asr.DecodeOptions) (asr.ASRStream, error) {
	return m.stream, nil
}

type drainOnlineStream struct {
	entered, release chan struct{}
	closes           atomic.Int32
}

func (*drainOnlineStream) Feed(context.Context, speech.AudioBuffer) error { return nil }
func (*drainOnlineStream) DecodeAvailable(context.Context) ([]asr.SegmentResult, error) {
	return nil, nil
}
func (s *drainOnlineStream) Finish(context.Context) (asr.SegmentResult, error) {
	close(s.entered)
	<-s.release
	return asr.SegmentResult{}, nil
}
func (s *drainOnlineStream) Close() error { s.closes.Add(1); return nil }

func TestRuntimeOnlineEmptyFinishRetainsLeaseUntilStreamCloses(t *testing.T) {
	stream := &drainOnlineStream{entered: make(chan struct{}), release: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(stream.release) }) }
	rt := newTestRuntime(t, func(o *Options) {
		o.Config.Resources.MaxSessions = 1
		o.Resolver = onlineTestResolver()
		o.OnlineASR = &drainOnlineProvider{ASRProvider: onlineMockProvider(), stream: stream}
	})
	t.Cleanup(release)
	cfg := speech.SessionConfig{Model: mockOnlineASRModelID, Streaming: speech.StreamingTrue}
	s, err := rt.NewSession(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = s.Finish(context.Background()) }()
	select {
	case <-stream.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("finish did not start")
	}
	if err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	for range s.Events() {
	}
	if err := s.Close(); speech.CodeOf(err) != speech.CodeDeadlineExceeded {
		t.Fatalf("pending close = %v, want DEADLINE_EXCEEDED", err)
	}
	if n := stream.closes.Load(); n != 0 {
		t.Fatalf("stream closed while running: %d", n)
	}
	if n := rt.manager.Status(mockOnlineASRModelID).RefCount; n != 1 {
		t.Fatalf("model references = %d", n)
	}
	if _, err := rt.NewSession(context.Background(), cfg); !errors.Is(err, speech.ErrResourceExhausted) {
		t.Fatalf("session slot: %v", err)
	}
	release()
	deadline := time.Now().Add(3 * time.Second)
	for {
		rt.mu.Lock()
		n := rt.sessionCount
		rt.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("slot not released")
		}
		time.Sleep(time.Millisecond)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("settled close: %v", err)
	}
	if n := stream.closes.Load(); n != 1 {
		t.Fatalf("stream close count = %d", n)
	}
	if n := rt.manager.Status(mockOnlineASRModelID).RefCount; n != 0 {
		t.Fatalf("model references after drain = %d", n)
	}
	next, err := rt.NewSession(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}
