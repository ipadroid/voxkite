package client

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	realtimeSubprotocol    = "voxkite.v1"
	maxRealtimeCreateBytes = 16 * 1024
)

func (c *Client) openRealtime(ctx context.Context, cfg speech.SessionConfig) (*websocket.Conn, speech.Event, error) {
	conn, event, _, err := c.openRealtimeAdmission(ctx, cfg)
	return conn, event, err
}

func (c *Client) openRealtimeAdmission(ctx context.Context, cfg speech.SessionConfig) (*websocket.Conn, speech.Event, bool, error) {
	empty := speech.Event{}
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, empty, false, speech.NewError(speech.CodeInvalidArgument, "model is required")
	}
	if cfg.Streaming != "" && !cfg.Streaming.Valid() {
		return nil, empty, false, speech.NewError(speech.CodeInvalidArgument, "invalid streaming mode")
	}
	if cfg.Mode == "" {
		cfg.Mode = speech.ModeRaw
	}
	if cfg.Purpose == "" {
		cfg.Purpose = speech.PurposeGeneral
	}
	if err := speech.ValidatePurposeMode(cfg.Purpose, cfg.Mode); err != nil {
		return nil, empty, false, err
	}
	if cfg.Format != (speech.AudioFormat{}) && cfg.Format != speech.FormatPCM16Mono16k {
		return nil, empty, false, speech.NewError(speech.CodeInvalidArgument, "invalid audio format")
	}
	var audio *speech.AudioFormat
	if cfg.Format != (speech.AudioFormat{}) {
		audio = &cfg.Format
	}
	basePayload := protocol.SessionCreatePayload{Model: cfg.Model, Language: cfg.Language, Mode: cfg.Mode, Purpose: cfg.Purpose, Audio: audio, Segmentation: cfg.Segmentation, Preview: cfg.Preview}
	payload := struct {
		protocol.SessionCreatePayload
		Streaming      speech.Streaming `json:"streaming,omitempty"`
		AudioAdmission string           `json:"audio_admission,omitempty"`
	}{SessionCreatePayload: basePayload, Streaming: cfg.Streaming}
	if c.opts.ConfirmAudioAdmission {
		payload.AudioAdmission = protocol.RealtimeAudioAdmissionV1
	}
	env, err := protocol.NewEnvelope(protocol.CmdSessionCreate, payload)
	if err != nil {
		return nil, empty, false, speech.NewError(speech.CodeInternal, "request failed")
	}
	env.RequestID = "create"
	data, err := protocol.Encode(env)
	if err != nil {
		return nil, empty, false, speech.NewError(speech.CodeInternal, "request failed")
	}
	if len(data) > maxRealtimeCreateBytes {
		return nil, empty, false, speech.NewError(speech.CodeInvalidArgument, "session configuration is too large")
	}
	ctx, cancel := c.requestContext(ctx)
	defer cancel()
	u := c.endpointURL("v1/realtime")
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	var conn *websocket.Conn
	for attempt := 0; attempt < c.opts.MaxAttempts; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, empty, false, speech.NewError(speech.CodeInternal, "request failed")
		}
		if err = c.authorize(req); err != nil {
			return nil, empty, false, err
		}
		var resp *http.Response
		conn, resp, err = websocket.Dial(ctx, u.String(), &websocket.DialOptions{HTTPClient: c.http, HTTPHeader: req.Header, Subprotocols: []string{realtimeSubprotocol}})
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return nil, empty, false, ctx.Err()
		}
		if errors.Is(err, context.Canceled) {
			return nil, empty, false, context.Canceled
		}
		var networkError net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkError) && networkError.Timeout()) {
			return nil, empty, false, context.DeadlineExceeded
		}
		retry := false
		delay := c.opts.RetryDelay
		result := error(speech.NewError(speech.CodeUnavailable, "connection failed"))
		if resp != nil && resp.Body != nil {
			result = decodeHTTPError(resp)
			resp.Body.Close()
			retry = retryableHTTPResponse(resp.StatusCode, speech.CodeOf(result))
			delay = retryDelay(resp, delay)
		} else {
			retry = networkError != nil && networkError.Temporary()
		}
		if !retry || attempt+1 >= c.opts.MaxAttempts {
			return nil, empty, false, result
		}
		if err = waitRetry(ctx, delay); err != nil {
			return nil, empty, false, err
		}
	}
	if conn.Subprotocol() != realtimeSubprotocol {
		conn.CloseNow()
		return nil, empty, false, speech.NewError(speech.CodeInternal, "invalid response")
	}
	conn.SetReadLimit(bodyLimit)
	fail := func(err error) (*websocket.Conn, speech.Event, bool, error) {
		conn.CloseNow()
		return nil, empty, false, err
	}
	if err = conn.Write(ctx, websocket.MessageText, data); err != nil {
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		return fail(speech.NewError(speech.CodeUnavailable, "connection failed"))
	}
	typ, body, err := conn.Read(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		return fail(speech.NewError(speech.CodeUnavailable, "connection failed"))
	}
	if typ != websocket.MessageText {
		return fail(speech.NewError(speech.CodeInternal, "invalid response"))
	}
	var bare struct {
		Error *speech.ErrorBody `json:"error"`
	}
	if json.Unmarshal(body, &bare) == nil && bare.Error != nil {
		return fail(realtimeError(bare.Error.Code))
	}
	reply, err := protocol.Decode(body)
	if err != nil {
		return fail(speech.NewError(speech.CodeInternal, "invalid response"))
	}
	if reply.Type == protocol.TypeError {
		var p speech.ErrorPayload
		if reply.DecodePayload(&p) != nil {
			return fail(speech.NewError(speech.CodeInternal, "invalid response"))
		}
		return fail(realtimeError(p.Error.Code))
	}
	if reply.Type != string(speech.EventSessionCreated) || reply.Seq != 1 || reply.RequestID != "create" {
		return fail(speech.NewError(speech.CodeInternal, "invalid response"))
	}
	ev, err := protocol.EnvelopeToEvent(reply)
	if err != nil {
		return fail(speech.NewError(speech.CodeInternal, "invalid response"))
	}
	p, ok := ev.Payload.(speech.SessionCreatedPayload)
	if !ok || !p.Streaming.Valid() || !p.Segmentation.Valid() || p.SampleRate != 16000 {
		return fail(speech.NewError(speech.CodeInternal, "invalid response"))
	}
	if cfg.Streaming == speech.StreamingTrue && p.Streaming != speech.StreamingTrue {
		return fail(speech.NewError(speech.CodeUnsupported, "server did not negotiate true_streaming"))
	}
	var extension struct {
		AudioAdmission string `json:"audio_admission"`
	}
	if err := reply.DecodePayload(&extension); err != nil {
		return fail(speech.ErrInternal)
	}
	return conn, ev, c.opts.ConfirmAudioAdmission && extension.AudioAdmission == protocol.RealtimeAudioAdmissionV1, nil
}

func realtimeError(code speech.Code) error {
	if !code.Valid() {
		code = speech.CodeInternal
	}
	return speech.NewError(code, "remote request failed")
}
