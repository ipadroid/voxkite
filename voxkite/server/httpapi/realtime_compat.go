package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/ws"
)

const (
	openAIRealtimePath             = "/openai/v1/realtime"
	openAIRealtimeSampleRate       = 24000
	maxOpenAIRealtimeControlBytes  = 128 * 1024
	maxOpenAIRealtimeSetupBytes    = 16 * 1024
	maxOpenAIRealtimeAppendBytes   = 64 * 1024
	maxOpenAIRealtimeBase64Len     = 96 * 1024
	maxOpenAIRealtimeFeedChunkByte = 3200
	openAIRealtimeFeedQueueSize    = 32
)

func openAIRealtimeHandler(opts ws.RealtimeSessionOptions, lifecycle context.Context) http.Handler {
	if lifecycle == nil {
		lifecycle = context.Background()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeError(w, r, http.StatusMethodNotAllowed, speech.CodeInvalidArgument, "method not allowed")
			return
		}
		model, ok := parseOpenAIRealtimeQuery(r)
		if !ok {
			writeError(w, r, http.StatusBadRequest, speech.CodeInvalidArgument, "invalid realtime query parameters")
			return
		}
		if opts.Runtime == nil {
			writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, "service unavailable")
			return
		}
		// Origin 已由 service.go 的 protect(ScopeInference, ...) 校验。
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		serveOpenAIRealtime(lifecycle, conn, opts, model)
	})
}

// parseOpenAIRealtimeQuery 仅允许合法编码的 model（必填）与 intent（可选，仅 transcription），拒绝查询凭证。
func parseOpenAIRealtimeQuery(r *http.Request) (string, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return "", false
	}
	for k := range q {
		if k != "model" && k != "intent" {
			return "", false
		}
	}
	models := q["model"]
	if len(models) != 1 {
		return "", false
	}
	model := strings.TrimSpace(models[0])
	if model == "" || len(model) > 128 {
		return "", false
	}
	if intents, hasIntent := q["intent"]; hasIntent {
		if len(intents) != 1 || intents[0] != "transcription" {
			return "", false
		}
	}
	return model, true
}

type openAIRealtimeRead struct {
	typ  websocket.MessageType
	data []byte
}

type openAIRealtimeCommandHeader struct {
	Type    string `json:"type"`
	EventID string `json:"event_id"`
}

type openAIRealtimeSessionUpdate struct {
	Type    string                       `json:"type"`
	EventID string                       `json:"event_id"`
	Session *openAIRealtimeSessionConfig `json:"session"`
}

type openAIRealtimeSessionConfig struct {
	Type  string                     `json:"type"`
	Audio *openAIRealtimeAudioConfig `json:"audio"`
}

type openAIRealtimeAudioConfig struct {
	Input *openAIRealtimeAudioInput `json:"input"`
}

type openAIRealtimeAudioInput struct {
	Format        *openAIRealtimeAudioFormat        `json:"format"`
	Transcription *openAIRealtimeTranscriptionInput `json:"transcription"`
	TurnDetection json.RawMessage                   `json:"turn_detection"`
}

type openAIRealtimeAudioFormat struct {
	Type string `json:"type"`
	Rate int    `json:"rate"`
}

type openAIRealtimeTranscriptionInput struct {
	Model    string `json:"model"`
	Language string `json:"language"`
}

type openAIRealtimeAppend struct {
	Type    string `json:"type"`
	EventID string `json:"event_id"`
	Audio   string `json:"audio"`
}

type openAIRealtimeCommit struct {
	Type    string `json:"type"`
	EventID string `json:"event_id"`
}

func checkNoDuplicateJSONKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := validateJSONValue(dec); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing json")
	}
	return nil
}

func validateJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := keyTok.(string)
			if !ok {
				return errors.New("invalid json key")
			}
			if _, dup := seen[key]; dup {
				return errors.New("duplicate json key")
			}
			seen[key] = struct{}{}
			if err := validateJSONValue(dec); err != nil {
				return err
			}
		}
		end, err := dec.Token()
		if err != nil || end != json.Delim('}') {
			return errors.New("unclosed json object")
		}
	case '[':
		for dec.More() {
			if err := validateJSONValue(dec); err != nil {
				return err
			}
		}
		end, err := dec.Token()
		if err != nil || end != json.Delim(']') {
			return errors.New("unclosed json array")
		}
	}
	return nil
}

