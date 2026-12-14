package workerhost

import (
	"encoding/json"
	"testing"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestWorkerCapabilitiesAndModelsDescribeRoutableFamilies(t *testing.T) {
	h, _ := newTestHost(t, Options{})
	peer := startTestHost(t, h)
	peer.hello(t, "hello-s05", protocol.Version, 0, nil, 0)
	for _, tc := range []struct{ id, command string }{{"caps-s05", protocol.CmdRuntimeCapabilities}, {"models-s05", protocol.CmdModelList}} {
		peer.sendCommand(t, tc.id, tc.command, nil, 0)
		response := peer.nextEnvelopeWithRequestID(t, tc.id)
		if response.Type != protocol.TypeResponse {
			t.Fatalf("%s: %s", tc.command, response.Type)
		}
		var payload protocol.ResponsePayload
		if err := response.DecodePayload(&payload); err != nil {
			t.Fatal(err)
		}
		var caps speech.Capabilities
		if err := json.Unmarshal(payload.Result, &caps); err != nil {
			t.Fatal(err)
		}
		if tc.command == protocol.CmdRuntimeCapabilities && caps.Mode != "worker" {
			t.Fatalf("mode = %q", caps.Mode)
		}
		if len(caps.Models) != 1 || caps.Models[0].ID != "fake-model" {
			t.Fatalf("models = %+v", caps.Models)
		}
	}
}
