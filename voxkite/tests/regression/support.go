// Package regression holds the real voice regression suite of Voxkite.
//
// The suite runs the real models of the machine against real audio. It never
// stores audio or model bytes in the repository: the fixtures are located
// through the VOXKITE_REGRESSION_FIXTURES environment variable and the
// models are imported read only from the local model cache into a temporary
// store outside the repository.
//
// The suite compiles without the native build tag. A build without native
// support answers the load of a model with speech.ErrUnsupported; the suite
// then skips itself with a clear message. A skipped test does not count as
// a native acceptance (see Voxkite-design/docs/TESTING.md).
package regression

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

// The environment variables that locate the real assets of the suite.
const (
	// fixturesEnv holds the directory that carries the fixture files named
	// by the manifest.
	fixturesEnv = "VOXKITE_REGRESSION_FIXTURES"
	// modelCacheEnv holds the root of the model cache of the machine.
	modelCacheEnv = "VOXKITE_MODEL_CACHE"
)

// The identifiers of the models the suite runs.
const (
	asrModelID = "sensevoice-int8"
	vadModelID = "silero-vad"
)

// catalogPath is the path of the model catalog, relative to the package
// directory of this package.
const catalogPath = "../../models/catalog.json"

// The bounds of the suite.
//
// The bounds are deliberately loose: they detect a broken pipeline, not a
// slow machine. The performance numbers of the machine are collected by the
// benchmark tasks, not here.
const (
	// maxDecodeRTF is the largest real time factor a single decode may
	// reach. The baseline of the machine is about 0.1.
	maxDecodeRTF = 1.0
	// maxFinishDuration is the longest time a session may take between the
	// call of Finish and the terminal event.
	maxFinishDuration = 30 * time.Second
	// maxRealtimeDuration is the longest time a realtime session may take
	// from the creation to the terminal event.
	maxRealtimeDuration = 60 * time.Second
	// modelImportTimeout bounds the import of the models of the machine.
	modelImportTimeout = 10 * time.Minute
	// decodeTimeout bounds one native decode.
	decodeTimeout = 2 * time.Minute
	// closeGrace is the time the suite waits for the resources of a runtime
	// to come back before it gives up on them.
	closeGrace = 5 * time.Second
	// closeRetryDelay is the pause between two attempts to close a runtime.
	closeRetryDelay = 20 * time.Millisecond
	// frameBytes is the size of the audio frames the suite admits: 100
	// milliseconds of 16 kHz mono PCM16.
	frameBytes = 3200
	// eventStreamGrace is the time the suite waits for the event stream of
	// a session to be closed after its terminal event.
	eventStreamGrace = 10 * time.Second
	// backpressureDelay is the pause between two attempts to admit a frame
	// that the pipeline refused while its segments were in flight.
	backpressureDelay = 20 * time.Millisecond
	// acceptedReportInterval is the number of samples between two
	// audio.accepted events. The session coalesces its progress counter
	// over one second of audio, so the last report may lag behind the
	// admission by that many samples.
	acceptedReportInterval = 16000
)

// sharedModels holds the models imported for the whole test binary.
//
// The import copies the models of the machine, so it runs once and the
// result is shared by every test of the binary.
var sharedModels struct {
	once sync.Once
	dir  string
	asr  string
	vad  string
	err  error
}

// fixturesRoot returns the directory that carries the fixture files.
//
// A missing directory skips the suite: the fixtures are not part of the
// repository and a machine without them cannot run the suite.
func fixturesRoot(t *testing.T) string {
	t.Helper()
	root := os.Getenv(fixturesEnv)
	if root == "" {
		t.Skipf("the real audio fixtures are not located: set %s to the directory that carries them", fixturesEnv)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		t.Skipf("the fixture directory %q is not available", root)
	}
	return root
}

// modelCacheDir returns the root of the model cache of the machine.
//
// The cache is only read: the suite never writes into it and never into the
// default store of the machine.
func modelCacheDir() string {
	if dir := os.Getenv(modelCacheEnv); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "voxkite-models")
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Caches", "voxkite", "models")
	}
	if dir := os.Getenv("XDG_CACHE_HOME"); dir != "" {
		return filepath.Join(dir, "voxkite", "models")
	}
	return filepath.Join(home, ".cache", "voxkite", "models")
}

