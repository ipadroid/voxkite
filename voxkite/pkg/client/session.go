package client

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	sessionMaxFrames     = 64
	sessionMaxBytes      = 4800000
	sessionEventCapacity = 64
)

type remoteSession struct {
	conn                                                   *websocket.Conn
	admission                                              bool
	frameSeq, accepted                                     uint64
	pending                                                chan protocol.AudioAdmissionPayload
	feedGate                                               chan struct{}
	writing                                                bool
	timeout                                                time.Duration
	id                                                     string
	mu                                                     sync.Mutex
	queue                                                  []audioChunk
	bytes, retained                                        int
	mode                                                   speech.Mode
	purpose                                                speech.Purpose
	finishing, canceling, finishSent, cancelSent, terminal bool
	result                                                 speech.Transcript
	err                                                    error
	done                                                   chan struct{}
	wake                                                   chan struct{}
	events                                                 chan speech.Event
	publish                                                sync.Mutex
	seq                                                    uint64
	stopLifecycle                                          func() bool
}

type audioChunk struct {
	data   []byte
	offset int
}

// NewSession opens an independent realtime speech session.
func (c *Client) NewSession(ctx context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	owner := c.opts.SessionLifecycle
	if owner != nil {
		if owner.Err() != nil {
			return nil, speech.ErrCanceled
		}
		if ctx == nil {
			ctx = context.Background()
		}
		handshake, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(owner, cancel)
		defer cancel()
		defer stop()
		ctx = handshake
	}
	conn, created, admission, err := c.openRealtimeAdmission(ctx, cfg)
	if owner != nil && owner.Err() != nil {
		if conn != nil {
			conn.CloseNow()
		}
		return nil, speech.ErrCanceled
	}
	if err != nil {
		return nil, err
	}
	if cfg.Mode == "" {
		cfg.Mode = speech.ModeRaw
	}
	if cfg.Purpose == "" {
		cfg.Purpose = speech.PurposeGeneral
	}
	s := &remoteSession{feedGate: make(chan struct{}, 1), admission: admission, mode: cfg.Mode, purpose: cfg.Purpose, conn: conn, timeout: c.opts.RequestTimeout, id: created.SessionID, done: make(chan struct{}), wake: make(chan struct{}, 1), events: make(chan speech.Event, sessionEventCapacity), seq: created.Seq}
	s.events <- created
	if owner != nil {
		s.mu.Lock()
		s.stopLifecycle = context.AfterFunc(owner, func() { s.fail(speech.CodeCanceled) })
		s.mu.Unlock()
	}
	go s.reader()
	go s.writer()
	return s, nil
}
func (s *remoteSession) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *remoteSession) Events() <-chan speech.Event { return s.events }
func (s *remoteSession) Feed(ctx context.Context, frame speech.AudioFrame) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if frame.Format != speech.FormatPCM16Mono16k || len(frame.Data)%2 != 0 {
		return speech.ErrInvalidArgument
	}
	if s.admission && len(frame.Data) > 0 {
		return s.feedConfirmed(ctx, frame)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.terminal || s.finishing || s.canceling {
		return speech.ErrCanceled
	}
	if len(frame.Data) == 0 {
		return nil
	}
	if len(s.queue) >= sessionMaxFrames || len(frame.Data) > sessionMaxBytes-s.retained {
		return speech.ErrBackpressure
	}
	data := make([]byte, len(frame.Data))
	copy(data, frame.Data)
	s.queue = append(s.queue, audioChunk{data: data})
	s.retained += len(frame.Data)
	s.bytes += len(frame.Data)
	s.signal()
	return nil
}
func (s *remoteSession) feedConfirmed(ctx context.Context, frame speech.AudioFrame) error {
	if len(frame.Data) > 3200 {
		return speech.ErrInvalidArgument
	}
	select {
	case s.feedGate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-s.done:
		return speech.ErrCanceled
	}
	defer func() { <-s.feedGate }()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.terminal || s.finishing || s.canceling {
		s.mu.Unlock()
		return speech.ErrCanceled
	}
	s.frameSeq++
	seq, start := s.frameSeq, s.accepted
	ch := make(chan protocol.AudioAdmissionPayload, 1)
	s.pending = ch
	s.writing = true
	s.mu.Unlock()
	unknown := func() error {
		err := errors.Join(speech.ErrAudioAdmissionUnknown, speech.NewError(speech.CodeWorkerLost, "audio admission outcome unknown"))
		s.end(speech.Event{Type: speech.EventError, SessionID: s.id, Payload: speech.ErrorPayload{Error: speech.ErrorBody{Code: speech.CodeWorkerLost, Message: "audio admission outcome unknown"}, Terminal: true}}, speech.Transcript{}, err)
		return err
	}
	writeCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	err := s.conn.Write(writeCtx, websocket.MessageBinary, frame.Data)
	s.mu.Lock()
	s.writing = false
	s.mu.Unlock()
	s.signal()
	if err != nil {
		return unknown()
	}
	select {
	case p := <-ch:
		return s.resolveAdmission(p, seq, start, len(frame.Data), unknown)
	case <-s.done:
		select {
		case p := <-ch:
			return s.resolveAdmission(p, seq, start, len(frame.Data), unknown)
		default:
			return unknown()
		}
	case <-writeCtx.Done():
		select {
		case p := <-ch:
			return s.resolveAdmission(p, seq, start, len(frame.Data), unknown)
		default:
			return unknown()
		}
	}
}
func (s *remoteSession) resolveAdmission(p protocol.AudioAdmissionPayload, seq, start uint64, size int, unknown func() error) error {
	if p.FrameSeq != seq || p.StartSample != start || (p.Error == nil && p.AcceptedSamples != start+uint64(size/2)) || (p.Error != nil && p.AcceptedSamples != start) {
		return unknown()
	}
	s.mu.Lock()
	s.pending = nil
	if p.Error == nil {
		s.accepted = p.AcceptedSamples
	}
	s.mu.Unlock()
	s.signal()
	if p.Error != nil {
		return speech.NewError(p.Error.Code, "remote audio rejected")
	}
	return nil
}
func (s *remoteSession) Finish(ctx context.Context) (speech.Transcript, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return speech.Transcript{}, err
	}
	s.mu.Lock()
	if !s.terminal && !s.canceling {
		s.finishing = true
		s.signal()
	}
	s.mu.Unlock()
	select {
	case <-s.done:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.result, s.err
	case <-ctx.Done():
		return speech.Transcript{}, ctx.Err()
	}
}
func (s *remoteSession) Cancel() error {
	s.mu.Lock()
	if s.terminal {
		s.mu.Unlock()
		return nil
	}
	s.canceling = true
	s.signal()
	s.mu.Unlock()
	timer := time.NewTimer(s.timeout)
	defer timer.Stop()
	select {
	case <-s.done:
		s.mu.Lock()
		defer s.mu.Unlock()
		if speech.CodeOf(s.err) == speech.CodeCanceled {
			return nil
		}
		return s.err
	case <-timer.C:
		s.fail(speech.CodeDeadlineExceeded)
		return speech.ErrDeadlineExceeded
	}
}
func (s *remoteSession) Close() error {
	s.fail(speech.CodeCanceled)
	return nil
}
func (s *remoteSession) fail(code speech.Code) {
	err := speech.NewError(code, "realtime session ended")
	s.end(speech.Event{Type: speech.EventError, SessionID: s.id, Payload: speech.ErrorPayload{Error: speech.ErrorBody{Code: code, Message: "realtime session ended", Retryable: code.Retryable()}, Terminal: true}}, speech.Transcript{}, err)
}
func (s *remoteSession) end(ev speech.Event, result speech.Transcript, err error) {
	s.mu.Lock()
	if s.terminal {
		s.mu.Unlock()
		return
	}
	s.terminal = true
	if s.stopLifecycle != nil {
		s.stopLifecycle()
		s.stopLifecycle = nil
	}
	s.result = result
	s.err = err
	s.queue = nil
	s.bytes = 0
	s.retained = 0
	if ev.Seq == 0 {
		ev.Seq = s.seq + 1
	}
	close(s.done)
	s.mu.Unlock()
	s.conn.CloseNow()
	s.publish.Lock()
	defer s.publish.Unlock()
	s.events <- ev
	close(s.events)
	s.signal()
}
func (s *remoteSession) emit(ev speech.Event) bool {
	s.publish.Lock()
	defer s.publish.Unlock()
	s.mu.Lock()
	terminal := s.terminal
	s.mu.Unlock()
	if terminal {
		return false
	}
	if ev.Type == speech.EventTranscriptPartial {
		if len(s.events) < cap(s.events)-1 {
			select {
			case s.events <- ev:
			default:
			}
		}
		return true
	}
	timer := time.NewTimer(s.timeout)
	defer timer.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	// Keep one slot reserved for the terminal event.
	for len(s.events) >= cap(s.events)-1 {
		select {
		case <-timer.C:
			return false
		case <-s.done:
			return false
		case <-ticker.C:
		}
	}
	s.events <- ev
	return true
}
func (s *remoteSession) reader() {
	for {
		typ, data, err := s.conn.Read(context.Background())
		if err != nil {
			s.fail(speech.CodeUnavailable)
			return
		}
		if typ != websocket.MessageText {
			s.fail(speech.CodeInternal)
			return
		}
		env, err := protocol.DecodeRealtime(data)
		if err != nil || env.SessionID != s.id || env.Type == string(speech.EventSessionCreated) {
			s.fail(speech.CodeInternal)
			return
		}
		if env.Type == protocol.AudioAdmission {
			p, decodeErr := env.DecodeRealtimeAudioAdmission()
			s.mu.Lock()
			pending := s.pending
			s.mu.Unlock()
			if decodeErr != nil || pending == nil {
				s.fail(speech.CodeInternal)
				return
			}
			select {
			case pending <- p:
			default:
				s.fail(speech.CodeInternal)
				return
			}
			continue
		}
		s.mu.Lock()
		invalidSeq := env.Seq <= s.seq
		if !invalidSeq {
			s.seq = env.Seq
		}
		s.mu.Unlock()
		if invalidSeq {
			s.fail(speech.CodeInternal)
			return
		}
		ev, err := protocol.EnvelopeToEvent(env)
		if err != nil {
			s.fail(speech.CodeInternal)
			return
		}
		switch ev.Type {
		case speech.EventTranscriptCorrected:
			if s.mode == speech.ModeRaw {
				s.fail(speech.CodeInternal)
				return
			}
		case speech.EventSessionCompleted:
			result := ev.Payload.(speech.Transcript)
			if result.Mode != s.mode || result.Purpose != s.purpose || (s.mode == speech.ModeRaw && (result.SelectedText != result.RawText || result.NormalizedText != "" || result.RewrittenText != "")) {
				s.fail(speech.CodeInternal)
				return
			}
			s.end(ev, result, nil)
			return
		case speech.EventSessionCanceled:
			s.end(ev, speech.Transcript{}, speech.ErrCanceled)
			return
		case speech.EventError:
			p := ev.Payload.(speech.ErrorPayload)
			if !p.Error.Code.Valid() {
				p.Error.Code = speech.CodeInternal
			}
			p.Error.Message = "remote request failed"
			p.Error.RequestID = ""
			p.Error.Retryable = p.Error.Code.Retryable()
			ev.Payload = p
			if p.Terminal {
				s.end(ev, speech.Transcript{}, realtimeError(p.Error.Code))
				return
			}
		}
		if !s.emit(ev) {
			s.fail(speech.CodeSlowConsumer)
			return
		}
	}
}
func (s *remoteSession) write(typ websocket.MessageType, data []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	return s.conn.Write(ctx, typ, data)
}
func (s *remoteSession) command(typ, id string) error {
	env, err := protocol.NewEnvelope(typ, nil)
	if err != nil {
		return err
	}
	env.RequestID = id
	env.SessionID = s.id
	data, err := protocol.Encode(env)
	if err != nil {
		return err
	}
	return s.write(websocket.MessageText, data)
}
func (s *remoteSession) writer() {
	for {
		s.mu.Lock()
		if s.terminal {
			s.mu.Unlock()
			return
		}
		if s.canceling && !s.cancelSent && !s.writing {
			s.queue = nil
			s.bytes = 0
			s.retained = 0
			s.cancelSent = true
			s.mu.Unlock()
			if err := s.command(protocol.CmdSessionCancel, "cancel"); err != nil {
				s.fail(writeErrorCode(err))
				return
			}
			continue
		}
		if s.canceling {
			s.mu.Unlock()
			select {
			case <-s.wake:
			case <-s.done:
				return
			}
			continue
		}
		if s.pending != nil {
			s.mu.Unlock()
			select {
			case <-s.wake:
			case <-s.done:
				return
			}
			continue
		}
		n := s.bytes
		if n > 3200 {
			n = 3200
		}
		if n < 320 && !s.finishing {
			n = 0
		}
		if n > 0 {
			buf := make([]byte, 0, n)
			for _, b := range s.queue {
				take := n - len(buf)
				if take > len(b.data)-b.offset {
					take = len(b.data) - b.offset
				}
				buf = append(buf, b.data[b.offset:b.offset+take]...)
				if len(buf) == n {
					break
				}
			}
			s.mu.Unlock()
			if err := s.write(websocket.MessageBinary, buf); err != nil {
				s.fail(writeErrorCode(err))
				return
			}
			s.mu.Lock()
			if !s.terminal {
				left := n
				for left > 0 && len(s.queue) > 0 {
					if left >= len(s.queue[0].data)-s.queue[0].offset {
						left -= len(s.queue[0].data) - s.queue[0].offset
						s.retained -= len(s.queue[0].data)
						s.queue[0] = audioChunk{}
						s.queue = s.queue[1:]
					} else {
						s.queue[0].offset += left
						left = 0
					}
				}
				s.bytes -= n
			}
			s.mu.Unlock()
			continue
		}
		if s.finishing && !s.finishSent {
			s.finishSent = true
			s.mu.Unlock()
			if err := s.command(protocol.CmdSessionFinish, "finish"); err != nil {
				s.fail(writeErrorCode(err))
				return
			}
			continue
		}
		s.mu.Unlock()
		select {
		case <-s.wake:
		case <-s.done:
			return
		}
	}
}

func writeErrorCode(err error) speech.Code {
	if errors.Is(err, context.DeadlineExceeded) {
		return speech.CodeDeadlineExceeded
	}
	return speech.CodeUnavailable
}
