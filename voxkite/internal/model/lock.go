package model

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// lockPollInterval is the interval between two attempts to acquire a
// contended lock.
const lockPollInterval = 5 * time.Millisecond

// errLockUnsupported marks a platform without advisory file locks.
var errLockUnsupported = errors.New("model: advisory file locks are not supported on this platform")

// lockFile acquires an exclusive advisory lock on path.
//
// The lock is held by an open file descriptor, so it is released when the
// process dies. The wait is bounded by timeout and stops early when ctx is
// cancelled. A timeout returns a *speech.Error with code RESOURCE_EXHAUSTED,
// a cancelled context returns a *speech.Error with code CANCELED and a
// platform without advisory locks returns speech.ErrUnsupported.
//
// The returned function releases the lock and closes the file. It is
// idempotent.
func lockFile(ctx context.Context, path string, timeout time.Duration) (func(), error) {
	return lockFileMode(ctx, path, timeout, false)
}

func lockFileMode(ctx context.Context, path string, timeout time.Duration, shared bool) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !lockSupported {
		return nil, speech.ErrUnsupported
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, speech.WrapError(speech.CodeInternal, err, "cannot open the model lock file")
	}
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			f.Close()
			return nil, storeContextError(err)
		}
		acquired, err := flockTry(f, shared)
		if err != nil {
			f.Close()
			return nil, speech.WrapError(speech.CodeInternal, err, "cannot lock the model version")
		}
		if acquired {
			break
		}
		if !time.Now().Before(deadline) {
			f.Close()
			return nil, speech.NewError(speech.CodeResourceExhausted,
				"the model lock is held by another process")
		}
		timer := time.NewTimer(lockPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			f.Close()
			return nil, storeContextError(ctx.Err())
		case <-timer.C:
		}
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			_ = flockUnlock(f)
			_ = f.Close()
		})
	}
	return release, nil
}
