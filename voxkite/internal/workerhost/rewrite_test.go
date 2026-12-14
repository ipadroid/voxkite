package workerhost

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type rewriteRuntime struct {
	*fakeRuntime
	process func(context.Context, transcript.Input) (transcript.Result, error)
}

func TestRewriteGenerationAndProviderError(t *testing.T) {
	rt := &rewriteRuntime{fakeRuntime: newFakeRuntime(), process: func(context.Context, transcript.Input) (transcript.Result, error) {
		return transcript.Result{}, errors.New("private provider detail")
	}}
	h, _ := newTestHost(t, Options{Runtime: rt, Capabilities: []string{protocol.CmdTextRewrite}})
	p := startTestHost(t, h)
	p.hello(t, "hello", protocol.Version, 0, []string{protocol.CmdTextRewrite}, 12)
	payload := protocol.TextRewritePayload{Text: "private input", Mode: speech.ModeSmart}
	p.sendCommand(t, "stale", protocol.CmdTextRewrite, payload, 11)
	p.sendCommand(t, "ping", protocol.CmdPing, nil, 12)
	if e := p.nextEnvelope(t); e.RequestID != "ping" || e.Type != protocol.CmdPong {
		t.Fatalf("stale command was not dropped: %+v", e)
	}
	p.sendCommand(t, "error", protocol.CmdTextRewrite, payload, 12)
	e := p.nextEnvelope(t)
	if e.Type != protocol.TypeError || strings.Contains(string(e.Payload), "private") {
		t.Fatalf("unsanitized provider error: %+v", e)
	}
	p.sendCommand(t, "zero", protocol.CmdTextRewrite, payload, 0)
	select {
	case _, ok := <-p.frames:
		if ok {
			t.Fatal("zero generation was accepted")
		}
	case <-time.After(time.Second):
		t.Fatal("zero generation did not close the invalid connection")
	}
}

