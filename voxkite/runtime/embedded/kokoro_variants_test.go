package embedded

import (
	"github.com/ipadroid/voxkite/internal/model"
	"testing"
)

func TestKokoroVariantManifest(t *testing.T) {
	e := model.Entry{ID: "custom-kokoro", Provider: "sherpa-onnx", Task: "tts", Capabilities: []string{"kokoro:v1_1", "voices:103", "sample_rate:24000"}, Files: []model.FileEntry{{RelativePath: "voice.fp16.onnx"}}}
	if got := kokoroWeights(e); got != "voice.fp16.onnx" {
		t.Fatal(got)
	}
	e.Files = append(e.Files, model.FileEntry{RelativePath: "other.onnx"})
	if kokoroWeights(e) != "" {
		t.Fatal("ambiguous weights")
	}
	e.Files = e.Files[:1]
	e.Capabilities = e.Capabilities[1:]
	if kokoroWeights(e) != "" {
		t.Fatal("missing layout declaration")
	}
}
