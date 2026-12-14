package workerhost

import (
	"context"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestDuplicatePendingIDClosesWithoutAmbiguousReply(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	rt := newFakeRuntime()
	rt.newSession = func(context.Context, speech.SessionConfig) (speech.Session, error) {
		close(started)
		<-release
		return newFakeSession(), nil
	}
	h, _ := newTestHost(t, Options{Runtime: rt})
	peer := startTestHost(t, h)
	peer.hello(t, "hello", protocol.Version, 0, nil, 0)
	payload := protocol.SessionCreatePayload{Model: "fake-model"}
	peer.sendCommand(t, "duplicate", protocol.CmdSessionCreate, payload, 0)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first request did not start")
	}
	peer.sendCommand(t, "duplicate", protocol.CmdSessionCreate, payload, 0)
	select {
	case frame, ok := <-peer.frames:
		if ok {
			t.Fatalf("duplicate produced an ambiguous reply: %+v", frame)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("duplicate did not close the connection")
	}
}

// TestTheRequestMapRefusesMoreThanTheLimit checks that the map of the
// pending requests is bounded.
func TestTheRequestMapRefusesMoreThanTheLimit(t *testing.T) {
	m := newRequestMap(2)

	if err := m.add(newRequest("a", protocol.CmdSessionCreate)); err != nil {
		t.Fatalf("the first request was refused: %v", err)
	}
	if err := m.add(newRequest("b", protocol.CmdSessionCreate)); err != nil {
		t.Fatalf("the second request was refused: %v", err)
	}
	err := m.add(newRequest("c", protocol.CmdSessionCreate))
	if err == nil {
		t.Fatal("the third request was accepted, want a refusal")
	}
	if code := speech.CodeOf(err); code != speech.CodeBackpressure {
		t.Fatalf("the third request was refused with the code %q, want %q", code, speech.CodeBackpressure)
	}
	if got := m.len(); got != 2 {
		t.Fatalf("the map holds %d requests, want 2", got)
	}
}

// TestTheRequestMapRefusesADuplicateID checks that a peer cannot reuse the id
// of a request that is still pending.
func TestTheRequestMapRefusesADuplicateID(t *testing.T) {
	m := newRequestMap(4)

	if err := m.add(newRequest("a", protocol.CmdSessionCreate)); err != nil {
		t.Fatalf("the first request was refused: %v", err)
	}
	err := m.add(newRequest("a", protocol.CmdSessionCreate))
	if err == nil {
		t.Fatal("the duplicate request id was accepted, want a refusal")
	}
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Fatalf("the duplicate request id was refused with the code %q, want %q",
			code, speech.CodeInvalidArgument)
	}
}

// TestTheRequestMapTerminatesEveryRequest checks that no request stays
// unanswered when the connection ends.
func TestTheRequestMapTerminatesEveryRequest(t *testing.T) {
	m := newRequestMap(8)

	requests := make([]*request, 0, 3)
	for _, id := range []string{"a", "b", "c"} {
		req := newRequest(id, protocol.CmdSessionCreate)
		if err := m.add(req); err != nil {
			t.Fatalf("the request %q was refused: %v", id, err)
		}
		requests = append(requests, req)
	}

	failure := speech.NewError(speech.CodeUnavailable, "the connection ended")
	if failed := m.failAll(failure); failed != 3 {
		t.Fatalf("the map terminated %d requests, want 3", failed)
	}
	if got := m.len(); got != 0 {
		t.Fatalf("the map holds %d requests after the failure, want 0", got)
	}
	for _, req := range requests {
		err := req.wait()
		if err == nil {
			t.Fatalf("the request %q was finished without an error", req.id)
		}
		if code := speech.CodeOf(err); code != speech.CodeUnavailable {
			t.Fatalf("the request %q was finished with the code %q, want %q",
				req.id, code, speech.CodeUnavailable)
		}
	}
}

// TestTheRequestMapRefusesAfterTheFailure checks that a map that was closed
// by the failure of the connection does not accept a request any more.
func TestTheRequestMapRefusesAfterTheFailure(t *testing.T) {
	m := newRequestMap(4)
	m.failAll(speech.NewError(speech.CodeUnavailable, "the connection ended"))

	err := m.add(newRequest("a", protocol.CmdSessionCreate))
	if err == nil {
		t.Fatal("the closed map accepted a request")
	}
	if code := speech.CodeOf(err); code != speech.CodeUnavailable {
		t.Fatalf("the closed map refused the request with the code %q, want %q",
			code, speech.CodeUnavailable)
	}
}

// TestTheRequestIsFinishedOnlyOnce checks that a request is never finished
// twice.
func TestTheRequestIsFinishedOnlyOnce(t *testing.T) {
	req := newRequest("a", protocol.CmdSessionCreate)

	req.finish(speech.NewError(speech.CodeUnavailable, "the first error"))
	req.finish(speech.NewError(speech.CodeInternal, "the second error"))

	err := req.wait()
	if code := speech.CodeOf(err); code != speech.CodeUnavailable {
		t.Fatalf("the request was finished with the code %q, want %q", code, speech.CodeUnavailable)
	}
}
