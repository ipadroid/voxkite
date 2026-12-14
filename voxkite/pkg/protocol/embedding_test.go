package protocol

import (
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestIPCEmbeddingContract(t *testing.T) {
	golden := `{"v":1,"type":"embedding.encode","request_id":"rpc-25","generation":4,"payload":{"model":"q8","input":["你好"],"dimensions":1024,"profile":"raw-v1"}}`
	env, err := Decode([]byte(golden))
	if err != nil {
		t.Fatal(err)
	}
	req, err := env.DecodeEmbedding()
	if err != nil || req.Model != "q8" || len(req.Input) != 1 || req.Input[0] != "你好" || req.Dimensions != 1024 {
		t.Fatalf("request %+v, %v", req, err)
	}
	if _, err := DecodeRealtime([]byte(golden)); speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("WebSocket: %v", err)
	}
	for _, raw := range []string{
		strings.Replace(golden, `,"generation":4`, "", 1),
		strings.Replace(golden, `"generation":4`, `"generation":4,"seq":1`, 1),
	} {
		if _, err := Decode([]byte(raw)); speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("invalid envelope: %v", err)
		}
	}
	env.Payload = []byte(`{"model":"q8","input":["x"],"dimensions":null,"profile":"raw-v1"}`)
	if _, err := env.DecodeEmbedding(); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("null dimension: %v", err)
	}
	env.Payload = []byte(strings.Repeat("x", MaxEmbeddingPayloadBytes+1))
	if _, err := env.DecodeEmbedding(); speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("oversize: %v", err)
	}
}
