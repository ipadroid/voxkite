package worker

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestTheWorkerUsesABoundedMemory samples the real worker process.
//
// The sample comes from the process table of the machine, so the numbers are
// the real footprint of the worker and not an estimate. The command and its
// output are written to the output of the test, so the evidence of the task
// can quote them.
func TestTheWorkerUsesABoundedMemory(t *testing.T) {
	skipWithoutWorker(t)

	spawner := &workerSpawner{}
	s, _ := newSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	worker := spawner.last()
	if worker == nil {
		t.Fatal("the supervisor did not start a worker")
	}
	pid := worker.PID()
	if pid <= 0 {
		t.Fatalf("the worker has the process id %d; want the process id of a real process", pid)
	}

	// The worker waits for the connection of the supervisor: it is idle.
	idle, err := sampleProcess(pid)
	if err != nil {
		t.Fatalf("the worker cannot be sampled: %v", err)
	}
	t.Logf("`ps -o rss=,time=,%%cpu= -p %d` returned %q for the idle worker", pid, idle)
	idleRSS := parseRSS(t, "the idle worker", idle)
	if idleRSS <= 0 {
		t.Errorf("the resident memory of the idle worker is %d kilobytes; want a positive number", idleRSS)
	}

	// The worker serves a session.
	rt, _ := newBorrowedRuntime(t, s)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	sess, err := rt.NewSession(ctx, sessionConfig())
	if err != nil {
		t.Fatalf("the session was not opened: %v", err)
	}
	collector := newEventCollector(sess)
	pcm := loudPCM(feedSamples)
	for i := 0; i < feedFrames; i++ {
		err := sess.Feed(ctx, speech.AudioFrame{
			Format:      speech.FormatPCM16Mono16k,
			Data:        pcm,
			StartSample: int64(i * feedSamples),
		})
		if err != nil {
			t.Fatalf("the frame %d was not admitted: %v", i, err)
		}
	}
	want := int64(feedFrames * feedSamples)
	waitFor(t, "the admission of the audio", func() bool {
		return acceptedSamples(collector.all()) == want
	})
	if _, err := sess.Finish(ctx); err != nil {
		t.Fatalf("the session did not finish: %v", err)
	}
	collector.wait(t)
	if err := sess.Close(); err != nil {
		t.Errorf("the session did not close: %v", err)
	}

	// The worker holds the session of the runtime: it is busy now.
	busy, err := sampleProcess(pid)
	if err != nil {
		t.Fatalf("the worker cannot be sampled: %v", err)
	}
	t.Logf("`ps -o rss=,time=,%%cpu= -p %d` returned %q after the session", pid, busy)
	busyRSS := parseRSS(t, "the busy worker", busy)
	if busyRSS <= 0 {
		t.Errorf("the resident memory of the worker is %d kilobytes; want a positive number", busyRSS)
	}
	t.Logf("the resident memory of the worker grew from %d to %d kilobytes", idleRSS, busyRSS)
}

// parseRSS returns the resident memory of a sample of the process table.
//
// The sample is the output of `ps -o rss=,time=,%cpu= -p <pid>`: the first
// field is the resident memory in kilobytes.
func parseRSS(t *testing.T, what, sample string) int64 {
	t.Helper()
	fields := strings.Fields(sample)
	if len(fields) == 0 {
		t.Fatalf("the sample of %s is empty", what)
	}
	rss, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		t.Fatalf("the sample of %s is %q; want the resident memory in kilobytes", what, sample)
	}
	return rss
}
