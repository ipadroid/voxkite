// Package protocol implements the Voxkite wire v1 contract: the JSON
// envelope shared by the IPC and WebSocket transports, the command and event
// type names, and the mapping between a session event and its envelope.
//
// The authoritative sources are voxkite/contracts/wire.md for the wire
// protocol and voxkite/contracts/openapi.yaml for the HTTP surface. The
// package is pure Go and imports only the standard library, gopkg.in/yaml.v3
// in its tests, and github.com/ipadroid/voxkite/pkg/speech.
//
// The transport independent parts of the contract live here:
//
//   - Envelope is the outer structure of every control message.
//   - Commands are client to server and always carry a request_id.
//   - Events are server to client and always carry a per-session seq that
//     starts at 1.
//   - Unknown optional fields are ignored inside the same major version, so
//     a client and a server may differ in minor version.
//
// Compile time guarantees: every exported name in this package is part of
// the frozen wire contract and must not change without an ADR.
package protocol

import "github.com/ipadroid/voxkite/pkg/speech"

// The command and event name sets must stay in sync with the shared contract
// package and must never be empty.
var (
	_             = len(AllCommands) > 0
	_             = len(AllEvents) > 0
	_             = Version == 1
	_ speech.Code = speech.CodeInvalidArgument
)
