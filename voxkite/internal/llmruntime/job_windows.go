//go:build windows

package llmruntime

import (
	"errors"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// windowsJob owns a non-inheritable job handle. Calls are serialized: Close
// waits for any active operation, and later operations return ERROR_INVALID_HANDLE.
// The caller retains ownership of process handles passed to assign and must keep
// them valid until assign returns. Closing the job terminates its processes.
type windowsJob struct {
	mu       sync.Mutex
	handle   windows.Handle
	closeErr error
}

func newWindowsJob() (*windowsJob, error) {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if err != nil {
		if closeErr := windows.CloseHandle(h); closeErr != nil {
			return nil, errors.Join(err, closeErr)
		}
		return nil, err
	}
	return &windowsJob{handle: h}, nil
}

func (j *windowsJob) assign(process windows.Handle) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return windows.ERROR_INVALID_HANDLE
	}
	return windows.AssignProcessToJobObject(j.handle, process)
}

func (j *windowsJob) terminate(exitCode uint32) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return windows.ERROR_INVALID_HANDLE
	}
	return windows.TerminateJobObject(j.handle, exitCode)
}

func (j *windowsJob) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle != 0 {
		j.closeErr = windows.CloseHandle(j.handle)
		j.handle = 0
	}
	return j.closeErr
}
