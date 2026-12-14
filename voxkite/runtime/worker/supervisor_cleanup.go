package worker

import (
	"errors"
	"io"
	"os"
	"time"

	"github.com/ipadroid/voxkite/internal/llmruntime"
)

const managedOwnerCleanupTimeout = 15 * time.Second

var errManagedOwnerCleanup = errors.New("worker: managed owner cleanup could not be confirmed")

type managedOwnerCleanup struct {
	read *os.File
	done chan error
}

func observeManagedOwnerCleanup(read *os.File) *managedOwnerCleanup {
	cleanup := &managedOwnerCleanup{read: read, done: make(chan error, 1)}
	go func() { cleanup.done <- readManagedOwnerGeneration(read) }()
	return cleanup
}

// wait runs after the worker was reaped. Each outstanding writer belongs to
// an owner. Missing receipts, an invalid stream or timeout fence the generation.
func (c *managedOwnerCleanup) wait(timeout time.Duration) error {
	if err := c.read.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		_ = c.read.Close()
		<-c.done
		return errManagedOwnerCleanup
	}
	err := <-c.done
	return errors.Join(err, c.read.Close())
}

func readManagedOwnerGeneration(read io.Reader) error {
	var registered bool
	var active uint64
	var buffer [256]byte
	for {
		n, err := read.Read(buffer[:])
		for _, marker := range buffer[:n] {
			if !registered {
				if marker != llmruntime.OwnerTrackingWorker {
					return errManagedOwnerCleanup
				}
				registered = true
				continue
			}
			switch marker {
			case llmruntime.OwnerTrackingStarted:
				active++
			case llmruntime.OwnerTrackingCleaned:
				if active == 0 {
					return errManagedOwnerCleanup
				}
				active--
			default:
				return errManagedOwnerCleanup
			}
		}
		if err != nil {
			if err == io.EOF && registered && active == 0 {
				return nil
			}
			return errManagedOwnerCleanup
		}
	}
}
