// Package ws implements the realtime endpoint of the Voxkite server.
//
// The package holds the one-time ticket of the WebSocket handshake (G18-1):
// a browser cannot set the Authorization header of a handshake, so a client
// that holds an inference scope bearer token exchanges it for a ticket and
// offers the ticket in the subprotocol. The store keeps the SHA-256 digest of
// a live ticket and never the ticket itself, a ticket is consumed exactly
// once, and the server answers with the subprotocol only and never echoes the
// ticket.
//
// The rules come from Voxkite-design/docs/SECURITY.md, "WebSocket Ticket",
// and Voxkite-design/docs/API.md, "WebSocket Ticket".
//
// The WebSocket upgrade, the session lifecycle and the frame handling are
// added by later tasks.
package ws