func decodeStrictJSON(data []byte, dst any) error {
	if err := checkNoDuplicateJSONKeys(data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("trailing json")
	}
	return nil
}

func validateOpenAISessionUpdate(data []byte, expectedModel string) (language string, eventID string, ok bool) {
	if len(data) > maxOpenAIRealtimeSetupBytes || !utf8.Valid(data) {
		return "", "", false
	}
	var msg openAIRealtimeSessionUpdate
	if err := decodeStrictJSON(data, &msg); err != nil {
		return "", "", false
	}
	if len(msg.EventID) > 128 || msg.Type != "session.update" || msg.Session == nil {
		return "", "", false
	}
	if msg.Session.Type != "transcription" || msg.Session.Audio == nil || msg.Session.Audio.Input == nil {
		return "", "", false
	}
	in := msg.Session.Audio.Input
	if in.Format == nil || in.Format.Type != "audio/pcm" || in.Format.Rate != openAIRealtimeSampleRate {
		return "", "", false
	}
	if in.Transcription == nil || strings.TrimSpace(in.Transcription.Model) != expectedModel {
		return "", "", false
	}
	if string(bytes.TrimSpace(in.TurnDetection)) != "null" {
		return "", "", false
	}
	lang := strings.TrimSpace(in.Transcription.Language)
	if len(lang) > 64 {
		return "", "", false
	}
	return lang, msg.EventID, true
}

func decodeStrictPCM24kBase64(encoded string) ([]byte, bool) {
	if encoded == "" || len(encoded) > maxOpenAIRealtimeBase64Len || strings.ContainsAny(encoded, "\r\n") {
		return nil, false
	}
	pcm24k, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(pcm24k) == 0 || len(pcm24k) > maxOpenAIRealtimeAppendBytes || len(pcm24k)%2 != 0 {
		return nil, false
	}
	return pcm24k, true
}

func openAIRealtimeErrorBody(code speech.Code, clientEventID string) map[string]any {
	errType := "invalid_request_error"
	errCode := "invalid_parameter"
	msg := "invalid realtime message"
	switch code {
	case speech.CodeUnauthenticated:
		errType, errCode, msg = "authentication_error", "invalid_api_key", "missing or invalid credentials"
	case speech.CodeForbidden:
		errType, errCode, msg = "permission_error", "permission_denied", "origin or scope not allowed"
	case speech.CodeModelNotFound:
		errCode, msg = "model_not_found", "model not found"
	case speech.CodeModelNotReady:
		errCode, msg = "model_not_ready", "model not ready"
	case speech.CodeUnsupported:
		errCode, msg = "unsupported_parameter", "unsupported realtime setting"
	case speech.CodeResourceExhausted:
		errType, errCode, msg = "rate_limit_error", "rate_limit_exceeded", "session limit exceeded"
	case speech.CodeBackpressure:
		errType, errCode, msg = "rate_limit_error", "rate_limit_exceeded", "too many requests"
	case speech.CodeDeadlineExceeded:
		errType, errCode, msg = "server_error", "timeout", "realtime session timed out"
	case speech.CodeUnavailable, speech.CodeWorkerLost:
		errType, errCode, msg = "server_error", "service_unavailable", "service unavailable"
	case speech.CodeInternal, speech.CodeSlowConsumer:
		errType, errCode, msg = "server_error", "internal_error", "realtime session error"
	}
	body := map[string]any{
		"type":    errType,
		"code":    errCode,
		"message": msg,
		"param":   nil,
	}
	if clientEventID != "" {
		body["event_id"] = clientEventID
	}
	return map[string]any{
		"event_id": newOpenAIID("evt_"),
		"type":     "error",
		"error":    body,
	}
}

