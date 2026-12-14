package main

import (
	"log/slog"
	"os"
	"runtime"
	"strings"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/rewriter"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func buildRewriteProvider(cleanup config.TextCleanupConfig, catalog *model.Catalog, store *model.Store, logger *slog.Logger) rewriter.Rewriter {
	if !cleanup.Enabled {
		return nil
	}
	var seams rewriter.Seams
	var cacheDir string
	if cleanup.Provider == config.CleanupProviderLlamacpp && strings.TrimSpace(cleanup.Endpoint) == "" {
		if runtime.GOOS != "darwin" || store == nil || catalog == nil {
			return nil
		}
		path, err := os.Executable()
		if err != nil {
			logger.Warn("the text cleanup is not available", "code", speech.CodeUnavailable)
			return nil
		}
		seams.WorkerPath = path
		cacheDir = store.Root()
	}
	provider, err := rewriter.Build(cleanup, catalog, cacheDir, seams)
	if err != nil {
		logger.Warn("the text cleanup is not available", "code", speech.CodeOf(err))
		return nil
	}
	return provider
}
