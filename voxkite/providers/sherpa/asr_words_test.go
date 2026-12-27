package sherpa

import (
	"math"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestBuildParakeetWordsSampleTokens(t *testing.T) {
	tokens := []string{
		" The", " sun", " was", " ris", "ing", " over", " the", " l", "ake", ",",
		" we", " p", "ack", "ed", " our", " bo", "oks", " and", " w", "al", "ked", " to", " sch", "ool", ".",
	}
	timestamps := make([]float32, len(tokens))
	durations := make([]float32, len(tokens))
	for i := range tokens {
		timestamps[i] = float32(i) * 0.1
		durations[i] = 0.08
	}
	// 段起点为 1.0 秒（16000 样本），段长为 4.0 秒（64000 样本，总样本 80000）
	words, err := buildParakeetWords(tokens, timestamps, durations, 16000, 80000, ModelSampleRate)
	if err != nil {
		t.Fatalf("buildParakeetWords: %v", err)
	}
	wantWords := []string{"The", "sun", "was", "rising", "over", "the", "lake", "we", "packed", "our", "books", "and", "walked", "to", "school"}
	if len(words) != len(wantWords) {
		t.Fatalf("len(words) = %d, want %d: %+v", len(words), len(wantWords), words)
	}
	for i, w := range wantWords {
		if words[i].Word != w {
			t.Errorf("words[%d].Word = %q, want %q", i, words[i].Word, w)
		}
		if words[i].Start < 1.0 || words[i].End > 5.0 || words[i].End < words[i].Start {
			t.Errorf("words[%d] = %+v out of bounds [1.0, 5.0]", i, words[i])
		}
	}
	// "lake" 由 " l"(7) 和 "ake"(8) 组成，不含 ","(9)
	lake := words[6]
	if math.Abs(lake.Start-1.7) > 1e-4 || math.Abs(lake.End-1.88) > 1e-4 {
		t.Errorf("lake = %+v, want Start~1.70 End~1.88", lake)
	}
	// "school" 由 " sch"(22) 和 "ool"(23) 组成，不含 "."(24)
	school := words[14]
	if math.Abs(school.Start-3.2) > 1e-4 || math.Abs(school.End-3.38) > 1e-4 {
		t.Errorf("school = %+v, want Start~3.20 End~3.38", school)
	}
}

func TestBuildParakeetWordsQuotesApostrophesAndBounds(t *testing.T) {
	tokens := []string{" \"", "Don", "'", "t", "!", "\"", " it", "'s", " O", "'B", "rien", "'s", "."}
	timestamps := []float32{0.0, 0.05, 0.15, 0.20, 0.25, 0.28, 0.40, 0.50, 0.70, 0.80, 0.90, 1.00, 1.05}
	durations := []float32{0.02, 0.08, 0.04, 0.05, 0.02, 0.02, 0.08, 0.08, 0.08, 0.08, 0.08, 0.15, 0.02}
	// 段长只有 1.10 秒（endSample = 17600），测试段尾浮点误差夹紧
	words, err := buildParakeetWords(tokens, timestamps, durations, 0, 17600, ModelSampleRate)
	if err != nil {
		t.Fatalf("buildParakeetWords: %v", err)
	}
	want := []string{"Don't", "it's", "O'Brien's"}
	if len(words) != len(want) {
		t.Fatalf("len(words) = %d, want %d: %+v", len(words), len(want), words)
	}
	for i, w := range want {
		if words[i].Word != w {
			t.Errorf("words[%d].Word = %q, want %q", i, words[i].Word, w)
		}
	}
	if math.Abs(words[0].Start-0.05) > 1e-4 || math.Abs(words[0].End-0.25) > 1e-4 {
		t.Errorf("Don't = %+v, want [0.05, 0.25]", words[0])
	}
	if math.Abs(words[2].End-1.10) > 1e-4 {
		t.Errorf("O'Brien's.End = %v, want clamped to 1.10", words[2].End)
	}
}

func TestBuildParakeetWordsInvalidArrays(t *testing.T) {
	cases := []struct {
		name       string
		tokens     []string
		timestamps []float32
		durations  []float32
	}{
		{name: "missing_timestamps", tokens: []string{" hello"}, timestamps: nil, durations: []float32{0.1}},
		{name: "mismatched_durations", tokens: []string{" hello", " world"}, timestamps: []float32{0.1, 0.3}, durations: []float32{0.1}},
		{name: "negative_timestamp", tokens: []string{" hello"}, timestamps: []float32{-0.1}, durations: []float32{0.1}},
		{name: "negative_duration", tokens: []string{" hello"}, timestamps: []float32{0.1}, durations: []float32{-0.1}},
		{name: "nan_timestamp", tokens: []string{" hello"}, timestamps: []float32{float32(math.NaN())}, durations: []float32{0.1}},
		{name: "non_monotonic", tokens: []string{" hello", " world"}, timestamps: []float32{0.5, 0.2}, durations: []float32{0.1, 0.1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := buildParakeetWords(tc.tokens, tc.timestamps, tc.durations, 0, 16000, ModelSampleRate)
			if speech.CodeOf(err) != speech.CodeUnsupported {
				t.Fatalf("CodeOf(%v) = %v, want %v", err, speech.CodeOf(err), speech.CodeUnsupported)
			}
		})
	}
}

func TestBuildParakeetWordsFloat32SampleAlignment(t *testing.T) {
	// 实机回归：segStart=0.038（608 样本），over 的 float32 终点为
	// 1.0779999916553498，下一词 the 的起点为 1.0779999618530274。
	// 两者差小于一个采样点，按最近 16kHz 采样点统一后必须相等且不重叠。
	tokens := []string{" over", " the"}
	timestamps := []float32{0.88, 1.04}
	durations := []float32{0.16, 0.08}
	words, err := buildParakeetWords(tokens, timestamps, durations, 608, 608+3*ModelSampleRate, ModelSampleRate)
	if err != nil {
		t.Fatalf("buildParakeetWords: %v", err)
	}
	if len(words) != 2 {
		t.Fatalf("len(words) = %d, want 2: %+v", len(words), words)
	}
	wantWords := []string{"over", "the"}
	for i, w := range words {
		if w.Word != wantWords[i] {
			t.Errorf("words[%d].Word = %q, want %q", i, w.Word, wantWords[i])
		}
		if w.End <= w.Start {
			t.Errorf("words[%d] = %+v has non-positive duration", i, w)
		}
		if math.Abs(w.Start*float64(ModelSampleRate)-math.Round(w.Start*float64(ModelSampleRate))) > 1e-9 ||
			math.Abs(w.End*float64(ModelSampleRate)-math.Round(w.End*float64(ModelSampleRate))) > 1e-9 {
			t.Errorf("words[%d] = %+v is not aligned to %d Hz samples", i, w, ModelSampleRate)
		}
	}
	if words[1].Start < words[0].End {
		t.Fatalf("adjacent words overlap: over=%+v the=%+v", words[0], words[1])
	}
	if math.Abs(words[0].Start-0.918) > 1e-9 {
		t.Errorf("over.Start = %v, want 0.918", words[0].Start)
	}
	if math.Abs(words[0].End-1.078) > 1e-9 || math.Abs(words[1].Start-1.078) > 1e-9 {
		t.Errorf("boundary = over.End %v / the.Start %v, want both 1.078", words[0].End, words[1].Start)
	}
	if math.Abs(words[1].End-1.158) > 1e-9 {
		t.Errorf("the.End = %v, want 1.158", words[1].End)
	}
}

func TestBuildParakeetWordsStandaloneWhitespaceToken(t *testing.T) {
	tokens := []string{"Hello", " ", "world"}
	timestamps := []float32{0.0, 0.1, 0.2}
	durations := []float32{0.1, 0.01, 0.1}
	words, err := buildParakeetWords(tokens, timestamps, durations, 0, 12800, ModelSampleRate)
	if err != nil {
		t.Fatalf("buildParakeetWords: %v", err)
	}
	wantWords := []string{"Hello", "world"}
	if len(words) != len(wantWords) {
		t.Fatalf("len(words) = %d, want %d: %+v", len(words), len(wantWords), words)
	}
	for i, want := range wantWords {
		if words[i].Word != want {
			t.Errorf("words[%d].Word = %q, want %q", i, words[i].Word, want)
		}
	}
	if words[0].End > words[1].Start {
		t.Fatalf("standalone whitespace did not split words: %+v", words)
	}
}

func TestBuildParakeetWordsInvalidWordTimes(t *testing.T) {
	cases := []struct {
		name                   string
		tokens                 []string
		timestamps, durations  []float32
		startSample, endSample int64
	}{
		{
			name:       "zero_duration",
			tokens:     []string{" hello"},
			timestamps: []float32{0.1},
			durations:  []float32{0},
			endSample:  16000,
		},
		{
			name:       "entirely_outside_segment",
			tokens:     []string{" hello"},
			timestamps: []float32{0.2},
			durations:  []float32{0.05},
			endSample:  1600,
		},
		{
			name:       "significant_overlap",
			tokens:     []string{" over", " the"},
			timestamps: []float32{0.88, 1.0},
			durations:  []float32{0.16, 0.08},
			endSample:  48000,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := buildParakeetWords(tc.tokens, tc.timestamps, tc.durations, tc.startSample, tc.endSample, ModelSampleRate)
			if speech.CodeOf(err) != speech.CodeUnsupported {
				t.Fatalf("CodeOf(%v) = %v, want %v", err, speech.CodeOf(err), speech.CodeUnsupported)
			}
		})
	}
}