func openAISessionPayload(sessionID, model, language string) map[string]any {
	transcription := map[string]any{
		"model": model,
	}
	if language != "" {
		transcription["language"] = language
	}
	return map[string]any{
		"id":     sessionID,
		"object": "realtime.session",
		"type":   "transcription",
		"audio": map[string]any{
			"input": map[string]any{
				"format": map[string]any{
					"type": "audio/pcm",
					"rate": openAIRealtimeSampleRate,
				},
				"transcription":  transcription,
				"turn_detection": nil,
			},
		},
	}
}

// openAITranscriptAccumulator 按 transcript.Assemble 规则以 O(len(seg)) 增量拼接已确认分段。
type openAITranscriptAccumulator struct {
	lastSegText string
	emitted     strings.Builder
}

func (a *openAITranscriptAccumulator) push(seg speech.Segment) string {
	if strings.TrimSpace(seg.Text) == "" {
		return ""
	}
	var delta string
	if a.lastSegText == "" {
		delta = seg.Text
	} else {
		joined := transcript.Assemble([]speech.Segment{{Text: a.lastSegText}, {Text: seg.Text}})
		delta = joined[len(a.lastSegText):]
	}
	a.lastSegText = seg.Text
	a.emitted.WriteString(delta)
	return delta
}

func (a *openAITranscriptAccumulator) text() string {
	return a.emitted.String()
}

type openAISessionOpenResult struct {
	session speech.Session
	err     error
}

func awaitOpenAISessionSetup(
	ctx context.Context,
	conn *websocket.Conn,
	reads <-chan openAIRealtimeRead,
	opts ws.RealtimeSessionOptions,
	model string,
	wireSessID string,
	setupTimer *time.Timer,
	sessionTimer *time.Timer,
	ticker *time.Ticker,
	writeJSON func(any) error,
	fail func(speech.Code, string),
) (speech.Session, bool) {
	var opening <-chan openAISessionOpenResult
	var session speech.Session
	var events <-chan speech.Event
	var language string

	closeIncomplete := func() {
		if session != nil {
			_ = session.Cancel()
			_ = session.Close()
		}
	}

	for {
		select {
		case <-ctx.Done():
			closeIncomplete()
			return nil, false
		case <-setupTimer.C:
			closeIncomplete()
			fail(speech.CodeDeadlineExceeded, "")
			return nil, false
		case <-sessionTimer.C:
			closeIncomplete()
			fail(speech.CodeDeadlineExceeded, "")
			return nil, false
		case <-ticker.C:
			pctx, stop := context.WithTimeout(ctx, opts.WriteTimeout)
			err := conn.Ping(pctx)
			stop()
			if err != nil {
				closeIncomplete()
				return nil, false
			}
		case msg := <-reads:
			// opening 或 session 已存在时拒绝第二个 session.update，防止覆盖会话
			if opening != nil || session != nil || msg.typ != websocket.MessageText {
				closeIncomplete()
				fail(speech.CodeInvalidArgument, "")
				return nil, false
			}
			lang, _, ok := validateOpenAISessionUpdate(msg.data, model)
			if !ok {
				fail(speech.CodeInvalidArgument, "")
				return nil, false
			}
			language = lang
			resCh := make(chan openAISessionOpenResult)
			opening = resCh
			cfg := speech.SessionConfig{
				Model:     model,
				Language:  language,
				Mode:      speech.ModeRaw,
				Purpose:   speech.PurposeGeneral,
				Format:    speech.FormatPCM16Mono16k,
				Streaming: speech.StreamingTrue,
			}
			go func() {
				s, err := opts.Runtime.NewSession(ctx, cfg)
				select {
				case resCh <- openAISessionOpenResult{s, err}:
				case <-ctx.Done():
					if err == nil && s != nil {
						_ = s.Close()
					}
				}
			}()
		case res := <-opening:
			opening = nil
			if res.err != nil || res.session == nil {
				code := speech.CodeOf(res.err)
				if !code.Valid() {
					code = speech.CodeInternal
				}
				fail(code, "")
				return nil, false
			}
			session = res.session
			events = session.Events()
		case ev, ok := <-events:
			if !ok {
				closeIncomplete()
				fail(speech.CodeInternal, "")
				return nil, false
			}
			switch ev.Type {
			case speech.EventSessionCreated:
				p, ok := ev.Payload.(speech.SessionCreatedPayload)
				if !ok || p.Streaming != speech.StreamingTrue || p.SampleRate != 16000 || !p.Segmentation.Valid() {
					closeIncomplete()
					fail(speech.CodeUnsupported, "")
					return nil, false
				}
				if err := writeJSON(map[string]any{
					"event_id": newOpenAIID("evt_"),
					"type":     "session.updated",
					"session":  openAISessionPayload(wireSessID, model, language),
				}); err != nil {
					closeIncomplete()
					return nil, false
				}
				setupTimer.Stop()
				return session, true
			case speech.EventError:
				p, _ := ev.Payload.(speech.ErrorPayload)
				closeIncomplete()
				fail(p.Error.Code, "")
				return nil, false
			default:
				closeIncomplete()
				fail(speech.CodeInternal, "")
				return nil, false
			}
		}
	}
}

