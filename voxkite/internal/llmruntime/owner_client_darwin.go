package llmruntime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

const (
	ownerClientPipeTimeout  = 5 * time.Second
	ownerClientReadyTimeout = DefaultStartupTimeout + 2*ownerClientPipeTimeout
)

var errOwnerClient = errors.New("Darwin owner operation failed")

// ownerTracking belongs to the Worker executable for its entire lifetime.
var ownerTracking *os.File

// InitializeDarwinOwnerTracking adopts the inherited generation writer.
// The Worker calls this once, before starting the runtime or any child.
func InitializeDarwinOwnerTracking(writer *os.File) error {
	if err := writeTrackingMarker(writer, OwnerTrackingWorker); err != nil {
		return errors.Join(err, writer.Close())
	}
	ownerTracking = writer
	return nil
}

// DarwinOwnerClient holds the lifeline of a private managed owner.
type DarwinOwnerClient struct {
	endpoint  Endpoint
	lifeline  *os.File
	closeOnce sync.Once
	closeErr  error
	done      chan struct{}
	waitErr   error
}

// StartDarwinOwnerWithCleanupReceipt starts the private owner with a dedicated
// cleanup receipt writer. It takes ownership of receiptW, which must be non-nil.
// The observer holds the read end independently.
func StartDarwinOwnerWithCleanupReceipt(ctx context.Context, absoluteWorkerPath string, opts SupervisorOptions, receiptW *os.File) (*DarwinOwnerClient, error) {
	if receiptW == nil {
		return nil, errOwnerClient
	}
	return startDarwinOwner(ctx, absoluteWorkerPath, opts, receiptW, false)
}

// StartDarwinOwner starts the private owner and waits for its endpoint.
func StartDarwinOwner(ctx context.Context, absoluteWorkerPath string, opts SupervisorOptions) (*DarwinOwnerClient, error) {
	return startDarwinOwner(ctx, absoluteWorkerPath, opts, nil, true)
}

func startDarwinOwner(ctx context.Context, absoluteWorkerPath string, opts SupervisorOptions, receiptW *os.File, useTracking bool) (*DarwinOwnerClient, error) {
	defer func() {
		if receiptW != nil {
			receiptW.Close()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(absoluteWorkerPath) {
		return nil, errOwnerClient
	}
	startR, startW, err := os.Pipe()
	if err != nil {
		return nil, errOwnerClient
	}
	defer startR.Close()
	defer startW.Close()
	readyR, readyW, err := os.Pipe()
	if err != nil {
		return nil, errOwnerClient
	}
	defer readyR.Close()
	defer readyW.Close()
	lifeR, lifeW, err := os.Pipe()
	if err != nil {
		return nil, errOwnerClient
	}
	defer lifeR.Close()
	transferred := false
	defer func() {
		if !transferred {
			lifeW.Close()
		}
	}()
	cmd := exec.Command(absoluteWorkerPath, "__managed-owner")
	// 停止守护进程组（含升级到 SIGKILL）时，使独立 owner 保持存活以观测 lifeline EOF 并回收其私有推理进程组。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.ExtraFiles = []*os.File{startR, readyW, lifeR}
	if receiptW != nil {
		cmd.Args = append(cmd.Args, "--cleanup-receipt")
		cmd.ExtraFiles = append(cmd.ExtraFiles, receiptW)
	} else if useTracking && ownerTracking != nil {
		cmd.Args = append(cmd.Args, "--generation-cleanup")
		cmd.ExtraFiles = append(cmd.ExtraFiles, ownerTracking)
	}
	startErr := cmd.Start()
	var operationErr error
	if receiptW != nil {
		// Only the owner may keep a writer while startup is in progress.
		operationErr = receiptW.Close()
		receiptW = nil
	}
	if startErr != nil {
		return nil, errOwnerClient
	}
	c := &DarwinOwnerClient{lifeline: lifeW, done: make(chan struct{})}
	go func() {
		if cmd.Wait() != nil {
			c.waitErr = errOwnerClient
		}
		close(c.done)
	}()
	startR.Close()
	readyW.Close()
	lifeR.Close()
	// Closing these descriptors interrupts a pending pipe operation when the
	// caller cancels. The lease remains independent after readiness succeeds.
	stop := context.AfterFunc(ctx, func() { startW.Close(); readyR.Close() })
	now := time.Now()
	if operationErr == nil {
		operationErr = startW.SetWriteDeadline(now.Add(ownerClientPipeTimeout))
	}
	if operationErr == nil {
		operationErr = readyR.SetReadDeadline(now.Add(ownerClientReadyTimeout))
	}
	if operationErr == nil {
		operationErr = WriteDarwinOwnerStart(startW, opts)
	}
	startW.Close()
	if operationErr == nil {
		c.endpoint, operationErr = ReadDarwinOwnerReady(readyR)
	}
	readyR.Close()
	stop()
	if err := ctx.Err(); err != nil {
		operationErr = err
	}
	if operationErr != nil {
		lifeW.Close()
		cleanup, cancel := context.WithTimeout(context.Background(), ownerClientPipeTimeout)
		defer cancel()
		_ = c.Wait(cleanup)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, errOwnerClient
	}
	transferred = true
	return c, nil
}

// Endpoint returns the endpoint supplied by the owner.
func (c *DarwinOwnerClient) Endpoint() Endpoint { return c.endpoint }

// Wait waits for the owner to exit; cancellation does not stop it.
func (c *DarwinOwnerClient) Wait(ctx context.Context) error {
	select {
	case <-c.done:
		return c.waitErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close releases the lifeline and waits for the owner. It may be retried.
func (c *DarwinOwnerClient) Close(ctx context.Context) error {
	c.closeOnce.Do(func() {
		if c.lifeline.Close() != nil {
			c.closeErr = errOwnerClient
		}
	})
	if err := c.Wait(ctx); err != nil {
		return err
	}
	return c.closeErr
}
