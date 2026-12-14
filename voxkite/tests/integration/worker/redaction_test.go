package worker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	wk "github.com/ipadroid/voxkite/runtime/worker"
)

// The secret of the redaction tests. The worker must never write it into a
// log line.
const testSecret = "voxkite-g16-1-secret-token"

// TestTheLogOfTheWorkerHoldsNoTranscriptAndNoPathOfTheHost checks the
// privacy of the log of a real worker.
//
// The worker runs a session whose transcript is synthetic but not empty, and
// its log must hold neither the transcript nor a path of the host that
// carries the name of the user nor the secret of the process.
func TestTheLogOfTheWorkerHoldsNoTranscriptAndNoPathOfTheHost(t *testing.T) {
	skipWithoutWorker(t)

	spawner := &workerSpawner{}
	s, _ := newSupervisor(t, spawner, func(opts *wk.Options) {
		opts.Spec.Env = append(os.Environ(), "VOXKITE_TEST_SECRET="+testSecret)
	})
	startSupervisor(t, s)

	transcript := runSession(t, s)

	workerLog := spawner.last().stderrLog()
	if workerLog == "" {
		t.Fatal("the worker wrote no log; the privacy check would be vacuous")
	}
	t.Logf("the log of the worker is %q", workerLog)
	t.Logf("the transcript of the session is %q", transcript)

	assertNoPrivateText(t, "the log of the worker", workerLog, transcript)
}

// TestTheLogOfTheSupervisorHoldsNoPathAndNoSecret checks the privacy of the
// log of the supervisor.
//
// The supervisor starts the worker with the process of the operating system,
// so it holds the log of the worker and reports it when the worker leaves.
// The log of the supervisor must hold neither a path of the host that carries
// the name of the user nor the secret of the process.
func TestTheLogOfTheSupervisorHoldsNoPathAndNoSecret(t *testing.T) {
	skipWithoutWorker(t)

	s, logs := newSupervisor(t, nil, func(opts *wk.Options) {
		opts.Spec.Env = append(os.Environ(), "VOXKITE_TEST_SECRET="+testSecret)
	})
	startSupervisor(t, s)

	// At shutdown the supervisor reports omitted worker lines by count.
	stopSupervisor(t, s)
	waitFor(t, "retirement diagnostic", func() bool { return strings.Contains(logs.String(), "worker: log lines omitted") })

	out := logs.String()
	if !strings.Contains(out, "worker: log lines omitted") || !strings.Contains(out, "unknown_lines=") {
		t.Fatalf("the supervisor did not report omitted worker lines: %q", out)
	}
	if strings.Contains(out, "synthetic") {
		t.Error("the supervisor exposed the worker's synthetic startup log")
	}

	assertNoPrivateText(t, "the log of the supervisor", out, "")
}

// TestTheWorkerRedactsThePathOfTheUser checks that a path of the host that
// carries the name of the user never reaches the log.
//
// The worker is started with a model identifier that holds the home
// directory of the user. The worker refuses the identifier and writes the
// reason into its log, so the log holds the path. The name of the user must
// be replaced before the line reaches the log.
func TestTheWorkerRedactsThePathOfTheUser(t *testing.T) {
	skipWithoutWorker(t)

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skipf("the home directory of the user is unknown: %v", err)
	}
	user := filepath.Base(home)
	if user == "" || user == "." || user == string(filepath.Separator) {
		t.Skipf("the name of the user cannot be read from the home directory %q", home)
	}

	spawner := &workerSpawner{}
	s, logs := newSupervisor(t, spawner, func(opts *wk.Options) {
		// The identifier of a model must be a single name, so the worker
		// refuses it and writes the reason into its log.
		opts.Spec.Args = []string{"--model", filepath.Join(home, "voxkite-g16-1-model")}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err = s.Start(ctx)
	if err == nil {
		t.Fatal("the supervisor started a worker that refuses its model identifier")
	}
	stopSupervisor(t, s)

	workerLog := spawner.last().stderrLog()
	if workerLog == "" {
		t.Fatal("the worker wrote no log; the redaction check would be vacuous")
	}
	t.Logf("the log of the worker is %q", workerLog)
	t.Logf("the log of the supervisor is %q", logs.String())

	if !strings.Contains(workerLog, "$HOME") {
		t.Errorf("the log of the worker = %q; want it to hold the placeholder of the home directory", workerLog)
	}
	if strings.Contains(workerLog, home) {
		t.Errorf("the log of the worker = %q; want it to hold no path of the home directory", workerLog)
	}
	if strings.Contains(workerLog, user) {
		t.Errorf("the log of the worker = %q; want it to hold no name of the user", workerLog)
	}
	if strings.Contains(logs.String(), user) {
		t.Errorf("the log of the supervisor = %q; want it to hold no name of the user", logs.String())
	}
}

// runSession runs one session over the connection of the supervisor and
// returns the transcript of the session.
//
// The session waits for the report of the admitted audio before it is
// finished, so the audio is in the session when the session is flushed.
func runSession(t *testing.T, s *wk.Supervisor) string {
	t.Helper()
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
	transcript, err := sess.Finish(ctx)
	if err != nil {
		t.Fatalf("the session did not finish: %v", err)
	}
	collector.wait(t)
	if err := sess.Close(); err != nil {
		t.Errorf("the session did not close: %v", err)
	}
	if transcript.RawText == "" {
		t.Fatal("the transcript of the session is empty; the privacy check would be vacuous")
	}
	return transcript.RawText
}

// assertNoPrivateText checks that a log line holds neither the transcript of
// the session nor a path of the host nor the secret of the process.
func assertNoPrivateText(t *testing.T, what, text, transcript string) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	user := ""
	if home != "" {
		user = filepath.Base(home)
	}
	if transcript != "" && strings.Contains(text, transcript) {
		t.Errorf("%s holds the transcript %q", what, transcript)
	}
	if home != "" && strings.Contains(text, home) {
		t.Errorf("%s holds the home directory %q", what, home)
	}
	if user != "" && strings.Contains(text, user) {
		t.Errorf("%s holds the name of the user %q", what, user)
	}
	if strings.Contains(text, testSecret) {
		t.Errorf("%s holds the secret of the process", what)
	}
}
