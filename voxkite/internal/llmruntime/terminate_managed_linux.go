//go:build linux

package llmruntime

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func configureManagedCommand(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// Observe exit without reaping: the leader reserves the PGID until group
// cleanup finishes, and cmd.Wait remains the only reaper.
func (p *execProcess) waitManaged() error {
	var info unix.Siginfo
	var err error
	for {
		err = unix.Waitid(unix.P_PID, p.cmd.Process.Pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	p.groupMu.Lock()
	p.groupSignalsDisabled = true
	p.groupMu.Unlock()
	if err != nil {
		p.groupErr = fmt.Errorf("observe managed process exit: %w", err)
		if killErr := p.cmd.Process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
			p.groupErr = errors.Join(p.groupErr, killErr)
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
		err := syscall.Kill(-pid, syscall.SIGKILL)
		if err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		active, inspectErr := managedGroupActive(pid)
		if inspectErr != nil {
			return inspectErr
		}
		if !active {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("managed process group still has active members: %w", errExitWaitTimeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Zombies cannot execute and may remain until their new parent reaps them.
func managedGroupActive(pgid int) (bool, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, fmt.Errorf("inspect managed process group: %w", err)
	}
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("inspect process %s: %w", entry.Name(), err)
		}
		end := strings.LastIndexByte(string(data), ')')
		if end < 0 {
			return false, fmt.Errorf("invalid process stat for %s", entry.Name())
		}
		fields := strings.Fields(string(data[end+1:]))
		if len(fields) < 3 {
			return false, fmt.Errorf("invalid process stat for %s", entry.Name())
		}
		group, err := strconv.Atoi(fields[2])
		if err != nil {
			return false, fmt.Errorf("invalid process group for %s: %w", entry.Name(), err)
		}
		if group == pgid && fields[0] != "Z" && fields[0] != "X" {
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
	err := syscall.Kill(-p.cmd.Process.Pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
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
