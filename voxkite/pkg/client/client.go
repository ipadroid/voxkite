package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Options configures a remote client.
type Options struct {
	// ConfirmAudioAdmission requests per-frame admission confirmation.
	ConfirmAudioAdmission bool
	// SessionLifecycle controls the lifetime of all WebSocket sessions created by this client.
	// A nil context leaves sessions under their existing individual controls.
	SessionLifecycle context.Context
	Endpoint         string
	HTTPClient       *http.Client
	Token            func(context.Context) (string, error)
	RequestTimeout   time.Duration
	MaxAttempts      int
	RetryDelay       time.Duration
}

// ModelInfo describes a model in the public catalog.
type ModelInfo struct {
	ID           string   `json:"id"`
	Version      string   `json:"version"`
	Provider     string   `json:"provider"`
	Task         string   `json:"task"`
	Verification string   `json:"verification"`
	Capabilities []string `json:"capabilities"`
}

// Client communicates with a Voxkite server.
type Client struct {
	base *url.URL
	http *http.Client
	opts Options
}

// New validates options and constructs a client.
func New(o Options) (*Client, error) {
	u, e := url.Parse(o.Endpoint)
	if e != nil || u == nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return nil, speech.NewError(speech.CodeInvalidArgument, "invalid endpoint")
	}
	if u.Scheme != "https" {
		ip := net.ParseIP(u.Hostname())
		if u.Scheme != "http" || !(strings.EqualFold(u.Hostname(), "localhost") || ip != nil && ip.IsLoopback()) {
			return nil, speech.NewError(speech.CodeInvalidArgument, "invalid endpoint")
		}
	}
	if o.RequestTimeout < 0 || o.RetryDelay < 0 || o.MaxAttempts < 0 || o.MaxAttempts > 5 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "invalid options")
	}
	if o.RequestTimeout == 0 {
		o.RequestTimeout = 30 * time.Second
	}
	if o.MaxAttempts < 1 {
		o.MaxAttempts = 1
	}
	hc := http.Client{}
	if o.HTTPClient != nil {
		hc = *o.HTTPClient
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{base: u, http: &hc, opts: o}, nil
}

func (c *Client) endpointURL(route string) *url.URL { return c.base.JoinPath(route) }

func (c *Client) requestContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, c.opts.RequestTimeout)
}

func (c *Client) authorize(req *http.Request) error {
	if err := req.Context().Err(); err != nil {
		return err
	}
	if c.opts.Token == nil {
		return speech.NewError(speech.CodeUnauthenticated, "authentication failed")
	}
	token, err := c.opts.Token(req.Context())
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return context.Canceled
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return context.DeadlineExceeded
		}
		return speech.NewError(speech.CodeUnauthenticated, "authentication failed")
	}
	if token == "" || strings.ContainsFunc(token, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return speech.NewError(speech.CodeUnauthenticated, "authentication failed")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return nil
}

const bodyLimit = 1 << 20

func readJSON(r io.Reader, v any) error {
	b, e := io.ReadAll(io.LimitReader(r, bodyLimit+1))
	if e != nil || len(b) > bodyLimit {
		return errors.New("invalid response")
	}
	return json.Unmarshal(b, v)
}

func statusCode(s int) speech.Code {
	switch s {
	case 400:
		return speech.CodeInvalidArgument
	case 401:
		return speech.CodeUnauthenticated
	case 403:
		return speech.CodeForbidden
	case 404:
		return speech.CodeModelNotFound
	case 409:
		return speech.CodeModelNotReady
	case 413, 429:
		return speech.CodeResourceExhausted
	case 415, 422:
		return speech.CodeUnsupported
	case 503:
		return speech.CodeUnavailable
	case 504:
		return speech.CodeDeadlineExceeded
	default:
		return speech.CodeInternal
	}
}

