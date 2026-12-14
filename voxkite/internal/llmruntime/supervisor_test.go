package llmruntime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// fakeProcess is a process the fake starter returns.
type fakeProcess struct {
	mu       sync.Mutex
	baseURL  string
	stopped  bool
	stopCall int
}

// BaseURL returns the base URL of the fake server.
func (p *fakeProcess) BaseURL() string {
	return p.baseURL
}

// Stop records that the process was stopped.
func (p *fakeProcess) Stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopped = true
	p.stopCall++
	return nil
}

// stoppedReports reports whether the fake process was stopped.
func (p *fakeProcess) stoppedReports() (bool, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopped, p.stopCall
}

// fakeStarter starts fake processes and records the command lines.
type fakeStarter struct {
	mu       sync.Mutex
	specs    []ProcessSpec
	procs    []*fakeProcess
	failWith error
}

// Start records the specification and returns a fake process.
func (s *fakeStarter) Start(ctx context.Context, spec ProcessSpec) (Process, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failWith != nil {
		return nil, s.failWith
	}
	s.specs = append(s.specs, spec)
	proc := &fakeProcess{baseURL: "http://127.0.0.1:9999"}
	s.procs = append(s.procs, proc)
	return proc, nil
}

// count returns the number of started processes.
func (s *fakeStarter) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.procs)
}

// lastSpec returns the last recorded specification.
func (s *fakeStarter) lastSpec() ProcessSpec {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.specs[len(s.specs)-1]
}

// lastProcess returns the last started process.
func (s *fakeStarter) lastProcess() *fakeProcess {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.procs[len(s.procs)-1]
}

// newTestSupervisor creates a supervisor with a fake starter and a fake
// install directory.
func newTestSupervisor(t *testing.T, starter ProcessStarter, mutate func(*SupervisorOptions)) *Supervisor {
	t.Helper()
	dir := t.TempDir()
	binary := filepath.Join(dir, ServerEntrypoint)
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("cannot create the fake llama-server: %v", err)
	}
	model := filepath.Join(dir, "model.gguf")
	if err := os.WriteFile(model, []byte("model"), 0o600); err != nil {
		t.Fatalf("cannot create the fake model: %v", err)
	}
	opts := SupervisorOptions{
		InstallDir: dir,
		ModelPath:  model,
		Starter:    starter,
		IdleUnload: 50 * time.Millisecond,
	}
	if mutate != nil {
		mutate(&opts)
	}
	s, err := NewSupervisor(opts)
	if err != nil {
		t.Fatalf("cannot create the supervisor: %v", err)
	}
	t.Cleanup(func() {
		_ = s.Close()
	})
	return s
}

func TestTheSupervisorStartsTheServerOnTheFirstRequest(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, nil)

	if s.Running() {
		t.Fatal("the managed server runs before the first request")
	}
	if starter.count() != 0 {
		t.Fatalf("the starter was called %d times before the first request", starter.count())
	}

	endpoint, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatalf("cannot acquire the managed server: %v", err)
	}
	if !s.Running() {
		t.Fatal("the managed server does not run after the request")
	}
	if starter.count() != 1 {
		t.Fatalf("the starter was called %d times, want 1", starter.count())
	}
	if endpoint.BaseURL != "http://127.0.0.1:9999" {
		t.Fatalf("the endpoint holds the base url %q", endpoint.BaseURL)
	}
	if endpoint.APIKey == "" {
		t.Fatal("the endpoint holds no api key")
	}
	if err := s.Release(); err != nil {
		t.Fatalf("cannot release the request: %v", err)
	}
}

func TestTheSupervisorReusesTheRunningServer(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, nil)

	for i := 0; i < 3; i++ {
		if _, err := s.Acquire(context.Background()); err != nil {
			t.Fatalf("cannot acquire the managed server: %v", err)
		}
		if err := s.Release(); err != nil {
			t.Fatalf("cannot release the request: %v", err)
		}
	}
	if starter.count() != 1 {
		t.Fatalf("the starter was called %d times, want 1", starter.count())
	}
}

