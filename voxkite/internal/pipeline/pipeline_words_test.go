package pipeline

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/internal/session"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

type wordSpyASR struct {
	mu      sync.Mutex
	calls   []asr.DecodeOptions
	handler func(buf speech.AudioBuffer, opts asr.DecodeOptions) (asr.SegmentResult, error)
}

func (m *wordSpyASR) Decode(_ context.Context, buf speech.AudioBuffer, opts asr.DecodeOptions) (asr.SegmentResult, error) {
	m.mu.Lock()
	m.calls = append(m.calls, opts)
	m.mu.Unlock()
	if m.handler != nil {
		return m.handler(buf, opts)
	}
	return asr.SegmentResult{Text: "hello", StartSample: buf.StartSample, EndSample: buf.StartSample + int64(len(buf.Samples))}, nil
}

func (m *wordSpyASR) NewStream(context.Context, asr.DecodeOptions) (asr.ASRStream, error) {
	return nil, speech.ErrUnsupported
}

func (m *wordSpyASR) Close() error { return nil }

func newWordRig(t *testing.T, spy *wordSpyASR, cfg speech.SessionConfig, maxPendingResultBytes int) *rig {
	t.Helper()
	sched, err := scheduler.New(scheduler.Options{
		HeavySlots: 1, LightSlots: 1, MaxHeavyQueue: 8, MaxLightQueue: 8, AgingInterval: time.Second,
	})
	if err != nil {
		t.Fatalf("scheduler: %v", err)
	}
	t.Cleanup(func() { _ = sched.Close(context.Background()) })

	vadProvider := mock.NewVADProvider(mock.VADOptions{Mode: mock.VADFrameProbability})
	vadModel, err := vadProvider.Load(context.Background(), speech.ModelSpec{ID: "mock-vad", Path: "/mock/vad"})
	if err != nil {
		t.Fatalf("load vad: %v", err)
	}
	budget, err := resource.NewBudget(resource.Options{
		TotalBytes:         1 << 22,
		MaxSessionBytes:    1 << 20,
		ProviderCopyFactor: 1.0,
	})
	if err != nil {
		t.Fatalf("budget: %v", err)
	}
	t.Cleanup(func() { _ = budget.Close() })
	sb, err := budget.Session("word-test")
	if err != nil {
		t.Fatalf("session budget: %v", err)
	}
	if cfg.Format == (speech.AudioFormat{}) {
		cfg.Format = speech.FormatPCM16Mono16k
	}
	factory, err := New(Options{
		Scheduler: sched,
		ASR:       spy,
		VAD:       vadModel,
		VADConfig: testVADConfig(),
	}, cfg)
	if err != nil {
		t.Fatalf("pipeline.New: %v", err)
	}
	sess, err := session.New(context.Background(), session.Options{
		ID:                    "word-test",
		Config:                cfg,
		Budget:                sb,
		Engine:                factory,
		MaxPendingResultBytes: maxPendingResultBytes,
	})
	if err != nil {
		t.Fatalf("session.New: %v", err)
	}
	r := &rig{session: sess, scheduler: sched, budget: budget, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		for ev := range sess.Events() {
			r.mu.Lock()
			r.events = append(r.events, ev)
			r.mu.Unlock()
		}
	}()
	return r
}

func feedTwoSegmentsAndFinish(t *testing.T, r *rig) (speech.Transcript, error) {
	t.Helper()
	// 两段各 0.5 秒语音 + 0.8 秒静音，确保触发两段独立分段
	speechChunk := make([]byte, 16000) // 0.5s * 16000 * 2 bytes
	for i := 0; i < len(speechChunk); i += 2 {
		speechChunk[i] = 0x00
		speechChunk[i+1] = 0x40 // 非零振幅触发 mock VAD
	}
	silenceChunk := make([]byte, 25600) // 0.8s 静音

	var offset int64
	var feedErr error
	for _, chunk := range [][]byte{speechChunk, silenceChunk, speechChunk, silenceChunk} {
		if err := r.session.Feed(context.Background(), speech.AudioFrame{
			Format:      speech.FormatPCM16Mono16k,
			Data:        chunk,
			StartSample: offset,
		}); err != nil {
			feedErr = err
			break
		}
		offset += int64(len(chunk) / 2)
	}
	tr, err := r.session.Finish(context.Background())
	<-r.done
	if err == nil {
		err = feedErr
	}
	return tr, err
}

