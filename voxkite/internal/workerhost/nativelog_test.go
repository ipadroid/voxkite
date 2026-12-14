package workerhost

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestTheNativeLogIsBounded checks that a native library that floods the
// log cannot grow it without a limit.
func TestTheNativeLogIsBounded(t *testing.T) {
	const maxBytes = 64 << 10

	sink := &syncBuffer{}
	log, err := RedirectNativeLogs(NativeLogOptions{
		Sink:     sink,
		MaxBytes: maxBytes,
	})
	if err != nil {
		t.Fatalf("the native log cannot be created: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })

	// The flood holds four times the budget of the sink.
	flood := strings.Repeat("native log line of the sherpa library\n", 8192)
	for i := 0; i < 4; i++ {
		log.consume([]byte(flood))
	}

	if got := sink.Len(); got > maxBytes {
		t.Fatalf("the sink holds %d bytes, want at most %d", got, maxBytes)
	}
	if got := log.DroppedBytes(); got == 0 {
		t.Fatal("the redirector dropped no byte, want the bytes above the budget to be dropped")
	}
	if got := log.ForwardedBytes(); got != int64(sink.Len()) {
		t.Fatalf("the redirector counted %d forwarded bytes, want %d", got, sink.Len())
	}
	if !strings.Contains(sink.String(), "dropped") {
		t.Fatalf("the sink does not report the dropped bytes: %q", sink.String())
	}
	if !strings.Contains(sink.String(), "native log truncated") {
		t.Fatalf("the sink does not hold the notice about the truncation: %q", sink.String())
	}
}

// TestTheNativeLogIsRedacted checks that the log of a native library never
// holds the path of a model file with the name of the user in it.
func TestTheNativeLogIsRedacted(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("the home directory of the user is not available: %v", err)
	}
	modelPath := filepath.Join(home, "Library", "Caches", "voxkite", "models", "silero-vad", "silero_vad.onnx")

	sink := &syncBuffer{}
	log, err := RedirectNativeLogs(NativeLogOptions{
		Sink: sink,
	})
	if err != nil {
		t.Fatalf("the native log cannot be created: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })

	log.consume([]byte("loading the model " + modelPath + "\n"))
	log.consume([]byte("the recognition of the audio is done\n"))

	got := sink.String()
	if strings.Contains(got, home) {
		t.Fatalf("the native log holds the home directory of the user: %q", got)
	}
	if strings.Contains(got, filepath.Base(home)) {
		t.Fatalf("the native log holds the name of the user: %q", got)
	}
	if !strings.Contains(got, HomePlaceholder) {
		t.Fatalf("the native log does not hold the placeholder of the home directory: %q", got)
	}
}

// TestTheNativeLogCapturesTheStandardError checks that the redirection works
// on the level of the file descriptors, so that a native library that writes
// to the standard error is captured.
func TestTheNativeLogCapturesTheStandardError(t *testing.T) {
	sink := &syncBuffer{}
	log, err := RedirectNativeLogs(NativeLogOptions{
		Sink: sink,
	})
	if err != nil {
		t.Skipf("the platform does not support the redirection of the standard error: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })

	const marker = "voxkite-native-log-marker"
	if _, err := os.Stderr.WriteString(marker + "\n"); err != nil {
		t.Fatalf("the standard error cannot be written: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(sink.String(), marker) {
		if time.Now().After(deadline) {
			t.Fatalf("the standard error did not reach the sink, want the marker %q", marker)
		}
		time.Sleep(5 * time.Millisecond)
	}

	if err := log.Close(); err != nil {
		t.Fatalf("the native log cannot be closed: %v", err)
	}
}

// TestTheNativeLogRestoresTheStandardError checks that the redirection can be
// undone, so that the worker logs its own messages again.
func TestTheNativeLogRestoresTheStandardError(t *testing.T) {
	sink := &syncBuffer{}
	log, err := RedirectNativeLogs(NativeLogOptions{
		Sink: sink,
	})
	if err != nil {
		t.Skipf("the platform does not support the redirection of the standard error: %v", err)
	}

	const marker = "voxkite-after-the-restore"
	if _, err := os.Stderr.WriteString(marker + "\n"); err != nil {
		t.Fatalf("the standard error cannot be written: %v", err)
	}
	if err := log.Close(); err != nil {
		t.Fatalf("the native log cannot be closed: %v", err)
	}

	// The standard error works again: the write does not fail.
	if _, err := os.Stderr.WriteString(marker + "\n"); err != nil {
		t.Fatalf("the standard error cannot be written after the restore: %v", err)
	}
}

// TestTheNativeLogKeepsTheLinesWhole checks that a line that arrives in
// several reads reaches the sink as one line.
func TestTheNativeLogKeepsTheLinesWhole(t *testing.T) {
	sink := &syncBuffer{}
	log, err := RedirectNativeLogs(NativeLogOptions{
		Sink: sink,
	})
	if err != nil {
		t.Fatalf("the native log cannot be created: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })

	log.consume([]byte("the first half of "))
	log.consume([]byte("the line\n"))

	got := sink.String()
	if got != "the first half of the line\n" {
		t.Fatalf("the sink holds %q, want the whole line", got)
	}
}

// TestTheNativeLogReportsItsLimits checks that the redirector reports the
// limits that it works with.
func TestTheNativeLogReportsItsLimits(t *testing.T) {
	sink := &syncBuffer{}
	log, err := RedirectNativeLogs(NativeLogOptions{
		Sink:     sink,
		MaxBytes: 1024,
	})
	if err != nil {
		t.Fatalf("the native log cannot be created: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })

	for i := 0; i < 100; i++ {
		log.consume([]byte(fmt.Sprintf("line %d of the flood\n", i)))
	}
	if got := sink.Len(); got > 1024 {
		t.Fatalf("the sink holds %d bytes, want at most 1024", got)
	}
	if log.DroppedBytes() == 0 {
		t.Fatal("the redirector dropped no byte")
	}
}

func TestNativeLogDropsOversizedLogicalLines(t *testing.T) {
	const secret = "synthetic-secret-token"
	var sink syncBuffer
	log := &NativeLog{sink: &sink, redactor: NewRedactor("/unlikely-home", []string{secret}), maxBytes: 1 << 20, noticeBytes: 1024, noticeEvery: 1, nextNotice: 1}
	prefix := strings.Repeat("a", nativeLogMaxLineBytes-5)
	long := prefix + secret + " tail\n"
	chunks := []string{long[:nativeLogMaxLineBytes-2], long[nativeLogMaxLineBytes-2 : nativeLogMaxLineBytes+3], long[nativeLogMaxLineBytes+3:] + "safe\n", strings.Repeat("b", nativeLogMaxLineBytes), "\nlast-", secret[:9], secret[9:]}
	for _, chunk := range chunks {
		log.consume([]byte(chunk))
		if cap(log.line) > nativeLogMaxLineBytes || len(log.line) > nativeLogMaxLineBytes {
			t.Fatalf("line buffer len=%d cap=%d exceeds limit", len(log.line), cap(log.line))
		}
	}
	log.flushLine()
	got := sink.String()
	if strings.Contains(got, prefix) || strings.Contains(got, secret) || strings.Contains(got, " tail") {
		t.Fatalf("oversized line or secret leaked: %q", got)
	}
	if !strings.Contains(got, "safe\n"+strings.Repeat("b", nativeLogMaxLineBytes)+"\nlast-") {
		t.Fatal("valid lines were not preserved")
	}
	if log.DroppedBytes() != int64(len(long)) {
		t.Fatalf("dropped=%d, want %d", log.DroppedBytes(), len(long))
	}
	if !strings.Contains(got, "native log truncated:") || log.ForwardedBytes() != int64(sink.Len()) {
		t.Fatal("notice or forwarded count missing")
	}
}

func TestNativeLogDropsOversizedLineAtEOF(t *testing.T) {
	var sink syncBuffer
	log := &NativeLog{sink: &sink, redactor: NewRedactor("/unlikely-home", nil), maxBytes: 1 << 20, noticeBytes: 1024, noticeEvery: 1, nextNotice: 1}
	long := strings.Repeat("z", nativeLogMaxLineBytes+17)
	log.consume([]byte(long[:nativeLogMaxLineBytes]))
	log.consume([]byte(long[nativeLogMaxLineBytes:]))
	log.flushLine()
	if strings.Contains(sink.String(), "zzz") || log.DroppedBytes() != int64(len(long)) {
		t.Fatalf("oversized EOF line leaked or miscounted: dropped=%d", log.DroppedBytes())
	}
}

func TestNativeLogSummaryPrivacyAndCounts(t *testing.T) {
	for _, tc := range []struct {
		name               string
		chunks             []string
		processed, dropped int64
	}{
		{"empty", nil, 0, 0},
		{"normal", []string{"private-can", "ary\n"}, 15, 0},
		{"oversized", []string{strings.Repeat("x", nativeLogMaxLineBytes), "private-canary\n", "ok\n"}, 3, nativeLogMaxLineBytes + 15},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&output, nil))
			log := &NativeLog{sink: io.Discard, redactor: NewRedactor("/unlikely-home", nil), maxBytes: 1 << 20, noticeBytes: 1024, noticeEvery: 1 << 20, nextNotice: 1 << 20}
			for _, chunk := range tc.chunks {
				log.consume([]byte(chunk))
			}
			log.flushLine()
			log.LogSummary(logger)
			if tc.name == "empty" {
				if output.Len() != 0 {
					t.Fatalf("unexpected summary: %s", output.String())
				}
				return
			}
			if strings.Contains(output.String(), "private-canary") {
				t.Fatal("native content leaked")
			}
			var record map[string]any
			if err := json.Unmarshal(output.Bytes(), &record); err != nil {
				t.Fatal(err)
			}
			if len(record) != 5 || record["msg"] != "native log summary" || record["processed_bytes"] != float64(tc.processed) || record["dropped_bytes"] != float64(tc.dropped) {
				t.Fatalf("unexpected summary: %v", record)
			}
		})
	}
}

func TestNativeLogSummaryAfterRedirectClose(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	log, err := RedirectNativeLogs(NativeLogOptions{Sink: io.Discard, Home: "/unlikely-home"})
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"native-private-", "canary\n"} {
		if _, err := os.Stderr.WriteString(part); err != nil {
			_ = log.Close()
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	log.LogSummary(logger)
	var record map[string]any
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if len(record) != 5 || record["processed_bytes"] != float64(len("native-private-canary\n")) || record["dropped_bytes"] != float64(0) || strings.Contains(output.String(), "canary") {
		t.Fatalf("unexpected summary: %s", output.String())
	}
}
