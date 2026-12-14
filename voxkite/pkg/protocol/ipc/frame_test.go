package ipc

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// wireSessionID is the UUID used by the examples in contracts/wire.md.
const wireSessionID = "3f79acbc-1d79-4d5b-9778-3f1e4f566e11"

// failReader serves the given bytes and then fails with err.
type failReader struct {
	data []byte
	err  error
	read int
}

func (r *failReader) Read(p []byte) (int, error) {
	if r.read >= len(r.data) {
		return 0, r.err
	}
	n := copy(p, r.data[r.read:])
	r.read += n
	return n, nil
}

// oneByteWriter accepts at most one byte per Write call.
type oneByteWriter struct {
	buf bytes.Buffer
}

func (w *oneByteWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := w.buf.WriteByte(p[0]); err != nil {
		return 0, err
	}
	return 1, nil
}

// codeOf returns the speech error code of err, or an empty code.
func codeOf(err error) speech.Code {
	var se *speech.Error
	if errors.As(err, &se) {
		return se.Code
	}
	return ""
}

func TestJSONFrameRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		env  protocol.Envelope
	}{
		{
			name: "session.create",
			env: protocol.Envelope{
				V:          protocol.Version,
				Type:       protocol.CmdSessionCreate,
				RequestID:  "req-1",
				Generation: 1,
				Payload:    json.RawMessage(`{"model":"sensevoice-int8","language":"auto","mode":"raw","purpose":"general"}`),
			},
		},
		{
			name: "session.created",
			env: protocol.Envelope{
				V:         protocol.Version,
				Type:      "session.created",
				RequestID: "req-1",
				SessionID: wireSessionID,
				Seq:       1,
				Payload:   json.RawMessage(`{"streaming":"simulated_streaming","segmentation":"custom","sample_rate":16000}`),
			},
		},
		{
			name: "transcript.final",
			env: protocol.Envelope{
				V:         protocol.Version,
				Type:      "transcript.final",
				SessionID: wireSessionID,
				Seq:       5,
				Payload:   json.RawMessage(`{"segment_id":1,"revision":1,"start_sample":6400,"end_sample":38400,"text":"hello","language":"en"}`),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := WriteJSONFrame(&buf, tc.env); err != nil {
				t.Fatalf("WriteJSONFrame: %v", err)
			}
			raw := buf.Bytes()

			length := binary.BigEndian.Uint32(raw[:4])
			if int(length) != len(raw)-4 {
				t.Fatalf("length prefix = %d, want %d", length, len(raw)-4)
			}
			if raw[4] != KindJSON {
				t.Fatalf("kind byte = %d, want %d", raw[4], KindJSON)
			}

			want, err := protocol.Encode(tc.env)
			if err != nil {
				t.Fatalf("protocol.Encode: %v", err)
			}
			if !bytes.Equal(raw[5:], want) {
				t.Fatalf("wire body = %q, want %q", raw[5:], want)
			}

			f, err := ReadFrame(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("ReadFrame: %v", err)
			}
			if f.Kind != KindJSON {
				t.Fatalf("frame kind = %d, want %d", f.Kind, KindJSON)
			}
			if !bytes.Equal(f.JSON, want) {
				t.Fatalf("frame JSON = %q, want %q", f.JSON, want)
			}

			env, err := DecodeJSON(f)
			if err != nil {
				t.Fatalf("DecodeJSON: %v", err)
			}
			if env.Type != tc.env.Type {
				t.Errorf("type = %q, want %q", env.Type, tc.env.Type)
			}
			if env.SessionID != tc.env.SessionID {
				t.Errorf("session_id = %q, want %q", env.SessionID, tc.env.SessionID)
			}
			if env.RequestID != tc.env.RequestID {
				t.Errorf("request_id = %q, want %q", env.RequestID, tc.env.RequestID)
			}
			if env.Seq != tc.env.Seq {
				t.Errorf("seq = %d, want %d", env.Seq, tc.env.Seq)
			}
			if !bytes.Equal(env.Payload, tc.env.Payload) {
				t.Errorf("payload = %q, want %q", env.Payload, tc.env.Payload)
			}
			if _, err := protocol.Decode(f.JSON); err != nil {
				t.Errorf("protocol.Decode(frame JSON): %v", err)
			}
		})
	}
}