func TestTheSupervisorUnloadsTheServerAfterTheIdleTimeout(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, func(o *SupervisorOptions) {
		o.IdleUnload = 80 * time.Millisecond
	})

	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatalf("cannot acquire the managed server: %v", err)
	}
	if err := s.Release(); err != nil {
		t.Fatalf("cannot release the request: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !s.Running() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s.Running() {
		t.Fatal("the managed server was not unloaded after the idle timeout")
	}
	stopped, calls := starter.lastProcess().stoppedReports()
	if !stopped {
		t.Fatal("the managed process was not stopped")
	}
	if calls != 1 {
		t.Fatalf("the managed process was stopped %d times, want 1", calls)
	}
}

func TestTheSupervisorKeepsTheServerWhileARequestIsInFlight(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, func(o *SupervisorOptions) {
		o.IdleUnload = 80 * time.Millisecond
	})

	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatalf("cannot acquire the managed server: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if !s.Running() {
		t.Fatal("the managed server was unloaded while a request was in flight")
	}
	if err := s.Release(); err != nil {
		t.Fatalf("cannot release the request: %v", err)
	}
}

func TestTheSupervisorStartsTheServerAgainAfterTheUnload(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, func(o *SupervisorOptions) {
		o.IdleUnload = 80 * time.Millisecond
	})

	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatalf("cannot acquire the managed server: %v", err)
	}
	if err := s.Release(); err != nil {
		t.Fatalf("cannot release the request: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && s.Running() {
		time.Sleep(10 * time.Millisecond)
	}
	if s.Running() {
		t.Fatal("the managed server was not unloaded")
	}

	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatalf("cannot acquire the managed server again: %v", err)
	}
	if starter.count() != 2 {
		t.Fatalf("the starter was called %d times, want 2", starter.count())
	}
	if err := s.Release(); err != nil {
		t.Fatalf("cannot release the request: %v", err)
	}
}

func TestTheSupervisorNeverStartsTwoServersAtOnce(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, nil)

	const callers = 8
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer wg.Done()
			if _, err := s.Acquire(context.Background()); err != nil {
				t.Errorf("cannot acquire the managed server: %v", err)
				return
			}
			time.Sleep(20 * time.Millisecond)
			if err := s.Release(); err != nil {
				t.Errorf("cannot release the request: %v", err)
			}
		}()
	}
	wg.Wait()

	if starter.count() != 1 {
		t.Fatalf("the starter was called %d times, want 1", starter.count())
	}
}

func TestTheSupervisorOnlyStopsItsOwnProcess(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, nil)

	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatalf("cannot acquire the managed server: %v", err)
	}
	if err := s.Release(); err != nil {
		t.Fatalf("cannot release the request: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("cannot close the supervisor: %v", err)
	}
	if s.Running() {
		t.Fatal("the managed server runs after the close")
	}
	stopped, _ := starter.lastProcess().stoppedReports()
	if !stopped {
		t.Fatal("the managed process was not stopped")
	}
}

func TestTheSupervisorRefusesARequestAfterTheClose(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, nil)
	if err := s.Close(); err != nil {
		t.Fatalf("cannot close the supervisor: %v", err)
	}
	if _, err := s.Acquire(context.Background()); err == nil {
		t.Fatal("a request after the close was accepted")
	} else if speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("the error of the closed supervisor has the code %s", speech.CodeOf(err))
	}
}

func TestTheSupervisorRefusesANonLoopbackHost(t *testing.T) {
	starter := &fakeStarter{}
	dir := t.TempDir()
	binary := filepath.Join(dir, ServerEntrypoint)
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("cannot create the fake llama-server: %v", err)
	}
	model := filepath.Join(dir, "model.gguf")
	if err := os.WriteFile(model, []byte("model"), 0o600); err != nil {
		t.Fatalf("cannot create the fake model: %v", err)
	}
	_, err := NewSupervisor(SupervisorOptions{
		InstallDir: dir,
		ModelPath:  model,
		Host:       "0.0.0.0",
		Starter:    starter,
	})
	if err == nil {
		t.Fatal("a supervisor on a routable address was created")
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("the error of the routable host has the code %s", speech.CodeOf(err))
	}
}

