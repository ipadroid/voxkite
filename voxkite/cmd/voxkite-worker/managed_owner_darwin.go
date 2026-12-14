//go:build darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"golang.org/x/sys/unix"
)

var managedOwnerTimeout = 5 * time.Second

const managedOwnerReceiptFD = 6

func initializeOwnerTracking(args []string) error {
	if os.Getenv(llmruntime.OwnerTrackingEnv) != "1" || (len(args) > 0 && args[0] == "__managed-owner") {
		return nil
	}
	writer, err := ownerFile(llmruntime.OwnerTrackingFD, unix.O_WRONLY)
	if err != nil {
		return err
	}
	return llmruntime.InitializeDarwinOwnerTracking(writer)
}

func managedOwnerCommand(args []string, stderr io.Writer) int {
	withReceipt := len(args) == 1 && args[0] == "--cleanup-receipt"
	withTracking := len(args) == 1 && args[0] == "--generation-cleanup"
	if len(args) != 0 && !withReceipt && !withTracking {
		fmt.Fprintln(stderr, "voxkite-worker: invalid managed owner invocation")
		return exitUsage
	}
	if err := runManagedOwner(withReceipt, withTracking); err != nil {
		fmt.Fprintln(stderr, "voxkite-worker: managed owner failed")
		return exitFailure
	}
	return exitOK
}

func ownerFile(fd int, mode int) (*os.File, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return nil, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFIFO {
		return nil, errors.New("invalid descriptor")
	}
	// Darwin anonymous pipes have no filesystem device, unlike named FIFOs.
	if fd == managedOwnerReceiptFD && stat.Dev != 0 {
		return nil, errors.New("invalid receipt descriptor")
	}
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		return nil, err
	}
	if flags&unix.O_ACCMODE != mode {
		return nil, errors.New("invalid descriptor mode")
	}
	if _, err = unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
		return nil, err
	}
	if err = unix.SetNonblock(fd, true); err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), "managed owner pipe"), nil
}

func writeOwnerReady(file *os.File, endpoint llmruntime.Endpoint, timeout time.Duration) error {
	if err := file.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	return llmruntime.WriteDarwinOwnerReady(file, endpoint)
}

func runManagedOwner(withReceipt, withTracking bool) (result error) {
	// Close adopted pipes here. The command exits directly on validation failure.
	files := make([]*os.File, 3)
	defer func() {
		for _, f := range files {
			if f != nil {
				result = errors.Join(result, f.Close())
			}
		}
	}()
	for i, mode := range []int{unix.O_RDONLY, unix.O_WRONLY, unix.O_RDONLY} {
		file, err := ownerFile(3+i, mode)
		if err != nil {
			return err
		}
		files[i] = file
	}
	var receipt *os.File
	if withReceipt || withTracking {
		var err error
		receipt, err = ownerFile(managedOwnerReceiptFD, unix.O_WRONLY)
		if err != nil {
			return err
		}
		defer func() { result = errors.Join(result, receipt.Close()) }()
		if err := receipt.SetWriteDeadline(time.Time{}); err != nil {
			return err
		}
	}
	if err := files[0].SetReadDeadline(time.Now().Add(managedOwnerTimeout)); err != nil {
		return err
	}
	opts, err := llmruntime.ReadDarwinOwnerStart(files[0])
	if err != nil {
		return err
	}
	err = files[0].Close()
	files[0] = nil
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	lifeline := files[2]
	files[2] = nil
	ready := func(endpoint llmruntime.Endpoint) error {
		err := writeOwnerReady(files[1], endpoint, managedOwnerTimeout)
		closeErr := files[1].Close()
		files[1] = nil
		return errors.Join(err, closeErr)
	}
	if withTracking {
		return llmruntime.RunTrackedDarwinManagedOwner(ctx, lifeline, opts, ready, receipt)
	}
	err = llmruntime.RunDarwinManagedOwner(ctx, lifeline, opts, ready)
	if err != nil || receipt == nil {
		return err
	}
	if err := receipt.SetWriteDeadline(time.Now().Add(managedOwnerTimeout)); err != nil {
		return err
	}
	return llmruntime.WriteDarwinOwnerCleanupReceipt(receipt)
}
