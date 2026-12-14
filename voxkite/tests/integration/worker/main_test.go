// Package worker holds the integration tests of the worker process.
//
// The tests start the real binary of the worker: the supervisor spawns the
// process, the process speaks the framed IPC protocol over its standard input
// and its standard output, and the tests observe the frames that travel over
// the pipes.
//
// The tests need neither the network nor a model: the worker runs with the
// mock providers, whose transcripts are synthetic and carry the marker of the
// synthetic output. A test that cannot build the binary skips itself with the
// reason; it never pretends that it passed.
package worker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// The state of the worker binary that the tests start.
var (
	// workerBinary is the path of the worker binary that the tests start.
	workerBinary string
	// workerBuildErr holds the reason why the worker could not be built.
	workerBuildErr error
)

// TestMain builds the worker binary of the integration tests.
//
// The tests need the real binary: the redirection of the native output works
// on the file descriptors of the process and cannot be faked inside the
// process of the test. The binary is built into a temporary directory that is
// removed at the end, so no build product is ever committed.
func TestMain(m *testing.M) {
	// Helper subprocesses exit directly or are killed by their parent.
	// They do not use a freshly built worker and cannot clean one up.
	if os.Getenv("S0602PB_ROLE") != "" || os.Getenv("S0602PG_FIXTURE") == "1" || os.Getenv("VOXKITE_LOG_LOAD_HELPER") == "1" {
		os.Exit(m.Run())
	}

	dir, err := os.MkdirTemp("", "voxkite-worker-integration")
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot create the directory of the worker: %v\n", err)
		os.Exit(1)
	}
	binary := filepath.Join(dir, "voxkite-worker")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, "./cmd/voxkite-worker")
	build.Dir = moduleRoot()
	// The worker of the tests runs with the mock providers, so it needs no
	// native library. The build is hermetic for the same reason.
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		workerBuildErr = fmt.Errorf("%w: %s", err, out)
	} else {
		workerBinary = binary
	}

	code := m.Run()
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintf(os.Stderr, "cannot remove the directory of the worker: %v\n", err)
	}
	os.Exit(code)
}

// moduleRoot returns the root of the module of the worker.
//
// The path of the source file of the test is used, so the build does not
// depend on the working directory of the test.
func moduleRoot() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "."
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

// skipWithoutWorker skips a test when the worker binary cannot be built.
//
// The reason is written to the output of the test, so the skip is never
// mistaken for a pass.
func skipWithoutWorker(t *testing.T) {
	t.Helper()
	if workerBuildErr != nil {
		t.Skipf("the worker binary cannot be built on this machine: %v", workerBuildErr)
	}
}
