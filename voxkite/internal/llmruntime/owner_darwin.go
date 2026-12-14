//go:build darwin

package llmruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

var errOwnerLifelineEnded = errors.New("managed owner lifeline ended")

// RunDarwinManagedOwner owns one supervisor acquisition until the lifeline
// closes or ctx is cancelled. The caller must arrange for the lifeline write
// end to be held only by the parent, never by this process or its children.
// With valid arguments the read end is consumed and closed. The ready callback
// must return promptly.
func RunDarwinManagedOwner(ctx context.Context, lifeline *os.File, options SupervisorOptions, ready func(Endpoint) error) error {
	return runDarwinManagedOwner(ctx, lifeline, options, ready, nil)
}

// RunTrackedDarwinManagedOwner records ownership before acquiring a server
// and acknowledges cleanup independently of the outcome of startup or serving.
func RunTrackedDarwinManagedOwner(ctx context.Context, lifeline *os.File, options SupervisorOptions, ready func(Endpoint) error, tracking *os.File) error {
	return runDarwinManagedOwner(ctx, lifeline, options, ready, tracking)
}

func runDarwinManagedOwner(ctx context.Context, lifeline *os.File, options SupervisorOptions, ready func(Endpoint) error, tracking *os.File) (result error) {
	if ctx == nil || lifeline == nil || ready == nil {
		return errors.New("owner requires context, lifeline and ready callback")
	}
	reader, err := pollableOwnerLifeline(lifeline)
	if err := errors.Join(err, lifeline.Close()); err != nil {
		if reader != nil {
			err = errors.Join(err, reader.Close())
		}
		return fmt.Errorf("owner lifeline: %w", err)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	readDone := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, reader)
		readDone <- err
		cancel(errOwnerLifelineEnded)
	}()
	defer func() {
		closeErr := reader.Close()
		readErr := <-readDone
		if errors.Is(readErr, os.ErrClosed) {
			readErr = nil
		}
		result = errors.Join(result, closeErr, readErr)
	}()
	s, err := NewSupervisor(options)
	if err != nil {
		return err
	}
	tracked := false
	defer func() {
		cleanupErr := s.Close()
		if tracked && cleanupErr == nil {
			s.mu.Lock()
			proc := s.proc
			s.mu.Unlock()
			if p, ok := proc.(*execProcess); ok {
				// Close can return before an already-retiring process is reaped.
				cleanupErr = waitForExit(p.done, terminationTimeout)
				if cleanupErr == nil {
					cleanupErr = p.groupErr
				}
			}
			if cleanupErr == nil {
				cleanupErr = writeTrackingMarker(tracking, OwnerTrackingCleaned)
			}
		}
		result = errors.Join(result, cleanupErr)
	}()
	if tracking != nil {
		if err := writeTrackingMarker(tracking, OwnerTrackingStarted); err != nil {
			return err
		}
		tracked = true
	}
	endpoint, err := s.Acquire(ctx)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, s.Release()) }()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ready(endpoint); err != nil {
		return fmt.Errorf("owner ready: %w", err)
	}
	<-ctx.Done()
	// EOF is normal lease termination; cancellation by the caller is reported.
	if context.Cause(ctx) == errOwnerLifelineEnded {
		return nil
	}
	return ctx.Err()
}

// An inherited descriptor can be blocking and unknown to Go's runtime poller.
// Register a close-on-exec copy so Close can interrupt the pending Read.
func pollableOwnerLifeline(lifeline *os.File) (*os.File, error) {
	raw, err := lifeline.SyscallConn()
	if err != nil {
		return nil, err
	}
	var fd int
	var dupErr error
	if err := raw.Control(func(original uintptr) {
		fd, dupErr = unix.FcntlInt(original, unix.F_DUPFD_CLOEXEC, 0)
	}); err != nil {
		return nil, err
	}
	if dupErr != nil {
		return nil, dupErr
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		return nil, errors.Join(err, unix.Close(fd))
	}
	reader := os.NewFile(uintptr(fd), "managed owner lifeline")
	if err := reader.SetReadDeadline(time.Time{}); err != nil {
		return nil, errors.Join(err, reader.Close())
	}
	return reader, nil
}

func writeTrackingMarker(file *os.File, marker byte) error {
	if err := file.SetWriteDeadline(time.Now().Add(ownerClientPipeTimeout)); err != nil {
		return errDarwinOwnerCleanupReceipt
	}
	return WriteOwnerTrackingMarker(file, marker)
}