func (r *rewriteRuntime) Process(ctx context.Context, in transcript.Input) (transcript.Result, error) {
	return r.process(ctx, in)
}
func rewriteCode(t *testing.T, env protocol.Envelope) speech.Code {
	t.Helper()
	var p speech.ErrorPayload
	if err := env.DecodePayload(&p); err != nil {
		t.Fatal(err)
	}
	return p.Error.Code
}
func TestRewriteCancellationAndHeartbeat(t *testing.T) {
	started := make(chan struct{})
	rt := &rewriteRuntime{fakeRuntime: newFakeRuntime(), process: func(ctx context.Context, in transcript.Input) (transcript.Result, error) {
		close(started)
		<-ctx.Done()
		return transcript.Result{Selected: in.Text}, nil
	}}
	h, _ := newTestHost(t, Options{Runtime: rt, Capabilities: []string{protocol.CmdTextRewrite}})
	p := startTestHost(t, h)
	p.hello(t, "hello", protocol.Version, 0, []string{protocol.CmdTextRewrite}, 7)
	p.sendCommand(t, "rewrite", protocol.CmdTextRewrite, protocol.TextRewritePayload{Text: "secret", Mode: speech.ModeSmart}, 7)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("rewrite did not start")
	}
	p.sendCommand(t, "ping", protocol.CmdPing, nil, 7)
	if e := p.nextEnvelope(t); e.Type != protocol.CmdPong || e.RequestID != "ping" {
		t.Fatalf("pong: %+v", e)
	}
	p.sendCommand(t, "cancel", protocol.CmdTextRewriteCancel, protocol.TextRewriteCancelPayload{TargetRequestID: "rewrite"}, 7)
	seen := map[string]protocol.Envelope{}
	for len(seen) < 2 {
		e := p.nextEnvelope(t)
		seen[e.RequestID] = e
	}
	if seen["cancel"].Type != protocol.TypeResponse || seen["rewrite"].Type != protocol.TypeError || rewriteCode(t, seen["rewrite"]) != speech.CodeCanceled {
		t.Fatalf("replies: %+v", seen)
	}
}
func TestRewriteNegotiationAndBounds(t *testing.T) {
	for _, tc := range []struct {
		name       string
		host, peer []string
		gen        uint64
		want       bool
	}{{"enabled", []string{protocol.CmdTextRewrite}, []string{protocol.CmdTextRewrite}, 3, true}, {"host absent", nil, []string{protocol.CmdTextRewrite}, 3, false}, {"peer absent", []string{protocol.CmdTextRewrite}, nil, 3, false}, {"zero generation", []string{protocol.CmdTextRewrite}, []string{protocol.CmdTextRewrite}, 0, false}} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newTestHost(t, Options{Capabilities: tc.host})
			p := startTestHost(t, h)
			e := p.hello(t, "hello", protocol.Version, 0, tc.peer, tc.gen)
			var ack protocol.HelloAckPayload
			if err := e.DecodePayload(&ack); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, c := range ack.Capabilities {
				if c == protocol.CmdTextRewrite {
					found = true
				}
			}
			if found != tc.want {
				t.Fatalf("capabilities %v", ack.Capabilities)
			}
		})
	}
	rt := &rewriteRuntime{fakeRuntime: newFakeRuntime(), process: func(context.Context, transcript.Input) (transcript.Result, error) {
		return transcript.Result{Selected: strings.Repeat("x", protocol.MaxTextRewriteResultBytes)}, nil
	}}
	h, _ := newTestHost(t, Options{Runtime: rt, Capabilities: []string{protocol.CmdTextRewrite}})
	p := startTestHost(t, h)
	p.hello(t, "hello", protocol.Version, 0, []string{protocol.CmdTextRewrite}, 3)
	for _, tc := range []struct {
		id      string
		payload any
	}{{"input", protocol.TextRewritePayload{Text: strings.Repeat("x", protocol.MaxTextRewritePayloadBytes), Mode: speech.ModeSmart}}, {"output", protocol.TextRewritePayload{Text: "ok", Mode: speech.ModeSmart}}} {
		p.sendCommand(t, tc.id, protocol.CmdTextRewrite, tc.payload, 3)
		e := p.nextEnvelope(t)
		if e.Type != protocol.TypeError || rewriteCode(t, e) != speech.CodeResourceExhausted {
			b, _ := json.Marshal(e)
			t.Fatalf("%s: %s", tc.id, b)
		}
	}
}

func TestRewriteImmediateCancelAndDisconnect(t *testing.T) {
	for _, disconnect := range []bool{false, true} {
		t.Run(map[bool]string{false: "immediate", true: "disconnect"}[disconnect], func(t *testing.T) {
			entered := make(chan struct{})
			stopped := make(chan struct{})
			rt := &rewriteRuntime{fakeRuntime: newFakeRuntime(), process: func(ctx context.Context, _ transcript.Input) (transcript.Result, error) {
				close(entered)
				<-ctx.Done()
				close(stopped)
				return transcript.Result{}, ctx.Err()
			}}
			h, _ := newTestHost(t, Options{Runtime: rt, Capabilities: []string{protocol.CmdTextRewrite}})
			p := startTestHost(t, h)
			p.hello(t, "hello", protocol.Version, 0, []string{protocol.CmdTextRewrite}, 4)
			p.sendCommand(t, "work", protocol.CmdTextRewrite, protocol.TextRewritePayload{Text: "x", Mode: speech.ModeSmart}, 4)
			if disconnect {
				select {
				case <-entered:
				case <-time.After(time.Second):
					t.Fatal("not started")
				}
				p.cancel()
			} else {
				p.sendCommand(t, "cancel", protocol.CmdTextRewriteCancel, protocol.TextRewriteCancelPayload{TargetRequestID: "work"}, 4)
			}
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("context not canceled")
			}
			if !disconnect {
				replies := map[string]protocol.Envelope{}
				for len(replies) < 2 {
					e := p.nextEnvelope(t)
					replies[e.RequestID] = e
				}
				if rewriteCode(t, replies["work"]) != speech.CodeCanceled || replies["cancel"].Type != protocol.TypeResponse {
					t.Fatal(replies)
				}
			}
		})
	}
}

