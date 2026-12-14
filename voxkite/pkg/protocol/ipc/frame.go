package ipc

import (
	"encoding/binary"
	"errors"
	"io"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Frame kinds of the IPC wire format.
const (
	// KindJSON marks a frame whose body is a JSON encoded protocol.Envelope.
	KindJSON byte = 1
	// KindAudio marks a frame whose body is an audio frame.
	KindAudio byte = 2
)

// Limits of the IPC wire format.
const (
	// MaxFrameBytes is the maximum number of bytes that follow the 4 byte
	// length prefix: one kind byte plus the frame body.
	MaxFrameBytes = 1 << 20

	// MaxSendQueue is the default capacity of the Conn send queue.
	MaxSendQueue = 64

	// AudioHeaderBytes is the fixed size of an audio frame body header:
	// 16 byte session UUID, 8 byte seq and 8 byte start sample.
	AudioHeaderBytes = 16 + 8 + 8
)

// AudioFrame is the payload of an audio frame.
//
// The PCM payload is PCM16 little endian and must hold at least one sample,
// so its length is even and never zero.
type AudioFrame struct {
	// SessionID is the raw 16 byte UUID of the session the audio belongs to.
	SessionID [16]byte
	// Seq is the per session audio frame counter. It starts at 1 and must
	// not skip a value.
	Seq uint64
	// StartSample is the absolute offset of the first PCM sample on the
	// session sample timeline.
	StartSample uint64
	// PCM is the PCM16 little endian payload. ReadFrame allocates a new
	// slice for it, the caller owns it afterwards.
	PCM []byte
}

// Frame is one decoded IPC frame.
type Frame struct {
	// Kind is the frame kind: KindJSON or KindAudio.
	Kind byte
	// JSON holds the JSON encoded protocol.Envelope of a KindJSON frame.
	JSON []byte
	// Audio holds the payload of a KindAudio frame.
	Audio AudioFrame
}

// ReadFrame reads exactly one frame from r.
//
// The wire format is a 4 byte big endian length that counts the bytes after
// the length prefix, followed by one kind byte and the frame body. The length
// must be between 1 and MaxFrameBytes; it is validated before any body buffer
// is allocated, so an illegal length never makes the reader consume the body.
//
// A JSON frame body must be a valid protocol.Envelope, otherwise the error of
// protocol.Decode is returned. An unknown kind yields UNSUPPORTED and a
// malformed audio body yields INVALID_ARGUMENT.
//
// At a frame boundary io.EOF is returned when the peer closed the stream; a
// frame that is cut short yields io.ErrUnexpectedEOF.
func ReadFrame(r io.Reader) (Frame, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return Frame{}, io.EOF
		}
		return Frame{}, err
	}

	length := binary.BigEndian.Uint32(hdr[:])
	if length < 1 || length > MaxFrameBytes {
		return Frame{}, speech.NewError(speech.CodeInvalidArgument,
			"frame length %d is out of range 1..%d", length, MaxFrameBytes)
	}

	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		if errors.Is(err, io.EOF) {
			return Frame{}, io.ErrUnexpectedEOF
		}
		return Frame{}, err
	}

	switch body[0] {
	case KindJSON:
		payload := make([]byte, len(body)-1)
		copy(payload, body[1:])
		if _, err := protocol.Decode(payload); err != nil {
			return Frame{}, err
		}
		return Frame{Kind: KindJSON, JSON: payload}, nil
	case KindAudio:
		audio, err := decodeAudio(body[1:])
		if err != nil {
			return Frame{}, err
		}
		return Frame{Kind: KindAudio, Audio: audio}, nil
	default:
		return Frame{}, speech.NewError(speech.CodeUnsupported, "unknown frame kind %d", body[0])
	}
}

