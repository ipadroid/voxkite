//go:build !unix

package worker

import "fmt"

// procInfo is one process of the machine.
type procInfo struct {
	// pid is the process id of the process.
	pid int
	// ppid is the process id of the parent of the process.
	ppid int
	// stat is the state of the process.
	stat string
	// comm is the command of the process.
	comm string
}

// zombie reports whether the process waits for its reaping.
//
// The state of a process is not read on this platform, so the report is
// always false.
func (p procInfo) zombie() bool { return false }

// listChildren returns the processes whose parent is pid.
//
// The platform offers no portable process table to the test, so the list is
// empty.
func listChildren(pid int) ([]procInfo, error) {
	return nil, fmt.Errorf("the process table is not available on this platform")
}

// findProcess returns the process with the given id.
//
// The platform offers no portable process table to the test, so the process
// is never found.
func findProcess(pid int) (procInfo, bool) { return procInfo{}, false }

// killProcess kills the process with the given id.
//
// The platform offers no portable way to signal a process, so the call
// fails.
func killProcess(pid int) error {
	return fmt.Errorf("a process cannot be killed on this platform")
}

// sampleProcess returns the resident memory and the processor time of the
// process with the given id.
//
// The platform offers no portable process table to the test, so the sample
// fails.
func sampleProcess(pid int) (string, error) {
	return "", fmt.Errorf("the process table is not available on this platform")
}
