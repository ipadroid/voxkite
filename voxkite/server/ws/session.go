package ws

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// RealtimeSessionOptions configures an already upgraded realtime connection.
type RealtimeSessionOptions struct {
	Runtime                                                    speech.Runtime
	SetupTimeout, WriteTimeout, PingInterval, MaxAudioDuration time.Duration
}

type realtimeRead struct {
	typ  websocket.MessageType
	data []byte
}

// wireSessionID preserves a valid worker ID and gives embedded sessions
// a UUID without changing their internal IDs.
func wireSessionID(runtimeID string) (string, error) {
	event := protocol.Envelope{V: protocol.Version, Type: string(speech.EventSessionCreated), SessionID: runtimeID, Seq: 1}
	if event.Validate() == nil {
		return runtimeID, nil
	}
	var id [16]byte
	if _, err := io.ReadFull(rand.Reader, id[:]); err != nil {
		return "", speech.ErrInternal
	}
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]), nil
}

func serveRealtimeSession(parent context.Context, conn *websocket.Conn, opts RealtimeSessionOptions) {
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
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer conn.CloseNow()
	conn.SetReadLimit(maxRealtimeControlBytes)
	reads := make(chan realtimeRead, 1)
	go func() {
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				cancel()
				return
			}
			select {
			case reads <- realtimeRead{typ: typ, data: data}:
			case <-ctx.Done():
				return
			}
		}
	}()
	setup := time.NewTimer(opts.SetupTimeout)
	defer setup.Stop()
	ticker := time.NewTicker(opts.PingInterval)
	defer ticker.Stop()
	var session speech.Session
	type openResult struct {
		session speech.Session
		err     error
	}
	var opening <-chan openResult
	var events <-chan speech.Event
	var sessionID, createID, finishID, cancelID string
	var seq uint64
	var admission bool
	var frameSeq uint64
	var offset int64
	var short []byte
	var created, finishing, canceling, terminal bool
	var finishResult <-chan error
	var feedResult <-chan error
	var feedDeadline <-chan time.Time
	var deferredTerminal *speech.Event
	var feedSamples int64
	var finishAfterFeed bool
	defer func() {
		cancel()
		if session != nil {
			if !terminal {
				_ = session.Cancel()
			}
			_ = session.Close()
		}
	}()
	write := func(data []byte) error {
		c, stop := context.WithTimeout(ctx, opts.WriteTimeout)
		defer stop()
		return conn.Write(c, websocket.MessageText, data)
	}
	emitError := func(code speech.Code, requestID string) {
		if !code.Valid() {
			code = speech.CodeInternal
		}
		body := speech.ErrorBody{Code: code, Message: "realtime session error", Retryable: code.Retryable()}
		var b []byte
		var err error
		if sessionID == "" {
			body.RequestID = requestID
			b, err = json.Marshal(struct {
				Error speech.ErrorBody `json:"error"`
			}{body})
		} else {
			b, err = encodeRealtimeEvent(speech.Event{Type: speech.EventError, SessionID: sessionID, Seq: seq + 1, Payload: speech.ErrorPayload{Error: body, Terminal: true}}, requestID)
		}
		if err == nil {
			_ = write(b)
		}
	}
	// closeAfterError ends the connection after a terminal error frame.
	//
	// The close frame carries the status of the contract: a terminal error
	// closes the connection with a normal closure, a slow consumer closes it
	// with the internal error status. The connection is never dropped
	// without a close frame: the client has to see that the session ended.
	closeAfterError := func(code speech.Code, reason string) {
		status := websocket.StatusNormalClosure
		if code == speech.CodeSlowConsumer {
			status = websocket.StatusInternalError
		}
		_ = conn.Close(status, reason)
	}
	sendEvent := func(e speech.Event) bool {
		if e.Seq > seq {
			seq = e.Seq
		}
		id := ""
		if e.Type == speech.EventSessionCreated {
			var err error
			sessionID, err = wireSessionID(e.SessionID)
			if err != nil {
				emitError(speech.CodeInternal, createID)
				return false
			}
			id = createID
		}
		if sessionID != "" {
			e.SessionID = sessionID
		}
		end := realtimeTerminalEvent(e)
		if e.Type == speech.EventError {
			p := realtimeErrorPayload(e.Payload)
			if !p.Error.Code.Valid() {
				p.Error.Code = speech.CodeInternal
			}
			p.Error.Message = "realtime session error"
			p.Error.Retryable = p.Error.Code.Retryable()
			p.Error.RequestID = ""
			e.Payload = p
		}
		if end {
			if e.Type == speech.EventSessionCompleted {
				id = finishID
			} else if e.Type == speech.EventSessionCanceled {
				id = cancelID
			} else if cancelID != "" {
				id = cancelID
			} else {
				id = finishID
			}
		}
		b, err := encodeRealtimeEvent(e, id)
		if err == nil && e.Type == speech.EventSessionCreated && admission {
			var env protocol.Envelope
			var payload map[string]any
			if err = json.Unmarshal(b, &env); err == nil {
				err = json.Unmarshal(env.Payload, &payload)
			}
			if err == nil {
				payload["audio_admission"] = protocol.RealtimeAudioAdmissionV1
				env.Payload, err = json.Marshal(payload)
			}
			if err == nil {
				b, err = json.Marshal(env)
			}
		}
		if err != nil {
			emitError(speech.CodeInternal, "")
			closeAfterError(speech.CodeInternal, "")
			return false
		}
		if err = write(b); err != nil {
			emitError(speech.CodeSlowConsumer, "")
			closeAfterError(speech.CodeSlowConsumer, "slow consumer")
			return false
		}
		if e.Type == speech.EventSessionCreated {
			created = true
			setup.Stop()
		}
		if end {
			terminal = true
			closeStatus := websocket.StatusNormalClosure
			if e.Type == speech.EventError {
				if p, ok := e.Payload.(speech.ErrorPayload); ok && p.Error.Code == speech.CodeSlowConsumer {
					closeStatus = websocket.StatusInternalError
				}
			}
			_ = conn.Close(closeStatus, "")
			return false
		}
		return true
	}
	// fail reports a fatal error and ends the session.
	//
	// The error frame is written first and the connection is closed with a
	// close frame afterwards: the client sees the reason of the end and
	// then the end itself. A refusal of the adaptive state machine — a new
	// session or new audio while the capacity is overloaded — reaches the
	// client this way, so it is never silent.
	fail := func(code speech.Code, id string) {
		if events != nil {
			for remaining := len(events); remaining > 0; remaining-- {
				select {
				case e, ok := <-events:
					if !ok {
						emitError(code, id)
						closeAfterError(code, "")
						return
					}
					if !sendEvent(e) {
						return
					}
				default:
					emitError(code, id)
					closeAfterError(code, "")
					return
				}
			}
		}
		emitError(code, id)
		closeAfterError(code, "")
	}

	startFinish := func() {
		result := make(chan error, 1)
		finishResult = result
		go func() { _, err := session.Finish(ctx); result <- err }()
	}
	feed := func(data []byte) error {
		f, err := decodeRealtimePCM(data, offset)
		if err != nil {
			return err
		}
		maxSamples := int64(opts.MaxAudioDuration/time.Second)*16000 + int64(opts.MaxAudioDuration%time.Second)*16000/int64(time.Second)
		if int64(len(data)/2) > maxSamples-offset {
			return speech.ErrResourceExhausted
		}
		feedSamples = int64(len(data) / 2)
		result := make(chan error, 1)
		feedResult = result
		if admission {
			feedDeadline = time.After(2 * opts.WriteTimeout)
		}
		go func() {
			feedCtx, stop := context.WithTimeout(ctx, opts.WriteTimeout)
			defer stop()
			err := session.Feed(feedCtx, f)
			if feedCtx.Err() == context.DeadlineExceeded && speech.CodeOf(err) == speech.CodeDeadlineExceeded {
				err = speech.ErrBackpressure
			}
			result <- err
		}()
		return nil
	}

	for {
		readInput := reads
		if feedResult != nil && !admission {
			readInput = nil
		}
		select {
		case <-ctx.Done():
			return
		case <-feedDeadline:
			return
		case err := <-feedResult:
			feedResult = nil
			feedDeadline = nil
			if admission {
				if errors.Is(err, speech.ErrAudioAdmissionUnknown) {
					return
				}
				p := protocol.AudioAdmissionPayload{FrameSeq: frameSeq, StartSample: uint64(offset), AcceptedSamples: uint64(offset)}
				if err != nil {
					code := speech.CodeOf(err)
					if !code.Valid() {
						code = speech.CodeInternal
					}
					p.Error = &speech.ErrorBody{Code: code, Message: "audio rejected", Retryable: code.Retryable()}
				} else {
					offset += feedSamples
					p.AcceptedSamples = uint64(offset)
				}
				env, encodeErr := protocol.NewEnvelope(protocol.AudioAdmission, p)
				env.SessionID = sessionID
				var data []byte
				if encodeErr == nil {
					data, encodeErr = json.Marshal(env)
				}
				if encodeErr != nil || write(data) != nil {
					return
				}
			} else {
				if err != nil {
					fail(speech.CodeOf(err), finishID)
					return
				}
				offset += feedSamples
			}
			if deferredTerminal != nil {
				if !sendEvent(*deferredTerminal) {
					return
				}
				deferredTerminal = nil
			}
			if finishAfterFeed {
				finishAfterFeed = false
				startFinish()
			}
		case <-setup.C:
			fail(speech.CodeDeadlineExceeded, createID)
			return
		case <-ticker.C:
			pctx, stop := context.WithTimeout(ctx, opts.WriteTimeout)
			err := conn.Ping(pctx)
			stop()
			if err != nil {
				return
			}
		case result := <-opening:
			opening = nil
			if result.err != nil || result.session == nil {
				if result.err == nil {
					result.err = speech.ErrInternal
				}
				fail(speech.CodeOf(result.err), createID)
				return
			}
			session = result.session
			events = session.Events()
		case err := <-finishResult:
			finishResult = nil
			if err != nil {
				fail(speech.CodeOf(err), finishID)
				return
			}
		case e, ok := <-events:
			if admission && feedResult != nil && ok && realtimeTerminalEvent(e) {
				deferredTerminal = &e
				events = nil
				continue
			}
			if !ok {
				fail(speech.CodeInternal, "")
				return
			}
			if !sendEvent(e) {
				return
			}
		case msg := <-readInput:
			if msg.typ == websocket.MessageBinary {
				if !created || finishing || canceling || short != nil || feedResult != nil {
					fail(speech.CodeInvalidArgument, "")
					return
				}
				if _, err := decodeRealtimePCM(msg.data, offset); err != nil {
					fail(speech.CodeInvalidArgument, "")
					return
				}
				if admission {
					frameSeq++
				}
				if len(msg.data) < 320 && !admission {
					short = msg.data
					continue
				}
				if err := feed(msg.data); err != nil {
					if !admission {
						fail(speech.CodeOf(err), "")
						return
					}
					feedSamples = int64(len(msg.data) / 2)
					result := make(chan error, 1)
					result <- err
					feedResult = result
				}
				continue
			}
			if msg.typ != websocket.MessageText {
				fail(speech.CodeInvalidArgument, "")
				return
			}
			cmd, err := decodeRealtimeCommand(msg.data)
			if err != nil {
				fail(speech.CodeOf(err), "")
				return
			}
			if cmd.RequestID == createID || (cmd.RequestID == finishID && !(finishing && cmd.Type == protocol.CmdSessionFinish)) || (cancelID != "" && cmd.RequestID == cancelID) || (sessionID != "" && cmd.SessionID != "" && cmd.SessionID != sessionID) {
				fail(speech.CodeInvalidArgument, cmd.RequestID)
				return
			}
			if session == nil {
				if opening != nil {
					fail(speech.CodeInvalidArgument, cmd.RequestID)
					return
				}
				if cmd.Type != protocol.CmdSessionCreate || opts.Runtime == nil {
					fail(speech.CodeInvalidArgument, cmd.RequestID)
					return
				}
				config, err := realtimeSessionConfig(cmd)
				if err != nil {
					fail(speech.CodeOf(err), cmd.RequestID)
					return
				}
				var extension struct {
					AudioAdmission string `json:"audio_admission"`
				}
				if err := cmd.DecodePayload(&extension); err != nil {
					fail(speech.CodeInvalidArgument, cmd.RequestID)
					return
				}
				admission = extension.AudioAdmission == protocol.RealtimeAudioAdmissionV1
				createID = cmd.RequestID
				result := make(chan openResult)
				opening = result
				go func() {
					s, err := opts.Runtime.NewSession(ctx, config)
					select {
					case result <- openResult{s, err}:
					case <-ctx.Done():
						if err == nil && s != nil {
							_ = s.Close()
						}
					}
				}()

				continue
			}
			if !created || (short != nil && cmd.Type != protocol.CmdSessionFinish && cmd.Type != protocol.CmdSessionCancel) {
				fail(speech.CodeInvalidArgument, cmd.RequestID)
				return
			}
			switch cmd.Type {
			case protocol.CmdSessionFinish:
				if finishing {
					continue
				}
				if canceling {
					fail(speech.CodeInvalidArgument, cmd.RequestID)
					return
				}
				finishID = cmd.RequestID
				finishing = true
				if short != nil {
					if err := feed(short); err != nil {
						fail(speech.CodeOf(err), finishID)
						return
					}
					short = nil
					finishAfterFeed = true
				} else if feedResult != nil {
					finishAfterFeed = true
				} else {
					startFinish()
				}
			case protocol.CmdSessionCancel:
				if canceling {
					fail(speech.CodeInvalidArgument, cmd.RequestID)
					return
				}
				cancelID = cmd.RequestID
				canceling = true
				if err := session.Cancel(); err != nil {
					fail(speech.CodeOf(err), cancelID)
					return
				}
			default:
				fail(speech.CodeInvalidArgument, cmd.RequestID)
				return
			}
		}
	}
}

func realtimeTerminalEvent(e speech.Event) bool {
	switch e.Type {
	case speech.EventSessionCompleted, speech.EventSessionCanceled:
		return true
	case speech.EventError:
		return realtimeErrorPayload(e.Payload).Terminal
	default:
		return false
	}
}

func realtimeErrorPayload(payload any) speech.ErrorPayload {
	switch p := payload.(type) {
	case speech.ErrorPayload:
		return p
	case *speech.ErrorPayload:
		if p != nil {
			return *p
		}
	}
	return speech.ErrorPayload{}
}
