package worker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestRewriteUnavailableWithoutNegotiation(t *testing.T) {
	rt, w := startTestRuntime(t, nil)
	_, err := rt.Process(context.Background(), transcript.Input{Text: "private", Mode: speech.ModeSmart})
	if speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("got %v, want unavailable", err)
	}
	if got := len(w.envelopesOfType(protocol.CmdTextRewrite)); got != 0 {
		t.Fatalf("unnegotiated worker received %d requests", got)
	}
}

func rewriteWorker(t *testing.T, handle func(*fakeWorker, protocol.Envelope)) (*Runtime, *fakeWorker) {
	t.Helper()
	return startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdHello {
			var hello protocol.HelloPayload
			if err := env.DecodePayload(&hello); err != nil {
				t.Error(err)
				return
			}
			found := false
			for _, cap := range hello.Capabilities {
				if cap == protocol.CmdTextRewrite {
					found = true
				}
			}
			if !found {
				t.Error("rewrite capability not offered")
			}
			ack, _ := protocol.NewEnvelope(protocol.CmdHelloAck, protocol.HelloAckPayload{ProtocolMajor: protocol.Version, Capabilities: []string{protocol.CmdTextRewrite}})
			ack.RequestID, ack.Generation = env.RequestID, env.Generation
			w.send(ack)
			return
		}
		handle(w, env)
	})
}

func TestRewriteSuccessAndRejection(t *testing.T) {
	rt, _ := rewriteWorker(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type != protocol.CmdTextRewrite {
			return
		}
		payload, err := env.DecodeTextRewrite()
		if err != nil || payload.Text != "private" {
			t.Errorf("invalid payload: %v", err)
		}
		result, _ := json.Marshal(protocol.TextRewriteResult{RawText: "private", SelectedText: "clean", Warnings: []string{"warning"}})
		reply, _ := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{Result: result})
		reply.RequestID, reply.Generation = env.RequestID, env.Generation
		w.send(reply)
	})
	got, err := rt.Process(context.Background(), transcript.Input{Text: "private", Mode: speech.ModeSmart})
	if err != nil || got.Raw != "private" || got.Selected != "clean" || len(got.Warnings) != 1 {
		t.Fatalf("result: %+v, %v", got, err)
	}
	for _, in := range []transcript.Input{{Mode: speech.ModeRaw}, {Mode: speech.ModeSmart, MaxOutput: 1}, {Mode: speech.ModeSmart, Text: strings.Repeat("x", protocol.MaxTextRewritePayloadBytes)}} {
		if _, err := rt.Process(context.Background(), in); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
}

func TestRewriteCancellationUsesWireID(t *testing.T) {
	received := make(chan protocol.Envelope, 4)
	rt, _ := rewriteWorker(t, func(_ *fakeWorker, env protocol.Envelope) { received <- env })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := rt.Process(ctx, transcript.Input{Mode: speech.ModeSmart}); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("early cancel: %v", err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := rt.Process(ctx, transcript.Input{Text: "private", Mode: speech.ModeSmart})
		done <- err
	}()
	req := <-received
	cancel()
	if err := <-done; speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("cancel: %v", err)
	}
	select {
	case cmd := <-received:
		var payload protocol.TextRewriteCancelPayload
		if err := cmd.DecodePayload(&payload); err != nil || cmd.Type != protocol.CmdTextRewriteCancel || payload.TargetRequestID != req.RequestID || cmd.RequestID == req.RequestID || cmd.Generation != req.Generation {
			t.Fatalf("bad cancellation: %+v %+v %v", cmd, payload, err)
		}
	case <-time.After(time.Second):
		t.Fatal("missing cancellation")
	}
}

func TestRewriteWorkerLossAndError(t *testing.T) {
	for _, lost := range []bool{false, true} {
		rt, w := rewriteWorker(t, func(w *fakeWorker, env protocol.Envelope) {
			if lost {
				w.close()
			} else {
				w.answerError(env, speech.CodeResourceExhausted, "rejected")
			}
		})
		_, err := rt.Process(context.Background(), transcript.Input{Mode: speech.ModeSmart})
		want := speech.CodeResourceExhausted
		if lost {
			want = speech.CodeWorkerLost
		}
		if speech.CodeOf(err) != want {
			t.Fatalf("lost=%v: %v", lost, err)
		}
		if n := len(w.envelopesOfType(protocol.CmdTextRewrite)); n != 1 {
			t.Fatalf("sent %d requests", n)
		}
	}
}

func TestRewriteIgnoresOtherGenerationAndBoundsResult(t *testing.T) {
	rt, _ := rewriteWorker(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type != protocol.CmdTextRewrite {
			return
		}
		stale, _ := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{Result: json.RawMessage(`{"selected_text":"stale"}`)})
		stale.RequestID, stale.Generation = env.RequestID, env.Generation+1
		w.send(stale)
		large, _ := json.Marshal(protocol.TextRewriteResult{SelectedText: strings.Repeat("x", protocol.MaxTextRewriteResultBytes)})
		reply, _ := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{Result: large})
		reply.RequestID, reply.Generation = env.RequestID, env.Generation
		w.send(reply)
	})
	_, err := rt.Process(context.Background(), transcript.Input{Mode: speech.ModeSmart})
	if speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("got %v", err)
	}
}

