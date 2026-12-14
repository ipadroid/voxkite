//go:build darwin

package llmruntime

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func configureManagedCommand(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// waitManaged retains the group leader until the group has been killed, so its
// process group ID cannot be reused while a group signal is in flight.
func (p *execProcess) waitManaged() error {
	const pPID = 1
	const wExited = 0x04
	const wNoWait = 0x20
	var info [128]byte
	var errno syscall.Errno
	for {
		_, _, errno = syscall.Syscall6(syscall.SYS_WAITID, pPID, uintptr(p.cmd.Process.Pid), uintptr(unsafe.Pointer(&info[0])), wExited|wNoWait, 0, 0)
		if errno != syscall.EINTR {
			break
		}
	}
	p.groupMu.Lock()
	// The waiter now owns the remaining group cleanup. Disable concurrent
	// signals before Wait can release the PID.
	p.groupSignalsDisabled = true
	p.groupMu.Unlock()

	if errno != 0 {
		// Ownership of the group cannot be proven on the error path. Use the
		// direct process handle to bound recovery without signaling a PGID.
		p.groupErr = fmt.Errorf("observe managed process exit: %w", errno)
		if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			p.groupErr = errors.Join(p.groupErr, err)
		}
	} else if err := p.killExitedGroup(); err != nil {
		p.groupErr = fmt.Errorf("retire managed process group: %w", err)
	}
	return p.cmd.Wait()
}

func (p *execProcess) killExitedGroup() error {
	pid := p.cmd.Process.Pid
	deadline := time.Now().Add(terminationTimeout)
	for {
		signalErr := syscall.Kill(-pid, syscall.SIGKILL)
		if signalErr != nil && !errors.Is(signalErr, syscall.EPERM) && !errors.Is(signalErr, syscall.ESRCH) {
			return signalErr
		}
		active, err := managedGroupActive(pid)
		switch {
		case err != nil:
			return errors.Join(signalErr, err)
		case !active:
			return nil
		case signalErr != nil:
			return signalErr
		case !time.Now().Before(deadline):
			return fmt.Errorf("managed process group still has active members: %w", errExitWaitTimeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func managedGroupActive(pgid int) (bool, error) {
	// Darwin excludes zombies when signaling a group, and may return EPERM
	// when all members are zombies. Inspect group membership while the
	// unreaped session leader still reserves the group ID.
	const zombie = 5 // SZOMB from <sys/proc.h>.
	processes, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", pgid)
	if err != nil {
		return false, fmt.Errorf("inspect managed process group: %w", err)
	}
	for _, process := range processes {
		if process.Proc.P_stat != zombie {
			return true, nil
		}
	}
	return false, nil
}

func (p *execProcess) signalGroup(sig syscall.Signal) error {
	p.groupMu.Lock()
	defer p.groupMu.Unlock()
	if p.groupSignalsDisabled {
		return nil
	}
	pid := p.cmd.Process.Pid
	err := syscall.Kill(-pid, sig)
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ESRCH) {
		active, inspectErr := managedGroupActive(pid)
		if inspectErr == nil && !active {
			return nil
		}
		return errors.Join(err, inspectErr)
	}
	return err
}

func (p *execProcess) stopManaged() error {
	err := p.signalGroup(syscall.SIGTERM)
	if err != nil {
		err = errors.Join(err, p.signalGroup(syscall.SIGKILL))
	}
	if waitForExit(p.done, terminationTimeout) == nil {
		return err
	}
	err = errors.Join(err, p.signalGroup(syscall.SIGKILL))
	return errors.Join(err, waitForExit(p.done, terminationTimeout))
}
