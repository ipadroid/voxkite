package model

import (
	"reflect"
	"testing"
)

func TestParakeetCandidateCatalog(t *testing.T) {
	c := loadShippedCatalog(t)
	e, ok := c.Find("parakeet-tdt-0.6b-v3-int8", "asr-models-719769366")
	if !ok {
		t.Fatal("Parakeet candidate missing")
	}
	if e.Task != "asr" || e.Verification != VerificationUnverified || e.Redistribution != PermissionUnknown || e.CommercialUse != PermissionUnknown || e.SourceCommit != "" || !reflect.DeepEqual(e.Capabilities, []string{"offline"}) {
		t.Fatalf("unexpected candidate metadata: %+v", e)
	}
	wantFiles := []FileEntry{
		{"encoder.int8.onnx", 652282294, "1afbe69c1ffdabee94755f42e4daf1d93549131a3da11356bda84fcef0f2c479"},
		{"decoder.int8.onnx", 11845274, "0222a86147299d4dee90edf95b6d13827edb42ad8b7c9cf0b2582f030937c0b5"},
		{"joiner.int8.onnx", 6355277, "cbd02f3696e9944970111fb439d9c3fd365a80374565f13f2b9c7007d253fc98"},
		{"tokens.txt", 93939, "d58544679ea4bc6ac563d1f545eb7d474bd6cfa467f0a6e2c1dc1c7d37e3c35d"},
		{"README.md", 4905, "701a3375e3fe77308d280c673d34146162d2f1602b44f97d99086e3f537a1119"},
	}
	if !reflect.DeepEqual(e.Files, wantFiles) {
		t.Fatalf("unexpected file manifest: %+v", e.Files)
	}
	for _, p := range []Policy{{}, {AllowUnverified: true}} {
		if (e.CheckDownload(p) == nil) != p.AllowUnverified || e.CheckDistribute(p) == nil {
			t.Fatalf("unexpected download or distribution policy under %+v", p)
		}
	}
	if e.Archive == nil {
		t.Fatal("archive missing")
	}
	a := e.Archive
	if a.URL != "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-nemo-parakeet-tdt-0.6b-v3-int8.tar.bz2" || a.Size != 487211443 || a.SHA256 != "1495e91b59d7fc53ddca91f3431758ec99f8fa253fdb0e1e851be0f72b14b0f9" || a.StripPrefix != "sherpa-onnx-nemo-parakeet-tdt-0.6b-v3-int8" || !reflect.DeepEqual(a.ExcludePaths, []string{"test_wavs/en.wav", "test_wavs/fr.wav", "test_wavs/es.wav", "test_wavs/de.wav"}) {
		t.Fatalf("unexpected archive: %+v", a)
	}
}
