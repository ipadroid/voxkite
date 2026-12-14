package workerhost

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
)

// Defaults of the native log redirection.
const (
	// DefaultNativeLogBytes is the number of bytes that the redirected
	// native log may write into its sink. Everything above the limit is
	// dropped and counted.
	DefaultNativeLogBytes = 1 << 20
	// DefaultNativeLogNoticeBytes is the number of bytes that the sink
	// reserves for the notices about the dropped bytes.
	DefaultNativeLogNoticeBytes = 4 << 10
	// DefaultNativeLogNoticeEvery is the number of dropped bytes between
	// two notices.
	DefaultNativeLogNoticeEvery = 64 << 10
	// nativeLogMaxLineBytes is the longest line that the redirector keeps
	// excluding the newline. Longer logical lines are dropped in full.
	nativeLogMaxLineBytes = 8 << 10
	// nativeLogReadBytes is the size of the read buffer of the redirector.
	nativeLogReadBytes = 8 << 10
)

// NativeLogOptions configures the redirection of the native output.
type NativeLogOptions struct {
	// Sink receives the redacted native log. A nil sink selects the
	// standard error of the process as it was before the redirection.
	Sink io.Writer
	// MaxBytes is the number of bytes that the sink may receive. Everything
	// above the limit is dropped and counted. A value of zero or less
	// selects DefaultNativeLogBytes.
	MaxBytes int
	// NoticeBytes is the number of bytes that the sink reserves for the
	// notices about the dropped bytes. A value of zero or less selects
	// DefaultNativeLogNoticeBytes.
	NoticeBytes int
	// NoticeEvery is the number of dropped bytes between two notices. A
	// value of zero or less selects DefaultNativeLogNoticeEvery.
	NoticeEvery int64
	// Home is the home directory that is replaced in the log. An empty
	// value selects the home directory of the current user.
	Home string
	// Secrets are the strings that never reach the sink.
	Secrets []string
}

// NativeLog is the redirection of the standard output and the standard error
// of the process into a bounded and redacting log.
//
// The redirection replaces the file descriptors 1 and 2 of the process, so
// every byte that a native library writes reaches the sink of the
// redirector. The sink receives at most MaxBytes bytes; everything above the
// limit is dropped, counted and reported in a notice.
//
// A NativeLog is safe for concurrent use.
type NativeLog struct {
	// sink receives the native log.
	sink io.Writer
	// redactor removes the private local paths from the log.
	redactor *Redactor
	// maxBytes is the number of bytes that the sink may receive.
	maxBytes int
	// noticeBytes is the number of bytes that the sink reserves for the
	// notices.
	noticeBytes int
	// noticeEvery is the number of dropped bytes between two notices.
	noticeEvery int64

	// mu guards the fields below.
	mu sync.Mutex
	// line holds the bytes of a line that the last read did not complete.
	line []byte
	// discarding marks an oversized logical line until its newline or EOF.
	discarding bool
	// forwarded counts the bytes that the sink received.
	forwarded int64
	// dropped counts the bytes that the sink did not receive.
	dropped int64
	// nextNotice is the number of dropped bytes that triggers the next
	// notice.
	nextNotice int64
	// sinkErr is the last error of the sink.
	sinkErr error

	// streams holds the saved file descriptors of the standard output and
	// the standard error.
	streams *savedStreams
	// write is the write end of the pipe that the standard output and the
	// standard error point at.
	write *os.File
	// read is the read end of the pipe.
	read *os.File

	// done is closed when the reader goroutine has exited.
	done chan struct{}
	// closeOnce guards the shutdown.
	closeOnce sync.Once
}

// RedirectNativeLogs redirects the standard output and the standard error of
// the process into a bounded and redacting log.
//
// The function must be called before any native library is loaded: a native
// library that writes to the file descriptors 1 and 2 before the redirection
// writes into the frame stream of the standard input and output transport.
//
// The sink receives at most MaxBytes bytes. The bytes above the limit are
// dropped, counted and reported in a notice, so a native library that
// floods the log cannot fill the disk of the machine.
//
// The returned NativeLog restores the file descriptors when it is closed.
func RedirectNativeLogs(opts NativeLogOptions) (*NativeLog, error) {
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultNativeLogBytes
	}
	noticeBytes := opts.NoticeBytes
	if noticeBytes <= 0 {
		noticeBytes = DefaultNativeLogNoticeBytes
	}
	if noticeBytes > maxBytes/2 {
		noticeBytes = maxBytes / 2
	}
	noticeEvery := opts.NoticeEvery
	if noticeEvery <= 0 {
		noticeEvery = DefaultNativeLogNoticeEvery
	}

	sink := opts.Sink
	if sink == nil {
		// The default sink is a copy of the standard error of the process
		// as it was before the redirection. The sink must not point at the
		// pipe, or the log would feed itself.
		original, err := dupStderr()
		if err != nil {
			return nil, err
		}
		sink = original
	}

	read, write, err := os.Pipe()
	if err != nil {
		return nil, wrapInternal(err, "cannot create the pipe of the native log")
	}

	l := &NativeLog{
		sink:        sink,
		redactor:    NewRedactor(opts.Home, opts.Secrets),
		maxBytes:    maxBytes,
		noticeBytes: noticeBytes,
		noticeEvery: noticeEvery,
		nextNotice:  noticeEvery,
		write:       write,
		read:        read,
		done:        make(chan struct{}),
	}

	streams, err := redirectStreams(write)
	if err != nil {
		_ = read.Close()
		_ = write.Close()
		return nil, err
	}
	l.streams = streams

	go l.readLoop()
	return l, nil
}

