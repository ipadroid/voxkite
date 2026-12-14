package protocol

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// The golden files under testdata/wire are copies of the JSON examples of
// contracts/wire.md.
//
// Four of the six examples are complete envelopes and are used as they are.
//
// The two error examples of wire.md are not envelopes: they carry the error
// body only, without "v", "type", "session_id" and "seq". They are kept
// verbatim as <name>.json and are turned into a session error event envelope
// by the matching <name>.envelope.json file, which adds the missing envelope
// fields and wraps the error body in the session error payload. The test
// asserts that the error body of the envelope is byte identical to the error
// body of the verbatim example.

// envelopeGolden is an example of contracts/wire.md that is a full envelope.
type envelopeGolden struct {
	name       string
	file       string
	typ        string
	requestID  string
	sessionID  string
	seq        uint64
	newPayload func() any
}

var envelopeGoldens = []envelopeGolden{
	{
		name:      "session create",
		file:      "session_create.json",
		typ:       CmdSessionCreate,
		requestID: "req-1",
		newPayload: func() any {
			return &SessionCreatePayload{}
		},
	},
	{
		name:      "session created",
		file:      "session_created.json",
		typ:       string(speech.EventSessionCreated),
		requestID: "req-1",
		sessionID: testSessionID,
		seq:       1,
		newPayload: func() any {
			return &speech.SessionCreatedPayload{}
		},
	},
	{
		name:      "transcript final",
		file:      "transcript_final.json",
		typ:       string(speech.EventTranscriptFinal),
		sessionID: testSessionID,
		seq:       5,
		newPayload: func() any {
			return &speech.Segment{}
		},
	},
	{
		name:      "session completed",
		file:      "session_completed.json",
		typ:       string(speech.EventSessionCompleted),
		sessionID: testSessionID,
		seq:       6,
		newPayload: func() any {
			return &speech.Transcript{}
		},
	},
}

// errorGolden is an error example of contracts/wire.md together with the
// session error event envelope built from it.
type errorGolden struct {
	name string
	file string
	// envelopeFile holds the same error body inside a session error event.
	envelopeFile string
	sessionID    string
	seq          uint64
	wantBody     speech.ErrorBody
}

var errorGoldens = []errorGolden{
	{
		name:         "backpressure error",
		file:         "error_backpressure.json",
		envelopeFile: "error_backpressure.envelope.json",
		sessionID:    testSessionID,
		seq:          7,
		wantBody: speech.ErrorBody{
			Code:      speech.CodeBackpressure,
			Message:   "Audio queue is full",
			Retryable: true,
			RequestID: "req-1",
		},
	},
	{
		name:         "assessment policy error",
		file:         "error_assessment_policy.json",
		envelopeFile: "error_assessment_policy.envelope.json",
		sessionID:    testSessionID,
		seq:          8,
		wantBody: speech.ErrorBody{
			Code:      speech.CodeAssessmentPolicy,
			Message:   "assessment sessions must use mode=raw",
			Retryable: false,
			RequestID: "req-2",
		},
	},
}

func TestGoldenEnvelopes(t *testing.T) {
	for _, tc := range envelopeGoldens {
		t.Run(tc.name, func(t *testing.T) {
			raw := readGolden(t, tc.file)

			env, err := Decode(raw)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if err := env.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
			if env.Type != tc.typ {
				t.Errorf("Type = %q, want %q", env.Type, tc.typ)
			}
			if env.RequestID != tc.requestID {
				t.Errorf("RequestID = %q, want %q", env.RequestID, tc.requestID)
			}
			if env.SessionID != tc.sessionID {
				t.Errorf("SessionID = %q, want %q", env.SessionID, tc.sessionID)
			}
			if env.Seq != tc.seq {
				t.Errorf("Seq = %d, want %d", env.Seq, tc.seq)
			}

			// Decoding the payload into its concrete type and encoding it
			// again must reproduce the payload bytes of the example.
			payload := jsonMember(t, raw, "payload")
			dst := tc.newPayload()
			if err := env.DecodePayload(dst); err != nil {
				t.Fatalf("DecodePayload: %v", err)
			}
			reencoded, err := json.Marshal(dst)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			if !bytes.Equal(reencoded, payload) {
				t.Errorf("re-encoded payload = %s, want %s", reencoded, payload)
			}

			// Decoding and encoding the whole envelope must reproduce the
			// example byte for byte.
			out, err := Encode(env)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if !bytes.Equal(out, raw) {
				t.Errorf("Encode = %s, want %s", out, raw)
			}
		})
	}
}

