package model

import (
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestE02BEmbeddingTaskAndLegacyCatalog(t *testing.T) {
	for _, task := range []string{"asr", "tts", "llm", "vad", "embedding"} {
		input := `{"schema_version":1,"entries":[{"id":"example","version":"v1","task":"` + task + `","capabilities":["encode"]}]}`
		c, err := Parse(strings.NewReader(input))
		if err != nil {
			t.Errorf("task %s: %v", task, err)
			continue
		}
		if len(c.Entries[0].Capabilities) != 1 || c.Entries[0].Capabilities[0] != "encode" {
			t.Errorf("task %s: capabilities changed", task)
		}
	}
}

func TestE02ShippedArtifacts(t *testing.T) {
	cases := []struct {
		id, task, revision, filename, hash, source string
		size                                       int64
	}{
		{"qwen3.5-0.8b-q4-k-m", "llm", "6ab461498e2023f6e3c1baea90a8f0fe38ab64d0", "Qwen3.5-0.8B-Q4_K_M.gguf", "bd258782e35f7f458f8aced1adc053e6e92e89bc735ba3be89d38a06121dc517", "https://huggingface.co/unsloth/Qwen3.5-0.8B-GGUF", 532517120},
		{"qwen3-embedding-0.6b-q8_0", "embedding", "370f27d7550e0def9b39c1f16d3fbaa13aa67728", "Qwen3-Embedding-0.6B-Q8_0.gguf", "06507c7b42688469c4e7298b0a1e16deff06caf291cf0a5b278c308249c3e439", "https://huggingface.co/Qwen/Qwen3-Embedding-0.6B-GGUF", 639150592},
		{"qwen3-embedding-0.6b-q4_k_m", "embedding", "4e668f777b6ac56e0a0eaeae971b29c562dd762a", "Qwen3-Embedding-0.6B-Q4_K_M.gguf", "17c3e3f2eaabc6e321702b4a13680d042e72afc5d602f359f27a670c3e54718c", "https://huggingface.co/smarttasks/Qwen3-Embedding-0.6B-GGUF", 396474560},
		{"embeddinggemma-300m-q8_0", "embedding", "0f741b5a6585bd53aeb15cd1372c56f2a0f65e12", "embeddinggemma-300M-Q8_0.gguf", "b5ce9d77a3fc4b3b39ccb5643c36777911cc4eb46a66962eadfa3f5f60490d63", "https://huggingface.co/ggml-org/embeddinggemma-300M-GGUF", 333590944},
	}
	c := loadShippedCatalog(t)
	for _, want := range cases {
		t.Run(want.id, func(t *testing.T) {
			e, ok := c.Find(want.id, want.revision)
			if !ok {
				t.Fatal("missing fixed entry")
			}
			if e.Task != want.task || e.SourceCommit != want.revision || e.SourceURL != want.source || e.Format != "gguf" {
				t.Errorf("identity mismatch: %+v", e)
			}
			if len(e.Files) != 1 || e.Files[0] != (FileEntry{RelativePath: want.filename, Size: want.size, SHA256: want.hash}) {
				t.Errorf("file manifest mismatch: %+v", e.Files)
			}
			if e.Archive == nil || e.Archive.URL != want.source+"/resolve/"+want.revision+"/"+want.filename || e.Archive.Size != want.size || e.Archive.SHA256 != want.hash {
				t.Errorf("archive mismatch: %+v", e.Archive)
			}
			if e.Verification != VerificationUnverified || e.Redistribution != PermissionUnknown || e.CommercialUse != PermissionUnknown || e.BlockedReason != "" || e.Evidence != "evidence/E02.md" {
				t.Errorf("admission mismatch: %+v", e)
			}
			for _, p := range []Policy{{}, {AllowUnverified: true}} {
				if err := e.CheckDownload(p); (err == nil) != p.AllowUnverified {
					t.Errorf("download policy %+v: %v", p, err)
				}
				if err := e.CheckDistribute(p); speech.CodeOf(err) != speech.CodeForbidden {
					t.Errorf("distribution policy %+v: %v", p, err)
				}
			}
		})
	}
}
