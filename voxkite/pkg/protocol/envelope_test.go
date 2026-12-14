package protocol

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// testSessionID is the UUID used by the examples in contracts/wire.md.
const testSessionID = "3f79acbc-1d79-4d5b-9778-3f1e4f566e11"

// wireCommandNames is the command list of the "IPC command names" section of
// contracts/wire.md, copied verbatim.
var wireCommandNames = []string{
	"hello",
	"hello_ack",
	"ping",
	"pong",
	"shutdown",
	"runtime.capabilities",
	"runtime.metrics",
	"text.rewrite",
	"text.rewrite.cancel",
	"embedding.encode",
	"request.cancel",
	"transcribe.begin",
	"session.create",
	"session.feed",
	"session.finish",
	"session.cancel",
	"model.list",
	"model.load",
	"model.unload",
	"model.status",
	"response",
	"error",
}

// speechEventNames is the set of the speech.EventType constants.
var speechEventNames = []string{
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

func TestNewEnvelope(t *testing.T) {
	t.Run("nil payload", func(t *testing.T) {
		e, err := NewEnvelope(CmdPing, nil)
		if err != nil {
			t.Fatalf("NewEnvelope: %v", err)
		}
		if e.V != Version {
			t.Errorf("V = %d, want %d", e.V, Version)
		}
		if e.Type != CmdPing {
			t.Errorf("Type = %q, want %q", e.Type, CmdPing)
		}
		if e.Payload != nil {
			t.Errorf("Payload = %s, want nil", e.Payload)
		}
	})
	t.Run("typed payload", func(t *testing.T) {
		want := SessionCreatePayload{
			Model:    "sensevoice-int8",
			Language: "auto",
			Mode:     speech.ModeRaw,
			Purpose:  speech.PurposeGeneral,
			Audio:    &speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 16000, Channels: 1},
		}
		e, err := NewEnvelope(CmdSessionCreate, want)
		if err != nil {
			t.Fatalf("NewEnvelope: %v", err)
		}
		var got SessionCreatePayload
		if err := e.DecodePayload(&got); err != nil {
			t.Fatalf("DecodePayload: %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("payload = %+v, want %+v", got, want)
		}
	})
	t.Run("raw payload is used verbatim", func(t *testing.T) {
		raw := json.RawMessage(`{"model":"sensevoice-int8"}`)
		e, err := NewEnvelope(CmdSessionCreate, raw)
		if err != nil {
			t.Fatalf("NewEnvelope: %v", err)
		}
		if string(e.Payload) != string(raw) {
			t.Errorf("Payload = %s, want %s", e.Payload, raw)
		}
	})
	t.Run("empty type", func(t *testing.T) {
		if _, err := NewEnvelope("", nil); speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("err = %v, want INVALID_ARGUMENT", err)
		}
	})
	t.Run("unknown type", func(t *testing.T) {
		if _, err := NewEnvelope("session.explode", nil); speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("err = %v, want INVALID_ARGUMENT", err)
		}
	})
}

