package main

import (
	"context"
	"io"
	"net/http"

	"github.com/ipadroid/voxkite/internal/model"
)

func pullModel(ctx context.Context, client *http.Client, store *model.Store, entry model.Entry, allowUnverified bool, format string, stdout, stderr io.Writer) int {
	downloader, err := model.NewDownloader(model.DownloadOptions{Store: store, Policy: model.Policy{AllowUnverified: allowUnverified}, Client: client})
	if err != nil {
		return reportError(stderr, err)
	}
	if err := downloader.Pull(ctx, entry); err != nil {
		return reportError(stderr, err)
	}
	return reportError(stderr, writeModelInstalled(stdout, entry, format))
}
