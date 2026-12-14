//go:build native

package benchmarks

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	clockpkg "github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// SHA-256 of the PCM16LE payload in the en.wav locked in docs/upstream-lock.md.
const longSessionFixturePCMSHA256 = "c74240eeac58f90edc032c6b12feb08d372b4ddb9f117299eeab800846c45730"

const (
	// longSessionMinSeconds and longSessionMaxSeconds bound the paced
	// long-session duration accepted from VOXKITE_BENCH_LONG_SESSION_SECONDS.
	longSessionMinSeconds = 30
	longSessionMaxSeconds = 600
	// longSessionFinishGrace is added to the session duration to bound the
	// finish deadline of every measured (non-warmup) session.
	longSessionFinishGrace = 2 * time.Minute
)

// Pinned digests of the frame payload and of the StartSample offsets for the
// 30 s and 60 s sessions. They lock the byte-for-byte output of
// longSessionFrames so that widening the accepted duration range cannot
// change the existing fixtures.
const (
	longSessionFrames30DataSHA256   = "f0a4736080e30cd62e69303889bda0217490e187c16c538c162feb58de1f5d3f"
	longSessionFrames30StartsSHA256 = "bea56cd73c535450adb798cd23766732939fac4e59aa9103526434f52b753faa"
	longSessionFrames60DataSHA256   = "2ec5c33b7d7066c8e284d1b97b08485f105e1c5d9fb08038656b7332ffd77ce5"
	longSessionFrames60StartsSHA256 = "271c15aa3015f0ee2ec54a61f5e96dbc921466f7bb42432dd2a6b9dd502747da"
	longSessionFrameBytes           = 1600 * 2
	longSessionFramesPerBlock       = 100
	longSessionFramesPerSecond      = 10
)

func TestLongSessionParameters(t *testing.T) {
	for _, tc := range []struct {
		seconds, samples         string
		enabled                  bool
		wantSeconds, wantSamples int
		valid                    bool
	}{
		{"", "", false, 0, 0, true}, {"30", "", true, 30, 1, true}, {"60", "20", true, 60, 20, true},
		{"31", "1", true, 31, 1, true}, {"600", "1", true, 600, 1, true}, {"599", "", true, 599, 1, true},
		{"", "1", true, 0, 0, false}, {"030", "1", true, 0, 0, false}, {"+30", "1", true, 0, 0, false},
		{"-30", "1", true, 0, 0, false}, {" 30", "1", true, 0, 0, false}, {"30 ", "1", true, 0, 0, false},
		{"abc", "1", true, 0, 0, false}, {"29", "1", true, 0, 0, false}, {"0", "1", true, 0, 0, false},
		{"601", "1", true, 0, 0, false}, {"100000000000000000000", "1", true, 0, 0, false},
		{"30", "0", true, 0, 0, false}, {"30", "21", true, 0, 0, false}, {"30", "+1", true, 0, 0, false},
		{"30", "00", true, 0, 0, false}, {"30", "", false, 0, 0, true},
	} {
		seconds, samples, err := longSessionParameters(tc.seconds, tc.samples, tc.enabled)
		if (err == nil) != tc.valid || (tc.valid && (seconds != tc.wantSeconds || samples != tc.wantSamples)) {
			t.Errorf("parameters %+v got %d %d %v", tc, seconds, samples, err)
		}
	}
}