func TestDecodePayload(t *testing.T) {
	t.Run("missing payload", func(t *testing.T) {
		e := Envelope{V: Version, Type: CmdPing, RequestID: "r"}
		var dst SessionCreatePayload
		err := e.DecodePayload(&dst)
		if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("err = %v, want INVALID_ARGUMENT", err)
		}
	})
	t.Run("malformed payload", func(t *testing.T) {
		e := Envelope{V: Version, Type: CmdSessionCreate, RequestID: "r", Payload: json.RawMessage(`{"model":42}`)}
		var dst SessionCreatePayload
		err := e.DecodePayload(&dst)
		if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("err = %v, want INVALID_ARGUMENT", err)
		}
	})
	t.Run("nil target", func(t *testing.T) {
		e := Envelope{V: Version, Type: CmdPing, RequestID: "r", Payload: json.RawMessage(`{}`)}
		if err := e.DecodePayload(nil); speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("err = %v, want INVALID_ARGUMENT", err)
		}
	})
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name string
		env  Envelope
		want speech.Code
	}{
		{name: "command", env: Envelope{V: Version, Type: CmdPing, RequestID: "r"}},
		{name: "command reply", env: Envelope{V: Version, Type: TypeResponse, RequestID: "r"}},
		{name: "event", env: Envelope{V: Version, Type: string(speech.EventTranscriptFinal), SessionID: testSessionID, Seq: 1}},
		{name: "session created without session id", env: Envelope{V: Version, Type: string(speech.EventSessionCreated), Seq: 1}, want: speech.CodeInvalidArgument},
		{name: "session created with session id", env: Envelope{V: Version, Type: string(speech.EventSessionCreated), SessionID: testSessionID, Seq: 1}},
		{name: "error event", env: Envelope{V: Version, Type: TypeError, SessionID: testSessionID, Seq: 3}},
		{name: "error command reply", env: Envelope{V: Version, Type: TypeError, RequestID: "r"}},
		{name: "unsupported version", env: Envelope{V: 2, Type: CmdPing, RequestID: "r"}, want: speech.CodeUnsupported},
		{name: "empty type", env: Envelope{V: Version}, want: speech.CodeInvalidArgument},
		{name: "unknown type", env: Envelope{V: Version, Type: "session.explode"}, want: speech.CodeInvalidArgument},
		{name: "command without request id", env: Envelope{V: Version, Type: CmdPing}, want: speech.CodeInvalidArgument},
		{name: "event with seq zero", env: Envelope{V: Version, Type: string(speech.EventTranscriptFinal), SessionID: testSessionID}, want: speech.CodeInvalidArgument},
		{name: "event without session id", env: Envelope{V: Version, Type: string(speech.EventTranscriptFinal), Seq: 1}, want: speech.CodeInvalidArgument},
		{name: "session id is not a uuid", env: Envelope{V: Version, Type: string(speech.EventTranscriptFinal), SessionID: "not-a-uuid", Seq: 1}, want: speech.CodeInvalidArgument},
		{name: "error without request id and session id", env: Envelope{V: Version, Type: TypeError, Seq: 1}, want: speech.CodeInvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.env.Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			if speech.CodeOf(err) != tc.want {
				t.Fatalf("err = %v, want code %s", err, tc.want)
			}
		})
	}
}

func TestValidateUpperCaseUUID(t *testing.T) {
	env := Envelope{V: Version, Type: string(speech.EventTranscriptFinal), SessionID: "3F79ACBC-1D79-4D5B-9778-3F1E4F566E11", Seq: 1}
	if err := env.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	env := Envelope{
		V:          Version,
		Type:       CmdSessionCreate,
		RequestID:  "req-1",
		SessionID:  testSessionID,
		Seq:        7,
		Generation: 3,
		Payload:    json.RawMessage(`{"model":"sensevoice-int8"}`),
	}
	b, err := Encode(env)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(b) == 0 || b[len(b)-1] == '\n' {
		t.Fatalf("encoded bytes must not end with a newline: %q", b)
	}
	const want = `{"v":1,"type":"session.create","request_id":"req-1","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":7,"generation":3,"payload":{"model":"sensevoice-int8"}}`
	if string(b) != want {
		t.Fatalf("Encode = %s, want %s", b, want)
	}
	got, err := Decode(b)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if !reflect.DeepEqual(got, env) {
		t.Fatalf("round trip = %+v, want %+v", got, env)
	}
}

func TestEncodeDoesNotEscapeHTML(t *testing.T) {
	env := Envelope{V: Version, Type: string(speech.EventTranscriptFinal), SessionID: testSessionID, Seq: 1,
		Payload: json.RawMessage(`{"text":"a<b&c"}`)}
	b, err := Encode(env)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if !strings.Contains(string(b), `"text":"a<b&c"`) {
		t.Fatalf("Encode = %s, want unescaped HTML characters", b)
	}
}

