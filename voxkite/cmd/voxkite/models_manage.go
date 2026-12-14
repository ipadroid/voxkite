package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
)

var manageModelID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
var manageOperationID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func runModelsManage(ctx context.Context, injected *http.Client, action string, args []string, stdout, stderr io.Writer) int {
	positional, flags := splitArgs(args)
	fs := flag.NewFlagSet("models "+action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	endpoint := fs.String("endpoint", "", "service URL")
	configPath := fs.String("config", "", "configuration file")
	tokenFile := fs.String("token-file", "", "credentials file")
	timeout := fs.Duration("timeout", 10*time.Second, "request timeout")
	format := fs.String("format", formatText, "text or json")
	if err := fs.Parse(flags); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintf(stdout, "Usage: voxkite models %s <id> [--endpoint URL] [--config PATH] [--token-file PATH] [--timeout DURATION] [--format text|json]\n", action)
			return exitOK
		}
		fmt.Fprintln(stderr, "voxkite models: invalid arguments")
		return exitUsage
	}
	if len(positional) != 1 || !manageModelID.MatchString(positional[0]) || *timeout <= 0 || (*format != formatText && *format != formatJSON) {
		fmt.Fprintln(stderr, "voxkite models: invalid arguments")
		return exitUsage
	}
	cfg := config.Default()
	if *configPath != "" {
		var err error
		cfg, err = config.Load(*configPath)
		if err != nil {
			fmt.Fprintln(stderr, "voxkite models: invalid configuration")
			return exitUsage
		}
	}
	if *endpoint == "" {
		*endpoint = "http://127.0.0.1:" + strconv.Itoa(cfg.Server.Port)
	}
	u, err := url.Parse(*endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || (u.Scheme != "http" && u.Scheme != "https") {
		fmt.Fprintln(stderr, "voxkite models: invalid endpoint")
		return exitUsage
	}
	if u.Scheme == "http" {
		ip := net.ParseIP(u.Hostname())
		if ip == nil || !ip.IsLoopback() {
			fmt.Fprintln(stderr, "voxkite models: invalid endpoint")
			return exitUsage
		}
	}
	if *tokenFile == "" {
		dir, e := os.UserConfigDir()
		if e != nil {
			fmt.Fprintln(stderr, "voxkite models: credentials unavailable")
			return exitFailure
		}
		*tokenFile = filepath.Join(dir, "voxkite", "credentials.json")
	}
	data, err := readServeCredentials(*tokenFile)
	if err != nil {
		fmt.Fprintln(stderr, "voxkite models: credentials unavailable")
		return exitFailure
	}
	tokens, err := parseServeCredentials(data)
	if err != nil {
		fmt.Fprintln(stderr, "voxkite models: credentials unavailable")
		return exitFailure
	}
	hc := http.Client{}
	if injected != nil {
		hc = *injected
	}
	transport := hc.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	if tr, ok := transport.(*http.Transport); ok {
		clone := tr.Clone()
		if u.Scheme == "http" {
			clone.Proxy = nil
		}
		if clone.TLSClientConfig != nil {
			clone.TLSClientConfig = clone.TLSClientConfig.Clone()
			clone.TLSClientConfig.InsecureSkipVerify = false
		}
		hc.Transport = clone
	} else if u.Scheme == "http" {
		fmt.Fprintln(stderr, "voxkite models: invalid transport")
		return exitFailure
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	route := u.JoinPath("v1", "models", positional[0], action)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, route.String(), nil)
	if err != nil {
		fmt.Fprintln(stderr, "voxkite models: invalid endpoint")
		return exitUsage
	}
	req.Header.Set("Authorization", "Bearer "+tokens["admin"])
	resp, err := hc.Do(req)
	if err != nil {
		return manageRequestError(stderr, ctx.Err())
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	closeErr := resp.Body.Close()
	if err != nil || closeErr != nil {
		return manageRequestError(stderr, ctx.Err())
	}
	if len(body) > 4096 {
		fmt.Fprintln(stderr, "voxkite models: invalid response")
		return exitFailure
	}
	if resp.StatusCode != http.StatusAccepted {
		var envelope struct {
			Error struct {
				Code speech.Code `json:"code"`
			} `json:"error"`
		}
		code := speech.CodeInternal
		if json.Unmarshal(body, &envelope) == nil && envelope.Error.Code.Valid() {
			code = envelope.Error.Code
		}
		return reportError(stderr, speech.NewError(code, "service rejected request"))
	}
	var result struct {
		ID string `json:"operation_id"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	if dec.Decode(&result) != nil || !manageOperationID.MatchString(result.ID) || dec.Decode(new(any)) != io.EOF {
		fmt.Fprintln(stderr, "voxkite models: invalid response")
		return exitFailure
	}
	if *format == formatJSON {
		err = json.NewEncoder(stdout).Encode(struct {
			Status string `json:"status"`
			ID     string `json:"operation_id"`
		}{"accepted", result.ID})
	} else {
		_, err = fmt.Fprintf(stdout, "accepted operation_id=%s\n", result.ID)
	}
	if err != nil {
		fmt.Fprintln(stderr, "voxkite models: output failed")
		return exitFailure
	}
	return exitOK
}

func manageRequestError(stderr io.Writer, err error) int {
	if errors.Is(err, context.Canceled) {
		return reportError(stderr, speech.NewError(speech.CodeCanceled, "request canceled"))
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return reportError(stderr, speech.NewError(speech.CodeDeadlineExceeded, "request timed out"))
	}
	return reportError(stderr, speech.NewError(speech.CodeUnavailable, "request failed"))
}
