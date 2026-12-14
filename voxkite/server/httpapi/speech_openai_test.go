package httpapi

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

func TestOpenAISpeech(t *testing.T) {
	const path = "/openai/v1/audio/speech"
	const body = `{"model":"kokoro","input":"hello","voice":"af"`
	for _, tc := range []struct {
		name, path, token, body, errorCode string
		modelRate, wantStatus              int
		disabled                           bool
	}{
		{name: "wav", path: path, token: "token", body: body + `,"response_format":"wav","stream_format":"audio"}`, wantStatus: 200},
		{name: "pcm", path: path, token: "token", body: body + `,"response_format":"pcm","speed":1.25}`, wantStatus: 200},
		{name: "native_default", path: SpeechPath, token: "token", body: body + `}`, wantStatus: 200},
		{name: "omitted_format", path: path, token: "token", body: body + `}`, wantStatus: 422, errorCode: "unsupported_parameter"},
		{name: "mp3", path: path, token: "token", body: body + `,"response_format":"mp3"}`, wantStatus: 422, errorCode: "unsupported_parameter"},
		{name: "wrong_rate", path: path, token: "token", body: body + `,"response_format":"pcm"}`, modelRate: 16000, wantStatus: 422, errorCode: "unsupported_parameter"},
		{name: "sse", path: path, token: "token", body: body + `,"response_format":"wav","stream_format":"sse"}`, wantStatus: 422, errorCode: "unsupported_parameter"},
		{name: "instructions", path: path, token: "token", body: body + `,"response_format":"wav","instructions":"whisper"}`, wantStatus: 422, errorCode: "unsupported_parameter"},
		{name: "speed", path: path, token: "token", body: body + `,"response_format":"wav","speed":0}`, wantStatus: 400, errorCode: "invalid_parameter"},
		{name: "voice", path: path, token: "token", body: strings.Replace(body, `"af"`, `"alloy"`, 1) + `,"response_format":"wav"}`, wantStatus: 422, errorCode: "unsupported_parameter"},
		{name: "worker", path: path, token: "token", body: body + `,"response_format":"wav"}`, modelRate: -1, wantStatus: 422, errorCode: "unsupported_parameter"},
		{name: "disabled", path: path, token: "token", body: body + `,"response_format":"wav"}`, disabled: true, wantStatus: 422, errorCode: "unsupported_parameter"},
		{name: "auth", path: path, body: body + `,"response_format":"wav"}`, wantStatus: 401, errorCode: "invalid_api_key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &speechRuntime{}
			if tc.modelRate >= 0 {
				rate := tc.modelRate
				if rate == 0 {
					rate = 24000
				}
				rt.models = []speech.ModelCapabilities{speechModel("kokoro", rate)}
			}
			handler := ServiceHandler(ServiceOptions{
				AllowedHosts: []string{"example.test"},
				Auth: func(_ context.Context, token string) (middleware.Scopes, error) {
					if token == "token" {
						return middleware.NewScopes(middleware.ScopeInference), nil
					}
					return nil, speech.ErrUnauthenticated
				},
				Speech: SpeechOptions{Enabled: !tc.disabled, Runtime: rt, MaxInputBytes: 128, MaxChunkBytes: 128},
			})
			r := httptest.NewRequest(http.MethodPost, "http://example.test"+tc.path, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer "+tc.token)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tc.wantStatus {
				t.Fatalf("status=%d want %d, body=%s", w.Code, tc.wantStatus, w.Body)
			}
			if tc.errorCode != "" {
				var envelope struct {
					Error struct{ Code string } `json:"error"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil || envelope.Error.Code != tc.errorCode {
					t.Fatalf("error=%s, want %s", w.Body, tc.errorCode)
				}
				if len(rt.requests) != 0 {
					t.Fatal("rejected request reached synthesis")
				}
				return
			}
			data := w.Body.Bytes()
			if tc.name == "pcm" {
				if w.Header().Get("Content-Type") != "application/octet-stream" || !bytes.Equal(data, bytes.Repeat([]byte{1}, 16)) {
					t.Fatalf("expected raw PCM, headers=%v bytes=%x", w.Header(), data)
				}
				if len(rt.requests) != 1 || rt.requests[0].Speed != 1.25 {
					t.Fatalf("synthesis requests=%+v", rt.requests)
				}
			} else if w.Header().Get("Content-Type") != "audio/wav" || len(data) != 60 ||
				string(data[:4]) != "RIFF" || binary.LittleEndian.Uint32(data[24:28]) != 24000 {
				t.Fatalf("expected 24 kHz WAV, headers=%v bytes=%x", w.Header(), data)
			}
			if rt.closed != 1 {
				t.Fatalf("closed %d streams", rt.closed)
			}
		})
	}
}
