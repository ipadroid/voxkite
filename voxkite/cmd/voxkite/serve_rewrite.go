package main

import (
	"log/slog"
	"net/http"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/rewriter"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/openai"
	"github.com/ipadroid/voxkite/server/httpapi"
)

type cleanupRewriter = rewriter.Rewriter

type cleanupProviderSeams struct {
	transport http.RoundTripper
	resolver  openai.IPResolver
}

// rewriteProcessor builds the processor of the text cleanup endpoint.
//
// The endpoint is only served when the text cleanup is enabled and the
// rewriter could be built. A missing runtime, a missing model, an
// unsupported provider or a destination the operator did not authorize
// therefore does not stop the server: the endpoint answers 503
// UNAVAILABLE instead.
//
// The managed mode needs the directory of the installed llama.cpp runtime
// and the file of the model. The external mode needs neither: it talks to a
// server that already runs.
func (r *serveRuntime) rewriteProcessor(logger *slog.Logger) httpapi.TextProcessor {
	return r.rewriteProcessorWithSeams(logger, cleanupProviderSeams{})
}

// rewriteProcessorWithSeams builds the processor of the text cleanup with
// the given seams.
//
// The seams carry the transport and the resolver of the remote providers.
// They are never part of the configuration and never part of a request.
func (r *serveRuntime) rewriteProcessorWithSeams(logger *slog.Logger, seams cleanupProviderSeams) httpapi.TextProcessor {
	r.buildCleanupRewriter(logger, seams)
	if r.rewriter == nil {
		return nil
	}
	processor, err := transcript.NewProcessorWithProtection(r.normalizer, r.inferenceRewriter(), transcript.RewriteProtection(r.config.Text.Cleanup.Protection))
	if err != nil {
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn("the text cleanup processor could not be built", "error", err)
		return nil
	}
	return processor
}

func (r *serveRuntime) buildCleanupRewriter(logger *slog.Logger, seams cleanupProviderSeams) {
	cleanup := r.config.Text.Cleanup
	if !cleanup.Enabled && r.cleanupFactory == nil {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	factory := r.cleanupRewriter
	if r.cleanupFactory != nil {
		factory = r.cleanupFactory
	}
	provider, err := factory(cleanup, seams)
	if err != nil {
		logger.Warn("the text cleanup is not available", "code", speech.CodeOf(err))
		if provider != nil {
			if err := provider.Close(); err != nil {
				logger.Warn("the text cleanup provider was not closed cleanly", "code", speech.CodeOf(err))
			}
		}
		return
	}
	r.rewriter = provider
}

func (r *serveRuntime) cleanupRewriter(cleanup config.TextCleanupConfig, seams cleanupProviderSeams) (cleanupRewriter, error) {
	provider, err := rewriter.Build(cleanup, r.catalog, r.cacheDir, rewriter.Seams{Transport: seams.transport, Resolver: seams.resolver, WorkerPath: desktopOwnerPath()})
	if err != nil {
		// Build may return a typed nil from a provider constructor.
		return nil, err
	}
	return provider, nil
}
