//go:build native

package sherpa

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

type fakeOnline struct {
	streams []*fakeOnlineStream
	events  []string
}
type fakeOnlineStream struct {
	owner    *fakeOnline
	samples  []float32
	finished int
	deleted  int
	decoded  int
	reset    int
}

func (f *fakeOnline) newStream() onlineNativeStream {
	s := &fakeOnlineStream{owner: f}
	f.streams = append(f.streams, s)
	return s
}
func (f *fakeOnline) close()                          { f.events = append(f.events, "recognizer") }
func (f *fakeOnline) ready(s onlineNativeStream) bool { return len(s.(*fakeOnlineStream).samples) > 0 }
func (f *fakeOnline) decode(s onlineNativeStream)     { s.(*fakeOnlineStream).decoded++ }
func (f *fakeOnline) text(s onlineNativeStream) (string, error) {
	return string(rune('0' + int(s.(*fakeOnlineStream).samples[0]))), nil
}
func (f *fakeOnline) endpoint(s onlineNativeStream) bool { return s.(*fakeOnlineStream).decoded > 0 }
func (f *fakeOnline) reset(s onlineNativeStream)         { s.(*fakeOnlineStream).reset++ }
func (s *fakeOnlineStream) accept(v []float32)           { s.samples = append(s.samples, v...) }
func (s *fakeOnlineStream) finish()                      { s.finished++ }
func (s *fakeOnlineStream) close()                       { s.deleted++; s.owner.events = append(s.owner.events, "stream") }
func files(t *testing.T) onlinePaths {
	t.Helper()
	d := t.TempDir()
	p := onlinePaths{filepath.Join(d, "encoder"), filepath.Join(d, "decoder"), filepath.Join(d, "joiner"), filepath.Join(d, "tokens")}
	for _, v := range []string{p.encoder, p.decoder, p.joiner, p.tokens} {
		if err := os.WriteFile(v, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return p
}
func TestOnlineValidationBeforeNative(t *testing.T) {
	p := files(t)
	calls := 0
	factory := func(onlinePaths, int) onlineNativeRecognizer { calls++; return &fakeOnline{} }
	cases := []struct {
		name    string
		p       onlinePaths
		threads int
		ctx     context.Context
	}{{"threads", p, 0, context.Background()}, {"missing", onlinePaths{p.encoder, p.decoder, p.joiner, p.tokens + "missing"}, 1, context.Background()}, {"directory", onlinePaths{p.encoder, p.decoder, p.joiner, filepath.Dir(p.tokens)}, 1, context.Background()}}
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	cases = append(cases, struct {
		name    string
		p       onlinePaths
		threads int
		ctx     context.Context
	}{"empty", onlinePaths{p.encoder, p.decoder, p.joiner, empty}, 1, context.Background()})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cases = append(cases, struct {
		name    string
		p       onlinePaths
		threads int
		ctx     context.Context
	}{"canceled", p, 1, ctx})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := newOnlineRecognizerWith(tc.ctx, tc.p, tc.threads, factory)
			if err == nil || strings.Contains(err.Error(), filepath.Dir(p.encoder)) || strings.Contains(err.Error(), empty) {
				t.Fatalf("unsafe or missing error: %v", err)
			}
		})
	}
	if calls != 0 {
		t.Fatalf("native called %d times", calls)
	}
}
func TestOnlineStreamsLifecycle(t *testing.T) {
	f := &fakeOnline{}
	r, err := newOnlineRecognizerWith(context.Background(), files(t), 1, func(onlinePaths, int) onlineNativeRecognizer { return f })
	if err != nil {
		t.Fatal(err)
	}
	a, _ := r.newStream()
	b, _ := r.newStream()
	if err := a.accept([]float32{1}); err != nil {
		t.Fatal(err)
	}
	if err := b.accept([]float32{2}); err != nil {
		t.Fatal(err)
	}
	for i, s := range []*onlineStream{a, b} {
		ready, err := s.ready()
		if err != nil || !ready {
			t.Fatal(ready, err)
		}
		if err := s.decode(); err != nil {
			t.Fatal(err)
		}
		text, err := s.text()
		if err != nil || text != string(rune('1'+i)) {
			t.Fatal(text, err)
		}
		endpoint, err := s.endpoint()
		if err != nil || !endpoint {
			t.Fatal(endpoint, err)
		}
		if err := s.reset(); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.finish(); err != nil {
		t.Fatal(err)
	}
	if err := a.finish(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(a.accept([]float32{3}), speech.ErrInvalidArgument) {
		t.Fatal("accepted finished input")
	}
	if err := a.close(); err != nil {
		t.Fatal(err)
	}
	if err := a.close(); err != nil {
		t.Fatal(err)
	}
	if err := r.close(); err != nil {
		t.Fatal(err)
	}
	if err := r.close(); err != nil {
		t.Fatal(err)
	}
	if f.streams[0].finished != 1 || f.streams[0].deleted != 1 || f.streams[1].deleted != 1 || len(f.events) != 3 || f.events[2] != "recognizer" {
		t.Fatalf("release state: %+v %+v %v", f.streams[0], f.streams[1], f.events)
	}
	if _, err := b.ready(); !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatal(err)
	}
}

func TestOnlineConcurrentClose(t *testing.T) {
	f := &fakeOnline{}
	r, err := newOnlineRecognizerWith(context.Background(), files(t), 1, func(onlinePaths, int) onlineNativeRecognizer { return f })
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.newStream()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = s.accept([]float32{1})
			_, _ = s.ready()
			_ = s.finish()
			_ = s.close()
			_ = r.close()
		}()
	}
	wg.Wait()
	if f.streams[0].deleted != 1 || f.streams[0].finished > 1 || len(f.events) != 2 || f.events[0] != "stream" || f.events[1] != "recognizer" {
		t.Fatal("duplicate release or finish")
	}
}
func TestOnlineNativeModelSmoke(t *testing.T) {
	dir := os.Getenv("VOXKITE_ZIPFORMER_MODEL_DIR")
	if dir == "" {
		t.Skip("SKIP: VOXKITE_ZIPFORMER_MODEL_DIR not set; real model not validated")
	}
	p := onlinePaths{filepath.Join(dir, "encoder-epoch-99-avg-1.onnx"), filepath.Join(dir, "decoder-epoch-99-avg-1.onnx"), filepath.Join(dir, "joiner-epoch-99-avg-1.onnx"), filepath.Join(dir, "tokens.txt")}
	r, err := newOnlineRecognizer(context.Background(), p, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	s, err := r.newStream()
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if err := s.accept(make([]float32, 16000)); err != nil {
		t.Fatal(err)
	}
	if err := s.finish(); err != nil {
		t.Fatal(err)
	}
	for {
		ready, err := s.ready()
		if err != nil {
			t.Fatal(err)
		}
		if !ready {
			break
		}
		if err := s.decode(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.text(); err != nil {
		t.Fatal(err)
	}
}
