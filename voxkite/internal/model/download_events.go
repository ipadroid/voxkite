package model

import (
	"context"
	"math"
)

// DownloadObserver is scoped to the owner of one Pull. It must not block.
// Bytes counts bytes actually written to staging, including companions.
// Publishing runs immediately before the final cancellation check and rename.
type DownloadObserver struct {
	Bytes      func(int64)
	Verifying  func()
	Publishing func()
}
type downloadObserverKey struct{}

func WithDownloadObserver(ctx context.Context, obs DownloadObserver) context.Context {
	return context.WithValue(ctx, downloadObserverKey{}, obs)
}
func downloadObserver(ctx context.Context) DownloadObserver {
	o, _ := ctx.Value(downloadObserverKey{}).(DownloadObserver)
	return o
}
func (o DownloadObserver) Write(p []byte) (int, error) {
	if o.Bytes != nil {
		o.Bytes(int64(len(p)))
	}
	return len(p), nil
}

// TransferBytes returns the exact network payload including auxiliary files.
// Missing or inconsistent metadata must not produce a guessed progress bar.
func (e Entry) TransferBytes() int64 {
	if e.Archive == nil || e.Archive.Size <= 0 {
		return -1
	}
	n := e.Archive.Size
	for _, c := range e.Archive.Companions {
		var size int64
		for _, f := range e.Files {
			if f.RelativePath == c.RelativePath {
				size = f.Size
				break
			}
		}
		if size <= 0 || size > math.MaxInt64-n {
			return -1
		}
		n += size
	}
	return n
}