func TestPipelineWordTimestampsBothCommitPathsAndDefault(t *testing.T) {
	for _, tc := range []struct {
		name           string
		reserveBytes   int
		wordTimestamps bool
	}{
		{name: "commit_direct_default_off", reserveBytes: 0, wordTimestamps: false},
		{name: "commit_direct_words_on", reserveBytes: 0, wordTimestamps: true},
		{name: "commit_reserved_words_on", reserveBytes: 1 << 20, wordTimestamps: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			segNum := 0
			var mu sync.Mutex
			spy := &wordSpyASR{
				handler: func(buf speech.AudioBuffer, opts asr.DecodeOptions) (asr.SegmentResult, error) {
					mu.Lock()
					segNum++
					n := segNum
					mu.Unlock()
					start := float64(buf.StartSample) / 16000.0
					res := asr.SegmentResult{
						Text:        "seg",
						StartSample: buf.StartSample,
						EndSample:   buf.StartSample + int64(len(buf.Samples)),
					}
					if opts.WordTimestamps {
						res.Words = &asr.WordTimings{
							Words: []speech.Word{{Word: "seg" + string(rune('0'+n)), Start: start, End: start + 0.2}},
						}
					}
					return res, nil
				},
			}
			r := newWordRig(t, spy, speech.SessionConfig{WordTimestamps: tc.wordTimestamps}, tc.reserveBytes)
			tr, err := feedTwoSegmentsAndFinish(t, r)
			if err != nil {
				t.Fatalf("Finish: %v", err)
			}
			if !tc.wordTimestamps {
				if tr.Words != nil {
					t.Fatalf("default Words = %+v, want nil", tr.Words)
				}
				return
			}
			if len(tr.Words) != 2 {
				t.Fatalf("len(Words) = %d, want 2: %+v", len(tr.Words), tr.Words)
			}
			if tr.Words[0].Start >= tr.Words[1].Start {
				t.Fatalf("words out of order: %+v", tr.Words)
			}
		})
	}
}

func TestPipelineWordTimestampsRejectsUnsupportedModesAndMissingWords(t *testing.T) {
	spy := &wordSpyASR{}
	for _, tc := range []struct {
		name string
		cfg  speech.SessionConfig
	}{
		{name: "streaming", cfg: speech.SessionConfig{WordTimestamps: true, Streaming: speech.StreamingTrue, Format: speech.FormatPCM16Mono16k}},
		{name: "fast_mode", cfg: speech.SessionConfig{WordTimestamps: true, Mode: speech.ModeFast, Format: speech.FormatPCM16Mono16k}},
		{name: "smart_mode", cfg: speech.SessionConfig{WordTimestamps: true, Mode: speech.ModeSmart, Format: speech.FormatPCM16Mono16k}},
		{name: "rewrite_mode", cfg: speech.SessionConfig{WordTimestamps: true, Mode: speech.ModeRewrite, Format: speech.FormatPCM16Mono16k}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sched, err := scheduler.New(scheduler.Options{HeavySlots: 1, LightSlots: 1, MaxHeavyQueue: 4, MaxLightQueue: 4, AgingInterval: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sched.Close(context.Background()) })
			vadModel, vadErr := mock.NewVADProvider(mock.VADOptions{}).Load(context.Background(), speech.ModelSpec{ID: "v", Path: "/mock/vad"})
			if vadErr != nil {
				t.Fatalf("load vad: %v", vadErr)
			}
			_, err = New(Options{Scheduler: sched, ASR: spy, VAD: vadModel, VADConfig: testVADConfig()}, tc.cfg)
			if speech.CodeOf(err) != speech.CodeUnsupported {
				t.Fatalf("CodeOf(%v) = %v, want %v", err, speech.CodeOf(err), speech.CodeUnsupported)
			}
		})
	}

	// 模型未产出 Words 时不能伪造，必须失败并返回 UNSUPPORTED
	r := newWordRig(t, &wordSpyASR{
		handler: func(buf speech.AudioBuffer, opts asr.DecodeOptions) (asr.SegmentResult, error) {
			return asr.SegmentResult{Text: "hello", Words: nil, StartSample: buf.StartSample, EndSample: buf.StartSample + int64(len(buf.Samples))}, nil
		},
	}, speech.SessionConfig{WordTimestamps: true}, 0)
	_, err := feedTwoSegmentsAndFinish(t, r)
	if speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("missing words Finish error = %v (code %v), want %v", err, speech.CodeOf(err), speech.CodeUnsupported)
	}
}

