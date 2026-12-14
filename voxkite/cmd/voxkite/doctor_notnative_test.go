//go:build !native

package main

// This file holds the assertions of the doctor that only hold in a build
// without the native runtime. The tests are split by build tag, because a
// single file cannot carry both tags (ADR 0001-M).

import (
	"bytes"
	"path/filepath"
	"testing"
)

// TestTheDoctorReportsThatTheBuildHasNoNativeRuntime checks that the doctor
// says that the build has no native runtime.
//
// The stub of the sherpa provider refuses every load with UNSUPPORTED, and
// the doctor reports that error instead of the capability table (ADR 0001-M).
func TestTheDoctorReportsThatTheBuildHasNoNativeRuntime(t *testing.T) {
	dir := t.TempDir()
	args := []string{"doctor", "--model-cache", filepath.Join(dir, "cache"),
		"--catalog", filepath.Join(catalogRelativePath), "--format", "json"}
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	if code != exitUnsupported {
		t.Fatalf("exit code = %d, want %d (stdout=%q)", code, exitUnsupported, stdout.String())
	}
	report := decodeDoctorReport(t, stdout.Bytes())
	for _, m := range report.Models {
		if m.Code != "UNSUPPORTED" {
			t.Errorf("the code of the model %q is %q, want UNSUPPORTED", m.ID, m.Code)
		}
	}
}
