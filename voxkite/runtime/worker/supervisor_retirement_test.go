package worker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
)

func TestSupervisorRetirementAfterReap(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	proc, err := (execSpawner{}).Spawn(context.Background(), Spec{
		Binary: binary, Args: []string{"-test.run=^$"},
	})
	if err != nil {
		t.Fatal(err)
	}
	transport := newPipeConn(proc)
	conn := ipc.NewConn(transport, defaultControlQueue)
	if err := proc.Wait(); err != nil {
		t.Fatal(err)
	}

	// Reaping wins the OS race, but the supervisor can still see IPC
	// termination first. Check the raw errors that reach both cleanup paths.
	p := proc.(*execProcess)
	if err := p.cmd.Process.Kill(); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("kill after Wait = %v (%T), want os.ErrProcessDone", err, err)
	} else {
		t.Logf("kill after Wait = %v (%T)", err, err)
	}
	for name, pipe := range map[string]io.Closer{"stdin": p.stdin, "stdout": p.stdout} {
		err := pipe.Close()
		if !errors.Is(err, os.ErrClosed) {
			t.Fatalf("%s close after Wait = %v (%T), want os.ErrClosed", name, err, err)
		}
		t.Logf("%s close after Wait = %v (%T)", name, err, err)
	}

	var logs bytes.Buffer
	s := &Supervisor{log: slog.New(slog.NewTextHandler(&logs, nil))}
	s.killProcess(proc)
	if err := conn.Close(); err != nil {
		t.Errorf("connection close after Wait: %v", err)
	}
	if logs.Len() != 0 {
		t.Errorf("cleanup after Wait logged a warning: %s", &logs)
	}
}

type retirementPipe struct {
	io.ReadWriter
	closeErr error
}

func (p retirementPipe) Close() error { return p.closeErr }

type retirementProcess struct {
	Process
	killErr error
}

func (p retirementProcess) Kill() error { return p.killErr }

func TestSupervisorRetirementPreservesFailures(t *testing.T) {
	denied := &os.PathError{Op: "close", Path: "pipe", Err: os.ErrPermission}
	for _, tc := range []struct {
		name          string
		stdin, stdout error
	}{
		{"stdin failure", denied, os.ErrClosed},
		{"stdout failure", os.ErrClosed, denied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &pipeConn{
				r: retirementPipe{closeErr: tc.stdout},
				w: retirementPipe{closeErr: tc.stdin},
			}
			conn := ipc.NewConn(transport, defaultControlQueue)
			if err := conn.Close(); !errors.Is(err, os.ErrPermission) {
				t.Errorf("connection close = %v, want os.ErrPermission", err)
			}
		})
	}

	var logs bytes.Buffer
	s := &Supervisor{log: slog.New(slog.NewTextHandler(&logs, nil))}
	s.killProcess(retirementProcess{killErr: os.ErrPermission})
	if !strings.Contains(logs.String(), "worker: cannot kill the worker") {
		t.Errorf("kill failure was not logged: %s", &logs)
	}

}
