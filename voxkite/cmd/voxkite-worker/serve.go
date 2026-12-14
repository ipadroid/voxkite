package main

import (
	"context"
	"io"
	"log/slog"
	"os"

	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/internal/workerhost"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
	embeddingprovider "github.com/ipadroid/voxkite/providers/embedding"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

// serve composes the runtime of the worker and serves the connection of the
// supervisor.
//
// The frames of the protocol travel over the standard output of the process
// and the logs travel over the standard error. Both file descriptors are saved
// before the native output is redirected, because the redirection replaces the
// file descriptors 1 and 2 of the process: the frames would end up in the log
// otherwise.
//
// Every failure that happens after the redirection is written to the saved
// standard error, because the standard error of the process now points at the
// log of the native libraries.
func serve(ctx context.Context, opts options) error {
	return serveWithExit(ctx, opts, nil)
}

func serveWithExit(ctx context.Context, opts options, hardExit func()) error {
	env, err := newEnvironment(opts)
	if err != nil {
		return err
	}

	frames, logs, err := saveStreams()
	if err != nil {
		return err
	}
	defer frames.Close()
	defer logs.Close()

	redactor := workerhost.NewRedactor("", nil)
	logger := newLogger(logs, redactor)

	// Capture native output before loading any native object. Discard its
	// content and report only bounded counters after the reader has drained.
	native, err := workerhost.RedirectNativeLogs(workerhost.NativeLogOptions{
		Sink: io.Discard,
	})
	if err != nil {
		return err
	}
	defer func() {
		if err := native.Close(); err != nil {
			logger.Warn("native log close failed", "code", "NATIVE_LOG_CLOSE_FAILED")
		}
		native.LogSummary(logger)
	}()

	if env.synthetic {
		logger.Warn("the mock providers are in use: the transcripts are synthetic, they are not recognition results")
	} else if env.mock {
		logger.Warn("a mock provider is in use: its output is synthetic, it is not a recognition result")
	}

	if err := serveRuntimeWithExit(ctx, env, frames, logger, redactor, hardExit); err != nil {
		reportErrorTo(logs, err)
		return &reportedError{err: err}
	}
	return nil
}

// runtimeOptions builds the options of the embedded runtime of the worker.
//
// The options are built apart from the runtime, so a test can check the
// wiring of the runtime without serving a connection.
//
// The adaptive logger of the options is the logger of the worker: the
// transitions of the adaptive state machine travel the same redacted log
// path as every other record of the worker, and a transition holds the
// state, the next state and the reason of the transition, never a
// transcript.
func runtimeOptions(env *environment, logger *slog.Logger) embedded.Options {
	return runtimeOptionsWithMetrics(env, logger, nil)
}

// runtimeOptionsWithMetrics builds the options of the embedded runtime of the
// worker with the registry of the process level metrics.
//
// The registry holds the state of the adaptive slicing state machine of the
// worker. The parent process pulls it over the IPC connection, so the state
// of the worker is visible in the metrics of the parent process
// (ADR 0001-BW).
func runtimeOptionsWithMetrics(env *environment, logger *slog.Logger, metrics *observability.Registry) embedded.Options {
	return embedded.Options{
		ResidentMemory:  env.residentMemory,
		Config:          &env.config,
		ASR:             env.asrProvider,
		VAD:             env.vadProvider,
		TTS:             env.ttsProvider,
		Resolver:        env.resolver(),
		VADModelID:      env.vadModelID,
		AdaptiveMetrics: metrics,
		AdaptiveLogger:  logger,
	}
}

// serveRuntime builds the runtime of the worker and serves the connection.
func serveRuntime(ctx context.Context, env *environment, frames io.Writer, logger *slog.Logger, redactor *workerhost.Redactor) error {
	return serveRuntimeWithExit(ctx, env, frames, logger, redactor, nil)
}

func serveRuntimeWithExit(ctx context.Context, env *environment, frames io.Writer, logger *slog.Logger, redactor *workerhost.Redactor, hardExit func()) error {
	// The registry holds the state of the adaptive slicing state machine
	// of the worker. The parent process pulls it over the IPC connection
	// and mirrors it on its own metrics endpoint (ADR 0001-BW).
	metrics := observability.NewRegistry()
	runtimeOpts := runtimeOptionsWithMetrics(env, logger, metrics)
	capabilities := env.capabilities()
	if env.config.Embedding.Enabled {
		path, err := os.Executable()
		if err != nil {
			return speech.NewError(speech.CodeUnavailable, "cannot locate worker owner executable")
		}
		setup, err := embeddingprovider.NewPinnedRuntimeForModel(env.catalog, path, env.config.Embedding.Model)
		if err != nil {
			return err
		}
		runtimeOpts.EmbeddingProvider = setup.Provider
		runtimeOpts.BindEmbedding = setup.Bind
		runtimeOpts.Resolver = env.resolverWithLocalEmbeddings(embeddingprovider.SupportedModelIDs(env.catalog))
		capabilities = append(capabilities, protocol.EmbeddingV1)
	}
	if provider := buildRewriteProvider(env.config.Text.Cleanup, env.catalog, env.store, logger); provider != nil {
		defer func() {
			if err := provider.Close(); err != nil {
				logger.Warn("the text cleanup provider was not closed cleanly", "code", speech.CodeOf(err))
			}
		}()
		runtimeOpts.Rewriter = provider
		capabilities = append(capabilities, protocol.CmdTextRewrite)
	}
	if hardExit != nil {
		watchdog := workerhost.NewHeavyWatchdog(nil, workerhost.HeavyWatchdogLimit(env.config), hardExit)
		defer watchdog.Close()
		runtimeOpts.SchedulerEvent = watchdog.Observe
	}
	runtime, err := embedded.New(runtimeOpts)
	if err != nil {
		return err
	}
	defer func() {
		if err := runtime.Close(); err != nil {
			// A session that is still decoding keeps its lease, so the
			// close reports that the resources are not returned yet
			// (ADR 0001-O). The worker leaves anyway: the resources are
			// released when the process ends.
			logger.Warn("the runtime was not closed cleanly", "code", speech.CodeOf(err))
		}
	}()
	if err := runtime.Start(ctx); err != nil {
		return err
	}

	host, err := workerhost.New(workerhost.Options{
		Runtime:      workerRuntime{Runtime: runtime, catalog: env.catalog},
		Logger:       logger,
		Redactor:     redactor,
		Transport:    "stdio",
		Peer:         "supervisor",
		Capabilities: capabilities,
		Version:      version,
		Metrics:      metrics,
	})
	if err != nil {
		return err
	}

	return serveConn(ctx, host, os.Stdin, frames)
}

// serveConn serves one stdio connection of the peer.
//
// The connection ends when the peer closes the standard input, when the
// context is canceled or when the protocol fails. The teardown of the host
// stops the admission, closes the sessions, terminates the pending requests
// and drains the frames that are already queued.
func serveConn(ctx context.Context, host *workerhost.Host, in io.Reader, out io.Writer) error {
	transport := ipc.NewStdioTransport(ipc.StdioTransportOptions{In: in, Out: out})
	listener, err := transport.Listen(ctx)
	if err != nil {
		return err
	}
	defer listener.Close()

	conn, err := listener.Accept(ctx)
	if err != nil {
		return err
	}
	return host.Serve(ctx, conn)
}

// newLogger builds the logger of the worker.
//
// Every string of a record is redacted before it reaches the sink, so no log
// line holds a path of the host that carries the name of the user. The
// records carry the code of an error and never the raw error string, which
// may hold a path of the host.
func newLogger(w io.Writer, redactor *workerhost.Redactor) *slog.Logger {
	handler := slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})
	return slog.New(&redactHandler{inner: handler, redactor: redactor})
}

// reportedError is an error that was already written to the log of the worker.
//
// The standard error of the process points at the log of the native libraries
// once the redirection happened, so the failure of the connection is written
// to the saved standard error and not reported twice.
type reportedError struct {
	// err is the failure of the worker.
	err error
}

// Error returns the message of the failure.
func (e *reportedError) Error() string { return e.err.Error() }

// Unwrap returns the failure of the worker.
func (e *reportedError) Unwrap() error { return e.err }