// readLoop reads the redirected streams and writes them into the sink.
func (l *NativeLog) readLoop() {
	defer close(l.done)

	buf := make([]byte, nativeLogReadBytes)
	for {
		n, err := l.read.Read(buf)
		if n > 0 {
			l.consume(buf[:n])
		}
		if err != nil {
			l.flushLine()
			return
		}
	}
}

// consume splits the bytes of a read into lines and writes them into the
// sink.
func (l *NativeLog) consume(p []byte) {
	for len(p) > 0 {
		idx := bytes.IndexByte(p, '\n')
		end := len(p)
		if idx >= 0 {
			end = idx
		}
		part := p[:end]
		l.mu.Lock()
		if l.discarding || len(part) > nativeLogMaxLineBytes-len(l.line) {
			if !l.discarding {
				l.dropped += int64(len(l.line))
				clear(l.line)
				l.line = l.line[:0]
				l.discarding = true
			}
			l.dropped += int64(len(part))
			if idx >= 0 {
				l.dropped++
				l.discarding = false
			}
			l.noticeLocked()
			l.mu.Unlock()
		} else {
			if len(part) > 0 && l.line == nil {
				l.line = make([]byte, 0, nativeLogMaxLineBytes)
			}
			l.line = append(l.line, part...)
			if idx < 0 {
				l.mu.Unlock()
				return
			}
			line := string(l.line) + "\n"
			clear(l.line)
			l.line = l.line[:0]
			l.mu.Unlock()
			l.writeLine(line)
		}
		if idx < 0 {
			return
		}
		p = p[idx+1:]
	}
}

// flushLine writes a valid incomplete last line and ends any discard state.
func (l *NativeLog) flushLine() {
	l.mu.Lock()
	if l.discarding {
		l.discarding = false
		l.mu.Unlock()
		return
	}
	if len(l.line) == 0 {
		l.mu.Unlock()
		return
	}
	line := string(l.line)
	clear(l.line)
	l.line = l.line[:0]
	l.mu.Unlock()
	l.writeLine(line)
}

// writeLine redacts a line and writes it into the sink.
//
// The bytes that do not fit into the budget of the sink are dropped and
// counted.
func (l *NativeLog) writeLine(line string) {
	redacted := l.redactor.Redact(line)

	l.mu.Lock()
	defer l.mu.Unlock()

	room := int64(l.maxBytes) - int64(l.noticeBytes) - l.forwarded
	if room <= 0 {
		l.dropped += int64(len(redacted))
		l.noticeLocked()
		return
	}
	if int64(len(redacted)) > room {
		l.dropped += int64(len(redacted)) - room
		redacted = redacted[:int(room)]
	}
	written, err := l.sink.Write([]byte(redacted))
	l.forwarded += int64(written)
	if err != nil {
		l.dropped += int64(len(redacted) - written)
		l.sinkErr = err
	}
	l.noticeLocked()
}

// noticeLocked writes the notice about the dropped bytes when the counter
// reached the next threshold.
//
// The caller holds the lock.
func (l *NativeLog) noticeLocked() {
	if l.dropped < l.nextNotice {
		return
	}
	l.nextNotice = l.dropped + l.noticeEvery
	room := int64(l.maxBytes) - l.forwarded
	if room <= 0 {
		return
	}
	notice := fmt.Sprintf("native log truncated: %d bytes dropped\n", l.dropped)
	if int64(len(notice)) > room {
		notice = notice[:int(room)]
	}
	written, err := l.sink.Write([]byte(notice))
	l.forwarded += int64(written)
	if err != nil {
		l.sinkErr = err
	}
}

// DroppedBytes returns the number of bytes that the sink did not receive.
func (l *NativeLog) DroppedBytes() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.dropped
}

// ForwardedBytes returns the number of bytes that the sink received.
func (l *NativeLog) ForwardedBytes() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.forwarded
}

// Redactor returns the redactor of the log.
func (l *NativeLog) Redactor() *Redactor {
	return l.redactor
}

// SinkError returns the last error of the sink.
func (l *NativeLog) SinkError() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sinkErr
}

// Close stops the redirection and restores the file descriptors.
//
// It is idempotent.
func (l *NativeLog) Close() error {
	var err error
	l.closeOnce.Do(func() {
		if l.streams != nil {
			err = l.streams.restore()
		}
		// The write end of the pipe is closed, so the reader sees the end
		// of the stream and exits.
		if closeErr := l.write.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
		<-l.done
		if closeErr := l.read.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	})
	return err
}

// LogSummary emits only byte counts after the native log has been closed.
// Processed bytes use ForwardedBytes' sink accounting, including notices;
// dropped bytes use DroppedBytes' existing redaction and line-limit accounting.
func (l *NativeLog) LogSummary(logger *slog.Logger) {
	l.mu.Lock()
	processed, dropped := l.forwarded, l.dropped
	l.mu.Unlock()
	if processed == 0 && dropped == 0 {
		return
	}
	logger.Warn("native log summary", "processed_bytes", processed, "dropped_bytes", dropped)
}
