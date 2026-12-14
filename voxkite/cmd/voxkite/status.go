package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
)

type statusResult struct {
	Endpoint     string `json:"endpoint"`
	Live         bool   `json:"live"`
	Ready        bool   `json:"ready"`
	HealthStatus int    `json:"health_status"`
	ReadyStatus  int    `json:"ready_status"`
}

func runStatus(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return runStatusContext(ctx, args, stdout, stderr, nil)
}

func runStatusContext(ctx context.Context, args []string, stdout, stderr io.Writer, injected *http.Client) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	endpoint := fs.String("endpoint", "", "service base URL")
	configPath := fs.String("config", "", "configuration file")
	format := fs.String("format", "text", "text or json")
	timeout := fs.Duration("timeout", 3*time.Second, "total probe timeout")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stderr, "Usage: voxkite status [--endpoint <url>] [--config <path>] [--format text|json] [--timeout <duration>]")
			return exitOK
		}
		fmt.Fprintln(stderr, "voxkite status: invalid arguments")
		return exitUsage
	}
	if fs.NArg() != 0 || (*format != "text" && *format != "json") || *timeout <= 0 {
		fmt.Fprintln(stderr, "voxkite status: invalid arguments")
		return exitUsage
	}
	cfg := config.Default()
	if *configPath != "" {
		var err error
		cfg, err = config.Load(*configPath)
		if err != nil {
			fmt.Fprintln(stderr, "voxkite status: invalid configuration")
			return exitUsage
		}
	}
	if *endpoint == "" {
		*endpoint = "http://127.0.0.1:" + strconv.Itoa(cfg.Server.Port)
	}
	u, err := url.Parse(*endpoint)
	if err != nil || u == nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		fmt.Fprintln(stderr, "voxkite status: invalid endpoint")
		return exitUsage
	}
	if u.Scheme != "https" {
		ip := net.ParseIP(u.Hostname())
		if u.Scheme != "http" || !(strings.EqualFold(u.Hostname(), "localhost") || ip != nil && ip.IsLoopback()) {
			fmt.Fprintln(stderr, "voxkite status: invalid endpoint")
			return exitUsage
		}
	}
	hc := http.Client{}
	if injected != nil {
		hc = *injected
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	probe := func(path string) (int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.JoinPath(path).String(), nil)
		if err != nil {
			return 0, err
		}
		resp, err := hc.Do(req)
		if err != nil {
			return 0, err
		}
		code := resp.StatusCode
		if err := resp.Body.Close(); err != nil {
			fmt.Fprintln(stderr, "voxkite status: failed to close response")
		}
		return code, nil
	}
	health, healthErr := probe("healthz")
	ready, readyErr := probe("readyz")
	result := statusResult{
		Endpoint:     u.String(),
		Live:         health == http.StatusOK,
		Ready:        ready == http.StatusOK,
		HealthStatus: health,
		ReadyStatus:  ready,
	}
	if err := errors.Join(healthErr, readyErr); err != nil {
		var certErr *tls.CertificateVerificationError
		switch {
		case errors.As(err, &certErr):
			fmt.Fprintln(stderr, "voxkite status: TLS certificate verification failed")
		case errors.Is(err, context.DeadlineExceeded):
			fmt.Fprintln(stderr, "voxkite status: probe timed out")
		case errors.Is(err, context.Canceled):
			fmt.Fprintln(stderr, "voxkite status: probe canceled")
		default:
			fmt.Fprintln(stderr, "voxkite status: service could not be reached")
		}
	}
	if *format == "json" {
		err = json.NewEncoder(stdout).Encode(result)
	} else {
		state := func(code int) string {
			if code == 0 {
				return "unreachable"
			}
			if code == http.StatusOK {
				return "ok"
			}
			return "not ready"
		}
		_, err = fmt.Fprintf(stdout, "Endpoint: %s\nLive: %s (%d)\nReady: %s (%d)\n", result.Endpoint, state(result.HealthStatus), result.HealthStatus, state(result.ReadyStatus), result.ReadyStatus)
	}
	if err != nil {
		fmt.Fprintln(stderr, "voxkite status: output failed")
		return exitFailure
	}
	if !result.Live || !result.Ready {
		return exitFailure
	}
	return exitOK
}
