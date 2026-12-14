// Command peercred verifies that the credentials of the peer of a Unix
// domain socket can be read on this platform.
//
// The probe is an experiment of the packaging task G00C-3. It is never part
// of the product build.
//
// The probe runs two kinds of checks:
//
//   - The raw check reads the credentials of the peer of a real socket with
//     the LOCAL_PEERCRED socket option of macOS and with the getpeereid
//     function of the C library. The check uses a child process, so the
//     peer really is another process with another process id.
//
//   - The transport check uses the Unix domain socket transport of the
//     product (pkg/protocol/ipc) and reports the credentials that it hands
//     to its caller. The transport is only used, never modified.
//
// The probe writes one JSON object to its standard output.
//
// The exit code is 0 when every check passed, 1 when a check failed and 3
// when the platform does not report the credentials of a socket peer. The
// probe runs no check on such a platform, so it never reports a pass there.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// childMode selects what the child process does.
type childMode string

const (
	// childRaw connects to the socket with a plain net.Dial.
	childRaw childMode = "raw"
	// childTransport connects to the socket with the transport of the
	// product.
	childTransport childMode = "transport"
	// childTransportWrongUID connects to the socket with the transport of
	// the product and expects another user than the one of the server.
	childTransportWrongUID childMode = "transport-wrong-uid"
)

// peerCredential holds the credentials of the peer of a socket.
type peerCredential struct {
	// UID is the user id of the peer.
	UID int
	// PID is the process id of the peer.
	PID int
	// NGroups is the number of groups of the peer.
	NGroups int
}

// peerReport is the report of the child process.
type peerReport struct {
	// PeerUID is the user id that the child read from the server.
	PeerUID int `json:"peer_uid"`
	// PeerPID is the process id that the child read from the server.
	PeerPID int `json:"peer_pid"`
	// ErrorCode is the code of the error that the child ran into.
	ErrorCode string `json:"error_code,omitempty"`
	// Error is the message of that error.
	Error string `json:"error,omitempty"`
}

// check is the result of one check.
type check struct {
	// Name identifies the check.
	Name string `json:"name"`
	// OK reports whether the check passed.
	OK bool `json:"ok"`
	// Detail describes the observation.
	Detail string `json:"detail"`
	// Expected is the value that the probe expected.
	Expected string `json:"expected,omitempty"`
	// Observed is the value that the probe observed.
	Observed string `json:"observed,omitempty"`
}

// report is the machine readable result of the probe.
type report struct {
	UID       int      `json:"uid"`
	PID       int      `json:"pid"`
	Supported bool     `json:"supported"`
	Checks    []check  `json:"checks"`
	Notes     []string `json:"notes,omitempty"`
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "child" {
		childMain(childMode(os.Args[2]), os.Args[3])
		return
	}
	res := runChecks()
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(res); err != nil {
		fmt.Fprintf(os.Stderr, "peercred: cannot write the report: %v\n", err)
		os.Exit(2)
	}
	if !res.Supported {
		// No check ran, so a zero exit code would read as a pass.
		os.Exit(3)
	}
	failed := 0
	for _, c := range res.Checks {
		if !c.OK {
			failed++
		}
	}
	if failed != 0 {
		os.Exit(1)
	}
}

// runChecks runs every check of the probe.
func runChecks() report {
	res := report{
		UID:       os.Getuid(),
		PID:       os.Getpid(),
		Supported: peerCredentialsSupported,
	}
	if !peerCredentialsSupported {
		res.Notes = append(res.Notes, "this platform does not report the credentials of a socket peer")
		return res
	}

	// The check on a socket pair needs no child process, because both ends
	// belong to this process.
	res.Checks = append(res.Checks, socketPairChecks()...)

	// The checks on a real socket use a child process, so that the peer
	// really is another process.
	dir, err := os.MkdirTemp("", "vx-peercred-")
	if err != nil {
		res.Notes = append(res.Notes, "cannot create the socket directory: "+err.Error())
		return res
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0o700); err != nil {
		res.Notes = append(res.Notes, "cannot set the mode of the socket directory: "+err.Error())
		return res
	}

	res.Checks = append(res.Checks, realSocketChecks(dir)...)
	res.Checks = append(res.Checks, transportChecks(dir)...)
	return res
}