func TestTheSupervisorRefusesAMissingInstallDirectory(t *testing.T) {
	_, err := NewSupervisor(SupervisorOptions{
		InstallDir: filepath.Join(t.TempDir(), "absent"),
		ModelPath:  filepath.Join(t.TempDir(), "model.gguf"),
		Starter:    &fakeStarter{},
	})
	if err == nil {
		t.Fatal("a supervisor without an install directory was created")
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("the error of the missing install directory has the code %s", speech.CodeOf(err))
	}
}

func TestTheSupervisorRefusesAMissingModel(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, ServerEntrypoint)
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("cannot create the fake llama-server: %v", err)
	}
	_, err := NewSupervisor(SupervisorOptions{
		InstallDir: dir,
		ModelPath:  filepath.Join(dir, "absent.gguf"),
		Starter:    &fakeStarter{},
	})
	if err == nil {
		t.Fatal("a supervisor without a model was created")
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("the error of the missing model has the code %s", speech.CodeOf(err))
	}
}

func TestTheSupervisorRefusesAStartFailure(t *testing.T) {
	starter := &fakeStarter{failWith: fmt.Errorf("the binary is missing")}
	s := newTestSupervisor(t, starter, nil)
	if _, err := s.Acquire(context.Background()); err == nil {
		t.Fatal("a failed start was accepted")
	} else if speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("the error of the failed start has the code %s", speech.CodeOf(err))
	}
	if s.Running() {
		t.Fatal("the managed server runs after a failed start")
	}
}

func TestTheManagedServerBindsToTheLoopbackAndDisablesTheThinking(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, nil)

	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatalf("cannot acquire the managed server: %v", err)
	}
	spec := starter.lastSpec()
	args := spec.Args

	assertArg := func(name string) string {
		for i := 0; i < len(args)-1; i++ {
			if args[i] == name {
				return args[i+1]
			}
		}
		t.Fatalf("the command line does not hold %s: %v", name, args)
		return ""
	}
	if host := assertArg("--host"); host != "127.0.0.1" {
		t.Fatalf("the managed server binds to %q", host)
	}
	if reasoning := assertArg("--reasoning"); reasoning != "off" {
		t.Fatalf("the thinking mode is %q, want off", reasoning)
	}
	if origins := assertArg("--cors-origins"); origins == "*" {
		t.Fatal("the managed server accepts the origins of every caller")
	}
	if size := assertArg("-c"); size != "2048" {
		t.Fatalf("the context size is %q, want 2048", size)
	}
	if threads := assertArg("-t"); threads != "4" {
		t.Fatalf("the thread count is %q, want 4", threads)
	}
	if parallel := assertArg("-np"); parallel != "1" {
		t.Fatalf("the slot count is %q, want 1", parallel)
	}
	if layers := assertArg("-ngl"); layers != "0" {
		t.Fatalf("the gpu layer count is %q, want 0", layers)
	}
	if model := assertArg("-m"); model != s.Options().ModelPath {
		t.Fatalf("the model is %q, want %q", model, s.Options().ModelPath)
	}
	if err := s.Release(); err != nil {
		t.Fatalf("cannot release the request: %v", err)
	}
}

func TestTheThreadCountOfTheManagedServerIsInjectable(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, func(o *SupervisorOptions) {
		o.Threads = 2
	})
	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatalf("cannot acquire the managed server: %v", err)
	}
	args := starter.lastSpec().Args
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "-t" {
			if args[i+1] != "2" {
				t.Fatalf("the thread count is %q, want 2", args[i+1])
			}
			if err := s.Release(); err != nil {
				t.Fatalf("cannot release the request: %v", err)
			}
			return
		}
	}
	t.Fatalf("the command line does not hold the thread count: %v", args)
}

func TestTheApiKeyOfTheManagedServerIsInjectable(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, func(o *SupervisorOptions) {
		o.APIKey = "test-key"
	})
	endpoint, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatalf("cannot acquire the managed server: %v", err)
	}
	if endpoint.APIKey != "test-key" {
		t.Fatalf("the endpoint holds the api key %q", endpoint.APIKey)
	}
	spec := starter.lastSpec()
	if !environmentHolds(spec.Env, APIKeyEnv+"=test-key") {
		t.Fatalf("the environment does not hold %s with the api key of the supervisor", APIKeyEnv)
	}
	if err := s.Release(); err != nil {
		t.Fatalf("cannot release the request: %v", err)
	}
}

