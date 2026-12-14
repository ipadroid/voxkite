package ws

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	maxRealtimeControlBytes = 16 * 1024
	maxRealtimePCMBytes     = 3200
)

func wireError(code speech.Code) error {
	return speech.NewError(code, "invalid realtime message")
}

// realtimeSessionPayload is the payload of the realtime session create
// command.
//
// It is the frozen payload of the protocol extended by the streaming
// selector of the realtime endpoint. The selector is defined here and not
// in the protocol package: the protocol is shared with the IPC transport,
// and the incremental session is a property of the realtime endpoint.
//
// The selector accepts the values of the public streaming enumeration:
// "offline", "simulated_streaming" and "true_streaming". An absent
// selector keeps the offline pipeline, exactly like an empty
// speech.SessionConfig.Streaming does.
type realtimeSessionPayload struct {
	protocol.SessionCreatePayload
	// Streaming selects the recognition pipeline of the session.
	Streaming speech.Streaming `json:"streaming,omitempty"`
}

func decodeRealtimeCommand(data []byte) (protocol.Envelope, error) {
	if len(data) > maxRealtimeControlBytes || !utf8.Valid(data) {
		return protocol.Envelope{}, wireError(speech.CodeInvalidArgument)
	}
	e, err := protocol.Decode(data)
	if err != nil {
		return protocol.Envelope{}, wireError(speech.CodeOf(err))
	}
	if len(e.RequestID) > 128 || strings.TrimSpace(e.RequestID) == "" {
		return protocol.Envelope{}, wireError(speech.CodeInvalidArgument)
	}
	switch e.Type {
	case protocol.CmdSessionCreate:
		if e.SessionID != "" {
			return protocol.Envelope{}, wireError(speech.CodeInvalidArgument)
		}
	case protocol.CmdSessionFinish, protocol.CmdSessionCancel:
	default:
		return protocol.Envelope{}, wireError(speech.CodeInvalidArgument)
	}
	return e, nil
}

func realtimeSessionConfig(e protocol.Envelope) (speech.SessionConfig, error) {
	if e.Type != protocol.CmdSessionCreate {
		return speech.SessionConfig{}, wireError(speech.CodeInvalidArgument)
	}
	var p realtimeSessionPayload
	if err := e.DecodePayload(&p); err != nil {
		return speech.SessionConfig{}, wireError(speech.CodeOf(err))
	}
	if strings.TrimSpace(p.Model) == "" {
		return speech.SessionConfig{}, wireError(speech.CodeInvalidArgument)
	}
	format := speech.FormatPCM16Mono16k
	if p.Audio != nil && *p.Audio != format {
		return speech.SessionConfig{}, wireError(speech.CodeInvalidArgument)
	}
	if err := speech.ValidatePurposeMode(p.Purpose, p.Mode); err != nil {
		return speech.SessionConfig{}, wireError(speech.CodeOf(err))
	}
	streaming, err := realtimeStreaming(p.Streaming)
	if err != nil {
		return speech.SessionConfig{}, err
	}
	return speech.SessionConfig{
		Model:        p.Model,
		Language:     p.Language,
		Mode:         p.Mode,
		Purpose:      p.Purpose,
		Format:       format,
		Segmentation: p.Segmentation,
		Preview:      p.Preview,
		Streaming:    streaming,
	}, nil
}

// realtimeStreaming maps the streaming selector of the realtime endpoint
// onto the streaming behaviour of the session.
//
// The frozen contract reads two values of the session configuration: the
// empty value asks for the offline pipeline and "true_streaming" asks
// for the incremental decoder. The selector of the realtime endpoint is
// mapped onto exactly those two: an absent selector keeps the offline
// pipeline, and the offline selectors keep it as well — the offline
// pipeline already delivers its results per segment. An unknown value
// is refused with INVALID_ARGUMENT.
func realtimeStreaming(selector speech.Streaming) (speech.Streaming, error) {
	switch selector {
	case "", speech.StreamingOffline, speech.StreamingSimulated:
		return "", nil
	case speech.StreamingTrue:
		return speech.StreamingTrue, nil
	default:
		return "", wireError(speech.CodeInvalidArgument)
	}
}

func decodeRealtimePCM(pcm []byte, startSample int64) (speech.AudioFrame, error) {
	if len(pcm) < 2 || len(pcm) > maxRealtimePCMBytes || len(pcm)%2 != 0 || startSample < 0 || startSample > math.MaxInt64-int64(len(pcm)/2) {
		return speech.AudioFrame{}, wireError(speech.CodeInvalidArgument)
	}
	return speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: pcm, StartSample: startSample}, nil
}

func encodeRealtimeEvent(event speech.Event, requestID string) ([]byte, error) {
	e, err := protocol.EventToEnvelope(event)
	if err != nil {
		return nil, err
	}
	e.RequestID = requestID
	return protocol.Encode(e)
}
