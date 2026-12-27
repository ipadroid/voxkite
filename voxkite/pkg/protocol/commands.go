package protocol

import (
	"encoding/json"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Command and reply type names of the wire contract.
const (
	// CmdHello opens a session and negotiates the protocol version.
	CmdHello = "hello"
	// CmdHelloAck answers CmdHello.
	CmdHelloAck = "hello_ack"
	// CmdPing is the liveness probe.
	CmdPing = "ping"
	// CmdPong answers CmdPing.
	CmdPong = "pong"
	// CmdShutdown asks the peer to stop.
	CmdShutdown = "shutdown"
	// CmdRuntimeCapabilities asks for the runtime capability view.
	CmdRuntimeCapabilities = "runtime.capabilities"
	// CmdRuntimeMetrics asks for the process level metrics of the worker.
	// It is an IPC only control command: the parent pulls the snapshot, the
	// worker never pushes it.
	CmdRuntimeMetrics = "runtime.metrics"
	// CmdTextRewrite requests standalone text post-processing over IPC.
	CmdTextRewrite = "text.rewrite"
	// CmdTextRewriteCancel cancels an in-flight CmdTextRewrite over IPC.
	CmdTextRewriteCancel = "text.rewrite.cancel"
	// EmbeddingV1 negotiates standalone embedding and cancellation over IPC.
	EmbeddingV1 = "embedding.encode.v1"
	// CmdEmbedding encodes a standalone batch over IPC.
	CmdEmbedding = "embedding.encode"
	// CmdRequestCancel cancels an outstanding embedding request over IPC.
	CmdRequestCancel = "request.cancel"
	// CmdTranscribeBegin starts a file transcription; the audio itself is
	// transferred as a PCM session, never as a path.
	CmdTranscribeBegin = "transcribe.begin"
	// CmdSessionCreate creates a transcription session.
	CmdSessionCreate = "session.create"
	// CmdSessionFeed carries audio; on IPC the audio travels in a binary
	// frame instead of the JSON envelope.
	CmdSessionFeed = "session.feed"
	// CmdSessionFinish flushes, drains and aggregates the session.
	CmdSessionFinish = "session.finish"
	// CmdSessionCancel drops the pending work of the session.
	CmdSessionCancel = "session.cancel"
	// CmdModelList asks for the model catalog.
	CmdModelList = "model.list"
	// CmdModelLoad loads a model from the trusted catalog.
	CmdModelLoad = "model.load"
	// CmdModelUnload unloads a model.
	CmdModelUnload = "model.unload"
	// CmdModelStatus reports the residency of a model.
	CmdModelStatus = "model.status"
	// TypeResponse is the successful reply to a command.
	TypeResponse = "response"
	// TypeError is the failed reply to a command and the type of the
	// session error event.
	TypeError = "error"
)

// AllCommands lists every command type, including the two reply types.
var AllCommands = []string{
	CmdHello,
	CmdHelloAck,
	CmdPing,
	CmdPong,
	CmdShutdown,
	CmdRuntimeCapabilities,
	CmdRuntimeMetrics,
	CmdTextRewrite,
	CmdTextRewriteCancel,
	CmdEmbedding,
	CmdRequestCancel,
	CmdTranscribeBegin,
	CmdSessionCreate,
	CmdSessionFeed,
	CmdSessionFinish,
	CmdSessionCancel,
	CmdModelList,
	CmdModelLoad,
	CmdModelUnload,
	CmdModelStatus,
	TypeResponse,
	TypeError,
}

// IsCommand reports whether typ is a known command type.
func IsCommand(typ string) bool {
	for _, c := range AllCommands {
		if c == typ {
			return true
		}
	}
	return false
}

// HelloPayload is the payload of CmdHello.
type HelloPayload struct {
	ProtocolMajor int      `json:"protocol_major"`
	ProtocolMinor int      `json:"protocol_minor"`
	Nonce         string   `json:"nonce"`
	Capabilities  []string `json:"capabilities,omitempty"`
	Transport     string   `json:"transport,omitempty"`
	Peer          string   `json:"peer,omitempty"`
}

// HelloAckPayload is the payload of CmdHelloAck.
type HelloAckPayload struct {
	ProtocolMajor int      `json:"protocol_major"`
	ProtocolMinor int      `json:"protocol_minor"`
	Capabilities  []string `json:"capabilities,omitempty"`
	ServerVersion string   `json:"server_version,omitempty"`
}

// SessionCreatePayload is the payload of CmdSessionCreate. CmdTranscribeBegin
// reuses it and also accepts the optional word_timestamps selector.
type SessionCreatePayload struct {
	Model        string              `json:"model"`
	Language     string              `json:"language,omitempty"`
	Mode         speech.Mode         `json:"mode,omitempty"`
	Purpose      speech.Purpose      `json:"purpose,omitempty"`
	Audio        *speech.AudioFormat `json:"audio,omitempty"`
	Segmentation speech.Segmentation `json:"segmentation,omitempty"`
	Preview      bool                `json:"preview,omitempty"`
	// WordTimestamps is accepted only on transcribe.begin.
	WordTimestamps bool `json:"word_timestamps,omitempty"`
}

// ModelRef identifies a model in the trusted catalog. It is the payload of
// CmdModelLoad, CmdModelUnload and CmdModelStatus.
type ModelRef struct {
	Model string `json:"model"`
}

// ModelStatusPayload is the payload of CmdModelStatus. The state values are
// frozen by the model lifecycle task; only the shape is defined here.
type ModelStatusPayload struct {
	Model     string      `json:"model"`
	State     string      `json:"state"`
	Message   string      `json:"message,omitempty"`
	RefCount  int         `json:"ref_count,omitempty"`
	LoadedAt  *time.Time  `json:"loaded_at,omitempty"`
	LastUsed  *time.Time  `json:"last_used,omitempty"`
	ErrorCode speech.Code `json:"error_code,omitempty"`
	Retryable bool        `json:"retryable,omitempty"`
}

// RuntimeMetricsPayload is the result of CmdRuntimeMetrics.
//
// It carries the process level gauges of the worker that the parent may
// expose on its own metrics endpoint. A field that is absent means that the
// worker does not hold the corresponding series.
type RuntimeMetricsPayload struct {
	// AdaptiveState is the numeric state of the adaptive slicing state
	// machine of the worker: 0 normal, 1 degraded, 2 overloaded. The
	// encoding is the one of the voxkite_adaptive_state gauge. The field is
	// absent when the worker holds no adaptive state machine.
	AdaptiveState *int `json:"adaptive_state,omitempty"`
	// AudioBudget is absent when the worker does not report its audio budget.
	AudioBudget *AudioBudgetPayload `json:"audio_budget,omitempty"`
}

// AudioBudgetPayload is the aggregate audio budget of the current worker.
// It excludes per-session identities.
type AudioBudgetPayload struct {
	TotalBytes    int64            `json:"total_bytes"`
	UsedBytes     int64            `json:"used_bytes"`
	FreeBytes     int64            `json:"free_bytes"`
	ByCategory    map[string]int64 `json:"by_category"`
	UncappedBytes int64            `json:"uncapped_bytes"`
	GlobalBytes   int64            `json:"global_bytes"`
	ActiveLeases  int64            `json:"active_leases"`
	Rejected      int64            `json:"rejected"`
}

// ResponsePayload is the payload of TypeResponse. Result carries the
// command-specific result object, if any.
type ResponsePayload struct {
	Result json.RawMessage `json:"result,omitempty"`
}
