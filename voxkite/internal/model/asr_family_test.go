package model

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestCatalogZipformerFamily(t *testing.T) {
	c, e := Load(filepath.Join("..", "..", "models", "catalog.json"))
	if e != nil {
		t.Fatal(e)
	}
	seen := 0
	for _, entry := range c.Entries {
		if entry.ID != "x-asr-zipformer-zh-en-punct-int8" && entry.ID != "x-asr-160ms-streaming-zipformer-zh-en-punct-int8" && entry.ID != "x-asr-480ms-streaming-zipformer-zh-en-punct-int8" {
			continue
		}
		seen++
		raw, e := json.Marshal(entry)
		if e != nil {
			t.Fatal(e)
		}
		if !bytes.Contains(raw, []byte(`"asr_family":"zipformer2-transducer"`)) {
			t.Errorf("family metadata missing from %s", entry.ID)
		}
		if entry.Verification != VerificationUnverified || entry.CheckDownload(Policy{}) == nil {
			t.Error("availability must not promote the trust gate")
		}
		for _, bad := range []string{"missing", "ambiguous", "contradictory", "unknown-family", "foreign", "wrong-task"} {
			var x map[string]any
			if err := json.Unmarshal(raw, &x); err != nil {
				t.Fatal(err)
			}
			files := x["files"].([]any)
			switch bad {
			case "missing":
				x["files"] = files[1:]
			case "ambiguous":
				x["files"] = append(files, map[string]any{"relative_path": "encoder-extra.onnx"})
			case "contradictory":
				x["capabilities"] = []string{"offline", "true_streaming"}
			case "unknown-family":
				x["asr_family"] = "not-built-in"
			case "foreign":
				x["provider"] = "other"
			case "wrong-task":
				x["task"] = "tts"
			}
			data, err := json.Marshal(map[string]any{"schema_version": 1, "entries": []any{x}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = Parse(bytes.NewReader(data)); err == nil {
				t.Errorf("%s %s accepted", entry.ID, bad)
			}
		}
	}
	if seen != 3 {
		t.Fatalf("expected three entries, got %d", seen)
	}
}