// socketPairChecks reads the credentials of the peer of a socket pair.
//
// Both ends of the pair belong to this process, so the credentials must be
// the ones of this process.
func socketPairChecks() []check {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return []check{{Name: "socketpair.open", OK: false, Detail: err.Error()}}
	}
	local := os.NewFile(uintptr(fds[0]), "local")
	remote := os.NewFile(uintptr(fds[1]), "remote")
	defer local.Close()
	defer remote.Close()

	localConn, err := net.FileConn(local)
	if err != nil {
		return []check{{Name: "socketpair.open", OK: false, Detail: err.Error()}}
	}
	defer localConn.Close()
	remoteConn, err := net.FileConn(remote)
	if err != nil {
		return []check{{Name: "socketpair.open", OK: false, Detail: err.Error()}}
	}
	defer remoteConn.Close()

	unixConn, ok := localConn.(*net.UnixConn)
	if !ok {
		return []check{{Name: "socketpair.open", OK: false, Detail: "the connection is not a Unix socket"}}
	}

	cred, err := readLocalPeerCred(unixConn)
	if err != nil {
		return []check{{Name: "socketpair.local_peercred", OK: false, Detail: err.Error()}}
	}
	euid, egid, err := peerEID(unixConn)
	if err != nil {
		return []check{{Name: "socketpair.local_peercred", OK: false, Detail: err.Error()}}
	}
	return []check{
		{
			Name:     "socketpair.local_peercred",
			OK:       cred.UID == os.Getuid(),
			Detail:   "LOCAL_PEERCRED on a socket pair",
			Expected: fmt.Sprintf("uid=%d", os.Getuid()),
			Observed: fmt.Sprintf("uid=%d pid=%d groups=%d", cred.UID, cred.PID, cred.NGroups),
		},
		{
			Name:     "socketpair.getpeereid",
			OK:       euid == os.Getuid(),
			Detail:   "getpeereid on a socket pair",
			Expected: fmt.Sprintf("euid=%d", os.Getuid()),
			Observed: fmt.Sprintf("euid=%d egid=%d", euid, egid),
		},
	}
}

// realSocketChecks reads the credentials of a child process that connects to
// a real Unix domain socket.
func realSocketChecks(dir string) []check {
	path := filepath.Join(dir, "raw.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		return []check{{Name: "uds.accept", OK: false, Detail: err.Error()}}
	}
	defer listener.Close()
	if err := os.Chmod(path, 0o600); err != nil {
		return []check{{Name: "uds.accept", OK: false, Detail: err.Error()}}
	}

	child, err := startChild(childRaw, path)
	if err != nil {
		return []check{{Name: "uds.accept", OK: false, Detail: err.Error()}}
	}
	defer child.stop()

	conn, err := listener.Accept()
	if err != nil {
		return []check{{Name: "uds.accept", OK: false, Detail: err.Error()}}
	}
	defer conn.Close()
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return []check{{Name: "uds.accept", OK: false, Detail: "the connection is not a Unix socket"}}
	}

	cred, err := readLocalPeerCred(unixConn)
	if err != nil {
		return []check{{Name: "uds.local_peercred", OK: false, Detail: err.Error()}}
	}
	euid, egid, err := peerEID(unixConn)
	if err != nil {
		return []check{{Name: "uds.local_peercred", OK: false, Detail: err.Error()}}
	}

	checks := []check{
		{
			Name:     "uds.local_peercred_uid",
			OK:       cred.UID == os.Getuid(),
			Detail:   "LOCAL_PEERCRED of the child on a real socket",
			Expected: fmt.Sprintf("uid=%d", os.Getuid()),
			Observed: fmt.Sprintf("uid=%d", cred.UID),
		},
		{
			Name:     "uds.local_peercred_pid",
			OK:       cred.PID == child.pid,
			Detail:   "LOCAL_PEERPID of the child on a real socket",
			Expected: fmt.Sprintf("pid=%d", child.pid),
			Observed: fmt.Sprintf("pid=%d", cred.PID),
		},
		{
			Name:     "uds.getpeereid",
			OK:       euid == os.Getuid(),
			Detail:   "getpeereid of the child on a real socket",
			Expected: fmt.Sprintf("euid=%d", os.Getuid()),
			Observed: fmt.Sprintf("euid=%d egid=%d", euid, egid),
		},
	}
	return checks
}

