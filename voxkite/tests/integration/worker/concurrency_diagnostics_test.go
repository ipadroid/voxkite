package worker

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	wk "github.com/ipadroid/voxkite/runtime/worker"
)

func TestStartupDiagnosticsStages(t *testing.T) {
	spawner := &workerSpawner{}
	check := func(want string, started, handedOver, runtimeStarted bool) {
		t.Helper()
		got := startupDiagnostics(spawner, started, handedOver, runtimeStarted)
		if !strings.Contains(got, want) {
			t.Errorf("diagnostics = %q; want %q", got, want)
		}
		if strings.Contains(got, "secret") {
			t.Errorf("diagnostics exposed envelope data: %q", got)
		}
	}
	check("process_started=false hello=0 hello_ack=0 handshake_complete=false handover_complete=false runtime_started=false", false, false, false)
	p := &workerProcess{}
	spawner.processes = append(spawner.processes, p)
	p.recordSent(ipc.KindJSON, &protocol.Envelope{Type: protocol.CmdHello, RequestID: "secret"})
	check("process_started=true hello=1 hello_ack=0 handshake_complete=false handover_complete=false runtime_started=false", false, false, false)
	p.recordReceived(ipc.KindJSON, &protocol.Envelope{Type: protocol.CmdHelloAck, RequestID: "secret"})
	check("process_started=true hello=1 hello_ack=1 handshake_complete=false handover_complete=false runtime_started=false", false, false, false)
	check("process_started=true hello=1 hello_ack=1 handshake_complete=true handover_complete=false runtime_started=false", true, false, false)
	check("process_started=true hello=1 hello_ack=1 handshake_complete=true handover_complete=true runtime_started=false", true, true, false)
	check("process_started=true hello=1 hello_ack=1 handshake_complete=true handover_complete=true runtime_started=true", true, true, true)
}

func TestStartupDiagnosticsOnSpawnFailure(t *testing.T) {
	spawner := &workerSpawner{}
	s, _ := newSupervisor(t, spawner, func(opts *wk.Options) {
		opts.Spec.Binary = filepath.Join(t.TempDir(), "missing-worker")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.Start(ctx); err == nil {
		t.Fatal("starting a nonexistent worker succeeded")
	}
	got := startupDiagnostics(spawner, false, false, false)
	if !strings.Contains(got, "process_started=false hello=0 hello_ack=0 handshake_complete=false handover_complete=false runtime_started=false") {
		t.Fatalf("spawn failure diagnostics = %q", got)
	}
}
