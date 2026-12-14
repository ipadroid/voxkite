package main

import (
	"context"
	"errors"
	"io"

	"github.com/ipadroid/voxkite/pkg/speech"
)

type listenCapture interface {
	Read(context.Context, []byte) (int, error)
	Stop() error
}

// runListenSession owns capture and sess; their streams must have no other consumers.
func runListenSession(ctx context.Context, sess speech.Session, capture listenCapture, finish <-chan struct{}, onFinal func(speech.Segment) error) (transcript speech.Transcript, err error) {
	runCtx, cancel := context.WithCancel(ctx)
	stopRequest := make(chan struct{})
	stopDone := make(chan struct{})
	var stopErr error
	go func() {
		select {
		case <-finish:
		case <-stopRequest:
		case <-runCtx.Done():
		}
		stopErr = capture.Stop()
		close(stopDone)
	}()
	eventsDone := make(chan struct{})
	var eventErr error
	go func() {
		defer close(eventsDone)
		for event := range sess.Events() {
			if eventErr != nil {
				continue
			}
			switch event.Type {
			case speech.EventTranscriptFinal:
				if onFinal == nil {
					continue
				}
				segment, ok := event.Payload.(speech.Segment)
				if !ok {
					eventErr = speech.NewError(speech.CodeInternal, "invalid final event payload")
				} else {
					eventErr = onFinal(segment)
				}
			case speech.EventError:
				payload, ok := event.Payload.(speech.ErrorPayload)
				if !ok {
					eventErr = speech.NewError(speech.CodeInternal, "invalid session error payload")
				} else if payload.Terminal {
					eventErr = &speech.Error{
						Code: payload.Error.Code, Message: payload.Error.Message,
						Retryable: payload.Error.Retryable, RequestID: payload.Error.RequestID,
					}
				}
			}
			if eventErr != nil {
				cancel()
			}
		}
	}()
	completed := false
	stopRequested := false
	defer func() {
		cancel()
		var stopCleanupErr error
		if !stopRequested {
			<-stopDone
			stopCleanupErr = stopErr
		}
		var cancelErr error
		if !completed {
			cancelErr = sess.Cancel()
		}
		closeErr := sess.Close()
		<-eventsDone
		// The event consumer cancels runCtx to wake the capture and session calls.
		// Report the underlying event failure when this cancellation wakes them.
		if eventErr != nil && ctx.Err() == nil && speech.CodeOf(err) == speech.CodeCanceled {
			err = nil
		}
		err = errors.Join(err, eventErr, ctx.Err(), stopCleanupErr, cancelErr, closeErr)
		if err != nil {
			transcript = speech.Transcript{}
		}
	}()
	buf := make([]byte, 640)
	var offset int64
	for {
		n, readErr := capture.Read(runCtx, buf)
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				close(stopRequest)
				stopRequested = true
				<-stopDone
				if stopErr != nil {
					return speech.Transcript{}, stopErr
				}
				if err = runCtx.Err(); err != nil {
					return speech.Transcript{}, err
				}
				transcript, err = sess.Finish(runCtx)
				if err == nil {
					completed = true
				}
				return transcript, err
			}
			return speech.Transcript{}, readErr
		}
		if n <= 0 || n > len(buf) || n%2 != 0 {
			return speech.Transcript{}, speech.NewError(speech.CodeInternal, "invalid capture read length")
		}
		if err = sess.Feed(runCtx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: buf[:n], StartSample: offset}); err != nil {
			return speech.Transcript{}, err
		}
		offset += int64(n / 2)
	}
}
