//go:build darwin || linux

package main

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

type unixListenTerminal struct{ fd int }

func openListenTerminal() (listenTerminal, error) {
	fd, err := syscall.Open("/dev/tty", syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, speech.WrapError(speech.CodeInvalidArgument, err, "no controlling terminal; use --duration")
	}
	return unixListenTerminal{fd: fd}, nil
}

func (t unixListenTerminal) Close() error { return syscall.Close(t.fd) }

func (t unixListenTerminal) Wait(ctx context.Context) error {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	var b [128]byte
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, e := syscall.Read(t.fd, b[:])
		if n < 0 {
			n = 0
		}
		for _, ch := range b[:n] {
			if ch == '\n' || ch == '\r' {
				return nil
			}
		}
		if e != nil && !errors.Is(e, syscall.EAGAIN) && !errors.Is(e, syscall.EINTR) {
			return speech.WrapError(speech.CodeUnavailable, e, "could not read the controlling terminal")
		}
		if n == 0 && e == nil {
			return speech.WrapError(speech.CodeUnavailable, os.ErrClosed, "the controlling terminal closed")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
