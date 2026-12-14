package ws

import (
	"math"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestRealtimeCommand(t *testing.T) {
	for _, tc := range []struct {
		input string
		code  speech.Code
	}{
		{`{"v":1,"type":"session.create","request_id":"x","extra":1}`, ""},
		{`{"v":1,"type":"session.finish","request_id":"` + strings.Repeat("x", 128) + `"}`, ""},
		{`{"v":1,"type":"session.cancel","request_id":"` + strings.Repeat("x", 129) + `"}`, speech.CodeInvalidArgument},
		{`{"v":2,"type":"session.create","request_id":"x"}`, speech.CodeUnsupported},
		{`{"v":1,"type":"ping","request_id":"x"}`, speech.CodeInvalidArgument},
		{`{"v":1,"type":"session.finish","request_id":" "}`, speech.CodeInvalidArgument},
		{`{"v":1,"type":"session.create","request_id":"x","session_id":"12345678-1234-1234-1234-123456789abc"}`, speech.CodeInvalidArgument},
		{string([]byte{0xff}), speech.CodeInvalidArgument},
		{strings.Repeat(" ", 16385), speech.CodeInvalidArgument},
	} {
		_, err := decodeRealtimeCommand([]byte(tc.input))
		if speech.CodeOf(err) != tc.code {
			t.Fatalf("%q: %v", tc.input, err)
		}
	}
}

func TestRealtimeConfig(t *testing.T) {
	for _, tc := range []struct {
		payload string
		code    speech.Code
	}{
		{`{"model":"m"}`, ""}, {`{"model":" "}`, speech.CodeInvalidArgument},
		{`{"model":"m","audio":{}}`, speech.CodeInvalidArgument},
		{`{"model":"m","purpose":"assessment","mode":"fast"}`, speech.CodeAssessmentPolicy},
		{`[]`, speech.CodeInvalidArgument},
	} {
		e := protocol.Envelope{Type: protocol.CmdSessionCreate, Payload: []byte(tc.payload)}
		c, err := realtimeSessionConfig(e)
		if speech.CodeOf(err) != tc.code {
			t.Fatalf("%s: %v", tc.payload, err)
		}
		if err == nil && c.Format != speech.FormatPCM16Mono16k {
			t.Fatal(c)
		}
	}
}

func TestRealtimePCM(t *testing.T) {
	for _, tc := range []struct {
		n     int
		start int64
		ok    bool
	}{{2, 0, true}, {3200, 0, true}, {1, 0, false}, {3202, 0, false}, {3, 0, false}, {2, -1, false}, {2, math.MaxInt64, false}, {2, math.MaxInt64 - 1, true}} {
		b := make([]byte, tc.n)
		f, err := decodeRealtimePCM(b, tc.start)
		if (err == nil) != tc.ok {
			t.Fatal(tc, err)
		}
		if err == nil && (&f.Data[0] != &b[0] || f.Format != speech.FormatPCM16Mono16k || f.StartSample != tc.start) {
			t.Fatal("frame copied or wrong format or offset")
		}
	}
}

func TestRealtimeEvent(t *testing.T) {
	for _, ev := range []speech.Event{{Type: speech.EventSessionCreated, SessionID: "12345678-1234-1234-1234-123456789abc", Seq: 1, Payload: speech.SessionCreatedPayload{}}, {Type: speech.EventSessionCanceled, SessionID: "12345678-1234-1234-1234-123456789abc", Seq: 2, Payload: speech.SessionCanceledPayload{}}} {
		b, err := encodeRealtimeEvent(ev, "r")
		if err != nil {
			t.Fatal(err)
		}
		e, err := protocol.Decode(b)
		if err != nil || e.RequestID != "r" || e.Seq != ev.Seq || e.SessionID != ev.SessionID || e.Type != string(ev.Type) || e.Generation != 0 {
			t.Fatal(string(b), err)
		}
	}
}
