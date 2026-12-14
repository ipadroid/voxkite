package benchmarks

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"time"

	clockpkg "github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type sessionEventResult struct {
	end time.Time
	err error
}

// MeasureSessionFinish measures from immediately before Finish until the client
// receives session.completed. The caller owns the already-started runtime and
// should provide a context with a deadline. The helper closes its new session.
// A failed or canceled measurement returns zero duration and an error.
func MeasureSessionFinish(ctx context.Context, rt speech.Runtime, cfg speech.SessionConfig, frames []speech.AudioFrame) (time.Duration, error) {
	return measureSessionFinish(ctx, rt, cfg, frames, time.Now)
}

func measureSessionFinish(ctx context.Context, rt speech.Runtime, cfg speech.SessionConfig, frames []speech.AudioFrame, now func() time.Time) (duration time.Duration, err error) {
	return measureSessionFinishWithPacing(ctx, rt, cfg, frames, now, nil, nil)
}

func measurePacedSessionFinish(ctx context.Context, rt speech.Runtime, cfg speech.SessionConfig, frames []speech.AudioFrame, clk clockpkg.Clock) (time.Duration, error) {
	return measurePacedSessionFinishAudited(ctx, rt, cfg, frames, clk, nil)
}

func measurePacedSessionFinishAudited(ctx context.Context, rt speech.Runtime, cfg speech.SessionConfig, frames []speech.AudioFrame, clk clockpkg.Clock, audit *longSessionAudit) (time.Duration, error) {
	if clk == nil || (reflect.ValueOf(clk).Kind() == reflect.Ptr && reflect.ValueOf(clk).IsNil()) {
		return 0, speech.NewError(speech.CodeInvalidArgument, "nil clock")
	}
	return measureSessionFinishWithPacing(ctx, rt, cfg, frames, clk.Now, clk, audit)
}

func measureSessionFinishWithPacing(ctx context.Context, rt speech.Runtime, cfg speech.SessionConfig, frames []speech.AudioFrame, now func() time.Time, clk clockpkg.Clock, audit *longSessionAudit) (duration time.Duration, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if rt == nil || (reflect.ValueOf(rt).Kind() == reflect.Ptr && reflect.ValueOf(rt).IsNil()) {
		return 0, speech.NewError(speech.CodeInvalidArgument, "nil runtime")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	session, err := rt.NewSession(ctx, cfg)
	if err != nil {
		return 0, fmt.Errorf("new session: %w", err)
	}
	if session == nil || (reflect.ValueOf(session).Kind() == reflect.Ptr && reflect.ValueOf(session).IsNil()) {
		return 0, speech.NewError(speech.CodeInternal, "nil session")
	}
	stopEvents := make(chan struct{})
	results := make(chan sessionEventResult, 1)
	started := make(chan struct{})
	events := session.Events()
	go func() {
		defer close(results)
		result := sessionEventResult{}
		defer func() { results <- result }()
		recordError := func(err error) {
			if result.err == nil {
				result.err = err
			}
		}
		terminal := false
		for {
			select {
			case <-stopEvents:
				return
			case event, ok := <-events:
				if !ok {
					if !terminal {
						recordError(errors.New("event stream closed without terminal event"))
					}
					return
				}
				switch event.Type {
				case speech.EventSessionCompleted:
					if terminal {
						recordError(errors.New("duplicate terminal event"))
						continue
					}
					terminal = true
					select {
					case <-started:
						result.end = now()
					default:
						recordError(errors.New("completion before Finish"))
					}
				case speech.EventSessionCanceled:
					if terminal {
						recordError(errors.New("duplicate terminal event"))
					}
					terminal = true
					recordError(speech.NewError(speech.CodeCanceled, "session canceled"))
				case speech.EventError:
					p, ok := event.Payload.(speech.ErrorPayload)
					if !ok {
						recordError(errors.New("invalid error event payload"))
						continue
					}
					if p.Terminal {
						if terminal {
							recordError(errors.New("duplicate terminal event"))
						}
						terminal = true
						recordError(speech.NewError(p.Error.Code, "terminal session error"))
					}
				}
				if audit != nil {
					audit.event(event)
				}
			}
		}
	}()
	defer func() {
		closeErr := session.Close()
		close(stopEvents)
		<-results
		if closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close session: %w", closeErr))
		}
		if err != nil {
			duration = 0
		}
	}()
	var origin time.Time
	var samples int64
	var format speech.AudioFormat
	if clk != nil {
		origin = clk.Now()
	}
	for i, frame := range frames {
		if clk != nil {
			if err := frame.Format.Validate(); err != nil {
				return 0, fmt.Errorf("frame %d format: %w", i, err)
			}
			if i == 0 {
				format = frame.Format
			} else if frame.Format != format {
				return 0, speech.NewError(speech.CodeInvalidArgument, "inconsistent frame format")
			}
			bpf := format.BytesPerFrame()
			if len(frame.Data)%bpf != 0 || frame.StartSample != samples {
				return 0, speech.NewError(speech.CodeInvalidArgument, "invalid frame samples or offset")
			}
			count := int64(len(frame.Data) / bpf)
			if count > math.MaxInt64-samples {
				return 0, speech.NewError(speech.CodeInvalidArgument, "sample offset overflow")
			}
			samples += count
			rate := int64(format.SampleRate)
			seconds, remainder := samples/rate, samples%rate
			if seconds > math.MaxInt64/int64(time.Second) {
				return 0, speech.NewError(speech.CodeInvalidArgument, "duration overflow")
			}
			nanos := remainder * int64(time.Second) / rate
			base := seconds * int64(time.Second)
			if nanos > math.MaxInt64-base {
				return 0, speech.NewError(speech.CodeInvalidArgument, "duration overflow")
			}
			deadline := origin.Add(time.Duration(base + nanos))
			if wait := deadline.Sub(clk.Now()); wait > 0 {
				if err := clk.Sleep(ctx, wait); err != nil {
					return 0, err
				}
			}
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if err := session.Feed(ctx, frame); err != nil {
			return 0, fmt.Errorf("feed: %w", err)
		}
		if audit != nil {
			audit.feed(frame)
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	start := now()
	close(started)
	transcript, err := session.Finish(ctx)
	if err != nil {
		return 0, fmt.Errorf("finish: %w", err)
	}
	var result sessionEventResult
	select {
	case result = <-results:
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if result.err != nil {
		return 0, result.err
	}
	if result.end.IsZero() {
		return 0, errors.New("event stream closed without completion")
	}
	if audit != nil {
		if err := audit.validate(transcript); err != nil {
			return 0, err
		}
	}
	duration = result.end.Sub(start)
	if duration < 0 {
		return 0, errors.New("completion precedes Finish")
	}
	return duration, nil
}
