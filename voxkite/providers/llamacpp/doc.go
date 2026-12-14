// Package llamacpp implements the local text cleanup provider.
//
// The provider talks to a llama.cpp server over HTTP. It supports two modes:
//
//   - The managed mode starts the server itself with the supervisor of
//     internal/llmruntime. The server listens on the loopback interface
//     only, requires an API key, loads the model lazily and is unloaded
//     again when it stays idle. The provider only ever terminates a process
//     it started itself.
//   - The external mode sends the requests to a server that already runs.
//     The provider never starts and never stops such a server.
//
// Both modes use the same request: the system prompt of the smart mode
// carries the instructions, the user turn carries the transcript as data.
// The provider never returns a half finished suggestion: a failing request
// returns the original text together with a warning or an error.
//
// The provider refuses an assessment transcript with
// speech.ErrAssessmentPolicy, and it asserts that the thinking mode of the
// server is really off: a response that carries a reasoning content or a
// thinking fragment is rejected.
package llamacpp
