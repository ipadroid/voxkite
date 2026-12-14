package ipc

import (
	"bytes"
	"testing"

	"github.com/ipadroid/voxkite/pkg/protocol"
)

// FuzzReadFrame checks that arbitrary input never panics and that every frame
// returned without an error is well formed.
func FuzzReadFrame(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0, 0, 0, 1, 1})
	f.Add([]byte{0, 0, 0, 2, 2})

	var jsonFrame bytes.Buffer
	if err := WriteJSONFrame(&jsonFrame, protocol.Envelope{V: protocol.Version, Type: protocol.CmdPing, RequestID: "f"}); err != nil {
		f.Fatalf("WriteJSONFrame: %v", err)
	}
	f.Add(jsonFrame.Bytes())

	var audioFrame bytes.Buffer
	if err := WriteAudioFrame(&audioFrame, AudioFrame{Seq: 1, StartSample: 2, PCM: []byte{1, 2, 3, 4}}); err != nil {
		f.Fatalf("WriteAudioFrame: %v", err)
	}
	f.Add(audioFrame.Bytes())

	f.Fuzz(func(t *testing.T, data []byte) {
		frame, err := ReadFrame(bytes.NewReader(data))
		if err != nil {
			return
		}
		switch frame.Kind {
		case KindJSON:
			if _, err := DecodeJSON(frame); err != nil {
				t.Fatalf("a JSON frame must decode, got %v", err)
			}
		case KindAudio:
			if len(frame.Audio.PCM)%2 != 0 {
				t.Fatalf("audio pcm length %d is odd", len(frame.Audio.PCM))
			}
			if len(frame.Audio.PCM) < 2 {
				t.Fatalf("audio pcm length %d is empty", len(frame.Audio.PCM))
			}
		default:
			t.Fatalf("unknown frame kind %d", frame.Kind)
		}
	})
}
