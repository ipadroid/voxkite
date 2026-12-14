package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/providers/mock"
)

func TestTranscribeSegmentationOverride(t *testing.T) {
	dir := t.TempDir()
	wav := writeWAV(t, dir)
	const (
		noNative = "UNSUPPORTED: pipeline: the detection provider does not segment natively"
		noFrames = "UNSUPPORTED: pipeline: the detection provider does not report per-frame decisions"
	)
	for _, tc := range []struct {
		name, yaml, flag string
		nativeOnly       bool
		wantCode         int
		wantError        string
	}{
		{name: "default"},
		{name: "omitted preserves YAML custom", yaml: "custom"},
		{name: "omitted preserves YAML native", yaml: "native", wantCode: exitUnsupported, wantError: noNative},
		{name: "auto", flag: "--segmentation=auto"},
		{name: "native rejects frame VAD", flag: "--segmentation=native", wantCode: exitUnsupported, wantError: noNative},
		{name: "native overrides YAML custom", yaml: "custom", flag: "--segmentation=native", wantCode: exitUnsupported, wantError: noNative},
		{name: "custom overrides YAML native", yaml: "native", flag: "--segmentation=custom"},
		{name: "auto overrides YAML native", yaml: "native", flag: "--segmentation=auto"},
		{name: "unknown", yaml: "native", flag: "--segmentation=bogus", wantCode: exitUsage, wantError: `INVALID_ARGUMENT: unknown segmentation "bogus"`},
		{name: "explicit empty", yaml: "custom", flag: "--segmentation=", wantCode: exitUsage, wantError: `INVALID_ARGUMENT: unknown segmentation ""`},
		{name: "native VAD keeps YAML custom when omitted", yaml: "custom", nativeOnly: true, wantCode: exitUnsupported, wantError: noFrames},
		{name: "native VAD honors YAML native", yaml: "native", nativeOnly: true},
		{name: "native VAD uses native when it overrides YAML custom", yaml: "custom", flag: "--segmentation=native", nativeOnly: true},
		{name: "native VAD falls back to native with auto over YAML custom", yaml: "custom", flag: "--segmentation=auto", nativeOnly: true},
		{name: "native VAD rejects custom over YAML native", yaml: "native", flag: "--segmentation=custom", nativeOnly: true, wantCode: exitUnsupported, wantError: noFrames},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{wav, "--format=json"}, mockArgs(t, dir)...)
			if tc.yaml != "" {
				configPath := filepath.Join(t.TempDir(), "config.yaml")
				if err := os.WriteFile(configPath, []byte("vad:\n  segmentation: "+tc.yaml+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--config", configPath)
			}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			command := runTranscribe
			if tc.nativeOnly {
				command = func(args []string, stdout, stderr io.Writer) int {
					return runTranscribeWithEnvironment(args, stdout, stderr, func(opts environmentOptions) (*environment, error) {
						env, err := newEnvironment(opts)
						if err == nil {
							env.vadProvider = mock.NewVADProvider(mock.VADOptions{Mode: mock.VADNative})
						}
						return env, err
					})
				}
			}
			var stdout, stderr bytes.Buffer
			if code := command(args, &stdout, &stderr); code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d (stderr=%q)", code, tc.wantCode, stderr.String())
			}
			if tc.wantError != "" {
				if !strings.Contains(stderr.String(), tc.wantError) || stdout.Len() != 0 {
					t.Fatalf("want error %q without transcript (stdout=%q, stderr=%q)", tc.wantError, stdout.String(), stderr.String())
				}
				return
			}
			var output transcribeOutput
			if err := json.Unmarshal(stdout.Bytes(), &output); err != nil {
				t.Fatalf("decode output: %v (stdout=%q)", err, stdout.String())
			}
			if !output.Synthetic || output.Transcript.RawText == "" || len(output.Transcript.Segments) == 0 {
				t.Fatalf("want a synthetic transcript with speech, got %+v", output)
			}
		})
	}
}
