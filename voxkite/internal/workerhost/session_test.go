package workerhost

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestFinishWaitsForAudioAndPrecedingEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		sess := &gatedAudioSession{fakeSession: newFakeSession(), release: release}
		var feedsAtFinish []int64
		sess.finish = func(context.Context) (speech.Transcript, error) {
			feedsAtFinish = append([]int64{}, sess.fed...)
			return speech.Transcript{}, nil
		}
		r, route, wire := startAudioRoute(t, sess)
		queueAudio(r, route, 4)
		synctest.Wait()
		if total, used := ingressCounts(r.host, route); total != 8 || used != 8 {
			t.Fatalf("audio during blocked Feed: %d/%d", total, used)
		}

		dispatchSessionCommand(r, route, protocol.CmdSessionFinish, "finish")
		r.handleAudio(ipc.AudioFrame{SessionID: route.uuid, Seq: 5, StartSample: 4, PCM: []byte{0, 0}})
		dispatchSessionCommand(r, route, protocol.CmdPing, "ping")
		synctest.Wait()
		if feedsAtFinish != nil {
			t.Errorf("finish started while the first Feed was blocked, with offsets %v", feedsAtFinish)
		}
		assertEnvelopes(t, wire, []string{protocol.CmdPong})

		close(release)
		synctest.Wait()
		if total, used := ingressCounts(r.host, route); total != 0 || used != 0 {
			t.Fatalf("audio after normal drain: %d/%d", total, used)
		}
		if want := []int64{0, 1, 2, 3}; !reflect.DeepEqual(feedsAtFinish, want) {
			t.Errorf("finish saw offsets %v, want %v", feedsAtFinish, want)
		}
		assertEnvelopes(t, wire, nil)

		go r.forwardEvents(route)
		synctest.Wait()
		events := assertEnvelopes(t, wire, []string{
			string(speech.EventAudioAccepted), string(speech.EventAudioAccepted),
			string(speech.EventAudioAccepted), string(speech.EventAudioAccepted),
			string(speech.EventSessionCompleted),
		})
		if completed := events[len(events)-1]; completed.RequestID != "finish" || completed.Seq != 5 {
			t.Errorf("completed request/seq = %q/%d, want finish/5", completed.RequestID, completed.Seq)
		}
	})
}

func TestCancelDiscardsAudioWhileFinishWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sess := &gatedAudioSession{fakeSession: newFakeSession(), release: make(chan struct{})}
		finishCalled := false
		sess.finish = func(context.Context) (speech.Transcript, error) {
			finishCalled = true
			return speech.Transcript{}, nil
		}
		r, route, wire := startAudioRoute(t, sess)
		go r.forwardEvents(route)
		queueAudio(r, route, 4)
		synctest.Wait()

		dispatchSessionCommand(r, route, protocol.CmdSessionFinish, "finish")
		synctest.Wait()
		dispatchSessionCommand(r, route, protocol.CmdSessionCancel, "cancel")
		synctest.Wait()

		if finishCalled || sess.feedCalls != 1 || len(sess.fed) != 0 || !sess.wasCanceled() {
			t.Errorf("finish called=%t, Feed calls=%d, admitted=%v, canceled=%t",
				finishCalled, sess.feedCalls, sess.fed, sess.wasCanceled())
		}
		if route.ctx.Err() == nil || r.host.Stats().Pending != 0 {
			t.Errorf("cancel left the route active or requests pending: ctx=%v, pending=%d",
				route.ctx.Err(), r.host.Stats().Pending)
		}
		if total, used := ingressCounts(r.host, route); total != 0 || used != 0 {
			t.Fatalf("audio after cancel: %d/%d", total, used)
		}
		events := readEnvelopes(t, wire)
		assertCanceledFinish(t, events)
	})
}

