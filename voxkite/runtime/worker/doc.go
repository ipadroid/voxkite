// Package worker implements the supervisor side of the Voxkite worker
// process.
//
// A Supervisor owns the lifecycle of one worker child process: it starts the
// worker with an absolute path and without a shell, keeps the framed IPC
// connection to it, watches it with a startup, a heartbeat and a task
// watchdog, restarts it with an exponential backoff and a circuit breaker,
// and shuts it down without leaking a goroutine, a file descriptor or a
// zombie process.
//
// The worker owns the models and their leases. A request that is lost with a
// worker fails with WORKER_LOST and is never replayed, so the caller decides
// what to do with it. See Voxkite-design/docs/WORKER.md.
//
// The log of the worker is redacted before it reaches a log sink: the native
// libraries write the absolute path of a model to the standard error of the
// worker, and a structured log must not hold a path that carries the name of
// the user (ADR 0001-Q). The error log of the supervisor itself holds the
// error code only, never the raw error string.
//
// The package never imports a native library: the worker process loads the
// models, the supervisor only speaks the framed protocol to it.
package worker