func TestLongSessionFrames(t *testing.T) {
	format := speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 16000, Channels: 1}
	source := make([]byte, 7152*16*2)
	for i := range source {
		source[i] = byte(i*31 + 7)
	}
	for _, tc := range []struct {
		seconds   int
		frames    int
		dataSHA   string
		startsSHA string
	}{
		{30, 300, longSessionFrames30DataSHA256, longSessionFrames30StartsSHA256},
		{60, 600, longSessionFrames60DataSHA256, longSessionFrames60StartsSHA256},
	} {
		frames, err := longSessionFrames(format, source, tc.seconds)
		if err != nil {
			t.Fatalf("%ds: %v", tc.seconds, err)
		}
		if len(frames) != tc.frames {
			t.Fatalf("%ds: %d frames, want %d", tc.seconds, len(frames), tc.frames)
		}
		data := make([]byte, 0, len(frames)*longSessionFrameBytes)
		starts := make([]byte, 0, len(frames)*8)
		for i, f := range frames {
			if f.Format != format || len(f.Data) != longSessionFrameBytes || f.StartSample != int64(i*1600) {
				t.Fatalf("%ds frame %d: format/size/offset invalid", tc.seconds, i)
			}
			data = append(data, f.Data...)
			var b [8]byte
			binary.LittleEndian.PutUint64(b[:], uint64(f.StartSample))
			starts = append(starts, b[:]...)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != tc.dataSHA {
			t.Errorf("%ds: frame data digest %s, want %s", tc.seconds, got, tc.dataSHA)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(starts)); got != tc.startsSHA {
			t.Errorf("%ds: start sample digest %s, want %s", tc.seconds, got, tc.startsSHA)
		}
	}
	frames, err := longSessionFrames(format, source, 600)
	if err != nil {
		t.Fatalf("600s: %v", err)
	}
	if len(frames) != 6000 {
		t.Fatalf("600s: %d frames, want 6000", len(frames))
	}
	for i, f := range frames {
		if f.Format != format || len(f.Data) != longSessionFrameBytes || f.StartSample != int64(i*1600) {
			t.Fatalf("600s frame %d: format/size/offset invalid", i)
		}
		for j, b := range f.Data {
			pos := (i*longSessionFrameBytes + j) % 320000
			var want byte
			if pos < len(source) {
				want = source[pos]
			}
			if b != want {
				t.Fatalf("600s frame %d byte %d got %d want %d", i, j, b, want)
			}
		}
	}
	for _, tc := range []struct {
		format  speech.AudioFormat
		source  []byte
		seconds int
	}{{format, source[:len(source)-2], 30}, {format, source, 29}, {format, source, 601}, {speech.AudioFormat{}, source, 30}} {
		if _, err := longSessionFrames(tc.format, tc.source, tc.seconds); err == nil {
			t.Errorf("accepted invalid input %+v", tc.format)
		}
	}
}

func TestLongSessionFinishTimeout(t *testing.T) {
	for _, tc := range []struct {
		seconds int
		want    time.Duration
	}{
		{30, 30*time.Second + longSessionFinishGrace},
		{60, 60*time.Second + longSessionFinishGrace},
		{600, 600*time.Second + longSessionFinishGrace},
	} {
		if got := longSessionFinishTimeout(tc.seconds); got != tc.want {
			t.Errorf("seconds %d: got %s want %s", tc.seconds, got, tc.want)
		}
	}
}

func longSessionParameters(seconds, samples string, enabled bool) (int, int, error) {
	if !enabled {
		return 0, 0, nil
	}
	sec, err := parseLongSessionSeconds(seconds)
	if err != nil {
		return 0, 0, err
	}
	n := 1
	if samples != "" {
		for _, c := range samples {
			if c < '0' || c > '9' {
				return 0, 0, errors.New("samples must be a decimal integer from 1 to 20")
			}
		}
		var err error
		n, err = strconv.Atoi(samples)
		if err != nil || n < 1 || n > 20 {
			return 0, 0, errors.New("samples must be a decimal integer from 1 to 20")
		}
	}
	return sec, n, nil
}

// parseLongSessionSeconds accepts a plain decimal duration in seconds. The
// string must contain decimal digits only: no sign, no whitespace and no
// leading zero. The parsed value must be within the closed interval
// [longSessionMinSeconds, longSessionMaxSeconds].
func parseLongSessionSeconds(raw string) (int, error) {
	invalid := errors.New("seconds must be a decimal integer from 30 to 600")
	if raw == "" {
		return 0, invalid
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, invalid
		}
	}
	if len(raw) > 1 && raw[0] == '0' {
		return 0, invalid
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds < longSessionMinSeconds || seconds > longSessionMaxSeconds {
		return 0, invalid
	}
	return seconds, nil
}