func TestFinishReportsAudioRefusal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		sess := &gatedAudioSession{
			fakeSession: newFakeSession(),
			release:     release,
			feedErr:     speech.ErrBackpressure,
		}
		finishCalled := false
		sess.finish = func(context.Context) (speech.Transcript, error) {
			finishCalled = true
			return speech.Transcript{}, nil
		}
		r, route, wire := startAudioRoute(t, sess)
		go r.forwardEvents(route)
		queueAudio(r, route, 4)
		synctest.Wait()
		dispatchSessionCommand(r, route, protocol.CmdSessionFinish, "finish")
		synctest.Wait()

		close(release)
		synctest.Wait()
		if total, used := ingressCounts(r.host, route); total != 0 || used != 0 {
			t.Fatalf("audio after Feed failure: %d/%d", total, used)
		}
		if finishCalled || sess.feedCalls != 1 || len(sess.fed) != 0 {
			t.Errorf("finish called=%t, Feed calls=%d, admitted=%v", finishCalled, sess.feedCalls, sess.fed)
		}
		var terminalErrors, finishErrors int
		events := readEnvelopes(t, wire)
		for _, env := range events {
			checkErrorCode(t, env, speech.CodeBackpressure)
			switch {
			case env.SessionID == route.id:
				terminalErrors++
			case env.RequestID == "finish":
				finishErrors++
			}
		}
		if len(events) != 2 || terminalErrors != 1 || finishErrors != 1 {
			t.Errorf("got %d envelopes (%d terminal errors, %d finish errors), want 2 (1 each)",
				len(events), terminalErrors, finishErrors)
		}
	})
}

func TestFinishPreservesATerminalEventDuringAudioDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sess := &gatedAudioSession{fakeSession: newFakeSession(), release: make(chan struct{})}
		r, route, wire := startAudioRoute(t, sess)
		go r.forwardEvents(route)
		queueAudio(r, route, 4)
		synctest.Wait()
		dispatchSessionCommand(r, route, protocol.CmdSessionFinish, "finish")
		synctest.Wait()

		sess.emit(speech.Event{
			Type: speech.EventError,
			Payload: speech.ErrorPayload{
				Error:    speech.ErrorBody{Code: speech.CodeSlowConsumer, Message: "slow consumer"},
				Terminal: true,
			},
		})
		sess.closeEvents()
		synctest.Wait()

		events := assertEnvelopes(t, wire, []string{protocol.TypeError, protocol.TypeError})
		checkErrorCode(t, events[0], speech.CodeSlowConsumer)
		checkErrorCode(t, events[1], speech.CodeSlowConsumer)
		if events[0].SessionID != route.id || events[1].RequestID != "finish" {
			t.Errorf("terminal session ID = %q, finish request ID = %q, want %q and finish",
				events[0].SessionID, events[1].RequestID, route.id)
		}
	})
}

type gatedAudioSession struct {
	*fakeSession
	release   <-chan struct{}
	feedErr   error
	feedCalls int
	fed       []int64
}

