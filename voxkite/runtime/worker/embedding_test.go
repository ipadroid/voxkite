package worker

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestWorkerEmbeddingNegotiationAndCancel(t *testing.T) {
	input := speech.EmbeddingRequest{Model: "q8", Input: []string{"hello"}, Profile: speech.EmbeddingRawV1}
	legacy, old := startTestRuntime(t, nil)
	if _, err := legacy.Embed(context.Background(), input); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("legacy worker: %v", err)
	}
	if len(old.envelopesOfType(protocol.CmdEmbedding)) != 0 {
		t.Fatal("sent an unnegotiated command")
	}

	received := make(chan protocol.Envelope, 2)
	rt, _ := startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
		switch env.Type {
		case protocol.CmdHello:
			var hello protocol.HelloPayload
			if err := env.DecodePayload(&hello); err != nil || !slices.Contains(hello.Capabilities, protocol.EmbeddingV1) {
				t.Errorf("hello: %+v, %v", hello, err)
			}
			ack, _ := protocol.NewEnvelope(protocol.CmdHelloAck, protocol.HelloAckPayload{ProtocolMajor: protocol.Version, Capabilities: []string{protocol.EmbeddingV1}})
			ack.RequestID, ack.Generation = env.RequestID, env.Generation
			w.send(ack)
		case protocol.CmdEmbedding:
			req, err := env.DecodeEmbedding()
			if err != nil {
				t.Error(err)
				return
			}
			if req.Input[0] == "cancel" {
				received <- env
				return
			}
			out := json.RawMessage(`{"model":"q8","version":"1","vector_space_id":"space","profile":"raw-v1","dimensions":1,"embeddings":[[1]],"usage":{"prompt_tokens":2,"total_tokens":2}}`)
			reply, _ := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{Result: out})
			reply.RequestID, reply.Generation = env.RequestID, env.Generation+1
			w.send(reply)
			reply.Generation = env.Generation
			w.send(reply)
		case protocol.CmdRequestCancel:
			received <- env
		}
	})
	if result, err := rt.Embed(context.Background(), input); err != nil || result.Dimensions != 1 || result.Usage.PromptTokens != 2 {
		t.Fatalf("result: %+v, %v", result, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	input.Input = []string{"cancel"}
	done := make(chan error, 1)
	go func() { _, err := rt.Embed(ctx, input); done <- err }()
	var request protocol.Envelope
	select {
	case request = <-received:
	case <-time.After(time.Second):
		t.Fatal("request never reached worker")
	}
	cancel()
	if err := <-done; speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("canceled: %v", err)
	}
	select {
	case cmd := <-received:
		var value protocol.RequestCancelPayload
		if err := cmd.DecodePayload(&value); err != nil || cmd.Type != protocol.CmdRequestCancel || value.TargetRequestID != request.RequestID || cmd.Generation != request.Generation || cmd.RequestID == request.RequestID {
			t.Fatalf("cancellation: %+v %+v, %v", cmd, value, err)
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not receive cancellation")
	}
}
