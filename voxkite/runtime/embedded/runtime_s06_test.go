package embedded

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type s06Rewriter struct {
	calls, closes int
	fail          bool
}

func (r *s06Rewriter) Rewrite(_ context.Context, req rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	r.calls++
	if r.fail {
		return rewrite.RewriteResult{}, errors.New("failed")
	}
	return rewrite.RewriteResult{Text: req.Text}, nil
}
func (r *s06Rewriter) Close() error { r.closes++; return nil }

func TestS06RewriterTranscriptionAndBorrowing(t *testing.T) {
	rw := &s06Rewriter{}
	rt := newTestRuntime(t, func(o *Options) { o.Rewriter = rw })
	wav := speechWAV(t, 16000)
	for _, tc := range []struct {
		mode    speech.Mode
		purpose speech.Purpose
		calls   int
		fail    bool
	}{
		{speech.ModeSmart, speech.PurposeGeneral, 1, false},
		{speech.ModeRaw, speech.PurposeGeneral, 1, false},
		{speech.ModeRaw, speech.PurposeAssessment, 1, false},
		{speech.ModeSmart, speech.PurposeGeneral, 2, true},
	} {
		rw.fail = tc.fail
		tr, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{Model: mockASRModelID, Audio: bytes.NewReader(wav), Mode: tc.mode, Purpose: tc.purpose})
		if err != nil {
			t.Fatal(err)
		}
		if rw.calls != tc.calls {
			t.Fatalf("mode %s calls %d want %d", tc.mode, rw.calls, tc.calls)
		}
		if tc.mode == speech.ModeRaw && (tr.SelectedText != tr.RawText || tr.RewrittenText != "") {
			t.Fatalf("raw changed: %+v", tr)
		}
		if tc.fail && (tr.SelectedText != tr.RawText || !strings.Contains(strings.Join(tr.Warnings, " "), "rewriter failed")) {
			t.Fatalf("fallback: %+v", tr)
		}
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if rw.closes != 0 {
		t.Fatalf("borrowed rewriter closed %d times", rw.closes)
	}
}
