package session

import (
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestTranscriptWordTimestampLimits(t *testing.T) {
	tooMany := make([]speech.Word, speech.MaxTimedWords+1)
	for i := range tooMany {
		tooMany[i] = speech.Word{Word: "a", Start: float64(i) * 0.1, End: float64(i)*0.1 + 0.05}
	}
	if transcriptWithinLimits(speech.Transcript{Words: tooMany}) {
		t.Fatal("transcriptWithinLimits accepted more than MaxTimedWords words")
	}

	hugeWord := strings.Repeat("x", 8<<20)
	if transcriptWithinLimits(speech.Transcript{Words: []speech.Word{{Word: hugeWord, Start: 0, End: 1}}}) {
		t.Fatal("transcriptWithinLimits accepted oversized word payload")
	}

	okWords := []speech.Word{{Word: "hello", Start: 0.1, End: 0.4}}
	if !transcriptWithinLimits(speech.Transcript{RawText: "hello", SelectedText: "hello", Words: okWords}) {
		t.Fatal("transcriptWithinLimits rejected valid transcript with words")
	}
}