func (s *gatedAudioSession) Feed(ctx context.Context, frame speech.AudioFrame) error {
	s.feedCalls++
	select {
	case <-s.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	if s.feedErr != nil {
		return s.feedErr
	}
	s.fed = append(s.fed, frame.StartSample)
	s.emit(speech.Event{
		Type:    speech.EventAudioAccepted,
		Payload: speech.AudioAcceptedPayload{AcceptedSamples: frame.StartSample + 1},
	})
	return nil
}

type audioRouteWire struct{ bytes.Buffer }

func (w *audioRouteWire) Close() error { return nil }

func startAudioRoute(t *testing.T, sess speech.Session) (*router, *sessionRoute, *audioRouteWire) {
	t.Helper()
	h, _ := newTestHost(t, Options{Runtime: newFakeRuntime()})
	wire := &audioRouteWire{}
	r := newRouter(h, &fakePeerConn{ReadWriteCloser: wire})
	r.ctx, r.cancel = context.WithCancel(context.Background())
	t.Cleanup(func() {
		r.cancel()
		if err := r.conn.Close(); err != nil {
			t.Errorf("close test connection: %v", err)
		}
	})
	route, err := newSessionRoute(r.ctx, sess, speech.FormatPCM16Mono16k)
	if err != nil {
		t.Fatalf("create session route: %v", err)
	}
	r.sessions[route.id] = route
	r.host.stats.sessions.Add(1)
	go r.feedAudio(route)
	return r, route, wire
}

func queueAudio(r *router, route *sessionRoute, count uint64) {
	for i := uint64(0); i < count; i++ {
		r.handleAudio(ipc.AudioFrame{SessionID: route.uuid, Seq: i + 1, StartSample: i, PCM: []byte{0, 0}})
	}
}

func dispatchSessionCommand(r *router, route *sessionRoute, typ, requestID string) {
	r.handleEnvelope(protocol.Envelope{Type: typ, RequestID: requestID, SessionID: route.id})
}

func readEnvelopes(t *testing.T, wire io.Reader) []protocol.Envelope {
	t.Helper()
	var events []protocol.Envelope
	for {
		frame, err := ipc.ReadFrame(wire)
		if errors.Is(err, io.EOF) {
			return events
		}
		if err != nil {
			t.Fatalf("read worker frame: %v", err)
		}
		env, err := ipc.DecodeJSON(frame)
		if err != nil {
			t.Fatalf("decode worker envelope: %v", err)
		}
		events = append(events, env)
	}
}

func assertEnvelopes(t *testing.T, wire io.Reader, want []string) []protocol.Envelope {
	t.Helper()
	events := readEnvelopes(t, wire)
	var got []string
	for _, env := range events {
		got = append(got, env.Type)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("worker envelope types = %v, want %v", got, want)
	}
	return events
}

func checkErrorCode(t *testing.T, env protocol.Envelope, want speech.Code) {
	t.Helper()
	var payload speech.ErrorPayload
	if env.Type != protocol.TypeError {
		t.Errorf("envelope type = %q, want %q", env.Type, protocol.TypeError)
	} else if err := env.DecodePayload(&payload); err != nil {
		t.Errorf("decode error payload: %v", err)
	} else if payload.Error.Code != want || payload.Terminal != (env.SessionID != "") {
		t.Errorf("error payload = %+v, want code %s and terminal=%t", payload, want, env.SessionID != "")
	}
}

func assertCanceledFinish(t *testing.T, events []protocol.Envelope) {
	t.Helper()
	var canceled, finishErrors int
	for _, env := range events {
		switch env.RequestID {
		case "cancel":
			if env.Type == string(speech.EventSessionCanceled) {
				canceled++
			}
		case "finish":
			checkErrorCode(t, env, speech.CodeCanceled)
			finishErrors++
		}
	}
	if len(events) != 2 || canceled != 1 || finishErrors != 1 {
		t.Errorf("got %d envelopes (%d canceled, %d finish errors), want 2 (1 each)",
			len(events), canceled, finishErrors)
	}
}

func TestIngressPerSessionBudgetCancelsWithoutAdvancing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sess := &gatedAudioSession{fakeSession: newFakeSession(), release: make(chan struct{})}
		r, route, _ := startAudioRoute(t, sess)
		pcm := make([]byte, 512<<10)
		r.handleAudio(ipc.AudioFrame{SessionID: route.uuid, Seq: 1, StartSample: 0, PCM: pcm})
		synctest.Wait()
		r.handleAudio(ipc.AudioFrame{SessionID: route.uuid, Seq: 2, StartSample: uint64(len(pcm) / 2), PCM: pcm})
		r.handleAudio(ipc.AudioFrame{SessionID: route.uuid, Seq: 3, StartSample: uint64(len(pcm)), PCM: []byte{0, 0}})
		synctest.Wait()
		if route.ctx.Err() == nil {
			t.Fatal("session was not canceled when PCM exceeded 1 MiB")
		}
		route.mu.Lock()
		seq, offset := route.nextAudioSeq, route.nextStartSample
		route.mu.Unlock()
		if seq != 3 || offset != uint64(len(pcm)) {
			t.Fatalf("rejected frame advanced sequence/offset: %d/%d", seq, offset)
		}
	})
}

func ingressCounts(h *Host, s *sessionRoute) (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h.ingressMu.Lock()
	defer h.ingressMu.Unlock()
	return h.ingressBytes, s.audioBytes
}

func TestIngressHostBudgetAcrossSessionsAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := newTestHost(t, Options{})
		r := &router{host: h}
		var routes []*sessionRoute
		pcm := make([]byte, 512<<10)
		for i := 0; i < 5; i++ {
			route, err := newSessionRoute(context.Background(), newFakeSession(), speech.FormatPCM16Mono16k)
			if err != nil {
				t.Fatal(err)
			}
			routes = append(routes, route)
			if i == 4 {
				break
			}
			for j := uint64(0); j < 2; j++ {
				err := route.acceptAudio(ipc.AudioFrame{Seq: j + 1, StartSample: j * uint64(len(pcm)/2), PCM: pcm}, h)
				if err != nil {
					t.Fatalf("route %d frame %d: %v", i, j, err)
				}
			}
		}
		if total, _ := ingressCounts(h, routes[0]); total != 4<<20 {
			t.Fatalf("global bytes=%d", total)
		}
		rejected := ipc.AudioFrame{Seq: 1, StartSample: 0, PCM: []byte{0, 0}}
		if err := routes[4].acceptAudio(rejected, h); speech.CodeOf(err) != speech.CodeBackpressure {
			t.Fatalf("global limit: %v", err)
		}
		if total, used := ingressCounts(h, routes[4]); total != 4<<20 || used != 0 || routes[4].nextAudioSeq != 1 || routes[4].nextStartSample != 0 {
			t.Fatalf("rejected frame changed accounting/sequence: %d/%d seq=%d offset=%d", total, used, routes[4].nextAudioSeq, routes[4].nextStartSample)
		}
		for _, route := range routes[:4] {
			route.close()
			go r.feedAudio(route)
		}
		synctest.Wait()
		if total, _ := ingressCounts(h, routes[4]); total != 0 {
			t.Fatalf("global bytes after cleanup=%d", total)
		}
		if err := routes[4].acceptAudio(rejected, h); err != nil {
			t.Fatalf("admission did not recover: %v", err)
		}
		routes[4].close()
		go r.feedAudio(routes[4])
		synctest.Wait()
		if total, used := ingressCounts(h, routes[4]); total != 0 || used != 0 {
			t.Fatalf("recovery cleanup = %d/%d", total, used)
		}
	})
}

func TestIngressQueueFullReturnsReservationWithoutAdvancing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, _ := newTestHost(t, Options{})
		r := &router{host: h}
		route, err := newSessionRoute(context.Background(), newFakeSession(), speech.FormatPCM16Mono16k)
		if err != nil {
			t.Fatal(err)
		}
		for i := uint64(0); i < audioQueueDepth; i++ {
			if err := route.acceptAudio(ipc.AudioFrame{Seq: i + 1, StartSample: i, PCM: []byte{0, 0}}, h); err != nil {
				t.Fatal(err)
			}
		}
		err = route.acceptAudio(ipc.AudioFrame{Seq: audioQueueDepth + 1, StartSample: audioQueueDepth, PCM: []byte{0, 0}}, h)
		if speech.CodeOf(err) != speech.CodeBackpressure {
			t.Fatalf("queue full: %v", err)
		}
		if total, used := ingressCounts(h, route); total != audioQueueDepth*2 || used != audioQueueDepth*2 || route.nextAudioSeq != audioQueueDepth+1 || route.nextStartSample != audioQueueDepth {
			t.Fatalf("failed enqueue accounting: %d/%d seq=%d offset=%d", total, used, route.nextAudioSeq, route.nextStartSample)
		}
		route.close()
		go r.feedAudio(route)
		synctest.Wait()
		if total, used := ingressCounts(h, route); total != 0 || used != 0 {
			t.Fatalf("discarded queue accounting: %d/%d", total, used)
		}
	})
}

type ingressBlockedSession struct {
	*fakeSession
	entered chan struct{}
	release chan struct{}
	calls   int
}

func (s *ingressBlockedSession) Feed(_ context.Context, _ speech.AudioFrame) error {
	s.calls++
	close(s.entered)
	<-s.release
	return nil
}

func TestIngressCloseRetainsBorrowedFrameUntilFeedReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sess := &ingressBlockedSession{fakeSession: newFakeSession(), entered: make(chan struct{}), release: make(chan struct{})}
		r, route, _ := startAudioRoute(t, sess)
		pcm := make([]byte, 64<<10)
		r.handleAudio(ipc.AudioFrame{SessionID: route.uuid, Seq: 1, PCM: pcm})
		<-sess.entered
		r.handleAudio(ipc.AudioFrame{SessionID: route.uuid, Seq: 2, StartSample: uint64(len(pcm) / 2), PCM: pcm})
		route.close()
		synctest.Wait()
		if total, used := ingressCounts(r.host, route); total != 2*len(pcm) || used != total {
			t.Fatalf("premature release during Feed: %d/%d", total, used)
		}
		close(sess.release)
		synctest.Wait()
		if total, used := ingressCounts(r.host, route); total != 0 || used != 0 || sess.calls != 1 {
			t.Fatalf("after cancel: %d/%d Feed calls=%d", total, used, sess.calls)
		}
	})
}

