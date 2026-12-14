package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/microphone"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestListenHelpAndValidation(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
	}{{[]string{"listen", "--help"}, 0}, {[]string{"listen", "--duration=-1s"}, 2}, {[]string{"listen", "--format=bad"}, 2}} {
		var out, errout bytes.Buffer
		if got := run(tc.args, &out, &errout); got != tc.code {
			t.Fatalf("%v: code %d, stderr %s", tc.args, got, errout.String())
		}
		if tc.code == 0 && !strings.Contains(errout.String(), "-list-devices") {
			t.Fatal(errout.String())
		}
	}
}

type fakeListenRuntime struct {
	sess                 *pumpSession
	startErr, sessionErr error
	started, closed      int
}

func (r *fakeListenRuntime) Start(context.Context) error { r.started++; return r.startErr }
func (r *fakeListenRuntime) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	return r.sess, r.sessionErr
}
func (r *fakeListenRuntime) Close() error { r.closed++; return nil }

type fakeListenTerminal struct {
	wait   func(context.Context) error
	closed int
}

func (t *fakeListenTerminal) Wait(ctx context.Context) error { return t.wait(ctx) }
func (t *fakeListenTerminal) Close() error                   { t.closed++; return nil }

func testListenDeps(r *fakeListenRuntime, capture listenCapture) listenDeps {
	return listenDeps{list: func() ([]microphone.Device, error) {
		return []microphone.Device{{ID: "abc", Name: "mic", IsDefault: true}}, nil
	}, runtime: func(*environment) (listenRuntime, error) { return r, nil }, open: func(string) (listenCapture, error) { return capture, nil }, openTerminal: func() (listenTerminal, error) {
		return &fakeListenTerminal{wait: func(context.Context) error { return nil }}, nil
	}, readTimeout: time.Second}
}
func TestListenStagesAndOutput(t *testing.T) {
	for _, id := range []string{"", "abc"} {
		t.Run("device="+id, func(t *testing.T) {
			sess := &pumpSession{events: make(chan speech.Event, 2)}
			r := &fakeListenRuntime{sess: sess}
			capture := &pumpCapture{chunks: [][]byte{{0, 0}}, stopped: make(chan struct{})}
			d := testListenDeps(r, capture)
			original := d.open
			d.open = func(got string) (listenCapture, error) {
				if got != id {
					t.Errorf("device %q", got)
				}
				if r.started != 1 {
					t.Error("open before start")
				}
				return original(got)
			}
			var out, diag bytes.Buffer
			code := runListenWith(context.Background(), []string{"--asr-provider=mock", "--vad-provider=mock", "--device=" + id, "--format=json"}, &out, &diag, d)
			if code != 0 || r.closed != 1 || sess.finishes != 1 || sess.cancels != 0 || len(sess.frames) != 1 {
				t.Fatalf("code=%d rt=%+v sess=%+v diag=%s", code, r, sess, diag.String())
			}
			var data map[string]any
			if err := json.Unmarshal(out.Bytes(), &data); err != nil {
				t.Fatalf("json: %v: %s", err, out.String())
			}
		})
	}
}
func TestListenListAndOpenFailure(t *testing.T) {
	sess := &pumpSession{events: make(chan speech.Event, 2)}
	r := &fakeListenRuntime{sess: sess}
	d := testListenDeps(r, nil)
	d.open = func(string) (listenCapture, error) { return nil, speech.NewError(speech.CodeForbidden, "denied") }
	var out, diag bytes.Buffer
	if code := runListenWith(context.Background(), []string{"--list-devices", "--format=json"}, &out, &diag, d); code != 0 || r.started != 0 || !strings.Contains(out.String(), "abc") {
		t.Fatalf("list: %d %s", code, out.String())
	}
	out.Reset()
	diag.Reset()
	if code := runListenWith(context.Background(), []string{"--asr-provider=mock", "--vad-provider=mock"}, &out, &diag, d); code != 1 || r.closed != 1 || sess.cancels != 1 || sess.closes != 1 {
		t.Fatalf("open: %d %s %+v", code, diag.String(), sess)
	}
}
func TestListenTimeoutAndCancellation(t *testing.T) {
	c := &pumpCapture{stopped: make(chan struct{})}
	_, err := (timeoutCapture{listenCapture: c, timeout: time.Millisecond}).Read(context.Background(), make([]byte, 2))
	if speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("timeout: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = (timeoutCapture{listenCapture: c, timeout: time.Second}).Read(ctx, make([]byte, 2))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

type deadlineCapture struct{ result error }

func (c deadlineCapture) Read(ctx context.Context, b []byte) (int, error) {
	<-ctx.Done()
	if c.result != nil {
		return 0, c.result
	}
	return copy(b, []byte{1, 2}), nil
}

func (deadlineCapture) Stop() error { return nil }

func TestListenTimeoutPreservesReadResult(t *testing.T) {
	for _, wantErr := range []error{nil, io.EOF, speech.ErrResourceExhausted} {
		capture := timeoutCapture{listenCapture: deadlineCapture{result: wantErr}}
		b := make([]byte, 2)
		n, err := capture.Read(context.Background(), b)
		if !errors.Is(err, wantErr) || wantErr == nil && (n != 2 || b[0] != 1 || b[1] != 2) {
			t.Fatalf("read = (%d, %v, %v), want error %v", n, b, err, wantErr)
		}
	}
}

func TestListenParentCancellation(t *testing.T) {
	sess := &pumpSession{events: make(chan speech.Event, 2)}
	r := &fakeListenRuntime{sess: sess}
	capture := &pumpCapture{stopped: make(chan struct{})}
	d := testListenDeps(r, capture)
	opened := make(chan struct{})
	d.open = func(string) (listenCapture, error) { close(opened); return capture, nil }
	terminal := &fakeListenTerminal{wait: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
	d.openTerminal = func() (listenTerminal, error) { return terminal, nil }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- runListenWith(ctx, []string{"--asr-provider=mock", "--vad-provider=mock"}, io.Discard, io.Discard, d)
	}()
	<-opened
	cancel()
	code := <-done
	if code != 130 || sess.finishes != 0 || sess.cancels != 1 || sess.closes != 1 || r.closed != 1 || terminal.closed != 1 {
		t.Fatalf("code=%d session=%+v runtime=%+v", code, sess, r)
	}
}

func TestListenNeedsTTYOnlyForInteractiveRecording(t *testing.T) {
	sess := &pumpSession{events: make(chan speech.Event, 2)}
	r := &fakeListenRuntime{sess: sess}
	capture := &tailCapture{stopped: make(chan struct{})}
	d := testListenDeps(r, capture)
	terminalOpens, captureOpens := 0, 0
	d.openTerminal = func() (listenTerminal, error) {
		terminalOpens++
		return nil, speech.NewError(speech.CodeInvalidArgument, "no controlling terminal; use --duration")
	}
	d.open = func(string) (listenCapture, error) { captureOpens++; return capture, nil }
	args := []string{"--asr-provider=mock", "--vad-provider=mock"}
	var diag bytes.Buffer
	code := runListenWith(context.Background(), args, io.Discard, &diag, d)
	if code != exitUsage || r.started != 0 || captureOpens != 0 || terminalOpens != 1 || !strings.Contains(diag.String(), "--duration") {
		t.Fatalf("code=%d runtime=%+v capture opens=%d terminal opens=%d stderr=%s", code, r, captureOpens, terminalOpens, diag.String())
	}
	diag.Reset()
	code = runListenWith(context.Background(), append(args, "--duration=1ms"), io.Discard, &diag, d)
	if code != exitOK || terminalOpens != 1 || captureOpens != 1 || capture.stops != 1 || sess.finishes != 1 || sess.cancels != 0 || len(sess.frames) != 1 || r.closed != 1 {
		t.Fatalf("code=%d capture opens=%d terminal opens=%d session=%+v runtime=%+v stderr=%s", code, captureOpens, terminalOpens, sess, r, diag.String())
	}
}

func TestListenStartupFailures(t *testing.T) {
	for _, stage := range []string{"start", "session"} {
		t.Run(stage, func(t *testing.T) {
			r := &fakeListenRuntime{sess: &pumpSession{events: make(chan speech.Event, 2)}}
			failure := errors.New("startup failure")
			if stage == "start" {
				r.startErr = failure
			} else {
				r.sessionErr = failure
			}
			d := testListenDeps(r, nil)
			opened := false
			d.open = func(string) (listenCapture, error) { opened = true; return nil, nil }
			code := runListenWith(context.Background(), []string{"--asr-provider=mock", "--vad-provider=mock"}, io.Discard, io.Discard, d)
			if code != 1 || opened || r.closed != 1 {
				t.Fatalf("code=%d opened=%t closed=%d", code, opened, r.closed)
			}
		})
	}
}
func TestListenStubBeforeMissingModel(t *testing.T) {
	_, err := microphone.ListDevices()
	if speech.CodeOf(err) != speech.CodeUnsupported {
		t.Skip("microphone backend is available")
	}
	var out, diag bytes.Buffer
	if code := runListen([]string{"--catalog=/missing/catalog"}, &out, &diag); code != 3 || !strings.Contains(diag.String(), "UNSUPPORTED") {
		t.Fatalf("code=%d stderr=%s", code, diag.String())
	}
}
