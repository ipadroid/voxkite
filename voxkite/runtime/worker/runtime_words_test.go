package worker

import (
	"bytes"
	"context"
	"testing"

	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func wordTimestampWAV(t *testing.T, samples int) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer, err := audio.NewWAVWriter(&buf, workerSampleRate, 1)
	if err != nil {
		t.Fatalf("NewWAVWriter: %v", err)
	}
	if err := writer.WritePCM16(make([]byte, samples*2)); err != nil {
		t.Fatalf("WritePCM16: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return buf.Bytes()
}

func TestWorkerTranscribeWordTimestamps(t *testing.T) {
	payloads := make(chan protocol.SessionCreatePayload, 4)
	rt, _ := startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
		switch env.Type {
		case protocol.CmdTranscribeBegin:
			var payload protocol.SessionCreatePayload
			if err := env.DecodePayload(&payload); err != nil {
				t.Errorf("DecodePayload: %v", err)
				return
			}
			payloads <- payload
			w.answerCreated(env)
		case protocol.CmdSessionFinish:
			completed, err := protocol.NewEnvelope(string(speech.EventSessionCompleted), speech.Transcript{
				RawText:      "hello",
				SelectedText: "hello",
				Mode:         speech.ModeRaw,
				Purpose:      speech.PurposeGeneral,
				Words:        []speech.Word{{Word: "hello", Start: 0.1, End: 0.4}},
			})
			if err != nil {
				t.Errorf("NewEnvelope: %v", err)
				return
			}
			completed.RequestID = env.RequestID
			completed.SessionID = env.SessionID
			completed.Seq = 2
			completed.Generation = env.Generation
			w.send(completed)
		default:
			fakeHandler(w, env)
		}
	})

	// NewSession 不允许 WordTimestamps
	_, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Model:          speech.WordTimestampModel,
		WordTimestamps: true,
	})
	if speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("NewSession with WordTimestamps = %v (code %v), want %v", err, speech.CodeOf(err), speech.CodeUnsupported)
	}

	// 非 raw 模式被拒绝
	_, err = rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Model:          speech.WordTimestampModel,
		Mode:           speech.ModeFast,
		WordTimestamps: true,
		Audio:          bytes.NewReader(wordTimestampWAV(t, 1600)),
	})
	if speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("Transcribe fast mode = %v (code %v), want %v", err, speech.CodeOf(err), speech.CodeUnsupported)
	}

	// 不支持模型被拒绝
	_, err = rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Model:          "sensevoice-int8",
		WordTimestamps: true,
		Audio:          bytes.NewReader(wordTimestampWAV(t, 1600)),
	})
	if speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("Transcribe unsupported model = %v (code %v), want %v", err, speech.CodeOf(err), speech.CodeUnsupported)
	}

	// 正常请求透传 word_timestamps 并保留返回 Words
	tr, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Model:          speech.WordTimestampModel,
		WordTimestamps: true,
		Audio:          bytes.NewReader(wordTimestampWAV(t, 1600)),
	})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	select {
	case seenPayload := <-payloads:
		if !seenPayload.WordTimestamps {
			t.Fatal("transcribe.begin payload did not set word_timestamps=true")
		}
	default:
		t.Fatal("worker received no transcribe.begin")
	}
	if len(tr.Words) != 1 || tr.Words[0].Word != "hello" {
		t.Fatalf("tr.Words = %+v, want [hello]", tr.Words)
	}
}
