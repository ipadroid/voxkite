// Package workerhost is the worker side of the Voxkite IPC protocol.
//
// The host owns one connection at a time. It verifies the credentials of the
// peer, performs the handshake, routes the commands of the peer to an
// injected speech.Runtime and streams the events of the sessions back to the
// peer.
//
// # Injection
//
// The runtime is injected by the caller: the host never constructs a provider,
// never loads a model and never touches a native library. The process entry
// point (G13-4) builds the runtime and hands it over.
//
// # Structure
//
// The connection is served by a router. The router reads the frames of the
// connection in one goroutine and dispatches them:
//
//   - The control commands (ping, cancel, unload, status, shutdown) never
//     wait for the heavy work of the connection. They are answered from the
//     read loop or from a goroutine of their own, so a decoding that runs for
//     minutes never delays a heartbeat.
//   - The heavy commands (session creation, session finish, model load) run
//     in their own goroutine and are tracked by a pending map. Every request
//     of the peer is answered exactly once, and every request that is still
//     pending when the connection ends is terminated.
//
// # Sessions
//
// A session is addressed by the UUID that the host generates for it. The
// generation of the connection fences the frames of an older worker: a frame
// that carries a generation the host does not serve any more is dropped.
//
// # Logs
//
// The host never writes the transcript text, the audio content, a token or a
// ticket into a log, and it never writes the raw text of an error into a
// log: an error is logged with its fixed error code only. The native
// libraries of the worker write to the standard output and the standard
// error of the process, so RedirectNativeLogs redirects both streams into a
// bounded and redacting log before any native library is loaded.
package workerhost
