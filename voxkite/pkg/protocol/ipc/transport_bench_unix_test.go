//go:build unix

package ipc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

var roundTripID = [16]byte{0x3f, 0x79, 0xac, 0xbc, 0x1d, 0x79, 0x4d, 0x5b, 0x97, 0x78, 0x3f, 0x1e, 0x4f, 0x56, 0x6e, 0x11}

func roundTripFrame(i int) AudioFrame {
	pcm := make([]byte, 640)
	for j := range pcm {
		pcm[j] = byte(j*31 + 7)
	}
	return AudioFrame{SessionID: roundTripID, Seq: uint64(i) + 1, StartSample: uint64(i) * 320, PCM: pcm}
}

func checkRoundTripFrame(got Frame, want AudioFrame) error {
	if got.Kind != KindAudio || got.Audio.SessionID != want.SessionID || got.Audio.Seq != want.Seq || got.Audio.StartSample != want.StartSample || !bytes.Equal(got.Audio.PCM, want.PCM) {
		return fmt.Errorf("frame mismatch: kind=%d session=%x seq=%d start=%d pcm matches=%t", got.Kind, got.Audio.SessionID, got.Audio.Seq, got.Audio.StartSample, bytes.Equal(got.Audio.PCM, want.PCM))
	}
	return nil
}

type echoResult struct {
	count int
	err   error
}
type roundTripPair struct {
	reader     io.Reader
	writer     io.Writer
	closeWrite func() error
	closers    []io.Closer
	done       chan echoResult
	joined     bool
	pcm        []byte
}

func newRoundTripPair(tb testing.TB, name string) *roundTripPair {
	tb.Helper()
	p := &roundTripPair{pcm: roundTripFrame(0).PCM}
	tb.Cleanup(func() {
		for i := len(p.closers) - 1; i >= 0; i-- {
			if err := p.closers[i].Close(); err != nil && !errors.Is(err, os.ErrClosed) && !errors.Is(err, net.ErrClosed) {
				tb.Errorf("cleanup: %v", err)
			}
		}
		if p.done != nil && !p.joined {
			<-p.done
			p.joined = true
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var server PeerConn
	switch name {
	case "uds":
		tr, err := NewUDSTransport(UDSTransportOptions{Directory: tb.TempDir()})
		if err != nil {
			tb.Fatal(err)
		}
		listener, err := tr.Listen(ctx)
		if err != nil {
			tb.Fatal(err)
		}
		p.closers = append(p.closers, listener)
		client, err := tr.Dial(ctx)
		if err != nil {
			tb.Fatal(err)
		}
		p.closers = append(p.closers, client)
		server, err = listener.Accept(ctx)
		if err != nil {
			tb.Fatal(err)
		}
		p.closers = append(p.closers, server)
		p.reader, p.writer, p.closeWrite = client, client, client.Close
	case "stdio":
		inR, inW, err := os.Pipe()
		if err != nil {
			tb.Fatal(err)
		}
		p.closers = append(p.closers, inR, inW)
		outR, outW, err := os.Pipe()
		if err != nil {
			tb.Fatal(err)
		}
		p.closers = append(p.closers, outR, outW)
		listener, err := NewStdioTransport(StdioTransportOptions{In: inR, Out: outW}).Listen(ctx)
		if err != nil {
			tb.Fatal(err)
		}
		p.closers = append(p.closers, listener)
		server, err = listener.Accept(ctx)
		if err != nil {
			tb.Fatal(err)
		}
		p.reader, p.writer, p.closeWrite = outR, inW, inW.Close
	default:
		tb.Fatalf("unknown transport %q", name)
	}
	p.done = make(chan echoResult, 1)
	go func() {
		count, err := echoRoundTrips(server, p.pcm)
		if err != nil {
			for _, c := range p.closers {
				if closeErr := c.Close(); closeErr != nil && !errors.Is(closeErr, os.ErrClosed) && !errors.Is(closeErr, net.ErrClosed) {
					err = errors.Join(err, closeErr)
				}
			}
		}
		p.done <- echoResult{count: count, err: err}
	}()
	return p
}

func echoRoundTrips(stream io.ReadWriter, pcm []byte) (int, error) {
	for count := 0; ; count++ {
		frame, err := ReadFrame(stream)
		if errors.Is(err, io.EOF) {
			return count, nil
		}
		if err != nil {
			return count, fmt.Errorf("read: %w", err)
		}
		want := AudioFrame{SessionID: roundTripID, Seq: uint64(count) + 1, StartSample: uint64(count) * 320, PCM: pcm}
		if err := checkRoundTripFrame(frame, want); err != nil {
			return count, fmt.Errorf("validation: %w", err)
		}
		if err := WriteAudioFrame(stream, frame.Audio); err != nil {
			return count, fmt.Errorf("write: %w", err)
		}
	}
}

func exchangeRoundTrip(reader io.Reader, writer io.Writer, pcm []byte, i int) error {
	want := AudioFrame{SessionID: roundTripID, Seq: uint64(i) + 1, StartSample: uint64(i) * 320, PCM: pcm}
	if err := WriteAudioFrame(writer, want); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	got, err := ReadFrame(reader)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	return checkRoundTripFrame(got, want)
}

func (p *roundTripPair) exchange(i int) error {
	return exchangeRoundTrip(p.reader, p.writer, p.pcm, i)
}

func (p *roundTripPair) finish(tb testing.TB, count int) {
	tb.Helper()
	if err := p.closeWrite(); err != nil {
		tb.Fatalf("close client: %v", err)
	}
	result := <-p.done
	p.joined = true
	if result.err != nil || result.count != count {
		tb.Fatalf("echo: completed %d/%d: %v", result.count, count, result.err)
	}
}

func TestIPCFramedRoundTripSmoke(t *testing.T) {
	for _, name := range []string{"uds", "stdio"} {
		t.Run(name, func(t *testing.T) {
			pair := newRoundTripPair(t, name)
			for i := 0; i < 3; i++ {
				if err := pair.exchange(i); err != nil {
					t.Fatalf("round trip %d: %v", i, err)
				}
			}
			pair.finish(t, 3)
		})
	}
}

func BenchmarkIPCFramedRoundTrip(b *testing.B) {
	for _, name := range []string{"uds", "stdio"} {
		b.Run(name, func(b *testing.B) {
			pair := newRoundTripPair(b, name)
			b.ReportAllocs()
			b.SetBytes(1280)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := pair.exchange(i); err != nil {
					b.Fatalf("round trip %d: %v", i, err)
				}
			}
			b.StopTimer()
			pair.finish(b, b.N)
		})
	}
}