// WriteJSONFrame writes one JSON frame holding env.
//
// The envelope is encoded with protocol.Encode, so the frame body is compact
// JSON without HTML escaping and without a trailing newline. An envelope that
// does not fit into MaxFrameBytes yields INVALID_ARGUMENT.
func WriteJSONFrame(w io.Writer, env protocol.Envelope) error {
	payload, err := protocol.Encode(env)
	if err != nil {
		return err
	}
	frame, err := encodeFrame(KindJSON, payload)
	if err != nil {
		return err
	}
	return writeFull(w, frame)
}

// WriteAudioFrame writes one audio frame holding a.
//
// The PCM payload must be PCM16 little endian, so its length must be even and
// at least 2 bytes. A frame that does not fit into MaxFrameBytes yields
// INVALID_ARGUMENT.
func WriteAudioFrame(w io.Writer, a AudioFrame) error {
	body, err := encodeAudio(a)
	if err != nil {
		return err
	}
	frame, err := encodeFrame(KindAudio, body)
	if err != nil {
		return err
	}
	return writeFull(w, frame)
}

// DecodeJSON decodes the JSON frame f into a protocol.Envelope.
//
// A frame that is not a JSON frame yields INVALID_ARGUMENT, a malformed
// envelope yields the error of protocol.Decode.
func DecodeJSON(f Frame) (protocol.Envelope, error) {
	if f.Kind != KindJSON {
		return protocol.Envelope{}, speech.NewError(speech.CodeInvalidArgument,
			"frame kind %d is not a JSON frame", f.Kind)
	}
	env, err := protocol.Decode(f.JSON)
	if err != nil {
		return protocol.Envelope{}, err
	}
	return env, nil
}

// decodeAudio parses an audio frame body.
func decodeAudio(body []byte) (AudioFrame, error) {
	if len(body) < AudioHeaderBytes {
		return AudioFrame{}, speech.NewError(speech.CodeInvalidArgument,
			"audio frame body is %d bytes, want at least %d", len(body), AudioHeaderBytes)
	}

	var a AudioFrame
	copy(a.SessionID[:], body[:16])
	a.Seq = binary.BigEndian.Uint64(body[16:24])
	a.StartSample = binary.BigEndian.Uint64(body[24:32])

	pcm := body[AudioHeaderBytes:]
	if len(pcm)%2 != 0 {
		return AudioFrame{}, speech.NewError(speech.CodeInvalidArgument,
			"audio pcm payload of %d bytes is not a multiple of 2", len(pcm))
	}
	if len(pcm) < 2 {
		return AudioFrame{}, speech.NewError(speech.CodeInvalidArgument,
			"audio pcm payload is empty")
	}

	a.PCM = make([]byte, len(pcm))
	copy(a.PCM, pcm)
	return a, nil
}

// encodeAudio serialises an audio frame body.
func encodeAudio(a AudioFrame) ([]byte, error) {
	if len(a.PCM) < 2 || len(a.PCM)%2 != 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"audio pcm payload of %d bytes is not an even number of at least 2 bytes", len(a.PCM))
	}

	body := make([]byte, AudioHeaderBytes+len(a.PCM))
	copy(body[:16], a.SessionID[:])
	binary.BigEndian.PutUint64(body[16:24], a.Seq)
	binary.BigEndian.PutUint64(body[24:32], a.StartSample)
	copy(body[AudioHeaderBytes:], a.PCM)
	return body, nil
}

// encodeFrame prefixes body with the length and the kind byte.
func encodeFrame(kind byte, body []byte) ([]byte, error) {
	length := 1 + len(body)
	if length > MaxFrameBytes {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"frame of %d bytes exceeds the limit of %d bytes", length, MaxFrameBytes)
	}

	frame := make([]byte, 4+length)
	binary.BigEndian.PutUint32(frame[:4], uint32(length))
	frame[4] = kind
	copy(frame[5:], body)
	return frame, nil
}

// writeFull writes b completely and reports a short write as an error.
func writeFull(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		if n <= 0 || n > len(b) {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}