// transportChecks uses the Unix domain socket transport of the product and
// reports the credentials that it hands to its caller.
//
// The transport is used as it is, the probe never changes it.
func transportChecks(dir string) []check {
	var checks []check

	// The worker side of the transport.
	transport, err := ipc.NewUDSTransport(ipc.UDSTransportOptions{Directory: dir})
	if err != nil {
		return []check{{Name: "transport.listen", OK: false, Detail: err.Error()}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	listener, err := transport.Listen(ctx)
	if err != nil {
		return []check{{Name: "transport.listen", OK: false, Detail: err.Error()}}
	}
	defer listener.Close()

	child, err := startChild(childTransport, transport.SocketPath())
	if err != nil {
		return []check{{Name: "transport.dial", OK: false, Detail: err.Error()}}
	}
	defer child.stop()

	accepted, err := listener.Accept(ctx)
	if err != nil {
		return []check{{Name: "transport.accept", OK: false, Detail: err.Error()}}
	}
	defer accepted.Close()

	peer, err := accepted.Peer()
	if err != nil {
		return []check{{Name: "transport.peer", OK: false, Detail: err.Error()}}
	}
	socketMode, dirMode := "", ""
	socketOK := false
	if info, err := os.Stat(transport.SocketPath()); err == nil {
		socketMode = fmt.Sprintf("%04o socket=%v", info.Mode().Perm(), info.Mode()&os.ModeSocket != 0)
		socketOK = info.Mode().Perm() == 0o600 && info.Mode()&os.ModeSocket != 0
	}
	if info, err := os.Stat(transport.Directory()); err == nil {
		dirMode = fmt.Sprintf("%04o", info.Mode().Perm())
	}
	checks = append(checks,
		check{
			Name:     "transport.socket_mode",
			OK:       socketOK,
			Detail:   "the mode of the socket file and of its directory",
			Expected: "socket 0600 directory 0700",
			Observed: "socket " + socketMode + " directory " + dirMode,
		},
		check{
			Name:     "transport.peer_uid",
			OK:       peer.UID == os.Getuid(),
			Detail:   "the user id that the transport reports for the peer",
			Expected: fmt.Sprintf("uid=%d", os.Getuid()),
			Observed: fmt.Sprintf("uid=%d", peer.UID),
		},
		check{
			Name:     "transport.peer_pid",
			OK:       peer.PID == child.pid,
			Detail:   "the process id that the transport reports for the peer",
			Expected: fmt.Sprintf("pid=%d", child.pid),
			Observed: fmt.Sprintf("pid=%d", peer.PID),
		},
	)

	// The supervisor side of the transport: the child reports the
	// credentials of the server.
	childReport := child.report()
	checks = append(checks,
		check{
			Name:     "transport.dial_peer_uid",
			OK:       childReport.PeerUID == os.Getuid(),
			Detail:   "the user id that the transport reports for the server",
			Expected: fmt.Sprintf("uid=%d", os.Getuid()),
			Observed: fmt.Sprintf("uid=%d", childReport.PeerUID),
		},
		check{
			Name:     "transport.dial_peer_pid",
			OK:       childReport.PeerPID == os.Getpid(),
			Detail:   "the process id that the transport reports for the server",
			Expected: fmt.Sprintf("pid=%d", os.Getpid()),
			Observed: fmt.Sprintf("pid=%d", childReport.PeerPID),
		},
	)

	// The transport must refuse a peer whose user differs from the
	// expected one.
	checks = append(checks, transportRejectsChecks(dir)...)
	return checks
}

// transportRejectsChecks verifies that the transport refuses a peer of
// another user.
//
// The probe cannot change its own user, so it asks the transport to expect
// a user that is not the user of the probe. The connection of the peer must
// be refused on both ends.
func transportRejectsChecks(dir string) []check {
	var checks []check

	// The worker expects another user and must refuse the peer.
	transport, err := ipc.NewUDSTransport(ipc.UDSTransportOptions{
		Directory:   dir,
		ExpectedUID: os.Getuid() + 1,
	})
	if err != nil {
		return []check{{Name: "transport.reject", OK: false, Detail: err.Error()}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	listener, err := transport.Listen(ctx)
	if err != nil {
		return []check{{Name: "transport.reject", OK: false, Detail: err.Error()}}
	}
	defer listener.Close()

	child, err := startChild(childTransport, transport.SocketPath())
	if err != nil {
		return []check{{Name: "transport.reject", OK: false, Detail: err.Error()}}
	}
	defer child.stop()

	// The connection must not reach the caller.
	acceptCtx, acceptCancel := context.WithTimeout(ctx, 2*time.Second)
	defer acceptCancel()
	accepted, err := listener.Accept(acceptCtx)
	if err == nil {
		accepted.Close()
		checks = append(checks, check{
			Name:     "transport.reject_accept",
			OK:       false,
			Detail:   "the transport handed a connection of a refused peer to the caller",
			Observed: "the connection was accepted",
		})
	} else {
		checks = append(checks, check{
			Name:     "transport.reject_accept",
			OK:       true,
			Detail:   "the transport refused the peer before the caller saw it",
			Expected: "the accept fails",
			Observed: err.Error(),
		})
	}

	// The supervisor expects another user and must refuse the server.
	server, err := ipc.NewUDSTransport(ipc.UDSTransportOptions{
		Directory:   dir,
		ExpectedUID: os.Getuid() + 1,
	})
	if err != nil {
		return append(checks, check{Name: "transport.reject_dial", OK: false, Detail: err.Error()})
	}
	serverCtx, serverCancel := context.WithTimeout(ctx, 10*time.Second)
	defer serverCancel()
	serverListener, err := server.Listen(serverCtx)
	if err != nil {
		return append(checks, check{Name: "transport.reject_dial", OK: false, Detail: err.Error()})
	}
	defer serverListener.Close()

	dialChild, err := startChild(childTransportWrongUID, server.SocketPath())
	if err != nil {
		return append(checks, check{Name: "transport.reject_dial", OK: false, Detail: err.Error()})
	}
	defer dialChild.stop()

	dialReport := dialChild.report()
	checks = append(checks, check{
		Name:     "transport.reject_dial",
		OK:       dialReport.ErrorCode == string(speech.CodeForbidden),
		Detail:   "the dial of a server of another user must be refused",
		Expected: string(speech.CodeForbidden),
		Observed: dialReport.ErrorCode + " " + dialReport.Error,
	})
	return checks
}

// childProcess is a running child process.
type childProcess struct {
	cmd    *exec.Cmd
	pid    int
	stdout *bufio.Reader
}

// startChild starts the probe again as a child process.
func startChild(mode childMode, path string) (*childProcess, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "child", string(mode), path)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &childProcess{cmd: cmd, pid: cmd.Process.Pid, stdout: bufio.NewReader(stdout)}, nil
}

// stop ends the child process.
func (c *childProcess) stop() {
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
		_, _ = c.cmd.Process.Wait()
	}
}

// report waits for the report of the child process.
func (c *childProcess) report() peerReport {
	var res peerReport
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		line, err := c.stdout.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && line == "" {
				break
			}
			if err != nil && !errors.Is(err, io.EOF) {
				break
			}
		}
		if line == "" {
			continue
		}
		if err := json.Unmarshal([]byte(line), &res); err == nil {
			return res
		}
	}
	return res
}

