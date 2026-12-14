//go:build windows

package ipc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// The Windows constants of the named pipe transport.
const (
	// pipeAccessDuplex opens the pipe for reading and writing.
	pipeAccessDuplex = 0x00000003
	// fileFlagFirstPipeInstance makes the first instance of a pipe name
	// fail when another server already serves the name.
	fileFlagFirstPipeInstance = 0x00080000
	// pipeTypeByte and pipeReadModeByte and pipeWait are the mode of the
	// pipe: a byte stream that is read synchronously.
	pipeTypeByte     = 0x00000000
	pipeReadModeByte = 0x00000000
	pipeWait         = 0x00000000
	// pipeUnlimitedInstances is the number of instances of a pipe name.
	pipeUnlimitedInstances = 255
	// genericRead and genericWrite are the access rights of the client.
	genericRead  = 0x80000000
	genericWrite = 0x40000000
	// openExisting opens the pipe instance of an existing server.
	openExisting = 3
	// invalidHandleValue marks a failed handle.
	invalidHandleValue = ^uintptr(0)
	// errorPipeConnected is the answer of ConnectNamedPipe when the
	// client connected before the call.
	errorPipeConnected = 535
	// errorBrokenPipe is the error of a pipe whose peer is gone.
	errorBrokenPipe = 109
	// errorPipeNotConnected is the error of a pipe without a peer.
	errorPipeNotConnected = 233
	// errorAccessDenied is the error of a refused access.
	errorAccessDenied = 5
	// errorFileNotFound is the error of a pipe name without a server.
	errorFileNotFound = 2
	// processQueryLimitedInformation opens a process for its token.
	processQueryLimitedInformation = 0x1000
	// tokenQuery opens a token for the query of its user.
	tokenQuery = 0x0008
	// tokenUser selects the user of a token.
	tokenUser = 1
	// sddlRevision1 is the revision of the security descriptor string.
	sddlRevision1 = 1
	// namedPipeSDDL restricts the pipe to the user that created it.
	namedPipeSDDL = "D:P(A;;GA;;;OW)"
	// namedPipeBufferBytes is the size of the buffer of the pipe.
	namedPipeBufferBytes = 64 * 1024
)

// The Windows procedures of the named pipe transport.
var (
	kernel32Pipe = syscall.NewLazyDLL("kernel32.dll")
	advapi32Pipe = syscall.NewLazyDLL("advapi32.dll")

	procCreateNamedPipe             = kernel32Pipe.NewProc("CreateNamedPipeW")
	procConnectNamedPipe            = kernel32Pipe.NewProc("ConnectNamedPipe")
	procDisconnectNamedPipe         = kernel32Pipe.NewProc("DisconnectNamedPipe")
	procCreateFile                  = kernel32Pipe.NewProc("CreateFileW")
	procCloseHandle                 = kernel32Pipe.NewProc("CloseHandle")
	procReadFile                    = kernel32Pipe.NewProc("ReadFile")
	procWriteFile                   = kernel32Pipe.NewProc("WriteFile")
	procGetNamedPipeClientProcessID = kernel32Pipe.NewProc("GetNamedPipeClientProcessId")
	procGetCurrentProcess           = kernel32Pipe.NewProc("GetCurrentProcess")
	procOpenProcess                 = kernel32Pipe.NewProc("OpenProcess")
	procOpenProcessToken            = advapi32Pipe.NewProc("OpenProcessToken")
	procGetTokenInformation         = advapi32Pipe.NewProc("GetTokenInformation")
	procConvertStringSDDL           = advapi32Pipe.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	procLocalFree                   = kernel32Pipe.NewProc("LocalFree")
)

// NamedPipeTransportOptions configures a NamedPipeTransport.
type NamedPipeTransportOptions struct {
	// PipeName is the name of the named pipe. An empty name selects a
	// generated name.
	PipeName string
}

// NamedPipeTransport carries worker traffic over a Windows named pipe.
//
// The access control list of the pipe only allows the user that created it
// and the identity of the client is checked with the process id of the pipe
// and the token of that process.
type NamedPipeTransport struct {
	pipeName string
}

// NewNamedPipeTransport creates a Windows named pipe transport.
//
// An empty pipe name selects a generated name.
func NewNamedPipeTransport(opts NamedPipeTransportOptions) (*NamedPipeTransport, error) {
	name := opts.PipeName
	if name == "" {
		generated, err := namedPipeRandomName()
		if err != nil {
			return nil, err
		}
		name = generated
	}
	return &NamedPipeTransport{pipeName: name}, nil
}

// PipeName returns the name of the named pipe.
func (t *NamedPipeTransport) PipeName() string {
	return t.pipeName
}