func TestRewriteSuccessAndUnavailable(t *testing.T) {
	calls := 0
	rt := &rewriteRuntime{fakeRuntime: newFakeRuntime(), process: func(_ context.Context, in transcript.Input) (transcript.Result, error) {
		calls++
		return transcript.Result{Raw: in.Text, Selected: "done", Warnings: []string{"warning"}}, nil
	}}
	h, _ := newTestHost(t, Options{Runtime: rt, Capabilities: []string{protocol.CmdTextRewrite}})
	p := startTestHost(t, h)
	p.hello(t, "hello", protocol.Version, 0, []string{protocol.CmdTextRewrite}, 9)
	p.sendCommand(t, "ok", protocol.CmdTextRewrite, protocol.TextRewritePayload{Text: "input", Mode: speech.ModeRewrite}, 9)
	e := p.nextEnvelope(t)
	var response protocol.ResponsePayload
	if e.Type != protocol.TypeResponse || e.DecodePayload(&response) != nil {
		t.Fatalf("response: %+v", e)
	}
	var result protocol.TextRewriteResult
	if err := json.Unmarshal(response.Result, &result); err != nil || result.RawText != "input" || result.SelectedText != "done" || len(result.Warnings) != 1 {
		t.Fatalf("result: %+v %v", result, err)
	}
	p.sendCommand(t, "missing", protocol.CmdTextRewriteCancel, protocol.TextRewriteCancelPayload{TargetRequestID: "none"}, 9)
	if e := p.nextEnvelope(t); e.Type != protocol.TypeResponse {
		t.Fatal(e)
	}
	h2, _ := newTestHost(t, Options{Runtime: rt})
	p2 := startTestHost(t, h2)
	p2.hello(t, "hello", protocol.Version, 0, []string{protocol.CmdTextRewrite}, 9)
	p2.sendCommand(t, "no", protocol.CmdTextRewrite, protocol.TextRewritePayload{Text: "input", Mode: speech.ModeSmart}, 9)
	e = p2.nextEnvelope(t)
	if e.Type != protocol.TypeError || rewriteCode(t, e) != speech.CodeUnavailable {
		t.Fatal(e)
	}
	if calls != 1 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestRewriteRequestCancellationScopeAndAdmission(t *testing.T) {
	m := newRequestMap(2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rewrite := newRequest("rewrite", protocol.CmdTextRewrite)
	rewrite.cancel = cancel
	otherCtx, otherCancel := context.WithCancel(context.Background())
	defer otherCancel()
	other := newRequest("other", protocol.CmdPing)
	other.cancel = otherCancel
	if err := m.add(rewrite); err != nil {
		t.Fatal(err)
	}
	if err := m.add(other); err != nil {
		t.Fatal(err)
	}
	if err := m.add(newRequest("rewrite", protocol.CmdTextRewriteCancel)); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("duplicate: %v", err)
	}
	if err := m.add(newRequest("extra", protocol.CmdTextRewriteCancel)); speech.CodeOf(err) != speech.CodeBackpressure {
		t.Fatalf("limit: %v", err)
	}
	m.cancelStandalone("other", protocol.CmdTextRewrite)
	if otherCtx.Err() != nil {
		t.Fatal("canceled an unrelated request")
	}
	m.cancelStandalone("rewrite", protocol.CmdTextRewrite)
	if err := m.completeStandalone(rewrite, ctx); err != context.Canceled {
		t.Fatalf("completion after cancel: %v", err)
	}

	finishedCtx, finishedCancel := context.WithCancel(context.Background())
	defer finishedCancel()
	finished := newRequest("finished", protocol.CmdTextRewrite)
	finished.cancel = finishedCancel
	m.remove("rewrite")
	if err := m.add(finished); err != nil {
		t.Fatal(err)
	}
	if err := m.completeStandalone(finished, finishedCtx); err != nil {
		t.Fatal(err)
	}
	m.cancelStandalone("finished", protocol.CmdTextRewrite)
	if finishedCtx.Err() != nil {
		t.Fatal("canceled completed rewrite")
	}
}