func TestRewriteTimeoutCancels(t *testing.T) {
	received := make(chan protocol.Envelope, 2)
	rt, _ := rewriteWorker(t, func(_ *fakeWorker, env protocol.Envelope) { received <- env })
	rt.client.requestTimeout = 20 * time.Millisecond
	_, err := rt.Process(context.Background(), transcript.Input{Mode: speech.ModeSmart})
	if speech.CodeOf(err) != speech.CodeDeadlineExceeded {
		t.Fatalf("timeout: %v", err)
	}
	request := <-received
	select {
	case cancel := <-received:
		var payload protocol.TextRewriteCancelPayload
		if cancel.Type != protocol.CmdTextRewriteCancel || cancel.DecodePayload(&payload) != nil || payload.TargetRequestID != request.RequestID {
			t.Fatal("wrong cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("missing cancellation")
	}
}

func TestRewriteNegotiationIsGenerationBound(t *testing.T) {
	rt, w := rewriteWorker(t, func(_ *fakeWorker, _ protocol.Envelope) {})
	rt.client.mu.Lock()
	rt.client.generation++
	rt.client.mu.Unlock()
	_, err := rt.Process(context.Background(), transcript.Input{Mode: speech.ModeSmart})
	if speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("got %v", err)
	}
	if len(w.envelopesOfType(protocol.CmdTextRewrite)) != 0 {
		t.Fatal("sent on a different generation")
	}
}

func TestServiceRewriteDropsRetiredConnectionResult(t *testing.T) {
	requests := make(chan protocol.Envelope, 1)
	sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		switch env.Type {
		case protocol.CmdHello:
			ack, _ := protocol.NewEnvelope(protocol.CmdHelloAck, protocol.HelloAckPayload{
				ProtocolMajor: protocol.Version,
				Capabilities:  []string{protocol.CmdTextRewrite},
			})
			ack.RequestID, ack.Generation = env.RequestID, env.Generation
			c.send(ack)
		case protocol.CmdTextRewrite:
			requests <- env
		default:
			defaultFakeScript(c, env)
		}
	}}
	service, err := NewServiceRuntime(Options{Spawner: sp, HeartbeatInterval: time.Hour}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := service.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })

	done := make(chan error, 1)
	go func() {
		_, err := service.Process(ctx, transcript.Input{Text: "raw", Mode: speech.ModeSmart})
		done <- err
	}()
	var env protocol.Envelope
	select {
	case env = <-requests:
	case err := <-done:
		t.Fatalf("rewrite did not start: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	service.supervisor.mu.Lock()
	previous := service.supervisor.generation
	service.supervisor.generation++
	service.supervisor.mu.Unlock()
	defer func() {
		service.supervisor.mu.Lock()
		service.supervisor.generation = previous
		service.supervisor.mu.Unlock()
	}()
	reply, _ := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{
		Result: json.RawMessage(`{"raw_text":"raw","selected_text":"stale"}`),
	})
	reply.RequestID, reply.Generation = env.RequestID, env.Generation
	sp.last().send(reply)
	select {
	case err := <-done:
		if speech.CodeOf(err) != speech.CodeWorkerLost {
			t.Fatalf("rewrite on retired generation returned %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestRewriteRefusesChangedRawText(t *testing.T) {
	rt, _ := rewriteWorker(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdTextRewrite {
			reply, _ := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{
				Result: json.RawMessage(`{"raw_text":"changed","selected_text":"changed"}`),
			})
			reply.RequestID, reply.Generation = env.RequestID, env.Generation
			w.send(reply)
		}
	})
	_, err := rt.Process(context.Background(), transcript.Input{Text: "raw", Mode: speech.ModeSmart})
	if speech.CodeOf(err) != speech.CodeInternal {
		t.Fatalf("answer changed raw text: %v", err)
	}
}

func TestServiceRewriteKeepsLegacyHello(t *testing.T) {
	sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdHello {
			ack, _ := protocol.NewEnvelope(protocol.CmdHelloAck, protocol.HelloAckPayload{
				ProtocolMajor: protocol.Version,
				Capabilities:  []string{protocol.CmdTextRewrite},
			})
			ack.RequestID = env.RequestID
			c.send(ack)
			return
		}
		defaultFakeScript(c, env)
	}}
	service, err := NewServiceRuntime(Options{Spawner: sp, StartupTimeout: 500 * time.Millisecond, HeartbeatInterval: time.Hour}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := service.Start(ctx); err != nil {
		t.Fatal(err)
	}
	_, err = service.Process(ctx, transcript.Input{Text: "raw", Mode: speech.ModeSmart})
	if speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("legacy handshake enabled rewrite: %v", err)
	}
	if got := len(sp.last().envelopesOfType(protocol.CmdTextRewrite)); got != 0 {
		t.Fatalf("legacy worker received %d rewrite requests", got)
	}
}
