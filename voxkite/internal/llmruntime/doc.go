// Package llmruntime manages the llama.cpp runtime that Voxkite uses for
// the local text cleanup provider.
//
// The package implements the rules of Voxkite-design/docs/LLM-RUNTIME.md:
//
//   - The runtime is fetched from the official GitHub release of llama.cpp as
//     a precompiled archive. The release build is pinned, so the download is
//     verifiable and never floats on "latest".
//   - An install is refused unless the size and the SHA-256 digest of the
//     asset match the pinned manifest. An asset without an official digest is
//     never installed and never downgraded to a best effort download.
//   - The download uses HTTPS, bounds the redirects and the size, stages the
//     payload in a partial file next to the target and removes the staging
//     data on every failure.
//   - The install keeps the directory structure and every dynamic library of
//     the archive. llama-server resolves its libraries through
//     "@loader_path", so a single copied executable would not start.
//   - The install is atomic: the payload is extracted into a staging
//     directory, verified and only then renamed into place. A directory that
//     already holds a runtime is never overwritten.
//   - The managed supervisor starts llama-server itself, listens on the
//     loopback interface only, sets an API key, loads the model lazily and
//     unloads it again when it stays idle. It only ever terminates a process
//     it started itself.
//
// The package is pure Go. It imports only the standard library, the public
// speech contract and the clock abstraction of the repository.
package llmruntime