func TestDecodeRejects(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want speech.Code
	}{
		{name: "unsupported version", in: `{"v":2,"type":"ping","request_id":"r"}`, want: speech.CodeUnsupported},
		{name: "missing version", in: `{"type":"ping","request_id":"r"}`, want: speech.CodeUnsupported},
		{name: "missing type", in: `{"v":1,"request_id":"r"}`, want: speech.CodeInvalidArgument},
		{name: "empty type", in: `{"v":1,"type":"","request_id":"r"}`, want: speech.CodeInvalidArgument},
		{name: "unknown type", in: `{"v":1,"type":"session.explode"}`, want: speech.CodeInvalidArgument},
		{name: "command without request id", in: `{"v":1,"type":"ping"}`, want: speech.CodeInvalidArgument},
		{name: "event with seq zero", in: `{"v":1,"type":"transcript.final","session_id":"` + testSessionID + `"}`, want: speech.CodeInvalidArgument},
		{name: "event without session id", in: `{"v":1,"type":"transcript.final","seq":1}`, want: speech.CodeInvalidArgument},
		{name: "session id is not a uuid", in: `{"v":1,"type":"transcript.final","session_id":"nope","seq":1}`, want: speech.CodeInvalidArgument},
		{name: "truncated json", in: `{"v":1,"type":"ping","request_id":"r"`, want: speech.CodeInvalidArgument},
		{name: "trailing data", in: `{"v":1,"type":"ping","request_id":"r"} {"v":1}`, want: speech.CodeInvalidArgument},
		{name: "trailing garbage", in: `{"v":1,"type":"ping","request_id":"r"}x`, want: speech.CodeInvalidArgument},
		{name: "null document", in: `null`, want: speech.CodeInvalidArgument},
		{name: "not an object", in: `[]`, want: speech.CodeInvalidArgument},
		{name: "empty input", in: ``, want: speech.CodeInvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, err := Decode([]byte(tc.in))
			if err == nil {
				t.Fatalf("Decode(%s) = %+v, want an error", tc.in, env)
			}
			if speech.CodeOf(err) != tc.want {
				t.Fatalf("err = %v, want code %s", err, tc.want)
			}
			if tc.want == speech.CodeUnsupported && !errors.Is(err, speech.ErrUnsupported) {
				t.Fatalf("err = %v, want errors.Is(err, speech.ErrUnsupported)", err)
			}
		})
	}
}

func TestDecodeIgnoresUnknownFields(t *testing.T) {
	const in = `{"v":1,"type":"session.create","request_id":"req-1","future_field":{"a":1},` +
		`"payload":{"model":"sensevoice-int8","future_payload_field":true}}`
	env, err := Decode([]byte(in))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	var p SessionCreatePayload
	if err := env.DecodePayload(&p); err != nil {
		t.Fatalf("DecodePayload: %v", err)
	}
	if p.Model != "sensevoice-int8" {
		t.Fatalf("Model = %q, want %q", p.Model, "sensevoice-int8")
	}
}

func TestCommandAndEventSets(t *testing.T) {
	t.Run("all commands match wire.md", func(t *testing.T) {
		if !sameStringSet(AllCommands, wireCommandNames) {
			t.Fatalf("AllCommands = %v, want %v", AllCommands, wireCommandNames)
		}
	})
	t.Run("all events match the speech event types", func(t *testing.T) {
		if !sameStringSet(AllEvents, speechEventNames) {
			t.Fatalf("AllEvents = %v, want %v", AllEvents, speechEventNames)
		}
	})
	t.Run("no duplicates", func(t *testing.T) {
		for _, set := range [][]string{AllCommands, AllEvents} {
			seen := map[string]bool{}
			for _, v := range set {
				if seen[v] {
					t.Fatalf("duplicate name %q", v)
				}
				seen[v] = true
			}
		}
	})
	t.Run("is command", func(t *testing.T) {
		for _, c := range AllCommands {
			if !IsCommand(c) {
				t.Fatalf("IsCommand(%q) = false, want true", c)
			}
		}
		if IsCommand("session.explode") {
			t.Fatal("IsCommand(\"session.explode\") = true, want false")
		}
		if IsCommand("") {
			t.Fatal("IsCommand(\"\") = true, want false")
		}
	})
	t.Run("is event", func(t *testing.T) {
		for _, e := range AllEvents {
			if !IsEvent(e) {
				t.Fatalf("IsEvent(%q) = false, want true", e)
			}
		}
		if IsEvent("session.explode") {
			t.Fatal("IsEvent(\"session.explode\") = true, want false")
		}
		if IsEvent("") {
			t.Fatal("IsEvent(\"\") = true, want false")
		}
	})
}

