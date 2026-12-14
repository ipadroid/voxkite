package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
)

func TestWorkerRewriteCapability(t *testing.T) {
	skipWithoutTheBinary(t)

	const sensitive = "private-endpoint-detail"
	for _, tc := range []struct {
		name, endpoint string
		enabled        bool
		offer          bool
		wantCapability bool
		wantWarning    bool
	}{
		{name: "external", endpoint: "http://127.0.0.1:1", enabled: true, offer: true, wantCapability: true},
		{name: "legacy-peer", endpoint: "http://127.0.0.1:1", enabled: true},
		{name: "disabled", endpoint: "http://127.0.0.1:1", offer: true},
		{name: "build-failed", endpoint: "http://" + sensitive + "%", enabled: true, offer: true, wantWarning: true},
		{name: "managed", enabled: true, offer: true},
		{name: "blank-endpoint", endpoint: " ", enabled: true, offer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			data := fmt.Sprintf("text:\n  cleanup:\n    enabled: %t\n    endpoint: %q\n    allow_cloud: %t\n", tc.enabled, tc.endpoint, tc.enabled)
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, workerBinary, "--mock", "--config", path)
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			cmd.Stderr = &logs
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if cmd.ProcessState == nil {
					cancel()
					if err := cmd.Wait(); err != nil {
						t.Logf("worker after test cancellation: %v (%s)", err, &logs)
					}
				}
			})

			var caps []string
			if tc.offer {
				caps = []string{protocol.CmdTextRewrite}
			}
			hello, err := protocol.NewEnvelope(protocol.CmdHello, protocol.HelloPayload{
				ProtocolMajor: protocol.Version, Nonce: "0123456789abcdef", Transport: "stdio", Capabilities: caps,
			})
			if err != nil {
				t.Fatal(err)
			}
			hello.RequestID, hello.Generation = "hello", 1
			if err := ipc.WriteJSONFrame(in, hello); err != nil {
				t.Fatal(err)
			}
			ack := readEnvelope(t, out)
			var payload protocol.HelloAckPayload
			if err := ack.DecodePayload(&payload); err != nil {
				t.Fatal(err)
			}
			if ack.Type != protocol.CmdHelloAck || slices.Contains(payload.Capabilities, protocol.CmdTextRewrite) != tc.wantCapability {
				t.Fatalf("unexpected handshake: %s %+v", ack.Type, payload)
			}
			if err := in.Close(); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Wait(); err != nil {
				t.Fatalf("worker exit: %v (%s)", err, &logs)
			}
			if strings.Contains(logs.String(), sensitive) || strings.Contains(logs.String(), "the text cleanup is not available") != tc.wantWarning {
				t.Fatalf("unexpected worker logs: %s", &logs)
			}
		})
	}
}
