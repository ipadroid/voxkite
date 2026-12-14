package workerhost

import (
	"context"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestRouterReadHandoffDoesNotReadAheadWhileBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host, _ := newTestHost(t, Options{})
		local, peer := net.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		release := make(chan struct{})
		var releaseOnce sync.Once
		entered := make(chan struct{})
		defer func() { cancel(); releaseOnce.Do(func() { close(release) }); _ = peer.Close() }()
		sess := newFakeSession()
		sess.cancel = func() error { close(entered); <-release; return nil }
		route, err := newSessionRoute(ctx, sess, speech.FormatPCM16Mono16k)
		if err != nil {
			t.Fatal(err)
		}
		r := newRouter(host, &fakePeerConn{ReadWriteCloser: local})
		r.sessions[route.id] = route
		host.stats.sessions.Add(1)
		done := make(chan error, 1)
		go func() { done <- r.serve(ctx) }()
		hello, err := protocol.NewEnvelope(protocol.CmdHello, protocol.HelloPayload{ProtocolMajor: protocol.Version})
		if err != nil {
			t.Fatal(err)
		}
		hello.RequestID = "hello"
		if err := ipc.WriteJSONFrame(peer, hello); err != nil {
			t.Fatal(err)
		}
		if _, err := ipc.ReadFrame(peer); err != nil {
			t.Fatal(err)
		}
		// An invalid sequence causes the router to wait in the session's Cancel.
		first := ipc.AudioFrame{SessionID: route.uuid, Seq: 2, PCM: []byte{0, 0}}
		if err := ipc.WriteAudioFrame(peer, first); err != nil {
			t.Fatal(err)
		}
		<-entered
		second := ipc.AudioFrame{SessionID: route.uuid, Seq: 1, PCM: []byte{0, 0}}
		if err := ipc.WriteAudioFrame(peer, second); err != nil {
			t.Fatal(err)
		}
		third := make(chan error, 1)
		go func() { third <- ipc.WriteAudioFrame(peer, second) }()
		synctest.Wait()
		select {
		case err := <-third:
			t.Fatalf("reader consumed a second unadmitted frame while router was busy: %v", err)
		default:
		}
		// Cancellation must also release a reader blocked in the handoff.
		cancel()
		releaseOnce.Do(func() { close(release) })
		_ = peer.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("router did not exit after cancellation")
		}
	})
}

func TestRouterReadHandoffStopsOnCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local, peer := net.Pipe()
		defer peer.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		conn := ipc.NewConn(local, 1)
		defer func() {
			if err := conn.Close(); err != nil {
				t.Error(err)
			}
		}()
		r := &router{conn: conn, ctx: ctx}
		frames := make(chan frameResult)
		go r.readLoop(frames)
		if err := ipc.WriteAudioFrame(peer, ipc.AudioFrame{Seq: 1, PCM: []byte{0, 0}}); err != nil {
			t.Fatal(err)
		}
		cancel()
		synctest.Wait()
		select {
		case _, ok := <-frames:
			if ok {
				t.Fatal("reader delivered a frame after its handoff was canceled")
			}
		default:
			t.Fatal("reader did not exit after cancellation")
		}
	})
}