func runOpenAIRealtimeWriter(
	ctx context.Context,
	session speech.Session,
	resampler *audio.Resampler,
	feedQueue <-chan []byte,
	writeTimeout time.Duration,
	finishTimeout time.Duration,
	writerErrCh chan<- error,
	writerDone chan<- struct{},
) {
	defer close(writerDone)
	feedSamples := func(pcm16k []byte) error {
		for offset := 0; offset < len(pcm16k); offset += maxOpenAIRealtimeFeedChunkByte {
			end := offset + maxOpenAIRealtimeFeedChunkByte
			if end > len(pcm16k) {
				end = len(pcm16k)
			}
			fctx, stop := context.WithTimeout(ctx, writeTimeout)
			err := session.Feed(fctx, speech.AudioFrame{
				Format: speech.FormatPCM16Mono16k,
				Data:   pcm16k[offset:end],
			})
			stop()
			if fctx.Err() == context.DeadlineExceeded && speech.CodeOf(err) == speech.CodeDeadlineExceeded {
				err = speech.ErrBackpressure
			}
			if err != nil {
				return err
			}
		}
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			return
		case pcm24k, ok := <-feedQueue:
			if !ok {
				// 仅在 commit 正常关闭队列后才 Flush 并 Finish
				if tail := resampler.Flush(); len(tail) > 0 {
					pcmTail, err := audio.Float32ToPCM16(tail, nil)
					if err != nil {
						writerErrCh <- err
						return
					}
					if err := feedSamples(pcmTail); err != nil {
						writerErrCh <- err
						return
					}
				}
				finCtx, stop := context.WithTimeout(ctx, finishTimeout)
				_, err := session.Finish(finCtx)
				stop()
				writerErrCh <- err
				return
			}
			f24, err := audio.PCM16ToFloat32(pcm24k, nil)
			if err != nil {
				writerErrCh <- err
				return
			}
			f16 := resampler.Process(f24)
			if len(f16) == 0 {
				continue
			}
			pcm16k, err := audio.Float32ToPCM16(f16, nil)
			if err != nil {
				writerErrCh <- err
				return
			}
			if err := feedSamples(pcm16k); err != nil {
				writerErrCh <- err
				return
			}
		}
	}
}

