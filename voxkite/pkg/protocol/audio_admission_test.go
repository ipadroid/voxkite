package protocol

import (
	"errors"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestAudioAdmissionEnvelope(t *testing.T) {
	const valid = `{"v":1,"type":"audio.admission","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","generation":2,"payload":{"frame_seq":1,"start_sample":0,"accepted_samples":160}}`
	e, err := Decode([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := Encode(e)
	if err != nil || string(encoded) != valid {
		t.Fatalf("Encode = %s, %v", encoded, err)
	}
	if IsCommand(e.Type) || IsEvent(e.Type) {
		t.Fatal("admission uses the independent control envelope")
	}
	reject := AudioAdmissionPayload{
		FrameSeq: 1,
		Error:    &speech.ErrorBody{Code: speech.CodeBackpressure, Message: "audio budget exhausted", Retryable: true},
	}
	e, err = NewEnvelope(AudioAdmission, reject)
	if err != nil {
		t.Fatal(err)
	}
	e.SessionID, e.Generation = testSessionID, 2
	result, err := e.DecodeAudioAdmission()
	if err != nil || result.AcceptedSamples != 0 || result.Error == nil || result.Error.Code != speech.CodeBackpressure {
		t.Fatalf("DecodeAudioAdmission = %+v, %v", result, err)
	}
}

func TestAudioAdmissionRejectsMalformedControl(t *testing.T) {
	const prefix = `{"v":1,"type":"audio.admission","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11",`
	const payload = `"payload":{"frame_seq":1,"start_sample":0,"accepted_samples":160}}`
	for _, tc := range []struct {
		name string
		wire string
	}{
		{"no generation", prefix + payload},
		{"event sequence", prefix + `"generation":2,"seq":1,` + payload},
		{"request id", prefix + `"generation":2,"request_id":"wrong",` + payload},
		{"missing frame sequence", prefix + `"generation":2,` + strings.Replace(payload, `"frame_seq":1,`, "", 1)},
		{"missing start", prefix + `"generation":2,` + strings.Replace(payload, `"start_sample":0,`, "", 1)},
		{"missing accepted count", prefix + `"generation":2,` + strings.Replace(payload, `,"accepted_samples":160`, "", 1)},
		{"missing error code", prefix + `"generation":2,"payload":{"frame_seq":1,"start_sample":0,"accepted_samples":0,"error":{}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Decode([]byte(tc.wire))
			if !errors.Is(err, speech.ErrInvalidArgument) {
				t.Fatalf("Decode = %v, want INVALID_ARGUMENT", err)
			}
		})
	}
}

func TestRealtimeAudioAdmissionUsesConnectionIdentity(t *testing.T) {
	const valid = `{"v":1,"type":"audio.admission","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","payload":{"frame_seq":1,"start_sample":0,"accepted_samples":160}}`
	if _, err := Decode([]byte(valid)); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("IPC Decode = %v, want INVALID_ARGUMENT", err)
	}
	e, err := DecodeRealtime([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	reply, err := e.DecodeRealtimeAudioAdmission()
	if err != nil || reply.FrameSeq != 1 || reply.AcceptedSamples != 160 {
		t.Fatalf("DecodeRealtimeAudioAdmission = %+v, %v", reply, err)
	}
	for _, wire := range []string{
		strings.Replace(valid, `"payload":`, `"generation":2,"payload":`, 1),
		strings.Replace(valid, `"payload":`, `"seq":1,"payload":`, 1),
		strings.Replace(valid, `"start_sample":0,`, "", 1),
	} {
		if _, err = DecodeRealtime([]byte(wire)); !errors.Is(err, speech.ErrInvalidArgument) {
			t.Fatalf("DecodeRealtime(%s) = %v, want INVALID_ARGUMENT", wire, err)
		}
	}
}