func TestIngressConnectionTeardownWaitsForBorrowedPCM(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sess := &ingressBlockedSession{fakeSession: newFakeSession(), entered: make(chan struct{}), release: make(chan struct{})}
		r, route, _ := startAudioRoute(t, sess)
		pcm := make([]byte, 4096)
		r.handleAudio(ipc.AudioFrame{SessionID: route.uuid, Seq: 1, PCM: pcm})
		<-sess.entered
		r.handleAudio(ipc.AudioFrame{SessionID: route.uuid, Seq: 2, StartSample: uint64(len(pcm) / 2), PCM: pcm})
		r.teardown()
		synctest.Wait()
		if total, used := ingressCounts(r.host, route); total != 2*len(pcm) || used != total {
			t.Fatalf("teardown released borrowed audio: %d/%d", total, used)
		}
		close(sess.release)
		synctest.Wait()
		if total, used := ingressCounts(r.host, route); total != 0 || used != 0 || sess.calls != 1 {
			t.Fatalf("teardown cleanup: %d/%d Feed calls=%d", total, used, sess.calls)
		}
	})
}

func TestIngressGlobalExhaustionTerminatesRoute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sess := newFakeSession()
		r, victim, _ := startAudioRoute(t, sess)
		pcm := make([]byte, 512<<10)
		var held []*sessionRoute
		for i := 0; i < 4; i++ {
			route, err := newSessionRoute(context.Background(), newFakeSession(), speech.FormatPCM16Mono16k)
			if err != nil {
				t.Fatal(err)
			}
			held = append(held, route)
			for j := uint64(0); j < 2; j++ {
				if err := route.acceptAudio(ipc.AudioFrame{Seq: j + 1, StartSample: j * uint64(len(pcm)/2), PCM: pcm}, r.host); err != nil {
					t.Fatal(err)
				}
			}
		}
		r.handleAudio(ipc.AudioFrame{SessionID: victim.uuid, Seq: 1, PCM: []byte{0, 0}})
		synctest.Wait()
		if victim.ctx.Err() == nil || !sess.wasCanceled() {
			t.Fatal("global exhaustion did not terminate the session")
		}
		if total, used := ingressCounts(r.host, victim); total != 4<<20 || used != 0 || victim.nextAudioSeq != 1 || victim.nextStartSample != 0 {
			t.Fatalf("global refusal changed accounting/sequence: %d/%d seq=%d offset=%d", total, used, victim.nextAudioSeq, victim.nextStartSample)
		}
		for _, route := range held {
			route.close()
			go r.feedAudio(route)
		}
		synctest.Wait()
		if total, _ := ingressCounts(r.host, victim); total != 0 {
			t.Fatalf("global cleanup retained %d bytes", total)
		}
		replacement, err := newSessionRoute(context.Background(), newFakeSession(), speech.FormatPCM16Mono16k)
		if err != nil {
			t.Fatal(err)
		}
		if err := replacement.acceptAudio(ipc.AudioFrame{Seq: 1, PCM: []byte{0, 0}}, r.host); err != nil {
			t.Fatalf("replacement session could not admit audio: %v", err)
		}
		replacement.close()
		go r.feedAudio(replacement)
		synctest.Wait()
		if total, used := ingressCounts(r.host, replacement); total != 0 || used != 0 {
			t.Fatalf("replacement cleanup: %d/%d", total, used)
		}
	})
}

func TestIngressConcurrentGlobalReservation(t *testing.T) {
	h, _ := newTestHost(t, Options{})
	r := &router{host: h}
	pcm := make([]byte, 512<<10)
	routes := make([]*sessionRoute, 12)
	errs := make([]error, len(routes))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range routes {
		route, err := newSessionRoute(context.Background(), newFakeSession(), speech.FormatPCM16Mono16k)
		if err != nil {
			t.Fatal(err)
		}
		routes[i] = route
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = routes[i].acceptAudio(ipc.AudioFrame{Seq: 1, PCM: pcm}, h)
		}(i)
	}
	close(start)
	wg.Wait()
	accepted := 0
	for _, err := range errs {
		if err == nil {
			accepted++
		} else if speech.CodeOf(err) != speech.CodeBackpressure {
			t.Fatalf("reservation: %v", err)
		}
	}
	if accepted != 8 {
		t.Fatalf("accepted %d frames, want 8", accepted)
	}
	if total, _ := ingressCounts(h, routes[0]); total != 4<<20 {
		t.Fatalf("global bytes = %d", total)
	}
	for _, route := range routes {
		route.close()
		go r.feedAudio(route)
	}
	for _, route := range routes {
		<-route.audioDone
	}
	if total, _ := ingressCounts(h, routes[0]); total != 0 {
		t.Fatalf("global bytes after cleanup = %d", total)
	}
}