func TestEventEnvelopeRoundTrip(t *testing.T) {
	cases := []struct {
		name  string
		event speech.Event
	}{
		{
			name: "session created",
			event: speech.Event{
				Type:      speech.EventSessionCreated,
				SessionID: testSessionID,
				Seq:       1,
				Payload: speech.SessionCreatedPayload{
					Streaming:    speech.StreamingSimulated,
					Segmentation: speech.SegmentationCustom,
					SampleRate:   16000,
				},
			},
		},
		{
			name: "audio accepted",
			event: speech.Event{
				Type:      speech.EventAudioAccepted,
				SessionID: testSessionID,
				Seq:       2,
				Payload:   speech.AudioAcceptedPayload{AcceptedSamples: 6400},
			},
		},
		{
			name: "vad speech started",
			event: speech.Event{
				Type:      speech.EventVADSpeechStarted,
				SessionID: testSessionID,
				Seq:       3,
				Payload:   speech.VADSpeechPayload{Sample: 1600},
			},
		},
		{
			name: "vad speech stopped",
			event: speech.Event{
				Type:      speech.EventVADSpeechStopped,
				SessionID: testSessionID,
				Seq:       4,
				Payload:   speech.VADSpeechPayload{Sample: 4800},
			},
		},
		{
			name: "transcript partial",
			event: speech.Event{
				Type:      speech.EventTranscriptPartial,
				SessionID: testSessionID,
				Seq:       5,
				Payload: speech.Segment{
					SegmentID:   1,
					Revision:    1,
					StartSample: 6400,
					EndSample:   9600,
					Text:        "帮我优化",
					Language:    "zh",
				},
			},
		},
		{
			name: "transcript final",
			event: speech.Event{
				Type:      speech.EventTranscriptFinal,
				SessionID: testSessionID,
				Seq:       6,
				Payload: speech.Segment{
					SegmentID:   1,
					Revision:    1,
					StartSample: 6400,
					EndSample:   38400,
					Text:        "帮我优化 Redis。",
					Language:    "zh",
				},
			},
		},
		{
			name: "transcript corrected",
			event: speech.Event{
				Type:      speech.EventTranscriptCorrected,
				SessionID: testSessionID,
				Seq:       7,
				Payload: speech.TranscriptCorrectedPayload{
					Text:     "帮我优化 Redis。",
					Mode:     speech.ModeFast,
					Warnings: []string{"filler removed"},
				},
			},
		},
		{
			name: "session completed",
			event: speech.Event{
				Type:      speech.EventSessionCompleted,
				SessionID: testSessionID,
				Seq:       8,
				Payload: speech.Transcript{
					RawText:      "帮我优化 Redis。",
					SelectedText: "帮我优化 Redis。",
					Mode:         speech.ModeRaw,
					Purpose:      speech.PurposeGeneral,
					Segments: []speech.Segment{{
						SegmentID:   1,
						Revision:    1,
						StartSample: 6400,
						EndSample:   38400,
						Text:        "帮我优化 Redis。",
					}},
					Warnings: []string{},
				},
			},
		},
		{
			name: "session canceled",
			event: speech.Event{
				Type:      speech.EventSessionCanceled,
				SessionID: testSessionID,
				Seq:       9,
				Payload:   speech.SessionCanceledPayload{Reason: "client canceled"},
			},
		},
		{
			name: "error",
			event: speech.Event{
				Type:      speech.EventError,
				SessionID: testSessionID,
				Seq:       10,
				Payload: speech.ErrorPayload{
					Error: speech.ErrorBody{
						Code:      speech.CodeBackpressure,
						Message:   "Audio queue is full",
						Retryable: true,
						RequestID: "req-1",
					},
					Terminal: false,
				},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, err := EventToEnvelope(tc.event)
			if err != nil {
				t.Fatalf("EventToEnvelope: %v", err)
			}
			if env.Type != string(tc.event.Type) {
				t.Errorf("Type = %q, want %q", env.Type, tc.event.Type)
			}
			if env.SessionID != tc.event.SessionID {
				t.Errorf("SessionID = %q, want %q", env.SessionID, tc.event.SessionID)
			}
			if env.Seq != tc.event.Seq {
				t.Errorf("Seq = %d, want %d", env.Seq, tc.event.Seq)
			}
			if err := env.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
			b, err := Encode(env)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			decoded, err := Decode(b)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			got, err := EnvelopeToEvent(decoded)
			if err != nil {
				t.Fatalf("EnvelopeToEvent: %v", err)
			}
			if got.Type != tc.event.Type {
				t.Errorf("Type = %q, want %q", got.Type, tc.event.Type)
			}
			if got.SessionID != tc.event.SessionID {
				t.Errorf("SessionID = %q, want %q", got.SessionID, tc.event.SessionID)
			}
			if got.Seq != tc.event.Seq {
				t.Errorf("Seq = %d, want %d", got.Seq, tc.event.Seq)
			}
			if !reflect.DeepEqual(got.Payload, tc.event.Payload) {
				t.Errorf("Payload = %+v, want %+v", got.Payload, tc.event.Payload)
			}
		})
	}
}