// modelSource returns the directory of a model in the cache of the machine.
//
// The cache holds the models in the layout of the release: the directory of
// the model carries the identifier and the version of the catalog entry.
func modelSource(entry model.Entry) (string, bool) {
	root := modelCacheDir()
	for _, candidate := range []string{
		filepath.Join(root, entry.ID+"-"+entry.Version),
		filepath.Join(root, entry.ID, entry.Version),
		filepath.Join(root, entry.ID),
	} {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate, true
		}
	}
	return "", false
}

// models returns the directories of the imported models.
//
// The models of the cache are imported into a temporary store outside the
// repository, with the same code path as the command "voxkite models
// import". The cache itself is only read.
func models(t *testing.T) (string, string) {
	t.Helper()
	sharedModels.once.Do(func() {
		catalog, err := model.Load(catalogPath)
		if err != nil {
			sharedModels.err = fmt.Errorf("the catalog cannot be read: %w", err)
			return
		}
		dir, err := os.MkdirTemp("", "voxkite-regression-store-")
		if err != nil {
			sharedModels.err = fmt.Errorf("the temporary store cannot be created: %w", err)
			return
		}
		sharedModels.dir = dir
		store, err := model.NewStore(model.StoreOptions{Root: dir})
		if err != nil {
			sharedModels.err = fmt.Errorf("the temporary store cannot be built: %w", err)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), modelImportTimeout)
		defer cancel()
		for _, id := range []string{asrModelID, vadModelID} {
			entry, ok := catalog.Find(id, "")
			if !ok {
				sharedModels.err = fmt.Errorf("the catalog holds no model %q", id)
				return
			}
			source, found := modelSource(entry)
			if !found {
				sharedModels.err = fmt.Errorf("the model %q is not in the model cache of the machine (%q)", id, modelCacheDir())
				return
			}
			if err := store.Import(ctx, entry, source); err != nil {
				sharedModels.err = fmt.Errorf("the model %q cannot be imported: %w", id, err)
				return
			}
			if id == asrModelID {
				sharedModels.asr = store.Dir(entry.ID, entry.Version)
			} else {
				sharedModels.vad = store.Dir(entry.ID, entry.Version)
			}
		}
	})
	if sharedModels.err != nil {
		t.Skipf("the real models of the machine are not available: %v", sharedModels.err)
	}
	if sharedModels.asr == "" || sharedModels.vad == "" {
		t.Skip("the real models of the machine are not available")
	}
	return sharedModels.asr, sharedModels.vad
}

// fixtureFile returns the path of a fixture of the manifest.
//
// A fixture that is not present in the fixture directory skips the test that
// needs it.
func fixtureFile(t *testing.T, entry manifestEntry) string {
	t.Helper()
	root := fixturesRoot(t)
	path := filepath.Join(root, entry.File)
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		t.Skipf("the fixture %q is not in the fixture directory %q", entry.File, root)
	}
	// The manifest carries the digest of every fixture: a file that does not
	// match it is not the file the suite was written against.
	if digest := fileDigest(t, path); digest != entry.SHA256 {
		t.Fatalf("the fixture %q has the digest %s, the manifest records %s", entry.File, digest, entry.SHA256)
	}
	return path
}

// readFixture reads a fixture into a mono float32 buffer and into the PCM16
// bytes of the same audio.
func readFixture(t *testing.T, path string) (speech.AudioBuffer, []byte) {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("the fixture %q cannot be opened: %v", path, err)
	}
	reader, err := audio.NewWAVReader(file, 0)
	if err != nil {
		_ = file.Close()
		t.Fatalf("the fixture %q is not a readable WAV file: %v", path, err)
	}
	info := reader.Info()
	var samples []float32
	chunk := make([]float32, 4096)
	for {
		n, readErr := reader.ReadMono(chunk)
		samples = append(samples, chunk[:n]...)
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				_ = file.Close()
				t.Fatalf("the fixture %q cannot be read: %v", path, readErr)
			}
			break
		}
	}
	if err := file.Close(); err != nil {
		t.Fatalf("the fixture %q cannot be closed: %v", path, err)
	}
	buf := speech.AudioBuffer{
		Format:  speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: info.SampleRate, Channels: 1},
		Samples: samples,
	}
	if err := buf.Format.Validate(); err != nil || buf.Duration() <= 0 {
		t.Fatalf("the fixture %q holds no usable audio", path)
	}
	pcm, err := audio.Float32ToPCM16(samples, nil)
	if err != nil {
		t.Fatalf("the fixture %q cannot be converted to PCM16: %v", path, err)
	}
	return buf, pcm
}

