package llmruntime

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrDarwinOwnerFrame indicates an invalid or unreadable owner frame.
var ErrDarwinOwnerFrame = errors.New("invalid Darwin owner frame")

// ErrDarwinOwnerValue indicates invalid owner frame fields.
var ErrDarwinOwnerValue = errors.New("invalid Darwin owner fields")

const ownerFrameLimit = 16384

type ownerStart struct {
	Version        int          `json:"version"`
	InstallDir     string       `json:"install_dir"`
	ModelPath      string       `json:"model_path"`
	StartupTimeout int64        `json:"startup_timeout_ns,omitempty"`
	Threads        int          `json:"threads,omitempty"`
	ContextSize    int          `json:"context_size,omitempty"`
	Mode           InstanceMode `json:"mode,omitempty"`
}
type ownerReady struct {
	Version int    `json:"version"`
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"`
}

func readOwnerObject(r io.Reader, allowed map[string]bool, dst any) error {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return ErrDarwinOwnerFrame
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > ownerFrameLimit {
		return ErrDarwinOwnerFrame
	}
	body := make([]byte, int(n))
	if _, err := io.ReadFull(r, body); err != nil || !utf8.Valid(body) {
		return ErrDarwinOwnerFrame
	}
	d := json.NewDecoder(bytes.NewReader(body))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return ErrDarwinOwnerFrame
	}
	seen := make(map[string]bool)
	for d.More() {
		token, err = d.Token()
		if err != nil {
			return ErrDarwinOwnerFrame
		}
		key, ok := token.(string)
		if !ok || !allowed[key] || seen[key] {
			return ErrDarwinOwnerValue
		}
		seen[key] = true
		var raw json.RawMessage
		if err = d.Decode(&raw); err != nil {
			return ErrDarwinOwnerFrame
		}
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return ErrDarwinOwnerValue
		}
	}
	if _, err = d.Token(); err != nil {
		return ErrDarwinOwnerFrame
	}
	if _, err = d.Token(); err != io.EOF {
		return ErrDarwinOwnerFrame
	}
	if err = json.Unmarshal(body, dst); err != nil {
		return ErrDarwinOwnerValue
	}
	return nil
}
func writeOwnerObject(w io.Writer, value any) error {
	body, err := json.Marshal(value)
	if err != nil || len(body) == 0 || len(body) > ownerFrameLimit {
		return ErrDarwinOwnerFrame
	}
	frame := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(frame, uint32(len(body)))
	copy(frame[4:], body)
	n, err := w.Write(frame)
	if err != nil || n != len(frame) {
		return ErrDarwinOwnerFrame
	}
	return nil
}
func validOwnerStart(s ownerStart) bool {
	return s.Version == 1 && s.InstallDir != "" && s.ModelPath != "" && utf8.ValidString(s.InstallDir) && utf8.ValidString(s.ModelPath) && s.StartupTimeout >= 0 && s.Threads >= 0 && s.ContextSize >= 0 && (s.Mode == InstanceModeGeneration || s.Mode == InstanceModeEmbedding || s.Mode == InstanceModeEmbeddingGemma)
}
func validOwnerReady(s ownerReady) bool {
	if s.Version != 1 || s.APIKey == "" || !utf8.ValidString(s.APIKey) || strings.Contains(s.BaseURL, "#") {
		return false
	}
	u, err := url.Parse(s.BaseURL)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return false
	}
	port := u.Port()
	if port == "" {
		return false
	}
	for _, c := range port {
		if c < '0' || c > '9' {
			return false
		}
	}
	p, err := strconv.Atoi(port)
	return err == nil && p > 0 && p <= 65535
}

// ReadDarwinOwnerStart reads exactly one private owner startup frame.
func ReadDarwinOwnerStart(r io.Reader) (SupervisorOptions, error) {
	var s ownerStart
	if err := readOwnerObject(r, map[string]bool{"version": true, "install_dir": true, "model_path": true, "startup_timeout_ns": true, "threads": true, "context_size": true, "mode": true}, &s); err != nil {
		return SupervisorOptions{}, err
	}
	if !validOwnerStart(s) {
		return SupervisorOptions{}, ErrDarwinOwnerValue
	}
	return SupervisorOptions{InstallDir: s.InstallDir, ModelPath: s.ModelPath, StartupTimeout: time.Duration(s.StartupTimeout), Threads: s.Threads, ContextSize: s.ContextSize, Mode: s.Mode}, nil
}

// WriteDarwinOwnerStart writes one private owner startup frame.
func WriteDarwinOwnerStart(w io.Writer, opts SupervisorOptions) error {
	s := ownerStart{Version: 1, InstallDir: opts.InstallDir, ModelPath: opts.ModelPath, StartupTimeout: int64(opts.StartupTimeout), Threads: opts.Threads, ContextSize: opts.ContextSize, Mode: opts.Mode}
	if !validOwnerStart(s) {
		return ErrDarwinOwnerValue
	}
	return writeOwnerObject(w, s)
}

// ReadDarwinOwnerReady reads exactly one private owner readiness frame.
func ReadDarwinOwnerReady(r io.Reader) (Endpoint, error) {
	var s ownerReady
	if err := readOwnerObject(r, map[string]bool{"version": true, "base_url": true, "api_key": true}, &s); err != nil {
		return Endpoint{}, err
	}
	if !validOwnerReady(s) {
		return Endpoint{}, ErrDarwinOwnerValue
	}
	return Endpoint{BaseURL: s.BaseURL, APIKey: s.APIKey}, nil
}

// WriteDarwinOwnerReady writes one private owner readiness frame.
func WriteDarwinOwnerReady(w io.Writer, endpoint Endpoint) error {
	s := ownerReady{Version: 1, BaseURL: endpoint.BaseURL, APIKey: endpoint.APIKey}
	if !validOwnerReady(s) {
		return ErrDarwinOwnerValue
	}
	return writeOwnerObject(w, s)
}