func longSessionFrames(format speech.AudioFormat, source []byte, seconds int) ([]speech.AudioFrame, error) {
	if format.Encoding != speech.EncodingPCM16 || format.SampleRate != 16000 || format.Channels != 1 || len(source) != 7152*16*2 || seconds < longSessionMinSeconds || seconds > longSessionMaxSeconds {
		return nil, errors.New("invalid long session audio or duration")
	}
	block := make([]byte, 10*format.SampleRate*2)
	copy(block, source)
	frames := make([]speech.AudioFrame, 0, seconds*longSessionFramesPerSecond)
	const frameBytes = longSessionFrameBytes
	for i := 0; i < seconds*longSessionFramesPerSecond; i++ {
		offset := (i % longSessionFramesPerBlock) * frameBytes
		frames = append(frames, speech.AudioFrame{Format: format, Data: block[offset : offset+frameBytes : offset+frameBytes], StartSample: int64(i * 1600)})
	}
	return frames, nil
}

// longSessionFinishTimeout bounds the finish deadline of a measured session.
// The budget scales with the session duration so that a long session is not
// canceled while the model is still processing it.
func longSessionFinishTimeout(seconds int) time.Duration {
	return time.Duration(seconds)*time.Second + longSessionFinishGrace
}

func TestCollectEmbeddedPacedLongSessions(t *testing.T) {
	raw, enabled := os.LookupEnv("VOXKITE_BENCH_LONG_SESSION_SECONDS")
	if !enabled {
		t.Skip("set VOXKITE_BENCH_LONG_SESSION_SECONDS to a duration from 30 to 600 seconds to enable long session collection")
	}
	samplesRaw, samplesSet := os.LookupEnv("VOXKITE_BENCH_LONG_SESSION_SAMPLES")
	if samplesSet && samplesRaw == "" {
		t.Fatal("VOXKITE_BENCH_LONG_SESSION_SAMPLES must be a decimal integer from 1 to 20")
	}
	seconds, n, err := longSessionParameters(raw, samplesRaw, enabled)
	if err != nil {
		t.Fatal(err)
	}
	if !warmReportSupported() {
		t.Skip("long session report requires macOS amd64")
	}
	fixture := newSessionFixture(t)
	var source []byte
	for _, f := range fixture.frames {
		source = append(source, f.Data...)
	}
	if fmt.Sprintf("%x", sha256.Sum256(source)) != longSessionFixturePCMSHA256 {
		t.Fatal("SHA-256 mismatch for the long-session PCM fixture")
	}
	frames, err := longSessionFrames(fixture.cfg.Format, source, seconds)
	if err != nil {
		t.Fatal(err)
	}
	first := true
	sampleIndex := 0
	measure := func() (time.Duration, error) {
		if first {
			first = false
			return fixture.measure()
		}
		ctx, cancel := context.WithTimeout(context.Background(), longSessionFinishTimeout(seconds))
		defer cancel()
		audit := &longSessionAudit{seconds: seconds}
		elapsed, err := measurePacedSessionFinishAudited(ctx, fixture.rt, fixture.cfg, frames, clockpkg.New(), audit)
		if err == nil {
			sampleIndex++
			t.Logf("long_session_audit sample=%d frames=%d samples=%d accepted_samples=%d finals=%d blocks=%d", sampleIndex, audit.frames, audit.samples, audit.progress[len(audit.progress)-1], len(audit.finals), audit.coverage)
		}
		return elapsed, err
	}
	duration := time.Duration(seconds) * time.Second
	samples, err := collectWarmSessions(n, duration, measure, fixture.observer)
	if err != nil {
		t.Fatalf("long session collection failed: %s", fixture.safeError(err))
	}
	line, err := warmReport(samples, duration, sessionASRThreads)
	if err != nil {
		t.Fatalf("long session report: %v", err)
	}
	t.Logf("benchmark_run=%s", line)
}
