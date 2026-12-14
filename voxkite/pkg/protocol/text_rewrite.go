package protocol

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	// MaxTextRewritePayloadBytes bounds the encoded request payload.
	MaxTextRewritePayloadBytes = 64 << 10
	// MaxTextRewriteResultBytes bounds the encoded result.
	MaxTextRewriteResultBytes = 512 << 10
)

// TextRewritePayload carries the HTTP-compatible standalone rewrite input.
type TextRewritePayload struct {
	Text    string         `json:"text"`
	Mode    speech.Mode    `json:"mode"`
	Purpose speech.Purpose `json:"purpose,omitempty"`
	Style   rewrite.Style  `json:"style,omitempty"`
}

// TextRewriteResult carries the standalone rewrite output.
type TextRewriteResult struct {
	RawText        string   `json:"raw_text"`
	NormalizedText string   `json:"normalized_text"`
	RewrittenText  string   `json:"rewritten_text"`
	SelectedText   string   `json:"selected_text"`
	Warnings       []string `json:"warnings"`
}

// TextRewriteCancelPayload identifies the wire request to cancel.
type TextRewriteCancelPayload struct {
	TargetRequestID string `json:"target_request_id"`
}

// DecodeTextRewrite validates a standalone rewrite payload before scheduling.
func (e Envelope) DecodeTextRewrite() (TextRewritePayload, error) {
	var in TextRewritePayload
	if len(e.Payload) > MaxTextRewritePayloadBytes {
		return in, speech.ErrResourceExhausted
	}
	if !utf8.Valid(e.Payload) {
		return in, speech.ErrInvalidArgument
	}
	var wire struct {
		Text    *string        `json:"text"`
		Mode    speech.Mode    `json:"mode"`
		Purpose speech.Purpose `json:"purpose"`
		Style   rewrite.Style  `json:"style"`
	}
	if err := json.Unmarshal(e.Payload, &wire); err != nil || wire.Text == nil {
		return in, speech.ErrInvalidArgument
	}
	if err := speech.ValidatePurposeMode(wire.Purpose, wire.Mode); err != nil {
		return in, err
	}
	if (wire.Mode != speech.ModeSmart && wire.Mode != speech.ModeRewrite) || !wire.Style.Valid() {
		return in, speech.ErrInvalidArgument
	}
	return TextRewritePayload{Text: *wire.Text, Mode: wire.Mode, Purpose: wire.Purpose, Style: wire.Style}, nil
}