func decodeHTTPError(resp *http.Response) error {
	var v struct {
		Error struct {
			Code      speech.Code `json:"code"`
			RequestID string      `json:"request_id"`
		} `json:"error"`
	}
	code := statusCode(resp.StatusCode)
	id := ""
	if readJSON(resp.Body, &v) == nil {
		if v.Error.Code.Valid() {
			code = v.Error.Code
		}
		if len(v.Error.RequestID) <= 128 && v.Error.RequestID != "" {
			valid := true
			for _, r := range v.Error.RequestID {
				if !(unicode.IsLetter(r) && r < 128 || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == ':') {
					valid = false
					break
				}
			}
			if valid {
				id = v.Error.RequestID
			}
		}
	}
	e := speech.NewError(code, "remote request failed")
	e.RequestID = id
	return e
}

// Models returns the server's public model catalog.
func (c *Client) Models(ctx context.Context) ([]ModelInfo, error) {
	ctx, cancel := c.requestContext(ctx)
	defer cancel()
	for attempt := 0; attempt < c.opts.MaxAttempts; attempt++ {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, c.endpointURL("v1/models").String(), nil)
		if e != nil {
			return nil, speech.NewError(speech.CodeInternal, "request failed")
		}
		if e = c.authorize(req); e != nil {
			return nil, e
		}
		resp, e := c.http.Do(req)
		retry := false
		delay := c.opts.RetryDelay
		if e != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var ne net.Error
			retry = errors.As(e, &ne) && (ne.Timeout() || ne.Temporary())
			e = speech.NewError(speech.CodeUnavailable, "connection failed")
		} else if resp.StatusCode != http.StatusOK {
			e = decodeHTTPError(resp)
			resp.Body.Close()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			code := speech.CodeOf(e)
			retry = retryableHTTPResponse(resp.StatusCode, code)
			delay = retryDelay(resp, delay)
		} else {
			var v struct {
				Models json.RawMessage `json:"models"`
			}
			err := readJSON(resp.Body, &v)
			resp.Body.Close()
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			var models []ModelInfo
			if err != nil || len(v.Models) == 0 || string(v.Models) == "null" || json.Unmarshal(v.Models, &models) != nil || models == nil {
				return nil, speech.NewError(speech.CodeInternal, "invalid response")
			}
			var fields []map[string]json.RawMessage
			if json.Unmarshal(v.Models, &fields) != nil {
				return nil, speech.NewError(speech.CodeInternal, "invalid response")
			}
			for _, field := range fields {
				for _, key := range []string{"id", "version", "provider", "task", "verification", "capabilities"} {
					if len(field[key]) == 0 || string(field[key]) == "null" {
						return nil, speech.NewError(speech.CodeInternal, "invalid response")
					}
				}
			}
			for _, m := range models {
				if m.Capabilities == nil || (m.Task != "asr" && m.Task != "vad" && m.Task != "tts" && m.Task != "llm" && m.Task != "embedding") || (m.Verification != "verified" && m.Verification != "unverified" && m.Verification != "blocked") {
					return nil, speech.NewError(speech.CodeInternal, "invalid response")
				}
			}
			return models, nil
		}
		if !retry || attempt+1 >= c.opts.MaxAttempts {
			return nil, e
		}
		if err := waitRetry(ctx, delay); err != nil {
			return nil, err
		}
	}
	return nil, speech.NewError(speech.CodeInternal, "request failed")
}

func retryableHTTPResponse(status int, code speech.Code) bool {
	if status < 400 || status == http.StatusUnauthorized || status == http.StatusForbidden || code == speech.CodeUnauthenticated || code == speech.CodeForbidden {
		return false
	}
	return status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable || code == speech.CodeBackpressure || code == speech.CodeWorkerLost || code == speech.CodeUnavailable
}

func retryDelay(resp *http.Response, fallback time.Duration) time.Duration {
	if seconds, err := strconv.ParseUint(resp.Header.Get("Retry-After"), 10, 31); err == nil {
		return time.Duration(seconds) * time.Second
	}
	return fallback
}

func waitRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
