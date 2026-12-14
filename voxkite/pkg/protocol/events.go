package protocol

import (
	"reflect"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// AllEvents lists every server to client event type. The values are the
// string form of the speech.EventType constants, so the two sets are equal by
// construction.
var AllEvents = []string{
	string(speech.EventSessionCreated),
	string(speech.EventAudioAccepted),
	string(speech.EventVADSpeechStarted),
	string(speech.EventVADSpeechStopped),
	string(speech.EventTranscriptPartial),
	string(speech.EventTranscriptFinal),
	string(speech.EventTranscriptCorrected),
	string(speech.EventSessionCompleted),
	string(speech.EventSessionCanceled),
	string(speech.EventError),
}

// IsEvent reports whether typ is a known event type.
func IsEvent(typ string) bool {
	for _, e := range AllEvents {
		if e == typ {
			return true
		}
	}
	return false
}

// EventToEnvelope converts a session event into its wire envelope. The
// session_id and seq of the event become the session_id and seq of the
// envelope, and the payload is marshalled according to the type mapping
// documented on speech.Event.
//
// An unknown event type, a missing payload or a payload of the wrong type
// yields an INVALID_ARGUMENT error.
func EventToEnvelope(ev speech.Event) (Envelope, error) {
	typ := string(ev.Type)
	if !IsEvent(typ) {
		return Envelope{}, speech.NewError(speech.CodeInvalidArgument, "unknown event type %q", ev.Type)
	}
	target := newEventPayload(ev.Type)
	if target == nil {
		return Envelope{}, speech.NewError(speech.CodeInvalidArgument, "unknown event type %q", ev.Type)
	}
	if err := assignPayload(target, ev.Payload); err != nil {
		return Envelope{}, err
	}
	e, err := NewEnvelope(typ, target)
	if err != nil {
		return Envelope{}, err
	}
	e.SessionID = ev.SessionID
	e.Seq = ev.Seq
	return e, nil
}

// EnvelopeToEvent converts a wire envelope back into a session event. The
// payload is decoded into the concrete type documented on speech.Event.
//
// A type that is not an event yields an INVALID_ARGUMENT error.
func EnvelopeToEvent(e Envelope) (speech.Event, error) {
	if !IsEvent(e.Type) {
		return speech.Event{}, speech.NewError(speech.CodeInvalidArgument, "envelope type %q is not an event", e.Type)
	}
	target := newEventPayload(speech.EventType(e.Type))
	if target == nil {
		return speech.Event{}, speech.NewError(speech.CodeInvalidArgument, "envelope type %q is not an event", e.Type)
	}
	if err := e.DecodePayload(target); err != nil {
		return speech.Event{}, err
	}
	return speech.Event{
		Type:      speech.EventType(e.Type),
		SessionID: e.SessionID,
		Seq:       e.Seq,
		Payload:   reflect.ValueOf(target).Elem().Interface(),
	}, nil
}

// newEventPayload returns a pointer to an empty payload holder for the given
// event type, following the mapping documented on speech.Event. It returns nil
// for an unknown event type.
func newEventPayload(t speech.EventType) any {
	switch t {
	case speech.EventSessionCreated:
		return &speech.SessionCreatedPayload{}
	case speech.EventAudioAccepted:
		return &speech.AudioAcceptedPayload{}
	case speech.EventVADSpeechStarted, speech.EventVADSpeechStopped:
		return &speech.VADSpeechPayload{}
	case speech.EventTranscriptPartial, speech.EventTranscriptFinal:
		return &speech.Segment{}
	case speech.EventTranscriptCorrected:
		return &speech.TranscriptCorrectedPayload{}
	case speech.EventSessionCompleted:
		return &speech.Transcript{}
	case speech.EventSessionCanceled:
		return &speech.SessionCanceledPayload{}
	case speech.EventError:
		return &speech.ErrorPayload{}
	default:
		return nil
	}
}

// assignPayload copies the concrete payload value src into dst, which must be
// a non-nil pointer to a struct. A pointer src is dereferenced first, so both
// a value and a pointer payload are accepted.
func assignPayload(dst any, src any) error {
	dv := reflect.ValueOf(dst)
	if dv.Kind() != reflect.Pointer || dv.IsNil() {
		return speech.NewError(speech.CodeInternal, "payload target must be a non-nil pointer")
	}
	if src == nil {
		return speech.NewError(speech.CodeInvalidArgument, "event payload is missing")
	}
	sv := reflect.ValueOf(src)
	if sv.Kind() == reflect.Pointer {
		if sv.IsNil() {
			return speech.NewError(speech.CodeInvalidArgument, "event payload is nil")
		}
		sv = sv.Elem()
	}
	if sv.Type() != dv.Elem().Type() {
		return speech.NewError(speech.CodeInvalidArgument,
			"event payload has type %s, want %s", sv.Type(), dv.Elem().Type())
	}
	dv.Elem().Set(sv)
	return nil
}
