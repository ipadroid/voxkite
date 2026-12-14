//go:build unix

package ipc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const childEnv = "VOXKITE_G00B_2C_HELPER"

// The subprocess exits directly so the test runner never writes to protocol stdout.
func TestIPCChildEchoHelper(t *testing.T) {
	mode := os.Getenv(childEnv)
	if mode == "" {
		t.Skip("subprocess helper")
	}
	if err := childEcho(mode); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func childEcho(mode string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var conn PeerConn
	switch mode {
	case "uds":
		tr, err := NewUDSTransport(UDSTransportOptions{SocketPath: os.Getenv(childEnv + "_SOCKET")})
		if err != nil {
			return err
		}
		conn, err = tr.Dial(ctx)
		if err != nil {
			return err
		}
	case "stdio":
		listener, err := NewStdioTransport(StdioTransportOptions{}).Listen(ctx)
		if err != nil {
			return err
		}
		conn, err = listener.Accept(ctx)
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown child transport %q", mode)
	}
	_, err := echoRoundTrips(conn, roundTripFrame(0).PCM)
	if err = errors.Join(err, conn.Close()); err != nil {
		return fmt.Errorf("child %w", err)
	}
	return nil
}

type childRoundTrip struct {
	cmd             *exec.Cmd
	cancel          context.CancelFunc
	reader          io.ReadCloser
	writer          io.WriteCloser
	closeWrite      func() error
	listener        Listener
	stderr          bytes.Buffer
	pcm             []byte
	started, waited bool
	setupTimer      *time.Timer
}

func newChildRoundTrip(tb testing.TB, name string) *childRoundTrip {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	p := &childRoundTrip{cancel: cancel, pcm: roundTripFrame(0).PCM}
	tb.Cleanup(func() {
		if p.writer != nil {
			_ = p.writer.Close()
		}
		if p.reader != nil {
			_ = p.reader.Close()
		}
		if p.listener != nil {
			_ = p.listener.Close()
		}
		if p.setupTimer != nil {
			p.setupTimer.Stop()
		}
		p.cancel()
		if p.started && !p.waited {
			_ = p.cmd.Wait()
			p.waited = true
		}
	})
	exe, err := os.Executable()
	if err != nil {
		tb.Fatal(err)
	}
	p.cmd = exec.CommandContext(ctx, exe, "-test.run=^TestIPCChildEchoHelper$")
	p.cmd.Env = append(os.Environ(), childEnv+"="+name)
	p.cmd.Stderr = &p.stderr
	setup, setupCancel := context.WithTimeout(ctx, 5*time.Second)
	defer setupCancel()
	switch name {
	case "uds":
		tr, err := NewUDSTransport(UDSTransportOptions{Directory: tb.TempDir()})
		if err != nil {
			tb.Fatal(err)
		}
		p.listener, err = tr.Listen(setup)
		if err != nil {
			tb.Fatal(err)
		}
		p.cmd.Env = append(p.cmd.Env, childEnv+"_SOCKET="+tr.SocketPath())
	case "stdio":
		p.writer, err = p.cmd.StdinPipe()
		if err != nil {
			tb.Fatal(err)
		}
		p.reader, err = p.cmd.StdoutPipe()
		if err != nil {
			tb.Fatal(err)
		}
		p.closeWrite = p.writer.Close
	default:
		tb.Fatalf("unknown transport %q", name)
	}
	if err := p.cmd.Start(); err != nil {
		tb.Fatal(err)
	}
	p.started = true
	p.setupTimer = time.AfterFunc(5*time.Second, p.cancel)
	if name == "uds" {
		conn, err := p.listener.Accept(setup)
		if err != nil {
			tb.Fatal(err)
		}
		p.reader, p.writer = conn, conn
		p.closeWrite = conn.(*udsConn).CloseWrite
	}
	return p
}

func (p *childRoundTrip) exchange(i int) error {
	err := exchangeRoundTrip(p.reader, p.writer, p.pcm, i)
	if p.setupTimer != nil {
		p.setupTimer.Stop()
		p.setupTimer = nil
	}
	return err
}
func (p *childRoundTrip) wait() error {
	err := p.cmd.Wait()
	p.waited = true
	if err != nil {
		return fmt.Errorf("child wait: %w: %s", err, p.stderr.String())
	}
	return nil
}
func (p *childRoundTrip) finish() error {
	if err := p.closeWrite(); err != nil {
		return err
	}
	return p.wait()
}

func TestIPCChildFramedRoundTripSmoke(t *testing.T) {
	for _, name := range []string{"uds", "stdio"} {
		t.Run(name, func(t *testing.T) {
			p := newChildRoundTrip(t, name)
			for i := 0; i < 3; i++ {
				if err := p.exchange(i); err != nil {
					t.Fatal(err)
				}
			}
			if err := p.finish(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestIPCChildFramedRoundTripFailure(t *testing.T) {
	for _, name := range []string{"uds", "stdio"} {
		t.Run(name, func(t *testing.T) {
			p := newChildRoundTrip(t, name)
			if err := WriteAudioFrame(p.writer, roundTripFrame(1)); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadFrame(p.reader); err == nil {
				t.Fatal("expected child to close without echo")
			}
			err := p.wait()
			if err == nil || !strings.Contains(err.Error(), "child validation: frame mismatch") {
				t.Fatalf("expected validation error, got %v", err)
			}
		})
	}
}

// Allocs are Go allocations in the parent only; process startup, warmup and cleanup are excluded.
func BenchmarkIPCChildFramedRoundTrip(b *testing.B) {
	for _, name := range []string{"uds", "stdio"} {
		b.Run(name, func(b *testing.B) {
			p := newChildRoundTrip(b, name)
			if err := p.exchange(0); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.SetBytes(1280)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := p.exchange(i + 1); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			if err := p.finish(); err != nil {
				b.Fatal(err)
			}
		})
	}
}
