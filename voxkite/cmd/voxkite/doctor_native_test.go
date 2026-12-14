//go:build native

package main

// This file holds the assertions of the doctor that only hold in a build with
// the native runtime. The tests are split by build tag, because a single file
// cannot carry both tags (ADR 0001-M).

import (
	"bytes"
	"path/filepath"
	"testing"
)

// TestTheDoctorReportsThatTheModelIsNotInstalled checks that the doctor says
// that the model of the catalog is not installed.
//
// The native runtime is present in this build, so the provider of the sherpa
// runtime fails on the missing model instead of on the missing runtime. The
// doctor reports that error instead of the capability table (ADR 0001-M).
//
// The models are not installed in the cache of the test, so the test never
// touches a model of the machine.
func TestTheDoctorReportsThatTheModelIsNotInstalled(t *testing.T) {
	dir := t.TempDir()
	args := []string{"doctor", "--model-cache", filepath.Join(dir, "cache"),
		"--catalog", filepath.Join(catalogRelativePath), "--format", "json"}
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	if code != exitFailure {
		t.Fatalf("exit code = %d, want %d (stdout=%q)", code, exitFailure, stdout.String())
	}
	report := decodeDoctorReport(t, stdout.Bytes())
	for _, m := range report.Models {
		if m.Code != "MODEL_NOT_FOUND" {
			t.Errorf("the code of the model %q is %q, want MODEL_NOT_FOUND", m.ID, m.Code)
		}
	}
}
