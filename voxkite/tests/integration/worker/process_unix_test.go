//go:build unix

package worker

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// procInfo is one process of the machine.
type procInfo struct {
	// pid is the process id of the process.
	pid int
	// ppid is the process id of the parent of the process.
	ppid int
	// stat is the state of the process. A process that was not reaped is a
	// zombie and its state starts with "Z".
	stat string
	// comm is the command of the process.
	comm string
}

// zombie reports whether the process waits for its reaping.
func (p procInfo) zombie() bool { return strings.HasPrefix(p.stat, "Z") }

// listChildren returns the processes whose parent is pid.
//
// The list comes from the process table of the machine, so a process that
// waits for its reaping is visible with its zombie state.
func listChildren(pid int) ([]procInfo, error) {
	out, err := exec.Command("ps", "-o", "pid=,ppid=,stat=,comm=", "-ax").Output()
	if err != nil {
		return nil, fmt.Errorf("cannot read the process table: %w", err)
	}
	var children []procInfo
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		child, err := strconv.Atoi(fields[1])
		if err != nil || child != pid {
			continue
		}
		self, err := strconv.Atoi(fields[0])
		if err != nil {
			continue
		}
		children = append(children, procInfo{
			pid:  self,
			ppid: child,
			stat: fields[2],
			comm: fields[3],
		})
	}
	return children, nil
}

// findProcess returns the process with the given id.
func findProcess(pid int) (procInfo, bool) {
	out, err := exec.Command("ps", "-o", "pid=,ppid=,stat=,comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return procInfo{}, false
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		self, err := strconv.Atoi(fields[0])
		if err != nil || self != pid {
			continue
		}
		parent, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		return procInfo{pid: self, ppid: parent, stat: fields[2], comm: fields[3]}, true
	}
	return procInfo{}, false
}

// killProcess kills the process with the given id.
//
// The signal is SIGKILL, so the process leaves without a chance to clean up:
// the test wants the death of a worker that crashed, not a graceful stop.
func killProcess(pid int) error {
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		return fmt.Errorf("cannot kill the process %d: %w", pid, err)
	}
	return nil
}

// sampleProcess returns the resident memory and the processor time of the
// process with the given id.
//
// The sample comes from the process table of the machine, so it is the real
// footprint of the worker and not an estimate of the test.
func sampleProcess(pid int) (string, error) {
	out, err := exec.Command("ps", "-o", "rss=,time=,%cpu=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return "", fmt.Errorf("cannot sample the process %d: %w", pid, err)
	}
	return strings.TrimSpace(string(out)), nil
}
