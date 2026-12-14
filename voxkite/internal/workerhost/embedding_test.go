package workerhost

import (
	"context"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type embeddingHostRuntime struct {
	*fakeRuntime
	embed func(context.Context, speech.EmbeddingRequest) (speech.EmbeddingResponse, error)
}

func (r *embeddingHostRuntime) Embed(ctx context.Context, in speech.EmbeddingRequest) (speech.EmbeddingResponse, error) {
	return r.embed(ctx, in)
}

func TestEmbeddingCancellationAndHeartbeat(t *testing.T) {
	started := make(chan struct{})
	rt := &embeddingHostRuntime{fakeRuntime: newFakeRuntime(), embed: func(ctx context.Context, in speech.EmbeddingRequest) (speech.EmbeddingResponse, error) {
		close(started)
		<-ctx.Done()
		return speech.EmbeddingResponse{}, ctx.Err()
	}}
	capability := []string{"embedding.encode.v1"}
	h, _ := newTestHost(t, Options{Runtime: rt, Capabilities: capability})
	p := startTestHost(t, h)
	p.hello(t, "hello", protocol.Version, 0, capability, 7)
	input := speech.EmbeddingRequest{Model: "m", Input: []string{"hello"}, Profile: speech.EmbeddingRawV1}
	p.sendCommand(t, "stale", "embedding.encode", input, 6)
	p.sendCommand(t, "work", "embedding.encode", input, 7)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("encoding did not start")
	}
	p.sendCommand(t, "ping", protocol.CmdPing, nil, 7)
	if e := p.nextEnvelope(t); e.Type != protocol.CmdPong || e.RequestID != "ping" {
		t.Fatalf("pong: %+v", e)
	}
	p.sendCommand(t, "cancel", "request.cancel", map[string]string{"target_request_id": "work"}, 7)
	seen := map[string]protocol.Envelope{}
	for len(seen) < 2 {
		e := p.nextEnvelope(t)
		seen[e.RequestID] = e
	}
	if seen["cancel"].Type != protocol.TypeResponse || seen["work"].Type != protocol.TypeError || rewriteCode(t, seen["work"]) != speech.CodeCanceled {
		t.Fatalf("replies: %+v", seen)
	}
}
