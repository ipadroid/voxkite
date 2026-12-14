package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Version is the current wire major version.
const Version = 1

// Envelope is the outer structure of every IPC / WS control message. The
// field order is the JSON field order and is part of the frozen wire
// contract: v, type, request_id, session_id, seq, generation, payload.
//
// request_id is mandatory for commands and echoed by the matching reply.
// session_id is a UUID and is absent before a session exists. seq is the
// per-session server event counter and starts at 1. generation is mandatory
// for IPC and may be omitted on WS.
type Envelope struct {
	V          int             `json:"v"`
	Type       string          `json:"type"`
	RequestID  string          `json:"request_id,omitempty"`
	SessionID  string          `json:"session_id,omitempty"`
	Seq        uint64          `json:"seq,omitempty"`
	Generation uint64          `json:"generation,omitempty"`
	Payload    json.RawMessage `json:"payload,omitempty"`
}

// uuidPattern matches the canonical 8-4-4-4-12 hexadecimal UUID form. Both
// lower and upper case hex digits are accepted.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// NewEnvelope builds an envelope of the current major version for typ. A nil
// payload leaves Envelope.Payload nil; a json.RawMessage payload is used
// verbatim; any other payload is marshalled compactly without HTML escaping,
// exactly like Encode does for the envelope itself.
//
// The type must be a known command, event or control type, otherwise an
// INVALID_ARGUMENT error is returned.
func NewEnvelope(typ string, payload any) (Envelope, error) {
	if typ == "" {
		return Envelope{}, speech.NewError(speech.CodeInvalidArgument, "envelope type must not be empty")
	}
	if !IsCommand(typ) && !IsEvent(typ) && typ != AudioAdmission {
		return Envelope{}, speech.NewError(speech.CodeInvalidArgument, "unknown envelope type %q", typ)
	}
	e := Envelope{V: Version, Type: typ}
	if payload == nil {
		return e, nil
	}
	if raw, ok := payload.(json.RawMessage); ok {
		if len(raw) == 0 {
			return e, nil
		}
		e.Payload = raw
		return e, nil
	}
	b, err := marshalCompact(payload)
	if err != nil {
		return Envelope{}, speech.WrapError(speech.CodeInvalidArgument, err, "cannot encode payload of type %T", payload)
	}
	e.Payload = b
	return e, nil
}

// marshalCompact encodes v as compact JSON without HTML escaping and without
// a trailing newline.
func marshalCompact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if n := len(out); n > 0 && out[n-1] == '\n' {
		out = out[:n-1]
	}
	return out, nil
}

// DecodePayload decodes the payload into dst, which must be a non-nil
// pointer. A missing payload and a malformed payload both yield an
// INVALID_ARGUMENT error.
func (e Envelope) DecodePayload(dst any) error {
	if len(e.Payload) == 0 {
		return speech.NewError(speech.CodeInvalidArgument, "envelope %q has no payload", e.Type)
	}
	if dst == nil {
		return speech.NewError(speech.CodeInvalidArgument, "decode target must not be nil")
	}
	if err := json.Unmarshal(e.Payload, dst); err != nil {
		return speech.WrapError(speech.CodeInvalidArgument, err, "cannot decode payload of envelope %q", e.Type)
	}
	return nil
}

// Validate checks the envelope against the wire contract.
//
// The major version must equal Version, otherwise UNSUPPORTED is returned.
// The type must be known. Command types require a non-empty request_id.
// Event types require seq >= 1 and a non-empty session_id, including
// session.created, which is the event that establishes the session id. A
// session_id that is present must always be a UUID.
//
// The error type is both a command reply and a session event. A session error
// event carries a session_id and is validated as an event; a command error
// reply carries a request_id and no session_id and is validated as a command.
func (e Envelope) Validate() error {
	return e.validate(false)
}

func (e Envelope) validate(realtime bool) error {
	if e.V != Version {
		return speech.NewError(speech.CodeUnsupported, "unsupported wire version %d, want %d", e.V, Version)
	}
	if e.Type == "" {
		return speech.NewError(speech.CodeInvalidArgument, "envelope type must not be empty")
	}
	if e.SessionID != "" && !uuidPattern.MatchString(e.SessionID) {
		return speech.NewError(speech.CodeInvalidArgument, "session_id %q is not a UUID", e.SessionID)
	}
	switch {
	case e.Type == AudioAdmission:
		_, err := e.decodeAudioAdmission(realtime)
		return err
	case e.Type == CmdTextRewrite || e.Type == CmdTextRewriteCancel || e.Type == CmdEmbedding || e.Type == CmdRequestCancel:
		if realtime {
			return speech.NewError(speech.CodeUnsupported, "standalone commands require IPC")
		}
		if e.Generation == 0 || e.SessionID != "" || e.Seq != 0 {
			return speech.NewError(speech.CodeInvalidArgument, "standalone commands require a generation and no session fields")
		}
		return e.validateCommand()
	case e.Type == TypeError:
		if e.SessionID != "" {
			return e.validateEvent()
		}
		return e.validateCommand()
	case IsEvent(e.Type):
		return e.validateEvent()
	case IsCommand(e.Type):
		return e.validateCommand()
	default:
		return speech.NewError(speech.CodeInvalidArgument, "unknown envelope type %q", e.Type)
	}
}

// validateEvent applies the event rules of the wire contract.
func (e Envelope) validateEvent() error {
	if e.Seq == 0 {
		return speech.NewError(speech.CodeInvalidArgument, "event %q requires seq >= 1", e.Type)
	}
	if e.SessionID == "" {
		return speech.NewError(speech.CodeInvalidArgument, "event %q requires a non-empty session_id", e.Type)
	}
	return nil
}

// validateCommand applies the command rules of the wire contract.
func (e Envelope) validateCommand() error {
	if e.RequestID == "" {
		return speech.NewError(speech.CodeInvalidArgument, "command %q requires a non-empty request_id", e.Type)
	}
	return nil
}

// Encode serialises the envelope. HTML escaping is disabled, the output is
// compact and carries no trailing newline.
func Encode(e Envelope) ([]byte, error) {
	out, err := marshalCompact(e)
	if err != nil {
		return nil, speech.WrapError(speech.CodeInvalidArgument, err, "cannot encode envelope")
	}
	return out, nil
}

// Decode parses and validates one envelope.
//
// Unknown fields are ignored, which keeps a client on the same major version
// able to talk to a newer server. Malformed JSON, trailing data after the
// top-level value, an unknown type and any validation failure yield an
// INVALID_ARGUMENT error; an unsupported major version yields UNSUPPORTED.
func Decode(b []byte) (Envelope, error) {
	return decode(b, false)
}

// DecodeRealtime parses an envelope from a realtime WebSocket. Its audio
// admission control messages omit the IPC generation.
func DecodeRealtime(b []byte) (Envelope, error) {
	return decode(b, true)
}

func decode(b []byte, realtime bool) (Envelope, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	var e *Envelope
	if err := dec.Decode(&e); err != nil {
		return Envelope{}, speech.WrapError(speech.CodeInvalidArgument, err, "cannot decode envelope")
	}
	if e == nil {
		return Envelope{}, speech.NewError(speech.CodeInvalidArgument, "envelope must not be null")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Envelope{}, speech.NewError(speech.CodeInvalidArgument, "unexpected trailing data after envelope")
	}
	if err := e.validate(realtime); err != nil {
		return Envelope{}, err
	}
	return *e, nil
}
