package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	webdemo "github.com/ipadroid/voxkite/examples/web"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
	"gopkg.in/yaml.v3"
)

type serveOptions struct {
	runtime                      serveRuntimeOptions
	host                         string
	webDemo                      bool
	port                         int
	tokenFile, certFile, keyFile string
	listening                    func(string)
	constructed                  func(*serveRuntime)
}

func runServe(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("serve", stderr)
	var opts serveOptions
	// The logger of the parent process carries the logs of the supervisor
	// of a worker. Its level is Info, so the operator of the product sees
	// the transitions of the adaptive state machine of the worker without
	// raising the level of the log.
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	opts.runtime.AdaptiveLogger = logger
	opts.runtime.Logger = logger
	var port int
	fs.StringVar(&opts.runtime.Environment.ConfigPath, "config", "", "configuration file")
	fs.StringVar(&opts.runtime.Mode, "runtime", "", "worker or embedded")
	fs.BoolVar(&opts.webDemo, "web-demo", false, "serve the loopback web demo")
	fs.StringVar(&opts.host, "host", "", "listen host")
	fs.IntVar(&port, "port", -1, "listen port")
	fs.StringVar(&opts.runtime.Environment.CatalogPath, "catalog", "", "model catalog")
	fs.StringVar(&opts.runtime.Environment.CacheDir, "model-cache", "", "model cache")
	fs.StringVar(&opts.runtime.WorkerPath, "worker-path", "", "worker executable")
	fs.StringVar(&opts.tokenFile, "token-file", "", "credentials file")
	fs.StringVar(&opts.certFile, "tls-cert", "", "TLS certificate")
	fs.StringVar(&opts.keyFile, "tls-key", "", "TLS private key")
	fs.StringVar(&opts.runtime.Environment.ASRProvider, "asr-provider", "", "ASR provider")
	fs.StringVar(&opts.runtime.Environment.VADProvider, "vad-provider", "", "VAD provider")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "voxkite serve: unexpected arguments")
		return exitUsage
	}
	portSet := false
	runtimeSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "runtime" {
			runtimeSet = true
		}
		if f.Name == "port" {
			portSet = true
		}
	})
	if runtimeSet && opts.runtime.Mode != "embedded" && opts.runtime.Mode != "worker" {
		return reportError(stderr, speech.NewError(speech.CodeInvalidArgument, "invalid runtime %q", opts.runtime.Mode))
	}
	cfg, _, err := loadServeConfig(opts.runtime)
	if err != nil {
		return reportError(stderr, err)
	}
	if opts.host == "" {
		opts.host = cfg.Server.Host
	}
	opts.port = cfg.Server.Port
	if portSet {
		opts.port = port
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return reportError(stderr, serve(ctx, opts))
}

func serve(ctx context.Context, opts serveOptions) (retErr error) {
	invalid := func(msg string) error { return speech.NewError(speech.CodeInvalidArgument, "%s", msg) }
	if opts.port < 0 || opts.port > 65535 {
		return invalid("invalid port")
	}
	if opts.runtime.Mode != "" && opts.runtime.Mode != "worker" && opts.runtime.Mode != "embedded" {
		return invalid("invalid runtime")
	}
	if (opts.certFile == "") != (opts.keyFile == "") {
		return invalid("TLS certificate and key must be supplied together")
	}
	host := opts.host
	if host == "localhost" {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	if opts.webDemo && (ip == nil || !ip.IsLoopback()) {
		return invalid("web demo requires a loopback listener")
	}
	var cert tls.Certificate
	var err error
	if opts.certFile != "" {
		cert, err = tls.LoadX509KeyPair(opts.certFile, opts.keyFile)
		if err != nil {
			return fmt.Errorf("load TLS certificate: %w", err)
		}
	}
	if (ip == nil || !ip.IsLoopback()) && opts.certFile == "" {
		return invalid("non-loopback listener requires TLS")
	}
	if opts.tokenFile == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return errors.New("cannot locate credentials directory")
		}
		opts.tokenFile = filepath.Join(dir, "voxkite", "credentials.json")
	}
	auth, err := loadServeAuth(opts.tokenFile)
	if err != nil {
		return err
	}
	// Check whether the configuration explicitly supplies an allowlist, even if it equals the default.
	customHosts := false
	if opts.runtime.Environment.ConfigPath != "" {
		data, err := os.ReadFile(opts.runtime.Environment.ConfigPath)
		if err != nil {
			return err
		}
		var c struct {
			Server struct {
				AllowedHosts *[]string `yaml:"allowed_hosts"`
			} `yaml:"server"`
		}
		if err := yaml.Unmarshal(data, &c); err != nil {
			return err
		}
		customHosts = c.Server.AllowedHosts != nil
	}
	lc := net.ListenConfig{}
	listener, err := lc.Listen(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(opts.port)))
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer func() {
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			retErr = errors.Join(retErr, err)
		}
	}()
	opts.runtime.WebDemo = opts.webDemo
	r, err := newServeRuntime(opts.runtime)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, r.Close()) }()
	if opts.constructed != nil {
		opts.constructed(r)
	}
	lifecycle, cancel := context.WithCancel(ctx)
	defer cancel()
	if err = r.Start(lifecycle); err != nil {
		return err
	}
	if !customHosts {
		port := listener.Addr().(*net.TCPAddr).Port
		r.config.Server.AllowedHosts = []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), net.JoinHostPort("localhost", strconv.Itoa(port)), net.JoinHostPort("::1", strconv.Itoa(port))}
	}
	handler := r.handler(lifecycle, auth, nil)
	if opts.webDemo {
		demo := middleware.HostAllowlist(r.config.Server.AllowedHosts)(webdemo.Handler())
		api := handler
		handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/demo" || strings.HasPrefix(req.URL.Path, "/demo/") {
				demo.ServeHTTP(w, req)
				return
			}
			api.ServeHTTP(w, req)
		})
	}
	srv := newServeHTTPServer(handler, lifecycle)
	listener = newLimitedListener(listener, serveConnectionLimit)
	if opts.certFile != "" {
		listener = tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener) }()
	if opts.listening != nil {
		opts.listening(listener.Addr().String())
	}
	select {
	case err = <-done:
		cancel()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return errors.Join(err, srv.Close())
	case <-ctx.Done():
		cancel()
		shutdownCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		err = srv.Shutdown(shutdownCtx)
		stop()
		if err != nil {
			err = errors.Join(err, srv.Close())
		}
		serveErr := <-done
		if !errors.Is(serveErr, http.ErrServerClosed) {
			err = errors.Join(err, serveErr)
		}
		return err
	}
}
