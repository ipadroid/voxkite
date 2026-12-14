package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/ipadroid/voxkite/internal/microphone"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type listenRuntime interface {
	Start(context.Context) error
	NewSession(context.Context, speech.SessionConfig) (speech.Session, error)
	Close() error
}

type listenTerminal interface {
	Wait(context.Context) error
	Close() error
}

type listenDeps struct {
	list         func() ([]microphone.Device, error)
	open         func(string) (listenCapture, error)
	runtime      func(*environment) (listenRuntime, error)
	openTerminal func() (listenTerminal, error)
	readTimeout  time.Duration
}

func defaultListenDeps() listenDeps {
	return listenDeps{list: microphone.ListDevices, open: func(id string) (listenCapture, error) { return microphone.Open(id) }, runtime: func(e *environment) (listenRuntime, error) {
		return newCommandRuntime(e)
	}, openTerminal: openListenTerminal, readTimeout: 5 * time.Second}
}
func runListen(args []string, stdout, stderr io.Writer) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	return runListenWith(ctx, args, stdout, stderr, defaultListenDeps())
}
func runListenWith(ctx context.Context, args []string, stdout, stderr io.Writer, deps listenDeps) (code int) {
	defer func() {
		if ctx.Err() != nil {
			code = 130
		}
	}()
	fs := newFlagSet("listen", stderr)
	configPath := fs.String("config", "", "read configuration from YAML")
	catalog := fs.String("catalog", "", "model catalog path")
	cache := fs.String("model-cache", "", "model cache root")
	asr := fs.String("asr-provider", "", "recognition provider")
	vad := fs.String("vad-provider", "", "detection provider")
	model := fs.String("model", "", "recognition model")
	language := fs.String("language", "", "language hint")
	mode := fs.String("mode", string(speech.ModeRaw), "raw|fast|smart|rewrite")
	purpose := fs.String("purpose", string(speech.PurposeGeneral), "general|assessment")
	format := fs.String("format", formatText, "text|json")
	segmentation := fs.String("segmentation", "", "auto|native|custom")
	list := fs.Bool("list-devices", false, "list capture devices")
	device := fs.String("device", "", "capture device ID")
	duration := fs.Duration("duration", 0, "capture duration (positive, e.g. 10s)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: voxkite listen [flags]\n\nPress Enter to finish an interactive recording, or set --duration. Ctrl-C cancels.\n\nFlags:")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() != 0 || *duration < 0 || (*format != formatText && *format != formatJSON) {
		fmt.Fprintln(stderr, "voxkite listen: invalid arguments")
		return exitUsage
	}
	durationSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "duration" {
			durationSet = true
		}
	})
	if durationSet && *duration <= 0 {
		fmt.Fprintln(stderr, "voxkite listen: duration must be positive")
		return exitUsage
	}
	if err := speech.ValidatePurposeMode(speech.Purpose(*purpose), speech.Mode(*mode)); err != nil {
		return reportError(stderr, err)
	}
	seg := speech.Segmentation(*segmentation)
	if seg != "" && !seg.Valid() {
		return reportError(stderr, speech.NewError(speech.CodeInvalidArgument, "unknown segmentation %q", *segmentation))
	}
	if *list {
		devices, err := deps.list()
		if err != nil {
			return reportError(stderr, err)
		}
		if *format == formatJSON {
			err = json.NewEncoder(stdout).Encode(devices)
		} else {
			for _, d := range devices {
				if _, err = fmt.Fprintf(stdout, "%s\t%s\tdefault=%t\n", d.ID, d.Name, d.IsDefault); err != nil {
					break
				}
			}
		}
		if err != nil {
			return reportError(stderr, err)
		}
		return exitOK
	}
	env, err := newEnvironment(environmentOptions{ConfigPath: *configPath, CatalogPath: *catalog, CacheDir: *cache, ASRProvider: *asr, VADProvider: *vad})
	if err != nil {
		return reportError(stderr, err)
	}
	// Enumeration also establishes whether this build has microphone support before model resolution.
	if _, err = deps.list(); err != nil {
		return reportError(stderr, err)
	}
	if env.synthetic {
		if _, err = fmt.Fprintln(stderr, "voxkite: the mock providers are in use: the transcript is synthetic, it is not a recognition result"); err != nil {
			return reportError(stderr, err)
		}
	}
	if env.catalogErr != nil && !env.synthetic {
		return reportError(stderr, env.catalogErr)
	}
	if env.asrProviderErr != nil {
		return reportError(stderr, env.asrProviderErr)
	}
	if env.vadProviderErr != nil {
		return reportError(stderr, env.vadProviderErr)
	}
	var terminal listenTerminal
	if *duration == 0 {
		terminal, err = deps.openTerminal()
		if err != nil {
			return reportError(stderr, err)
		}
		defer func() {
			if err := terminal.Close(); err != nil {
				if closeCode := reportError(stderr, err); code == exitOK {
					code = closeCode
				}
			}
		}()
	}
	rt, err := deps.runtime(env)
	if err != nil {
		return reportError(stderr, err)
	}
	err = rt.Start(ctx)
	if err != nil {
		return reportError(stderr, errors.Join(err, rt.Close()))
	}
	modelName := firstNonEmpty(*model, env.asrModelID)
	sess, err := rt.NewSession(ctx, speech.SessionConfig{Model: modelName, Language: *language, Mode: speech.Mode(*mode), Purpose: speech.Purpose(*purpose), Format: speech.FormatPCM16Mono16k, Segmentation: seg})
	if err != nil {
		return reportError(stderr, errors.Join(err, rt.Close()))
	}
	if err := ctx.Err(); err != nil {
		return reportError(stderr, errors.Join(err, sess.Cancel(), sess.Close(), rt.Close()))
	}
	capture, err := deps.open(*device)
	if err != nil {
		return reportError(stderr, errors.Join(err, sess.Cancel(), sess.Close(), rt.Close()))
	}
	finish := make(chan struct{})
	stopCtx, stopCancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		if *duration > 0 {
			timer := time.NewTimer(*duration)
			defer timer.Stop()
			select {
			case <-timer.C:
				close(finish)
				done <- nil
			case <-stopCtx.Done():
				done <- nil
			}
			return
		}
		if _, e := fmt.Fprintln(stderr, "voxkite: press Enter to finish recording"); e != nil {
			done <- e
			stopCancel()
			return
		}
		e := terminal.Wait(stopCtx)
		if e == nil {
			close(finish)
		} else if !errors.Is(e, context.Canceled) {
			stopCancel()
		}
		done <- e
	}()
	var final func(speech.Segment) error
	if *format == formatText {
		final = func(s speech.Segment) error { _, e := fmt.Fprintln(stdout, s.Text); return e }
	}
	transcript, pumpErr := runListenSession(stopCtx, sess, timeoutCapture{listenCapture: capture, timeout: deps.readTimeout}, finish, final)
	stopCancel()
	terminalErr := <-done
	if errors.Is(terminalErr, context.Canceled) {
		terminalErr = nil
	}
	err = errors.Join(terminalErr, pumpErr, rt.Close())
	if ctx.Err() != nil {
		return 130
	}
	if err != nil {
		return reportError(stderr, err)
	}
	for _, warning := range transcript.Warnings {
		if _, err = fmt.Fprintf(stderr, "voxkite: warning: %s\n", warning); err != nil {
			return reportError(stderr, err)
		}
	}
	if *format == formatJSON {
		err = json.NewEncoder(stdout).Encode(transcribeOutput{SchemaVersion: 1, Model: modelName, Synthetic: env.synthetic, Transcript: transcript})
	} else {
		_, err = fmt.Fprintln(stdout, transcript.SelectedText)
	}
	if err != nil {
		return reportError(stderr, err)
	}
	return exitOK
}

type timeoutCapture struct {
	listenCapture
	timeout time.Duration
}

func (c timeoutCapture) Read(ctx context.Context, b []byte) (int, error) {
	readCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	n, err := c.listenCapture.Read(readCtx, b)
	if ctx.Err() != nil {
		return n, ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) && errors.Is(readCtx.Err(), context.DeadlineExceeded) {
		return n, speech.NewError(speech.CodeUnavailable, "microphone: no PCM samples received")
	}
	return n, err
}
