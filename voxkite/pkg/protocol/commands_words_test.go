package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSessionCreatePayloadWordTimestampsJSON(t *testing.T) {
	defBytes, err := json.Marshal(SessionCreatePayload{Model: "sensevoice-int8"})
	if err != nil {
		t.Fatalf("Marshal default: %v", err)
	}
	if strings.Contains(string(defBytes), "word_timestamps") {
		t.Fatalf("default payload unexpectedly includes word_timestamps: %s", defBytes)
	}

	reqBytes, err := json.Marshal(SessionCreatePayload{Model: "parakeet-tdt-0.6b-v3-int8", WordTimestamps: true})
	if err != nil {
		t.Fatalf("Marshal word_timestamps: %v", err)
	}
	if !strings.Contains(string(reqBytes), `"word_timestamps":true`) {
		t.Fatalf("payload missing word_timestamps: %s", reqBytes)
	}

	var decoded SessionCreatePayload
	if err := json.Unmarshal(reqBytes, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if !decoded.WordTimestamps {
		t.Fatal("decoded.WordTimestamps = false, want true")
	}
}