// normalizeText reduces a transcript to the comparable characters of its
// content: no white space, no punctuation and no case.
//
// The normalization is applied to the hypothesis and to the reference alike,
// so the error rates measure the words of the model and not the formatting
// of the two texts.
func normalizeText(text string) string {
	var b strings.Builder
	for _, r := range text {
		switch {
		case unicode.IsSpace(r), unicode.IsPunct(r), unicode.IsSymbol(r):
			continue
		case unicode.IsUpper(r):
			b.WriteRune(unicode.ToLower(r))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// editDistance returns the Levenshtein distance between two sequences.
func editDistance(a, b []rune) int {
	previous := make([]int, len(b)+1)
	current := make([]int, len(b)+1)
	for j := range previous {
		previous[j] = j
	}
	for i := 1; i <= len(a); i++ {
		current[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			current[j] = min3(current[j-1]+1, previous[j]+1, previous[j-1]+cost)
		}
		copy(previous, current)
	}
	return previous[len(b)]
}

// min3 returns the smallest of three integers.
func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

// characterErrorRate returns the character error rate of a hypothesis
// against a reference.
//
// The rate is the edit distance between the normalized texts divided by the
// number of characters of the normalized reference. An empty reference
// yields zero when the hypothesis is empty and one otherwise.
func characterErrorRate(reference, hypothesis string) float64 {
	ref := []rune(normalizeText(reference))
	hyp := []rune(normalizeText(hypothesis))
	if len(ref) == 0 {
		if len(hyp) == 0 {
			return 0
		}
		return 1
	}
	return float64(editDistance(ref, hyp)) / float64(len(ref))
}

// wordErrorRate returns the word error rate of a hypothesis against a
// reference.
//
// The words are the white space separated tokens of the lower case text
// without punctuation. The rate is only meaningful for a language that
// separates its words: a reference that holds a single token carries no word
// boundary, so the rate is not defined and the suite reports it as such.
func wordErrorRate(reference, hypothesis string) (float64, bool) {
	ref := wordTokens(reference)
	hyp := wordTokens(hypothesis)
	if len(ref) == 0 {
		return 0, len(hyp) == 0
	}
	if len(ref) == 1 {
		return 0, false
	}
	return float64(tokenDistance(ref, hyp)) / float64(len(ref)), true
}

// wordTokens splits a text into its lower case words without punctuation.
func wordTokens(text string) []string {
	fields := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
	})
	return fields
}

// tokenDistance returns the Levenshtein distance between two word
// sequences.
func tokenDistance(a, b []string) int {
	previous := make([]int, len(b)+1)
	current := make([]int, len(b)+1)
	for j := range previous {
		previous[j] = j
	}
	for i := 1; i <= len(a); i++ {
		current[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			current[j] = min3(current[j-1]+1, previous[j]+1, previous[j-1]+cost)
		}
		copy(previous, current)
	}
	return previous[len(b)]
}

// isUnsupported reports whether the error says that the build carries no
// native runtime.
func isUnsupported(err error) bool {
	return speech.CodeOf(err) == speech.CodeUnsupported
}

// modelVersion returns the version of a model of the catalog.
func modelVersion(t *testing.T, id string) string {
	t.Helper()
	catalog, err := model.Load(catalogPath)
	if err != nil {
		t.Fatalf("the catalog cannot be read: %v", err)
	}
	entry, ok := catalog.Find(id, "")
	if !ok {
		t.Skipf("the catalog holds no model %q", id)
	}
	return entry.Version
}

// realRuntime starts an embedded runtime on the real models of the machine.
//
// The runtime is closed when the test ends. A build without native support
// cannot load the models of the machine and skips the test with a clear
// message.
func realRuntime(t *testing.T) *embedded.Runtime {
	t.Helper()
	asrDir, vadDir := models(t)
	resolver := embedded.StaticResolver{Specs: map[string]speech.ModelSpec{
		asrModelID: {ID: asrModelID, Version: modelVersion(t, asrModelID), Path: asrDir},
		vadModelID: {ID: vadModelID, Version: modelVersion(t, vadModelID), Path: vadDir},
	}}
	rt, err := embedded.New(embedded.Options{
		ASR:      sherpa.NewProvider(sherpa.Options{NumThreads: 1, Device: "cpu", Language: "auto", ITN: true}),
		VAD:      sherpa.NewVADProvider(sherpa.VADOptions{NumThreads: 1}),
		Resolver: resolver,
	})
	if err != nil {
		t.Fatalf("the embedded runtime cannot be built: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), modelImportTimeout)
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		if closeErr := closeRuntime(rt); closeErr != nil {
			t.Errorf("the embedded runtime cannot be closed: %v", closeErr)
		}
		if isUnsupported(err) {
			t.Skipf("the build carries no native runtime: %v", err)
		}
		t.Fatalf("the embedded runtime cannot be started: %v", err)
	}
	t.Cleanup(func() {
		if err := closeRuntime(rt); err != nil {
			t.Errorf("the embedded runtime cannot be closed: %v", err)
		}
	})
	return rt
}

// closeRuntime closes a runtime.
//
// A runtime may report RESOURCE_EXHAUSTED while the resources of a session
// are not back yet (ADR 0001-O). The suite retries until they are back
// instead of reading the error as "the runtime is still open".
func closeRuntime(rt *embedded.Runtime) error {
	deadline := time.Now().Add(closeGrace)
	for {
		err := rt.Close()
		if err == nil {
			return nil
		}
		if speech.CodeOf(err) != speech.CodeResourceExhausted {
			return err
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(closeRetryDelay)
	}
}

// feedPCM admits PCM16 bytes into a session in frames of 100 milliseconds.
//
// The frame size is the size of the realtime protocol of the server: it is
// the size the wire accepts and the size the pipeline is measured with.
//
// The pipeline refuses a frame with BACKPRESSURE while its segments are in
// flight and consumes nothing of it. A client that sends faster than the
// model decodes waits and sends the frame again: the suite does the same,
// because a refusal is a signal and not a loss of audio.
func feedPCM(t *testing.T, sess speech.Session, pcm []byte) {
	t.Helper()
	deadline := time.Now().Add(maxRealtimeDuration)
	for offset := 0; offset < len(pcm); offset += frameBytes {
		end := offset + frameBytes
		if end > len(pcm) {
			end = len(pcm)
		}
		frame := speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: pcm[offset:end]}
		for {
			ctx, cancel := context.WithTimeout(context.Background(), decodeTimeout)
			err := sess.Feed(ctx, frame)
			cancel()
			if err == nil {
				break
			}
			if speech.CodeOf(err) != speech.CodeBackpressure || time.Now().After(deadline) {
				t.Fatalf("the session cannot admit the audio at the sample %d: %v", offset/2, err)
			}
			time.Sleep(backpressureDelay)
		}
	}
}

// eventLog collects the events of a session while the session runs.
//
// The events are read in the background: a session that nobody reads may
// report its consumer as slow.
type eventLog struct {
	mu     sync.Mutex
	events []speech.Event
	done   chan struct{}
}

// collectEvents starts the collection of the events of a session.
func collectEvents(events <-chan speech.Event) *eventLog {
	log := &eventLog{done: make(chan struct{})}
	go func() {
		defer close(log.done)
		for event := range events {
			log.mu.Lock()
			log.events = append(log.events, event)
			log.mu.Unlock()
		}
	}()
	return log
}

// list returns the events collected so far.
func (l *eventLog) list() []speech.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]speech.Event(nil), l.events...)
}

// wait blocks until the event stream of the session is closed.
func (l *eventLog) wait(t *testing.T) {
	t.Helper()
	select {
	case <-l.done:
	case <-time.After(eventStreamGrace):
		t.Fatal("the session did not close its event stream")
	}
}
