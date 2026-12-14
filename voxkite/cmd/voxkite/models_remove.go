package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/ipadroid/voxkite/internal/model"
)

func removeModel(ctx context.Context, store *model.Store, entry model.Entry, format string, stdout, stderr io.Writer) int {
	if err := store.Remove(ctx, entry, nil); err != nil {
		return reportError(stderr, err)
	}
	if format == formatJSON {
		result := struct {
			ID      string `json:"id"`
			Version string `json:"version"`
			Removed bool   `json:"removed"`
		}{entry.ID, entry.Version, true}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return reportError(stderr, enc.Encode(result))
	}
	_, err := fmt.Fprintf(stdout, "%s %s  removed=yes\n", entry.ID, entry.Version)
	return reportError(stderr, err)
}