func TestAudioFrameRoundTrip(t *testing.T) {
	var id [16]byte
	for i := range id {
		id[i] = byte(i + 1)
	}
	pcm := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08}
	want := AudioFrame{
		SessionID:   id,
		Seq:         0x0102030405060708,
		StartSample: 0x1122334455667788,
		PCM:         pcm,
	}

	var buf bytes.Buffer
	if err := WriteAudioFrame(&buf, want); err != nil {
		t.Fatalf("WriteAudioFrame: %v", err)
	}
	raw := buf.Bytes()

	if len(raw) != 4+1+AudioHeaderBytes+len(pcm) {
		t.Fatalf("frame size = %d, want %d", len(raw), 4+1+AudioHeaderBytes+len(pcm))
	}
	length := binary.BigEndian.Uint32(raw[:4])
	if int(length) != len(raw)-4 {
		t.Fatalf("length prefix = %d, want %d", length, len(raw)-4)
	}
	if raw[4] != KindAudio {
		t.Fatalf("kind byte = %d, want %d", raw[4], KindAudio)
	}
	if !bytes.Equal(raw[5:21], id[:]) {
		t.Fatalf("session uuid = %x, want %x", raw[5:21], id[:])
	}
	if got := binary.BigEndian.Uint64(raw[21:29]); got != want.Seq {
		t.Fatalf("seq = %#x, want %#x", got, want.Seq)
	}
	if got := binary.BigEndian.Uint64(raw[29:37]); got != want.StartSample {
		t.Fatalf("start_sample = %#x, want %#x", got, want.StartSample)
	}
	if !bytes.Equal(raw[37:], pcm) {
		t.Fatalf("pcm = %x, want %x", raw[37:], pcm)
	}

	f, err := ReadFrame(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if f.Kind != KindAudio {
		t.Fatalf("frame kind = %d, want %d", f.Kind, KindAudio)
	}
	if f.Audio.SessionID != want.SessionID {
		t.Errorf("session uuid = %x, want %x", f.Audio.SessionID, want.SessionID)
	}
	if f.Audio.Seq != want.Seq {
		t.Errorf("seq = %d, want %d", f.Audio.Seq, want.Seq)
	}
	if f.Audio.StartSample != want.StartSample {
		t.Errorf("start_sample = %d, want %d", f.Audio.StartSample, want.StartSample)
	}
	if !bytes.Equal(f.Audio.PCM, pcm) {
		t.Errorf("pcm = %x, want %x", f.Audio.PCM, pcm)
	}
	if len(f.Audio.PCM) != len(pcm) {
		t.Errorf("pcm length = %d, want %d", len(f.Audio.PCM), len(pcm))
	}
}

func TestReadFrameRejectsInvalidLength(t *testing.T) {
	for _, length := range []uint32{0, MaxFrameBytes + 1, 0xFFFFFFFF} {
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], length)
		r := &failReader{data: hdr[:], err: errors.New("body must not be read")}
		_, err := ReadFrame(r)
		if err == nil {
			t.Fatalf("length %d: expected an error", length)
		}
		if got := codeOf(err); got != speech.CodeInvalidArgument {
			t.Fatalf("length %d: code = %q, want %q", length, got, speech.CodeInvalidArgument)
		}
		if r.read != 4 {
			t.Fatalf("length %d: reader consumed %d bytes, want 4", length, r.read)
		}
	}
}