func TestTheCommandLineOfTheManagedServerHoldsNoApiKey(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, func(o *SupervisorOptions) {
		o.APIKey = "secret-key"
	})
	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatalf("cannot acquire the managed server: %v", err)
	}
	spec := starter.lastSpec()
	for i, arg := range spec.Args {
		if arg == "--api-key" {
			t.Fatalf("the command line holds the api key argument at the position %d: %v", i, spec.Args)
		}
		if strings.Contains(arg, "secret-key") {
			t.Fatalf("the command line holds the api key at the position %d: %v", i, spec.Args)
		}
	}
	if err := s.Release(); err != nil {
		t.Fatalf("cannot release the request: %v", err)
	}
}

func TestTheEnvironmentOfTheManagedServerKeepsTheInheritedVariables(t *testing.T) {
	t.Setenv("VOXKITE_G21_3_INHERITED", "inherited-value")
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, nil)
	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatalf("cannot acquire the managed server: %v", err)
	}
	spec := starter.lastSpec()
	if !environmentHolds(spec.Env, "VOXKITE_G21_3_INHERITED=inherited-value") {
		t.Fatal("the environment of the managed server lost the inherited variables")
	}
	if !environmentHasPrefix(spec.Env, "PATH=") {
		t.Fatal("the environment of the managed server lost the PATH")
	}
	key := s.APIKey()
	if key == "" {
		t.Fatal("the supervisor holds no api key")
	}
	if !environmentHolds(spec.Env, APIKeyEnv+"="+key) {
		t.Fatalf("the environment does not hold %s with the api key of the supervisor", APIKeyEnv)
	}
	if err := s.Release(); err != nil {
		t.Fatalf("cannot release the request: %v", err)
	}
}

func TestTheEnvironmentOfTheManagedServerHoldsTheApiKeyOnlyOnce(t *testing.T) {
	t.Setenv(APIKeyEnv, "stale-key")
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, func(o *SupervisorOptions) {
		o.APIKey = "fresh-key"
	})
	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatalf("cannot acquire the managed server: %v", err)
	}
	spec := starter.lastSpec()
	count := 0
	for _, entry := range spec.Env {
		if strings.HasPrefix(entry, APIKeyEnv+"=") {
			count++
			if entry != APIKeyEnv+"=fresh-key" {
				t.Fatalf("the environment holds the api key %q", entry)
			}
		}
	}
	if count != 1 {
		t.Fatalf("the environment holds %d api key entries, want 1", count)
	}
	if err := s.Release(); err != nil {
		t.Fatalf("cannot release the request: %v", err)
	}
}

// environmentHolds reports whether the environment holds the entry.
//
// The environment of the supervisor may hold secrets, so the failure
// messages of the tests never print it.
func environmentHolds(env []string, entry string) bool {
	for _, candidate := range env {
		if candidate == entry {
			return true
		}
	}
	return false
}

// environmentHasPrefix reports whether the environment holds an entry that
// starts with the prefix.
func environmentHasPrefix(env []string, prefix string) bool {
	for _, candidate := range env {
		if strings.HasPrefix(candidate, prefix) {
			return true
		}
	}
	return false
}

func TestTheGeneratedApiKeyOfTwoSupervisorsDiffers(t *testing.T) {
	first := newTestSupervisor(t, &fakeStarter{}, nil)
	second := newTestSupervisor(t, &fakeStarter{}, nil)
	if first.APIKey() == second.APIKey() {
		t.Fatal("two supervisors share the api key")
	}
}

func TestTheLoopbackDetectionAcceptsOnlyLoopbackHosts(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "::1", "localhost"} {
		if !isLoopbackHost(host) {
			t.Fatalf("the loopback host %q was refused", host)
		}
	}
	for _, host := range []string{"0.0.0.0", "192.168.1.10", "example.com", ""} {
		if isLoopbackHost(host) {
			t.Fatalf("the routable host %q was accepted", host)
		}
	}
}
