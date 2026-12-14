package protocol

import (
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestTextRewriteEnvelope(t *testing.T) {
	for _, command := range []string{CmdTextRewrite, CmdTextRewriteCancel} {
		env, err := NewEnvelope(command, nil)
		if err != nil {
			t.Fatal(err)
		}
		env.RequestID = "rpc-12"
		if err := env.Validate(); speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("no generation: %v", err)
		}
		env.Generation = 1
		wire, err := Encode(env)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = Decode(wire); err != nil {
			t.Fatalf("IPC: %v", err)
		}
		if _, err = DecodeRealtime(wire); speech.CodeOf(err) != speech.CodeUnsupported {
			t.Fatalf("WebSocket: %v", err)
		}
		env.Seq = 1
		if err := env.Validate(); speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("event sequence on command: %v", err)
		}
	}
}

func TestDecodeTextRewrite(t *testing.T) {
	for _, tc := range []struct {
		payload string
		code    speech.Code
	}{
		{`{"text":"","mode":"smart"}`, ""},
		{`{"text":"今天","mode":"rewrite","style":"formal"}`, ""},
		{`{"mode":"smart"}`, speech.CodeInvalidArgument},
		{`{"text":null,"mode":"smart"}`, speech.CodeInvalidArgument},
		{`{"text":"raw","mode":"raw"}`, speech.CodeInvalidArgument},
		{`{"text":"raw","mode":"smart","purpose":"assessment"}`, speech.CodeAssessmentPolicy},
		{`{"text":"raw","mode":"smart","style":"unknown"}`, speech.CodeInvalidArgument},
		{`{"text":"` + strings.Repeat("x", MaxTextRewritePayloadBytes) + `","mode":"smart"}`, speech.CodeResourceExhausted},
	} {
		env := Envelope{Type: CmdTextRewrite, Payload: []byte(tc.payload)}
		_, err := env.DecodeTextRewrite()
		if code := speech.CodeOf(err); code != tc.code {
			t.Errorf("payload of %d bytes: got %v, want %q", len(tc.payload), err, tc.code)
		}
	}
}
