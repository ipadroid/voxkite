package main

import (
	"context"
	"io"
	"strings"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func importModel(ctx context.Context, store *model.Store, entry model.Entry, path, format string, stdout, stderr io.Writer) int {
	if entry.Verification == model.VerificationUnverified && strings.TrimSpace(entry.Evidence) == "" {
		return reportError(stderr, speech.NewError(speech.CodeInvalidArgument, "unverified model %q requires evidence recording local origin and operator", entry.ID))
	}
	if err := store.Import(ctx, entry, path); err != nil {
		return reportError(stderr, err)
	}
	return reportError(stderr, writeModelInstalled(stdout, entry, format))
}
