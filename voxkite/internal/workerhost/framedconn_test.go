package workerhost

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
)

type shortWritePeer struct{ net.Conn }

func (p shortWritePeer) Write(b []byte) (int, error) {
	if len(b) > 1 {
		b = b[:1]
	}
	return p.Conn.Write(b)
}

func TestFramedConnFlushWaitsForWholeFrame(t *testing.T) {
	local, peer := net.Pipe()
	defer peer.Close()
	framed := newFramedConn(shortWritePeer{local})
	conn := ipc.NewConn(framed, 2)
	defer conn.Close()
	env, err := protocol.NewEnvelope(protocol.CmdPong, nil)
	if err != nil {
		t.Fatal(err)
	}
	framed.queued()
	if err := conn.SendJSON(env); err != nil {
		t.Fatal(err)
	}
	first := make([]byte, 1)
	if _, err := io.ReadFull(peer, first); err != nil {
		t.Fatal(err)
	}
	if framed.flushed(5 * time.Millisecond) {
		t.Fatal("partial write counted as a complete frame")
	}
	read := make(chan error, 1)
	go func() {
		prefix := make([]byte, 3)
		if _, err := io.ReadFull(peer, prefix); err != nil {
			read <- err
			return
		}
		size := int(first[0])<<24 | int(prefix[0])<<16 | int(prefix[1])<<8 | int(prefix[2])
		_, err := io.CopyN(io.Discard, peer, int64(size))
		read <- err
	}()
	select {
	case err := <-read:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("frame did not finish")
	}
	if !framed.flushed(time.Second) {
		t.Fatal("completed frame not flushed")
	}
}

func TestFramedConnFlushReportsFailure(t *testing.T) {
	local, peer := net.Pipe()
	framed := newFramedConn(local)
	conn := ipc.NewConn(framed, 2)
	defer conn.Close()
	env, err := protocol.NewEnvelope(protocol.CmdPong, nil)
	if err != nil {
		t.Fatal(err)
	}
	framed.queued()
	if err := conn.SendJSON(env); err != nil {
		t.Fatal(err)
	}
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-conn.Done():
	case <-time.After(time.Second):
		t.Fatal("writer did not stop")
	}
	if !errors.Is(conn.WriteError(), io.ErrClosedPipe) {
		t.Fatalf("write error: %v", conn.WriteError())
	}
	if framed.flushed(time.Second) {
		t.Fatal("failed frame reported flushed")
	}
}