// Listen creates the worker side of the transport.
func (t *NamedPipeTransport) Listen(ctx context.Context) (Listener, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, transportContextError(err)
	}
	handle, err := namedPipeCreate(t.pipeName, true)
	if err != nil {
		return nil, err
	}
	return &namedPipeListener{transport: t, handle: handle}, nil
}

// Dial creates the supervisor side of the transport.
func (t *NamedPipeTransport) Dial(ctx context.Context) (PeerConn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, transportContextError(err)
	}
	name, err := syscall.UTF16PtrFromString(t.pipeName)
	if err != nil {
		return nil, speech.WrapError(speech.CodeInvalidArgument, err, "the pipe name is not valid")
	}
	handle, _, callErr := procCreateFile.Call(
		uintptr(unsafe.Pointer(name)),
		uintptr(genericRead|genericWrite),
		0,
		0,
		uintptr(openExisting),
		0,
		0,
	)
	if callErr != syscall.Errno(0) {
		switch callErr {
		case syscall.Errno(errorFileNotFound):
			return nil, speech.NewError(speech.CodeUnavailable,
				"the named pipe %q has no server", t.pipeName)
		case syscall.Errno(errorAccessDenied):
			return nil, speech.NewError(speech.CodeForbidden,
				"the named pipe %q refused the access", t.pipeName)
		default:
			return nil, speech.WrapError(speech.CodeUnavailable, callErr, "cannot open the named pipe")
		}
	}
	peer, err := namedPipePeerOfHandle(syscall.Handle(handle))
	if err != nil {
		namedPipeCloseHandle(syscall.Handle(handle))
		return nil, err
	}
	return &namedPipeConn{handle: syscall.Handle(handle), peer: peer}, nil
}

// namedPipeListener accepts the connections of a named pipe.
type namedPipeListener struct {
	transport *NamedPipeTransport
	// handle is the pipe instance that waits for the next client.
	handle syscall.Handle
	// rejected counts the clients that were refused.
	rejected atomic.Int64
	// closed records that the listener was closed.
	closed atomic.Bool
	// mu guards handle.
	mu sync.Mutex
}

// Accept waits for the next client.
//
// The client is refused when its process does not belong to the user that
// created the pipe.
func (l *namedPipeListener) Accept(ctx context.Context) (PeerConn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, transportContextError(err)
		}
		l.mu.Lock()
		handle := l.handle
		l.mu.Unlock()
		if handle == 0 {
			return nil, speech.NewError(speech.CodeUnavailable, "the listener is closed")
		}
		if err := namedPipeConnect(ctx, handle); err != nil {
			return nil, err
		}
		peer, err := namedPipePeerOfHandle(handle)
		if err != nil {
			namedPipeCloseHandle(handle)
			l.rejected.Add(1)
			continue
		}
		expected, err := namedPipeCurrentUserRID()
		if err != nil {
			namedPipeCloseHandle(handle)
			return nil, err
		}
		if peer.UID != expected {
			namedPipeCloseHandle(handle)
			l.rejected.Add(1)
			continue
		}
		next, err := namedPipeCreate(l.transport.pipeName, false)
		if err != nil {
			namedPipeCloseHandle(handle)
			return nil, err
		}
		l.mu.Lock()
		l.handle = next
		l.mu.Unlock()
		return &namedPipeConn{handle: handle, peer: peer}, nil
	}
}

// Rejected returns the number of clients that were refused.
func (l *namedPipeListener) Rejected() int64 {
	return l.rejected.Load()
}

// Addr returns the name of the named pipe.
func (l *namedPipeListener) Addr() string {
	return l.transport.pipeName
}

// Close stops the listener.
//
// It is idempotent.
func (l *namedPipeListener) Close() error {
	if !l.closed.CompareAndSwap(false, true) {
		return nil
	}
	l.mu.Lock()
	handle := l.handle
	l.handle = 0
	l.mu.Unlock()
	if handle != 0 {
		namedPipeCloseHandle(handle)
	}
	return nil
}

// namedPipeConn is one connection of a named pipe.
type namedPipeConn struct {
	handle syscall.Handle
	peer   PeerInfo
	// closed records that the connection was closed.
	closed atomic.Bool
}

// Read reads from the pipe.
func (c *namedPipeConn) Read(p []byte) (int, error) {
	if c.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	var read uint32
	err := namedPipeReadFile(c.handle, p, &read)
	if err != nil {
		return 0, err
	}
	return int(read), nil
}

// Write writes to the pipe.
func (c *namedPipeConn) Write(p []byte) (int, error) {
	if c.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	var written uint32
	err := namedPipeWriteFile(c.handle, p, &written)
	if err != nil {
		return 0, err
	}
	return int(written), nil
}

// Close closes the pipe.
func (c *namedPipeConn) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	namedPipeCloseHandle(c.handle)
	return nil
}

// Peer returns the credentials of the client of the pipe.
func (c *namedPipeConn) Peer() (PeerInfo, error) {
	return c.peer, nil
}