func serveOpenAIRealtime(parent context.Context, conn *websocket.Conn, opts ws.RealtimeSessionOptions, model string) {
	if opts.SetupTimeout <= 0 {
		opts.SetupTimeout = 5 * time.Second
	}
	if opts.WriteTimeout <= 0 {
		opts.WriteTimeout = 2 * time.Second
	}
	if opts.PingInterval <= 0 {
		opts.PingInterval = 20 * time.Second
	}
	if opts.MaxAudioDuration <= 0 {
		opts.MaxAudioDuration = 10 * time.Minute
	}
	finishTimeout := 30 * time.Second
	if opts.MaxAudioDuration > finishTimeout {
		finishTimeout = opts.MaxAudioDuration
	}
	maxSessionDuration := opts.MaxAudioDuration + 30*time.Second
	if maxSessionDuration < 30*time.Second {
		maxSessionDuration = 30 * time.Second
	}

	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer conn.CloseNow()
	conn.SetReadLimit(maxOpenAIRealtimeControlBytes)

	reads := make(chan openAIRealtimeRead, 1)
	go func() {
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				cancel()
				return
			}
			select {
			case reads <- openAIRealtimeRead{typ: typ, data: data}:
			case <-ctx.Done():
				return
			}
		}
	}()

	writeJSON := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		wctx, stop := context.WithTimeout(ctx, opts.WriteTimeout)
		defer stop()
		return conn.Write(wctx, websocket.MessageText, b)
	}

	fail := func(code speech.Code, clientEventID string) {
		if !code.Valid() {
			code = speech.CodeInternal
		}
		_ = writeJSON(openAIRealtimeErrorBody(code, clientEventID))
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}

	wireSessID := newOpenAIID("sess_")
	if err := writeJSON(map[string]any{
		"event_id": newOpenAIID("evt_"),
		"type":     "session.created",
		"session":  openAISessionPayload(wireSessID, model, ""),
	}); err != nil {
		return
	}

	setupTimer := time.NewTimer(opts.SetupTimeout)
	defer setupTimer.Stop()
	sessionTimer := time.NewTimer(maxSessionDuration)
	defer sessionTimer.Stop()
	ticker := time.NewTicker(opts.PingInterval)
	defer ticker.Stop()

	session, ok := awaitOpenAISessionSetup(ctx, conn, reads, opts, model, wireSessID, setupTimer, sessionTimer, ticker, writeJSON, fail)
	if !ok {
		return
	}

	var terminal bool
	var writerDone chan struct{}
	defer func() {
		cancel()
		if writerDone != nil {
			<-writerDone
		}
		if !terminal {
			_ = session.Cancel()
		}
		_ = session.Close()
	}()

	resampler, err := audio.NewResampler(openAIRealtimeSampleRate, 16000)
	if err != nil {
		fail(speech.CodeInternal, "")
		return
	}

	feedQueue := make(chan []byte, openAIRealtimeFeedQueueSize)
	writerErrCh := make(chan error, 1)
	writerDone = make(chan struct{})
	go runOpenAIRealtimeWriter(ctx, session, resampler, feedQueue, opts.WriteTimeout, finishTimeout, writerErrCh, writerDone)

	maxSamples24k := int64(opts.MaxAudioDuration/time.Second)*openAIRealtimeSampleRate +
		int64(opts.MaxAudioDuration%time.Second)*openAIRealtimeSampleRate/int64(time.Second)

	events := session.Events()
	var (
		inputSamples24k  int64
		committed        bool
		itemID           string
		pendingSegments  []speech.Segment
		acc              openAITranscriptAccumulator
		finishTimer      *time.Timer
		finishDeadlineCh <-chan time.Time
	)
	defer func() {
		if finishTimer != nil {
			finishTimer.Stop()
		}
	}()

	emitDelta := func(delta string) bool {
		if delta == "" {
			return true
		}
		return writeJSON(map[string]any{
			"event_id":      newOpenAIID("evt_"),
			"type":          "conversation.item.input_audio_transcription.delta",
			"item_id":       itemID,
			"content_index": 0,
			"delta":         delta,
		}) == nil
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-sessionTimer.C:
			fail(speech.CodeDeadlineExceeded, "")
			return
		case <-finishDeadlineCh:
			fail(speech.CodeDeadlineExceeded, "")
			return
		case <-ticker.C:
			pctx, stop := context.WithTimeout(ctx, opts.WriteTimeout)
			err := conn.Ping(pctx)
			stop()
			if err != nil {
				return
			}
		case err := <-writerErrCh:
			if err != nil {
				code := speech.CodeOf(err)
				if !code.Valid() {
					code = speech.CodeInternal
				}
				fail(code, "")
				return
			}
			writerErrCh = nil
		case ev, ok := <-events:
			if !ok {
				fail(speech.CodeInternal, "")
				return
			}
			switch ev.Type {
			case speech.EventTranscriptPartial:
				// 兼容契约：不推送 partial
			case speech.EventTranscriptFinal:
				seg, ok := ev.Payload.(speech.Segment)
				if !ok {
					fail(speech.CodeInternal, "")
					return
				}
				if !committed {
					pendingSegments = append(pendingSegments, seg)
					continue
				}
				if !emitDelta(acc.push(seg)) {
					return
				}
			case speech.EventSessionCompleted:
				if !committed {
					fail(speech.CodeInternal, "")
					return
				}
				tr, ok := ev.Payload.(speech.Transcript)
				if !ok || acc.text() != tr.RawText {
					fail(speech.CodeInternal, "")
					return
				}
				seconds := math.Round(float64(inputSamples24k)/float64(openAIRealtimeSampleRate)*1000) / 1000
				terminal = true
				if err := writeJSON(map[string]any{
					"event_id":      newOpenAIID("evt_"),
					"type":          "conversation.item.input_audio_transcription.completed",
					"item_id":       itemID,
					"content_index": 0,
					"transcript":    acc.text(),
					"usage": map[string]any{
						"type":    "duration",
						"seconds": seconds,
					},
				}); err != nil {
					return
				}
				_ = conn.Close(websocket.StatusNormalClosure, "")
				return
			case speech.EventSessionCanceled:
				terminal = true
				fail(speech.CodeInternal, "")
				return
			case speech.EventError:
				terminal = true
				p, _ := ev.Payload.(speech.ErrorPayload)
				fail(p.Error.Code, "")
				return
			}
		case msg := <-reads:
			if committed || msg.typ != websocket.MessageText || !utf8.Valid(msg.data) {
				fail(speech.CodeInvalidArgument, "")
				return
			}
			var hdr openAIRealtimeCommandHeader
			if err := json.Unmarshal(msg.data, &hdr); err != nil || len(hdr.EventID) > 128 {
				fail(speech.CodeInvalidArgument, "")
				return
			}
			switch hdr.Type {
			case "input_audio_buffer.append":
				var app openAIRealtimeAppend
				if err := decodeStrictJSON(msg.data, &app); err != nil {
					fail(speech.CodeInvalidArgument, hdr.EventID)
					return
				}
				pcm24k, ok := decodeStrictPCM24kBase64(app.Audio)
				if !ok {
					fail(speech.CodeInvalidArgument, hdr.EventID)
					return
				}
				samples24k := int64(len(pcm24k) / 2)
				if samples24k > maxSamples24k-inputSamples24k {
					fail(speech.CodeResourceExhausted, hdr.EventID)
					return
				}
				inputSamples24k += samples24k
				select {
				case feedQueue <- pcm24k:
				default:
					fail(speech.CodeBackpressure, hdr.EventID)
					return
				}
			case "input_audio_buffer.commit":
				var cmt openAIRealtimeCommit
				if err := decodeStrictJSON(msg.data, &cmt); err != nil {
					fail(speech.CodeInvalidArgument, hdr.EventID)
					return
				}
				if inputSamples24k == 0 {
					fail(speech.CodeInvalidArgument, hdr.EventID)
					return
				}
				committed = true
				itemID = newOpenAIID("item_")
				if err := writeJSON(map[string]any{
					"event_id":         newOpenAIID("evt_"),
					"type":             "input_audio_buffer.committed",
					"previous_item_id": nil,
					"item_id":          itemID,
				}); err != nil {
					return
				}
				// 多个 commit 前已确认的 final 分段分条输出
				for _, seg := range pendingSegments {
					if !emitDelta(acc.push(seg)) {
						return
					}
				}
				pendingSegments = nil
				close(feedQueue)
				finishTimer = time.NewTimer(finishTimeout)
				finishDeadlineCh = finishTimer.C
			default:
				fail(speech.CodeInvalidArgument, hdr.EventID)
				return
			}
		}
	}
}
