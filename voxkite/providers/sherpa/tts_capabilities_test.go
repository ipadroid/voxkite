package sherpa

import (
	"crypto/sha256"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestKokoroCapabilities(t *testing.T) {
	c := kokoroCapabilities()
	if c.ID != "kokoro-int8-multi-lang-v1_1" || c.Task != "tts" || c.Streaming != speech.StreamingOffline || c.Timestamps != speech.TimestampsNone || c.ITN || c.ContextPrompt || c.Translation || !reflect.DeepEqual(c.Languages, []string{"en", "zh"}) || !reflect.DeepEqual(c.SampleRates, []int{24000}) || !reflect.DeepEqual(c.Devices, []string{"cpu"}) {
		t.Fatalf("unexpected capabilities: %+v", c)
	}
	if len(c.Voices) != 103 {
		t.Fatalf("voices: %d", len(c.Voices))
	}
	names := make([]string, 0, len(c.Voices))
	seen := map[string]bool{}
	counts := map[string]int{}
	for i, v := range c.Voices {
		if seen[v.ID] {
			t.Fatalf("duplicate voice %q at %d", v.ID, i)
		}
		seen[v.ID] = true
		names = append(names, v.ID)
		var language string
		switch {
		case strings.HasPrefix(v.ID, "af_"):
			language = "en-us"
		case strings.HasPrefix(v.ID, "bf_"):
			language = "en-gb"
		case strings.HasPrefix(v.ID, "zf_"), strings.HasPrefix(v.ID, "zm_"):
			language = "zh"
		default:
			t.Fatalf("unknown voice %q", v.ID)
		}
		if v.Language != language || v.SampleRate != 24000 {
			t.Fatalf("voice %d: %+v", i, v)
		}
		counts[v.Language]++
	}
	// SHA-256 of newline-joined names in upstream-lock.md §10.4's ID order.
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(names, "\n")))); got != "108ae47594871ba2fe5b9288f41cec4dabe9c5dbadf3a9ee15e7947061028e3d" {
		t.Fatalf("voice order hash: %s", got)
	}
	if !reflect.DeepEqual(counts, map[string]int{"en-us": 2, "en-gb": 1, "zh": 100}) {
		t.Fatalf("language counts: %v", counts)
	}
	original := kokoroCapabilities()
	c.Languages[0] = "changed"
	c.SampleRates[0] = 1
	c.Devices[0] = "changed"
	c.Voices[0] = speech.Voice{}
	if got := kokoroCapabilities(); !reflect.DeepEqual(got, original) {
		t.Fatalf("mutated later capabilities: %+v", got)
	}
}