// namedPipeSecurityAttributes is the Windows SECURITY_ATTRIBUTES structure.
type namedPipeSecurityAttributes struct {
	Length        uint32
	Descriptor    *byte
	InheritHandle uint32
}

// namedPipeCreate creates an instance of a named pipe.
//
// The access control list of the pipe only allows the user that creates it.
// The first instance of a name fails when another server already serves the
// name.
func namedPipeCreate(name string, first bool) (syscall.Handle, error) {
	descriptor, freeDescriptor, err := namedPipeSecurityDescriptor()
	if err != nil {
		return 0, err
	}
	defer freeDescriptor()

	attributes := namedPipeSecurityAttributes{
		Length:        uint32(unsafe.Sizeof(namedPipeSecurityAttributes{})),
		Descriptor:    descriptor,
		InheritHandle: 0,
	}
	pipeName, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, speech.WrapError(speech.CodeInvalidArgument, err, "the pipe name is not valid")
	}
	openMode := uintptr(pipeAccessDuplex)
	if first {
		openMode |= fileFlagFirstPipeInstance
	}
	handle, _, callErr := procCreateNamedPipe.Call(
		uintptr(unsafe.Pointer(pipeName)),
		openMode,
		uintptr(pipeTypeByte|pipeReadModeByte|pipeWait),
		uintptr(pipeUnlimitedInstances),
		uintptr(namedPipeBufferBytes),
		uintptr(namedPipeBufferBytes),
		0,
		uintptr(unsafe.Pointer(&attributes)),
	)
	if callErr != syscall.Errno(0) {
		return 0, speech.WrapError(speech.CodeUnavailable, callErr, "cannot create the named pipe")
	}
	return syscall.Handle(handle), nil
}

// namedPipeSecurityDescriptor builds the security descriptor of the pipe.
//
// It only allows the user that owns the pipe.
func namedPipeSecurityDescriptor() (*byte, func(), error) {
	sddl, err := syscall.UTF16PtrFromString(namedPipeSDDL)
	if err != nil {
		return nil, func() {}, speech.WrapError(speech.CodeInvalidArgument, err, "the security descriptor is not valid")
	}
	var descriptor unsafe.Pointer
	ret, _, callErr := procConvertStringSDDL.Call(
		uintptr(unsafe.Pointer(sddl)),
		uintptr(sddlRevision1),
		uintptr(unsafe.Pointer(&descriptor)),
		0,
	)
	if ret == 0 {
		return nil, func() {}, speech.WrapError(speech.CodeInternal, callErr, "cannot build the security descriptor")
	}
	release := func() {
		if descriptor != nil {
			procLocalFree.Call(uintptr(descriptor))
		}
	}
	return (*byte)(descriptor), release, nil
}

// namedPipeConnect waits for a client of the pipe.
//
// A cancelled context closes the pipe instance, which ends the wait.
func namedPipeConnect(ctx context.Context, handle syscall.Handle) error {
	stop := make(chan struct{})
	var finished atomic.Bool
	watchdog := sync.WaitGroup{}
	watchdog.Add(1)
	go func() {
		defer watchdog.Done()
		select {
		case <-ctx.Done():
			if !finished.Load() {
				namedPipeCloseHandle(handle)
			}
		case <-stop:
		}
	}()
	defer func() {
		finished.Store(true)
		close(stop)
		watchdog.Wait()
	}()

	ret, _, callErr := procConnectNamedPipe.Call(uintptr(handle), 0)
	if ret == 0 && callErr != syscall.Errno(errorPipeConnected) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return transportContextError(ctxErr)
		}
		return speech.WrapError(speech.CodeUnavailable, callErr, "cannot accept a named pipe client")
	}
	return nil
}

// namedPipePeerOfHandle returns the credentials of the client of the pipe.
//
// The process id comes from the pipe itself, the user id from the token of
// the client process.
func namedPipePeerOfHandle(handle syscall.Handle) (PeerInfo, error) {
	var pid uint32
	ret, _, callErr := procGetNamedPipeClientProcessID.Call(uintptr(handle), uintptr(unsafe.Pointer(&pid)))
	if ret == 0 {
		return PeerInfo{}, speech.WrapError(speech.CodeInternal, callErr, "cannot read the client process id")
	}
	info := PeerInfo{PID: int(pid)}
	rid, err := namedPipeProcessUserRID(int(pid))
	if err != nil {
		return PeerInfo{}, err
	}
	info.UID = rid
	return info, nil
}

// namedPipeCurrentUserRID returns the local identifier of the user of the
// current process.
func namedPipeCurrentUserRID() (int, error) {
	process, _, _ := procGetCurrentProcess.Call()
	token, err := namedPipeOpenToken(syscall.Handle(process))
	if err != nil {
		return 0, err
	}
	defer namedPipeCloseHandle(token)
	return namedPipeTokenUserRID(token)
}

