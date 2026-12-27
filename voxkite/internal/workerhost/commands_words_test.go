package workerhost

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type spyWordRuntime struct {
	*fakeRuntime
	mu      sync.Mutex
	configs []speech.SessionConfig
}

func (s *spyWordRuntime) NewSession(ctx context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	s.mu.Lock()
	s.configs = append(s.configs, cfg)
	s.mu.Unlock()
	return s.fakeRuntime.NewSession(ctx, cfg)
}

func TestWorkerhostTranscribeBeginWordTimestamps(t *testing.T) {
	rt := &spyWordRuntime{fakeRuntime: newFakeRuntime()}
	h, _ := newTestHost(t, Options{Runtime: rt})
	peer := startTestHost(t, h)
	peer.hello(t, "hello-words", protocol.Version, 0, nil, 0)

	// session.create 携带 word_timestamps 必须被拒绝
	peer.sendCommand(t, "req-sc", protocol.CmdSessionCreate, protocol.SessionCreatePayload{
		Model:          speech.WordTimestampModel,
		WordTimestamps: true,
	}, 0)
	scReply := peer.nextEnvelopeWithRequestID(t, "req-sc")
	if scReply.Type != protocol.TypeError {
		t.Fatalf("session.create with word_timestamps returned %q, want error", scReply.Type)
	}

	// transcribe.begin 携带 word_timestamps 透传至 SessionConfig
	peer.sendCommand(t, "req-tb", protocol.CmdTranscribeBegin, protocol.SessionCreatePayload{
		Model:          speech.WordTimestampModel,
		WordTimestamps: true,
	}, 0)
	tbReply := peer.nextEnvelopeWithRequestID(t, "req-tb")
	if tbReply.Type != string(speech.EventSessionCreated) {
		t.Fatalf("transcribe.begin returned %q, want session.created", tbReply.Type)
	}

	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.configs) != 1 || !rt.configs[0].WordTimestamps {
		t.Fatalf("recorded SessionConfigs = %+v, want WordTimestamps=true", rt.configs)
	}
}

func TestWorkerhostFinishRejectsTranscriptBeyondIPC(t *testing.T) {
	words := make([]speech.Word, speech.MaxTimedWords)
	for i := range words {
		words[i] = speech.Word{Word: strings.Repeat("w", 300), Start: float64(i) * 0.01, End: float64(i)*0.01 + 0.005}
	}
	huge := speech.Transcript{
		RawText:      "x",
		SelectedText: "x",
		Mode:         speech.ModeRaw,
		Purpose:      speech.PurposeGeneral,
		Words:        words,
	}
	sess := newFakeSession()
	sess.finish = func(context.Context) (speech.Transcript, error) {
		return huge, nil
	}
	rt := newFakeRuntime()
	rt.newSession = func(context.Context, speech.SessionConfig) (speech.Session, error) {
		return sess, nil
	}
	h, _ := newTestHost(t, Options{Runtime: rt})
	peer := startTestHost(t, h)
	peer.hello(t, "hello-words-limit", protocol.Version, 0, nil, 0)

	peer.sendCommand(t, "req-create", protocol.CmdSessionCreate, protocol.SessionCreatePayload{Model: "fake-model"}, 0)
	created := peer.nextEnvelopeOfType(t, string(speech.EventSessionCreated))
	peer.sendSessionCommand(t, "req-finish", protocol.CmdSessionFinish, created.SessionID, nil)
	reply := peer.nextEnvelopeWithRequestID(t, "req-finish")
	if reply.Type != protocol.TypeError {
		t.Fatalf("oversized finish returned %q, want error", reply.Type)
	}
	var payload speech.ErrorPayload
	if err := reply.DecodePayload(&payload); err != nil {
		t.Fatalf("DecodePayload: %v", err)
	}
	if payload.Error.Code != speech.CodeResourceExhausted {
		t.Fatalf("oversized finish code = %q, want %q", payload.Error.Code, speech.CodeResourceExhausted)
	}
}
