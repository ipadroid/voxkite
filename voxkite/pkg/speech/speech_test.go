package speech

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestCodeRetryable(t *testing.T) {
	retryable := map[Code]bool{
		CodeInvalidArgument:   false,
		CodeUnsupported:       false,
		CodeModelNotFound:     false,
		CodeModelNotReady:     false,
		CodeResourceExhausted: true,
		CodeBackpressure:      true,
		CodeDeadlineExceeded:  true,
		CodeCanceled:          false,
		CodeWorkerLost:        true,
		CodeInternal:          false,
		CodeUnauthenticated:   false,
		CodeForbidden:         false,
		CodeSlowConsumer:      true,
		CodeUnavailable:       true,
		CodeAssessmentPolicy:  false,
	}
	if len(AllCodes) != len(retryable) {
		t.Fatalf("AllCodes has %d entries, table has %d", len(AllCodes), len(retryable))
	}
	for _, c := range AllCodes {
		want, ok := retryable[c]
		if !ok {
			t.Errorf("code %s missing from table", c)
			continue
		}
		if got := c.Retryable(); got != want {
			t.Errorf("%s.Retryable() = %v, want %v", c, got, want)
		}
		if !c.Valid() {
			t.Errorf("%s.Valid() = false", c)
		}
	}
	if Code("NOPE").Valid() {
		t.Error("undefined code reported valid")
	}
}

func TestErrorIsAndAs(t *testing.T) {
	err := NewError(CodeUnsupported, "no streaming for %s", "sensevoice")
	if !errors.Is(err, ErrUnsupported) {
		t.Error("errors.Is(err, ErrUnsupported) = false")
	}
	if errors.Is(err, ErrBackpressure) {
		t.Error("errors.Is matched a different code")
	}
	wrapped := fmt.Errorf("load: %w", err)
	if !errors.Is(wrapped, ErrUnsupported) {
		t.Error("wrapped error does not match sentinel")
	}
	if CodeOf(wrapped) != CodeUnsupported {
		t.Errorf("CodeOf(wrapped) = %q", CodeOf(wrapped))
	}
	if !Retryable(NewError(CodeBackpressure, "full")) {
		t.Error("BACKPRESSURE should be retryable")
	}
	if Retryable(errors.New("x")) {
		t.Error("unknown error should not be retryable")
	}
}

func TestErrorCauseAndRequestID(t *testing.T) {
	cause := errors.New("boom")
	err := WrapError(CodeInternal, cause, "decode failed")
	if !errors.Is(err, cause) {
		t.Error("cause not unwrapped")
	}
	withID := WithRequestID(err, "req-1")
	var e *Error
	if !errors.As(withID, &e) {
		t.Fatal("WithRequestID did not produce an *Error")
	}
	if e.RequestID != "req-1" || e.Code != CodeInternal || !errors.Is(e, cause) {
		t.Errorf("unexpected error: %+v", e)
	}
	if WithRequestID(nil, "req-1") != nil {
		t.Error("WithRequestID(nil) must be nil")
	}
	plain := WithRequestID(errors.New("plain"), "req-2")
	if CodeOf(plain) != CodeInternal {
		t.Errorf("CodeOf(plain) = %q, want INTERNAL", CodeOf(plain))
	}
}

func TestCodeOfContextErrors(t *testing.T) {
	if got := CodeOf(nil); got != "" {
		t.Errorf("CodeOf(nil) = %q, want empty", got)
	}
	if got := CodeOf(context.Canceled); got != CodeCanceled {
		t.Errorf("CodeOf(context.Canceled) = %q", got)
	}
	if got := CodeOf(fmt.Errorf("wait: %w", context.DeadlineExceeded)); got != CodeDeadlineExceeded {
		t.Errorf("CodeOf(deadline) = %q", got)
	}
	if got := CodeOf(errors.New("x")); got != CodeInternal {
		t.Errorf("CodeOf(unknown) = %q", got)
	}
}

func TestValidatePurposeMode(t *testing.T) {
	cases := []struct {
		purpose Purpose
		mode    Mode
		code    Code // "" means no error
	}{
		{PurposeGeneral, ModeRaw, ""},
		{PurposeGeneral, ModeRewrite, ""},
		{"", "", ""},
		{PurposeAssessment, ModeRaw, ""},
		{PurposeAssessment, "", ""},
		{PurposeAssessment, ModeFast, CodeAssessmentPolicy},
		{PurposeAssessment, ModeSmart, CodeAssessmentPolicy},
		{PurposeAssessment, ModeRewrite, CodeAssessmentPolicy},
		{"grading", ModeRaw, CodeInvalidArgument},
		{PurposeGeneral, "turbo", CodeInvalidArgument},
	}
	for _, tc := range cases {
		err := ValidatePurposeMode(tc.purpose, tc.mode)
		if got := CodeOf(err); got != tc.code {
			t.Errorf("ValidatePurposeMode(%q,%q) code = %q, want %q (err=%v)", tc.purpose, tc.mode, got, tc.code, err)
		}
		if tc.code == CodeAssessmentPolicy && Retryable(err) {
			t.Error("assessment policy error must not be retryable")
		}
	}
}

func TestAudioFormat(t *testing.T) {
	if err := FormatPCM16Mono16k.Validate(); err != nil {
		t.Fatalf("canonical format invalid: %v", err)
	}
	if got := FormatPCM16Mono16k.BytesPerSecond(); got != 32000 {
		t.Errorf("BytesPerSecond = %d, want 32000", got)
	}
	stereo := AudioFormat{Encoding: EncodingPCM16, SampleRate: 48000, Channels: 2}
	if got := stereo.BytesPerSecond(); got != 192000 {
		t.Errorf("stereo BytesPerSecond = %d, want 192000", got)
	}
	bad := []AudioFormat{
		{Encoding: "mp3", SampleRate: 16000, Channels: 1},
		{Encoding: EncodingPCM16, SampleRate: 4000, Channels: 1},
		{Encoding: EncodingPCM16, SampleRate: 16000, Channels: 0},
		{Encoding: EncodingPCM16, SampleRate: 16000, Channels: 3},
	}
	for _, f := range bad {
		if CodeOf(f.Validate()) != CodeInvalidArgument {
			t.Errorf("format %+v should be invalid", f)
		}
	}
}

func TestEnumsAndStates(t *testing.T) {
	for _, s := range AllStreamings {
		if !s.Valid() {
			t.Errorf("streaming %q invalid", s)
		}
	}
	for _, s := range AllSegmentations {
		if !s.Valid() {
			t.Errorf("segmentation %q invalid", s)
		}
	}
	for _, m := range AllModes {
		if !m.Valid() {
			t.Errorf("mode %q invalid", m)
		}
	}
	for _, p := range AllPurposes {
		if !p.Valid() {
			t.Errorf("purpose %q invalid", p)
		}
	}
	terminal := map[SessionState]bool{
		StateNew: false, StateActive: false, StateDraining: false,
		StateCompleted: true, StateCanceled: true, StateFailed: true,
	}
	for s, want := range terminal {
		if got := s.Terminal(); got != want {
			t.Errorf("%s.Terminal() = %v, want %v", s, got, want)
		}
	}
}

func TestAudioBufferDuration(t *testing.T) {
	b := AudioBuffer{Format: AudioFormat{Encoding: EncodingFloat32, SampleRate: 16000, Channels: 1}, Samples: make([]float32, 8000)}
	if got := b.Duration().Seconds(); got != 0.5 {
		t.Errorf("Duration = %v, want 0.5s", got)
	}
}