func TestFrameOfExactlyMaxFrameBytes(t *testing.T) {
	mk := func(n int) protocol.Envelope {
		return protocol.Envelope{
			V:         protocol.Version,
			Type:      protocol.CmdPing,
			RequestID: "p",
			Payload:   json.RawMessage(`{"padding":"` + strings.Repeat("x", n) + `"}`),
		}
	}
	base, err := protocol.Encode(mk(0))
	if err != nil {
		t.Fatalf("protocol.Encode: %v", err)
	}
	env := mk(MaxFrameBytes - 1 - len(base))
	payload, err := protocol.Encode(env)
	if err != nil {
		t.Fatalf("protocol.Encode: %v", err)
	}
	if len(payload) != MaxFrameBytes-1 {
		t.Fatalf("payload length = %d, want %d", len(payload), MaxFrameBytes-1)
	}

	var buf bytes.Buffer
	if err := WriteJSONFrame(&buf, env); err != nil {
		t.Fatalf("WriteJSONFrame: %v", err)
	}
	raw := buf.Bytes()
	if len(raw) != 4+MaxFrameBytes {
		t.Fatalf("frame size = %d, want %d", len(raw), 4+MaxFrameBytes)
	}
	if got := binary.BigEndian.Uint32(raw[:4]); got != MaxFrameBytes {
		t.Fatalf("length prefix = %d, want %d", got, MaxFrameBytes)
	}

	f, err := ReadFrame(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if f.Kind != KindJSON {
		t.Fatalf("kind = %d, want %d", f.Kind, KindJSON)
	}
	if !bytes.Equal(f.JSON, payload) {
		t.Fatalf("frame JSON differs from the encoded envelope")
	}
}

func TestWriteJSONFrameRejectsOversizedFrame(t *testing.T) {
	mk := func(n int) protocol.Envelope {
		return protocol.Envelope{
			V:         protocol.Version,
			Type:      protocol.CmdPing,
			RequestID: "p",
			Payload:   json.RawMessage(`{"padding":"` + strings.Repeat("x", n) + `"}`),
		}
	}
	base, err := protocol.Encode(mk(0))
	if err != nil {
		t.Fatalf("protocol.Encode: %v", err)
	}
	env := mk(MaxFrameBytes - len(base))
	var buf bytes.Buffer
	err = WriteJSONFrame(&buf, env)
	if err == nil {
		t.Fatal("expected an error for an oversized frame")
	}
	if got := codeOf(err); got != speech.CodeInvalidArgument {
		t.Fatalf("code = %q, want %q", got, speech.CodeInvalidArgument)
	}
	if buf.Len() != 0 {
		t.Fatalf("wrote %d bytes for a rejected frame", buf.Len())
	}
}

func TestReadFrameRejectsUnknownKind(t *testing.T) {
	raw := []byte{0, 0, 0, 2, 9, 0}
	_, err := ReadFrame(bytes.NewReader(raw))
	if err == nil {
		t.Fatal("expected an error for an unknown kind")
	}
	if got := codeOf(err); got != speech.CodeUnsupported {
		t.Fatalf("code = %q, want %q", got, speech.CodeUnsupported)
	}
}

func TestReadFrameTruncated(t *testing.T) {
	var jsonBuf bytes.Buffer
	if err := WriteJSONFrame(&jsonBuf, protocol.Envelope{V: protocol.Version, Type: protocol.CmdPing, RequestID: "r"}); err != nil {
		t.Fatalf("WriteJSONFrame: %v", err)
	}
	var audioBuf bytes.Buffer
	if err := WriteAudioFrame(&audioBuf, AudioFrame{PCM: []byte{1, 2}}); err != nil {
		t.Fatalf("WriteAudioFrame: %v", err)
	}

	frames := map[string][]byte{
		"json":  jsonBuf.Bytes(),
		"audio": audioBuf.Bytes(),
	}
	for name, raw := range frames {
		t.Run(name, func(t *testing.T) {
			if len(raw) < 8 {
				t.Fatalf("test frame is too small: %d bytes", len(raw))
			}
			for i := 0; i < len(raw); i++ {
				_, err := ReadFrame(bytes.NewReader(raw[:i]))
				switch {
				case i == 0:
					if !errors.Is(err, io.EOF) {
						t.Fatalf("truncation %d: err = %v, want io.EOF", i, err)
					}
				default:
					if !errors.Is(err, io.ErrUnexpectedEOF) {
						t.Fatalf("truncation %d: err = %v, want io.ErrUnexpectedEOF", i, err)
					}
				}
			}
		})
	}

	raw := frames["json"]
	want, err := ReadFrame(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	for name, r := range map[string]io.Reader{
		"one byte": iotest.OneByteReader(bytes.NewReader(raw)),
		"half":     iotest.HalfReader(bytes.NewReader(raw)),
	} {
		got, err := ReadFrame(r)
		if err != nil {
			t.Fatalf("%s reader: %v", name, err)
		}
		if got.Kind != want.Kind || !bytes.Equal(got.JSON, want.JSON) {
			t.Fatalf("%s reader: frame differs from the reference frame", name)
		}
	}
}

func TestReadFrameRejectsInvalidAudio(t *testing.T) {
	cases := []struct {
		name string
		body []byte
	}{
		{name: "short body", body: make([]byte, 10)},
		{name: "odd pcm", body: append(make([]byte, AudioHeaderBytes), 1, 2, 3)},
		{name: "empty pcm", body: make([]byte, AudioHeaderBytes)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := make([]byte, 4, 4+1+len(tc.body))
			binary.BigEndian.PutUint32(raw, uint32(1+len(tc.body)))
			raw = append(raw, KindAudio)
			raw = append(raw, tc.body...)

			_, err := ReadFrame(bytes.NewReader(raw))
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := codeOf(err); got != speech.CodeInvalidArgument {
				t.Fatalf("code = %q, want %q", got, speech.CodeInvalidArgument)
			}
		})
	}
}

func TestWriteAudioFrameRejectsInvalidPCM(t *testing.T) {
	for _, pcm := range [][]byte{nil, {}, {1}, {1, 2, 3}} {
		var buf bytes.Buffer
		err := WriteAudioFrame(&buf, AudioFrame{PCM: pcm})
		if err == nil {
			t.Fatalf("pcm %v: expected an error", pcm)
		}
		if got := codeOf(err); got != speech.CodeInvalidArgument {
			t.Fatalf("pcm %v: code = %q, want %q", pcm, got, speech.CodeInvalidArgument)
		}
		if buf.Len() != 0 {
			t.Fatalf("pcm %v: wrote %d bytes for a rejected frame", pcm, buf.Len())
		}
	}
}

func TestWriteFrameHandlesShortWrites(t *testing.T) {
	env := protocol.Envelope{V: protocol.Version, Type: protocol.CmdPing, RequestID: "r"}
	var reference bytes.Buffer
	if err := WriteJSONFrame(&reference, env); err != nil {
		t.Fatalf("WriteJSONFrame: %v", err)
	}

	w := &oneByteWriter{}
	if err := WriteJSONFrame(w, env); err != nil {
		t.Fatalf("WriteJSONFrame: %v", err)
	}
	if !bytes.Equal(w.buf.Bytes(), reference.Bytes()) {
		t.Fatalf("short write produced %x, want %x", w.buf.Bytes(), reference.Bytes())
	}

	audio := AudioFrame{Seq: 7, StartSample: 9, PCM: []byte{1, 2, 3, 4}}
	var audioReference bytes.Buffer
	if err := WriteAudioFrame(&audioReference, audio); err != nil {
		t.Fatalf("WriteAudioFrame: %v", err)
	}
	aw := &oneByteWriter{}
	if err := WriteAudioFrame(aw, audio); err != nil {
		t.Fatalf("WriteAudioFrame: %v", err)
	}
	if !bytes.Equal(aw.buf.Bytes(), audioReference.Bytes()) {
		t.Fatalf("short write produced %x, want %x", aw.buf.Bytes(), audioReference.Bytes())
	}
}

func TestDecodeJSONRejectsNonJSONFrame(t *testing.T) {
	f := Frame{Kind: KindAudio}
	_, err := DecodeJSON(f)
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := codeOf(err); got != speech.CodeInvalidArgument {
		t.Fatalf("code = %q, want %q", got, speech.CodeInvalidArgument)
	}
}