func TestEventToEnvelopeRejects(t *testing.T) {
	t.Run("unknown event type", func(t *testing.T) {
		_, err := EventToEnvelope(speech.Event{Type: "session.explode", SessionID: testSessionID, Seq: 1})
		if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("err = %v, want INVALID_ARGUMENT", err)
		}
	})
	t.Run("missing payload", func(t *testing.T) {
		_, err := EventToEnvelope(speech.Event{Type: speech.EventTranscriptFinal, SessionID: testSessionID, Seq: 1})
		if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("err = %v, want INVALID_ARGUMENT", err)
		}
	})
	t.Run("payload of the wrong type", func(t *testing.T) {
		_, err := EventToEnvelope(speech.Event{
			Type:      speech.EventTranscriptFinal,
			SessionID: testSessionID,
			Seq:       1,
			Payload:   speech.SessionCanceledPayload{},
		})
		if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("err = %v, want INVALID_ARGUMENT", err)
		}
	})
}

func TestEnvelopeToEventRejectsNonEvent(t *testing.T) {
	env := Envelope{V: Version, Type: CmdPing, RequestID: "r"}
	if _, err := EnvelopeToEvent(env); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("err = %v, want INVALID_ARGUMENT", err)
	}
}

func TestEventToEnvelopeAcceptsPointerPayload(t *testing.T) {
	ev := speech.Event{
		Type:      speech.EventTranscriptFinal,
		SessionID: testSessionID,
		Seq:       1,
		Payload:   &speech.Segment{SegmentID: 1, Revision: 1, StartSample: 0, EndSample: 1600, Text: "hi"},
	}
	env, err := EventToEnvelope(ev)
	if err != nil {
		t.Fatalf("EventToEnvelope: %v", err)
	}
	var seg speech.Segment
	if err := env.DecodePayload(&seg); err != nil {
		t.Fatalf("DecodePayload: %v", err)
	}
	if seg.Text != "hi" {
		t.Fatalf("Text = %q, want %q", seg.Text, "hi")
	}
}

func FuzzDecode(f *testing.F) {
	f.Add([]byte(`{"v":1,"type":"ping","request_id":"r"}`))
	f.Add([]byte(`{"v":1,"type":"session.created","session_id":"` + testSessionID + `","seq":1}`))
	f.Add([]byte(`{"v":1,"type":"transcript.final","session_id":"` + testSessionID + `","seq":5,"payload":{"segment_id":1}}`))
	f.Add([]byte(`{`))
	f.Add([]byte(``))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, data []byte) {
		env, err := Decode(data)
		if err != nil {
			if env.Type != "" || env.V != 0 {
				t.Fatalf("Decode returned %+v together with the error %v", env, err)
			}
			return
		}
		if err := env.Validate(); err != nil {
			t.Fatalf("a decoded envelope must validate, got %v", err)
		}
	})
}

// sameStringSet reports whether both slices hold the same names, ignoring the
// order and the duplicates.
func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := map[string]int{}
	for _, v := range a {
		set[v]++
	}
	for _, v := range b {
		set[v]--
		if set[v] < 0 {
			return false
		}
	}
	for _, n := range set {
		if n != 0 {
			return false
		}
	}
	return true
}