func TestGoldenErrors(t *testing.T) {
	for _, tc := range errorGoldens {
		t.Run(tc.name, func(t *testing.T) {
			// The verbatim example carries the error body only.
			raw := readGolden(t, tc.file)
			body := jsonMember(t, raw, "error")
			var got speech.ErrorBody
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if !reflect.DeepEqual(got, tc.wantBody) {
				t.Fatalf("error body = %+v, want %+v", got, tc.wantBody)
			}

			// The envelope carries the same error body inside the session
			// error payload.
			envRaw := readGolden(t, tc.envelopeFile)
			env, err := Decode(envRaw)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if err := env.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
			if env.Type != TypeError {
				t.Errorf("Type = %q, want %q", env.Type, TypeError)
			}
			if env.SessionID != tc.sessionID {
				t.Errorf("SessionID = %q, want %q", env.SessionID, tc.sessionID)
			}
			if env.Seq != tc.seq {
				t.Errorf("Seq = %d, want %d", env.Seq, tc.seq)
			}

			var payload speech.ErrorPayload
			if err := env.DecodePayload(&payload); err != nil {
				t.Fatalf("DecodePayload: %v", err)
			}
			if !reflect.DeepEqual(payload.Error, tc.wantBody) {
				t.Fatalf("payload error = %+v, want %+v", payload.Error, tc.wantBody)
			}
			if payload.Terminal {
				t.Error("Terminal = true, want false")
			}

			// The error body inside the envelope must be byte identical to
			// the error body of the verbatim example.
			envelopeBody := jsonMember(t, jsonMember(t, envRaw, "payload"), "error")
			if !bytes.Equal(envelopeBody, body) {
				t.Errorf("envelope error body = %s, want %s", envelopeBody, body)
			}

			// Decoding the payload into its concrete type and encoding it
			// again must reproduce the payload bytes of the envelope.
			payloadBytes := jsonMember(t, envRaw, "payload")
			reencoded, err := json.Marshal(&payload)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			if !bytes.Equal(reencoded, payloadBytes) {
				t.Errorf("re-encoded payload = %s, want %s", reencoded, payloadBytes)
			}

			// Decoding and encoding the whole envelope must reproduce the
			// envelope byte for byte.
			out, err := Encode(env)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if !bytes.Equal(out, envRaw) {
				t.Errorf("Encode = %s, want %s", out, envRaw)
			}
		})
	}
}

func TestGoldenEventEnvelopeMatchesWireExample(t *testing.T) {
	// The session created example of wire.md is the envelope of a session
	// created event. The event mapping carries the type, the session id, the
	// seq and the payload; the request id is a command level field and is
	// not part of speech.Event, so it is not part of the mapping.
	raw := readGolden(t, "session_created.json")
	env, err := Decode(raw)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	ev, err := EnvelopeToEvent(env)
	if err != nil {
		t.Fatalf("EnvelopeToEvent: %v", err)
	}
	if ev.Type != speech.EventSessionCreated {
		t.Fatalf("Type = %q, want %q", ev.Type, speech.EventSessionCreated)
	}
	if ev.SessionID != testSessionID {
		t.Fatalf("SessionID = %q, want %q", ev.SessionID, testSessionID)
	}
	if ev.Seq != 1 {
		t.Fatalf("Seq = %d, want 1", ev.Seq)
	}
	back, err := EventToEnvelope(ev)
	if err != nil {
		t.Fatalf("EventToEnvelope: %v", err)
	}
	if back.Type != env.Type || back.SessionID != env.SessionID || back.Seq != env.Seq {
		t.Fatalf("EventToEnvelope = %+v, want type %q, session %q and seq %d",
			back, env.Type, env.SessionID, env.Seq)
	}
	out, err := Encode(back)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	want := jsonMember(t, raw, "payload")
	if !bytes.Equal(jsonMember(t, out, "payload"), want) {
		t.Fatalf("payload = %s, want %s", jsonMember(t, out, "payload"), want)
	}
}

// readGolden reads a golden file and strips the trailing newline that a text
// file carries.
func readGolden(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "wire", name))
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	return bytes.TrimSuffix(b, []byte("\n"))
}

// jsonMember returns the raw bytes of a top-level member of a JSON object.
func jsonMember(t *testing.T, raw []byte, name string) json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	v, ok := m[name]
	if !ok {
		t.Fatalf("member %q is missing", name)
	}
	return v
}