// childMain is the entry point of the child process.
func childMain(mode childMode, path string) {
	var res peerReport
	switch mode {
	case childRaw:
		conn, err := net.Dial("unix", path)
		if err != nil {
			res.Error = err.Error()
			writeChildReport(res)
			os.Exit(1)
		}
		defer conn.Close()
		if _, err := conn.Write([]byte{0}); err != nil {
			res.Error = err.Error()
		}
		// The connection stays open until the parent closes it.
		buf := make([]byte, 1)
		for {
			if _, err := conn.Read(buf); err != nil {
				break
			}
		}
	case childTransport, childTransportWrongUID:
		expected := 0
		if mode == childTransportWrongUID {
			expected = os.Getuid() + 1
		}
		transport, err := ipc.NewUDSTransport(ipc.UDSTransportOptions{
			SocketPath:  path,
			ExpectedUID: expected,
		})
		if err != nil {
			res.Error = err.Error()
			writeChildReport(res)
			os.Exit(1)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		conn, err := transport.Dial(ctx)
		if err != nil {
			res.Error = err.Error()
			res.ErrorCode = string(speech.CodeOf(err))
			writeChildReport(res)
			os.Exit(1)
		}
		defer conn.Close()
		peer, err := conn.Peer()
		if err != nil {
			res.Error = err.Error()
			writeChildReport(res)
			os.Exit(1)
		}
		res.PeerUID = peer.UID
		res.PeerPID = peer.PID
		writeChildReport(res)
		// The connection stays open until the parent closes it.
		buf := make([]byte, 1)
		for {
			if _, err := conn.Read(buf); err != nil {
				break
			}
		}
	default:
		res.Error = "unknown child mode " + string(mode)
		writeChildReport(res)
		os.Exit(2)
	}
	writeChildReport(res)
}

// writeChildReport writes the report of the child process.
func writeChildReport(res peerReport) {
	data, err := json.Marshal(res)
	if err != nil {
		return
	}
	fmt.Println(string(data))
}
