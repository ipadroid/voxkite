package protocol

import (
	"encoding/json"
	"testing"
)

// TestRuntimeMetricsIsAControlCommand checks that the metrics command is a
// known command and that it follows the command rules of the wire contract:
// a non-empty request_id is mandatory and the payload is optional.
func TestRuntimeMetricsIsAControlCommand(t *testing.T) {
	if !IsCommand(CmdRuntimeMetrics) {
		t.Fatalf("IsCommand(%q) = false, want true", CmdRuntimeMetrics)
	}
	env, err := NewEnvelope(CmdRuntimeMetrics, nil)
	if err != nil {
		t.Fatalf("NewEnvelope: %v", err)
	}
	if len(env.Payload) != 0 {
		t.Fatalf("Payload = %s, want no payload", env.Payload)
	}
	if err := env.Validate(); err == nil {
		t.Fatal("a command without a request_id must not validate")
	}
	env.RequestID = "req-1"
	if err := env.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	// The reply is a response that echoes the request id.
	reply, err := NewEnvelope(TypeResponse, ResponsePayload{Result: json.RawMessage(`{"adaptive_state":2}`)})
	if err != nil {
		t.Fatalf("NewEnvelope: %v", err)
	}
	reply.RequestID = env.RequestID
	if err := reply.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	var payload RuntimeMetricsPayload
	if err := reply.DecodePayload(&struct {
		Result *RuntimeMetricsPayload `json:"result"`
	}{Result: &payload}); err != nil {
		t.Fatalf("DecodePayload: %v", err)
	}
	if payload.AdaptiveState == nil || *payload.AdaptiveState != 2 {
		t.Fatalf("AdaptiveState = %v, want 2", payload.AdaptiveState)
	}
}

// TestRuntimeMetricsPayloadOmitsAnAbsentState checks that a worker without
// an adaptive state machine answers with an empty object.
func TestRuntimeMetricsPayloadOmitsAnAbsentState(t *testing.T) {
	b, err := json.Marshal(RuntimeMetricsPayload{})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if string(b) != "{}" {
		t.Fatalf("payload = %s, want {}", b)
	}
}

// TestRuntimeMetricsPayloadCarriesTheState checks the numeric encoding of
// the adaptive state: 0 normal, 1 degraded, 2 overloaded.
func TestRuntimeMetricsPayloadCarriesTheState(t *testing.T) {
	for _, state := range []int{0, 1, 2} {
		value := state
		b, err := json.Marshal(RuntimeMetricsPayload{AdaptiveState: &value})
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		want := `{"adaptive_state":` + string(rune('0'+state)) + `}`
		if string(b) != want {
			t.Fatalf("payload = %s, want %s", b, want)
		}
		var got RuntimeMetricsPayload
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if got.AdaptiveState == nil || *got.AdaptiveState != state {
			t.Fatalf("AdaptiveState = %v, want %d", got.AdaptiveState, state)
		}
	}
}