func TestPipelineWordTimestampsBudgetCap(t *testing.T) {
	manyWords := make([]speech.Word, speech.MaxTimedWords)
	for i := range manyWords {
		manyWords[i] = speech.Word{Word: strings.Repeat("w", 20), Start: float64(i) * 0.01, End: float64(i)*0.01 + 0.005}
	}
	r := newWordRig(t, &wordSpyASR{
		handler: func(buf speech.AudioBuffer, opts asr.DecodeOptions) (asr.SegmentResult, error) {
			return asr.SegmentResult{
				Text:        "many",
				Words:       &asr.WordTimings{Words: manyWords},
				StartSample: buf.StartSample,
				EndSample:   buf.StartSample + int64(len(buf.Samples)),
			}, nil
		},
	}, speech.SessionConfig{WordTimestamps: true}, 0)
	_, err := feedTwoSegmentsAndFinish(t, r)
	if speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("oversized words Finish error = %v (code %v), want %v", err, speech.CodeOf(err), speech.CodeResourceExhausted)
	}
}

func TestPipelineWordTimestampsRejectsInvalidWordTimes(t *testing.T) {
	cases := []struct {
		name  string
		words func(segStart float64) []speech.Word
	}{
		{
			name: "zero_duration",
			words: func(s float64) []speech.Word {
				return []speech.Word{{Word: "bad", Start: s + 0.1, End: s + 0.1}}
			},
		},
		{
			name: "overlapping_words",
			words: func(s float64) []speech.Word {
				return []speech.Word{
					{Word: "one", Start: s + 0.1, End: s + 0.25},
					{Word: "two", Start: s + 0.2, End: s + 0.3},
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spy := &wordSpyASR{
				handler: func(buf speech.AudioBuffer, opts asr.DecodeOptions) (asr.SegmentResult, error) {
					start := float64(buf.StartSample) / 16000.0
					return asr.SegmentResult{
						Text:        "bad",
						Words:       &asr.WordTimings{Words: tc.words(start)},
						StartSample: buf.StartSample,
						EndSample:   buf.StartSample + int64(len(buf.Samples)),
					}, nil
				},
			}
			r := newWordRig(t, spy, speech.SessionConfig{WordTimestamps: true}, 0)
			_, err := feedTwoSegmentsAndFinish(t, r)
			if speech.CodeOf(err) != speech.CodeUnsupported {
				t.Fatalf("invalid words Finish error = %v (code %v), want %v", err, speech.CodeOf(err), speech.CodeUnsupported)
			}
		})
	}
}

func TestPipelineWordTimelineRejectsCrossSegmentOverlap(t *testing.T) {
	e := &engine{cfg: speech.SessionConfig{WordTimestamps: true}}
	first := []speech.Word{{Word: "one", Start: 0.1, End: 0.5}}
	if err := e.validateNextWordsLocked(first); err != nil {
		t.Fatalf("first segment words rejected: %v", err)
	}
	e.appendWordsLocked(first)
	overlap := []speech.Word{{Word: "two", Start: 0.49, End: 0.8}}
	if err := e.validateNextWordsLocked(overlap); speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("cross-segment overlap error = %v (code %v), want %v", err, speech.CodeOf(err), speech.CodeUnsupported)
	}
	touching := []speech.Word{{Word: "two", Start: 0.5, End: 0.8}}
	if err := e.validateNextWordsLocked(touching); err != nil {
		t.Fatalf("touching segment boundary rejected: %v", err)
	}
	off := &engine{}
	if err := off.validateNextWordsLocked(overlap); err != nil {
		t.Fatalf("word timestamps disabled: validation changed: %v", err)
	}
}
