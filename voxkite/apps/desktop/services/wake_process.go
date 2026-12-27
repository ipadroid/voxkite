package services

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/ipadroid/voxkite/internal/wake"
)

// One owner calls Detect and Close. Parent cancellation also interrupts a
// blocked pipe read, including a worker that never completes initialization.
type wakeProcess struct {
	cmd    *exec.Cmd
	input  io.WriteCloser
	output io.ReadCloser
	cancel context.CancelFunc
}

func startWakeProcess(parent context.Context, binaryPath, dir, lang string, p wake.Phrases) (wakeDetector, error) {
	if !filepath.IsAbs(binaryPath) || !wake.Valid(dir) {
		return nil, errors.New("wake runtime unavailable")
	}
	zh, en, field := wakePhones(dir, p)
	if field != "" {
		return nil, errors.New("invalid wake pronunciation")
	}
	ctx, cancel := context.WithCancel(parent)
	cmd := exec.CommandContext(ctx, binaryPath, "desktop-wake", dir, lang)
	// Prevent inherited log output, including diagnostics about user phonemes.
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		in.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	proc := &wakeProcess{cmd, in, out, cancel}
	timeout := time.AfterFunc(20*time.Second, cancel)
	defer timeout.Stop()
	var header []byte
	for _, entry := range []struct{ language, phones string }{{"zh", zh}, {"en", en}} {
		if lang == entry.language || lang == "zh-en" {
			header = binary.LittleEndian.AppendUint16(header, uint16(len(entry.phones)))
			header = append(header, entry.phones...)
		}
	}
	var ack [1]byte
	if _, err = in.Write(header); err == nil {
		_, err = io.ReadFull(out, ack[:])
	}
	if err != nil || ack[0] != wake.Ready {
		return nil, errors.Join(errors.New("wake handshake failed"), err, proc.Close())
	}
	return proc, nil
}

func (p *wakeProcess) Detect(pcm []byte) (bool, error) {
	if len(pcm) != wake.FrameBytes {
		return false, errors.New("invalid wake audio size")
	}
	if _, err := p.input.Write(pcm); err != nil {
		return false, err
	}
	var ack [1]byte
	if _, err := io.ReadFull(p.output, ack[:]); err != nil {
		return false, err
	}
	if ack[0] != wake.Hit && ack[0] != wake.Miss {
		return false, errors.New("unexpected wake response")
	}
	return ack[0] == wake.Hit, nil
}

func (p *wakeProcess) Close() error {
	p.cancel()
	err := p.cmd.Wait()
	var exit *exec.ExitError
	if errors.Is(err, context.Canceled) || errors.As(err, &exit) && exit.ProcessState.ExitCode() == -1 || errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