// namedPipeProcessUserRID returns the local identifier of the user of a
// process.
func namedPipeProcessUserRID(pid int) (int, error) {
	process, _, callErr := procOpenProcess.Call(uintptr(processQueryLimitedInformation), 0, uintptr(pid))
	if callErr != syscall.Errno(0) {
		return 0, speech.WrapError(speech.CodeForbidden, callErr, "cannot read the client process")
	}
	defer namedPipeCloseHandle(syscall.Handle(process))
	token, err := namedPipeOpenToken(syscall.Handle(process))
	if err != nil {
		return 0, err
	}
	defer namedPipeCloseHandle(token)
	return namedPipeTokenUserRID(token)
}

// namedPipeOpenToken opens the token of a process.
func namedPipeOpenToken(process syscall.Handle) (syscall.Handle, error) {
	var token syscall.Handle
	ret, _, callErr := procOpenProcessToken.Call(uintptr(process), uintptr(tokenQuery), uintptr(unsafe.Pointer(&token)))
	if ret == 0 {
		return 0, speech.WrapError(speech.CodeForbidden, callErr, "cannot open the process token")
	}
	return token, nil
}

// namedPipeTokenUserRID returns the local identifier of the user of a token.
func namedPipeTokenUserRID(token syscall.Handle) (int, error) {
	var size uint32
	procGetTokenInformation.Call(uintptr(token), uintptr(tokenUser), 0, 0, uintptr(unsafe.Pointer(&size)))
	if size == 0 {
		return 0, speech.NewError(speech.CodeInternal, "the token does not report its user")
	}
	buffer := make([]byte, size)
	ret, _, callErr := procGetTokenInformation.Call(
		uintptr(token),
		uintptr(tokenUser),
		uintptr(unsafe.Pointer(&buffer[0])),
		uintptr(size),
		uintptr(unsafe.Pointer(&size)),
	)
	if ret == 0 {
		return 0, speech.WrapError(speech.CodeInternal, callErr, "cannot read the token user")
	}
	// The buffer holds a TOKEN_USER structure whose first field is the
	// SID_AND_ATTRIBUTES of the user. The security identifier is the first
	// field of that structure.
	if len(buffer) < 8 {
		return 0, speech.NewError(speech.CodeInternal, "the token user is malformed")
	}
	return namedPipeSIDRID(&buffer[0])
}

// namedPipeSIDRID returns the last sub authority of a security identifier.
//
// The last sub authority of a user identifier is its local identifier.
func namedPipeSIDRID(sid *byte) (int, error) {
	base := unsafe.Pointer(sid)
	count := *(*byte)(unsafe.Pointer(uintptr(base) + 1))
	if count == 0 {
		return 0, speech.NewError(speech.CodeInternal, "the security identifier has no sub authority")
	}
	value := *(*uint32)(unsafe.Pointer(uintptr(base) + 8 + uintptr(count-1)*4))
	return int(value), nil
}

// namedPipeReadFile reads from the pipe.
func namedPipeReadFile(handle syscall.Handle, p []byte, read *uint32) error {
	if len(p) == 0 {
		return nil
	}
	ret, _, callErr := procReadFile.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(&p[0])),
		uintptr(len(p)),
		uintptr(unsafe.Pointer(read)),
		0,
	)
	if ret == 0 {
		return namedPipeIOError(callErr)
	}
	return nil
}

// namedPipeWriteFile writes to the pipe.
func namedPipeWriteFile(handle syscall.Handle, p []byte, written *uint32) error {
	if len(p) == 0 {
		return nil
	}
	ret, _, callErr := procWriteFile.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(&p[0])),
		uintptr(len(p)),
		uintptr(unsafe.Pointer(written)),
		0,
	)
	if ret == 0 {
		return namedPipeIOError(callErr)
	}
	return nil
}

// namedPipeIOError maps a pipe error to the typed error of the contract.
func namedPipeIOError(err error) error {
	switch {
	case errors.Is(err, syscall.Errno(errorBrokenPipe)), errors.Is(err, syscall.Errno(errorPipeNotConnected)):
		return io.EOF
	default:
		return speech.WrapError(speech.CodeUnavailable, err, "the named pipe failed")
	}
}

// namedPipeCloseHandle closes a Windows handle.
func namedPipeCloseHandle(handle syscall.Handle) {
	if handle == 0 {
		return
	}
	procCloseHandle.Call(uintptr(handle))
}

// namedPipeRandomName returns the name of a generated named pipe.
func namedPipeRandomName() (string, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", speech.WrapError(speech.CodeInternal, err, "cannot generate a pipe name")
	}
	return `\\.\pipe\voxkite-` + hex.EncodeToString(buf), nil
}
