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
		{"encoder.int8.onnx", 42455691, "d3b34b1c10a55f1346d8d7d9ab20e162ecda65dc128c3eb46cc80580d5e126ec"},
		{"decoder.int8.onnx", 11845274, "0222a86147299d4dee90edf95b6d13827edb42ad8b7c9cf0b2582f030937c0b5"},
		{"joiner.int8.onnx", 6355277, "cbd02f3696e9944970111fb439d9c3fd365a80374565f13f2b9c7007d253fc98"},
		{"tokens.txt", 93939, "d58544679ea4bc6ac563d1f545eb7d474bd6cfa467f0a6e2c1dc1c7d37e3c35d"},
		{"README.md", 7693, "e17f8ee93f912ce4c55258d89d2d224d2a4a1c725b0317b857aedbb5b0efa1a8"},
		{"encoder.int8.weights", 610897920, "20ae5418d9d0a91e0ebe711d1c308dc01b63995aa7e46da42ab2b4e53106e98f"},
		{"bpe.vocab", 117408, "41d5e71b3591642eff088151efd7acd4e750124cc0054c8ba9fa3245187a4804"},
		{"ort.config", 43, "50e7833bd35c72db4196a611dfa432ad0446a7c2fa06dbaa93b6d4ae2c864b14"},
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
	if a.URL != "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-nemo-parakeet-tdt-0.6b-v3-int8.tar.bz2" || a.Size != 488140948 || a.SHA256 != "45894326b0394a80b928be7f80dad937e94275acd0ebbd8de356c95f4d539f9d" || a.StripPrefix != "sherpa-onnx-nemo-parakeet-tdt-0.6b-v3-int8" || !reflect.DeepEqual(a.ExcludePaths, []string{"test_wavs/en.wav", "test_wavs/fr.wav", "test_wavs/es.wav", "test_wavs/de.wav"}) {
		t.Fatalf("unexpected archive: %+v", a)
	}
}
