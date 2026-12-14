package services

import (
	"context"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestEarlyDictationCapture(t *testing.T) {
	cap := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	speech := NewSpeechService(nil, NewAudioService(cap))
	client := &fakeSpeechClient{}
	speech.clientFactory = func() (SpeechClient, error) { return client, nil }
	svc := NewDictationService(speech, nil, nil, platform.Adapter{})
	defer svc.Close()
	adapter := &speechServiceAdapter{svc: svc}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := time.Now()
	early, stop, err := adapter.BeginCapture(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("fake input ready %v", time.Since(start))
	cap.streams[0].emit(make([]byte, 640))
	if _, err := speech.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"}); err == nil {
		t.Fatal("accepted conflicting session")
	}
	stop()
	if !cap.streams[0].stopped.Load() {
		t.Fatal("microphone still active after release")
	}
	id, err := adapter.StartRealtime(early, "", "sensevoice-int8", "", "fast")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := speech.StopRealtime(id); err != nil {
		t.Fatal(err)
	}
	if len(cap.streams) != 1 || client.sessions[0].fedBytes != 640 {
		t.Fatal("initial audio lost or device reopened")
	}
	_, _, err = adapter.BeginCapture(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	for deadline := time.Now().Add(time.Second); !cap.streams[1].stopped.Load(); {
		if time.Now().After(deadline) {
			t.Fatal("canceled input still active")
		}
		time.Sleep(time.Millisecond)
	}
}

type burstSession struct {
	*fakeSpeechSession
	reject   error
	attempts int
}

func (s *burstSession) Feed(ctx context.Context, frame speech.AudioFrame) error {
	s.attempts++
	if s.attempts == 65 {
		return s.reject
	}
	return s.fakeSpeechSession.Feed(ctx, frame)
}

func TestBufferedSpeechAdmission(t *testing.T) {
	for _, rejection := range []error{speech.ErrBackpressure, speech.ErrAudioAdmissionUnknown} {
		session := &burstSession{fakeSpeechSession: &fakeSpeechSession{events: make(chan speech.Event, 4)}, reject: rejection}
		frame := speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: make([]byte, 640)}
		for i := 0; i < 160; i++ {
			err := feedWithBackpressure(context.Background(), session, frame)
			if rejection == speech.ErrAudioAdmissionUnknown && i == 64 {
				if err != rejection || session.attempts != 65 || session.fedBytes != 64*640 {
					t.Fatal(err, session.attempts, session.fedBytes)
				}
				break
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if rejection == speech.ErrBackpressure && (session.attempts != 161 || session.fedBytes != 160*640) {
			t.Fatal(session.attempts, session.fedBytes)
		}
	}
}
