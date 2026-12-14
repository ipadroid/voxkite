package llmruntime

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func ownerFrame(s string) []byte {
	b := make([]byte, 4+len(s))
	binary.BigEndian.PutUint32(b, uint32(len(s)))
	copy(b[4:], s)
	return b
}

type ownerByteReader struct{ r io.Reader }

func (r ownerByteReader) Read(p []byte) (int, error) {
	if len(p) > 1 {
		p = p[:1]
	}
	return r.r.Read(p)
}

type ownerShortWriter struct{}

func (ownerShortWriter) Write(p []byte) (int, error) { return len(p) / 2, nil }

type ownerNoEOF struct{ r *bytes.Reader }

func (r ownerNoEOF) Read(p []byte) (int, error) {
	if r.r.Len() == 0 {
		return 0, errors.New("unexpected extra read")
	}
	return r.r.Read(p)
}

func TestDarwinOwnerWireRoundTrip(t *testing.T) {
	start := SupervisorOptions{InstallDir: "/private/install", ModelPath: "/private/model", StartupTimeout: time.Second, Threads: 2, ContextSize: 4096, Mode: InstanceModeEmbedding}
	var b bytes.Buffer
	if err := WriteDarwinOwnerStart(&b, start); err != nil {
		t.Fatal(err)
	}
	got, err := ReadDarwinOwnerStart(ownerByteReader{&b})
	if err != nil || got.InstallDir != start.InstallDir || got.ModelPath != start.ModelPath || got.StartupTimeout != start.StartupTimeout || got.Threads != 2 || got.ContextSize != 4096 || got.Mode != start.Mode {
		t.Fatalf("start round trip failed: %v", err)
	}
	endpoint := Endpoint{BaseURL: "http://[::1]:8080", APIKey: "private-key"}
	if err = WriteDarwinOwnerReady(&b, endpoint); err != nil {
		t.Fatal(err)
	}
	ready, err := ReadDarwinOwnerReady(ownerNoEOF{bytes.NewReader(b.Bytes())})
	if err != nil || ready != endpoint {
		t.Fatalf("ready round trip failed: %v", err)
	}
}
func TestDarwinOwnerWireRejectsBadFrames(t *testing.T) {
	cases := [][]byte{nil, {0, 0, 0}, {0, 0, 0, 0}, {0, 0, 64, 1}, {0, 0, 0, 2, '{'}, ownerFrame(`{"version":1,"install_dir":"secret-path","model_path":"x","version":1}`), ownerFrame(`{"version":1,"install_dir":"secret-path","model_path":"x","unknown":"secret-token"}`), ownerFrame(`{"version":1,"install_dir":null,"model_path":"x"}`), ownerFrame(`{"version":2,"install_dir":"x","model_path":"x"}`), ownerFrame(`{"version":1,"install_dir":"x","model_path":"x","threads":-1}`), ownerFrame(`{"version":1,"install_dir":"x","model_path":"x","mode":3}`), ownerFrame(`{"version":1,"install_dir":"x","model_path":"x"} {}`), ownerFrame(string([]byte{0xff}))}
	for i, frame := range cases {
		_, err := ReadDarwinOwnerStart(bytes.NewReader(frame))
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("case %d: expected sanitized error", i)
		}
	}
}
func TestDarwinOwnerWireReadyValidation(t *testing.T) {
	for _, url := range []string{"https://127.0.0.1:80", "http://localhost:80", "http://127.0.0.1", "http://127.0.0.1:0", "http://127.0.0.1:65536", "http://127.0.0.1:80/", "http://u:p@127.0.0.1:80", "http://127.0.0.1:80?x=y", "http://127.0.0.1:80#x"} {
		var b bytes.Buffer
		if err := WriteDarwinOwnerReady(&b, Endpoint{BaseURL: url, APIKey: "secret-token"}); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("invalid endpoint accepted or leaked")
		}
	}
	for _, s := range []string{`{"version":1,"base_url":"http://127.0.0.1:80","api_key":""}`, `{"version":1,"base_url":"http://127.0.0.1:80","api_key":"x","api_key":"y"}`} {
		if _, err := ReadDarwinOwnerReady(bytes.NewReader(ownerFrame(s))); err == nil {
			t.Fatal("invalid ready accepted")
		}
	}
}
func TestDarwinOwnerWireBoundsAndShortWrite(t *testing.T) {
	valid := `{"version":1,"install_dir":"` + strings.Repeat("x", 16384-len(`{"version":1,"install_dir":"","model_path":"x"}`)) + `","model_path":"x"}`
	if _, err := ReadDarwinOwnerStart(bytes.NewReader(ownerFrame(valid))); err != nil {
		t.Fatalf("maximum frame rejected: %v", err)
	}
	if _, err := ReadDarwinOwnerStart(bytes.NewReader(ownerFrame(valid + " "))); err == nil {
		t.Fatal("oversized frame accepted")
	}
	if err := WriteDarwinOwnerStart(ownerShortWriter{}, SupervisorOptions{InstallDir: "x", ModelPath: "x"}); err == nil {
		t.Fatal("short write accepted")
	}
}

type ownerErrorIO struct{}

func (ownerErrorIO) Read([]byte) (int, error)  { return 0, errors.New("secret-path secret-token") }
func (ownerErrorIO) Write([]byte) (int, error) { return 0, errors.New("secret-path secret-token") }
func TestDarwinOwnerWireSanitizesIOAndReadsOneStart(t *testing.T) {
	if _, err := ReadDarwinOwnerStart(ownerErrorIO{}); err != ErrDarwinOwnerFrame {
		t.Fatal("read error not sanitized")
	}
	if err := WriteDarwinOwnerReady(ownerErrorIO{}, Endpoint{BaseURL: "http://127.0.0.1:80", APIKey: "x"}); err != ErrDarwinOwnerFrame {
		t.Fatal("write error not sanitized")
	}
	frame := ownerFrame(`{"version":1,"install_dir":"x","model_path":"y"}`)
	if _, err := ReadDarwinOwnerStart(ownerNoEOF{bytes.NewReader(frame)}); err != nil {
		t.Fatalf("start read past frame: %v", err)
	}
	if _, err := ReadDarwinOwnerReady(bytes.NewReader(ownerFrame(`{"version":1,"base_url":"http://127.0.0.1:80/secret-path","api_key":"secret-token"}`))); err != ErrDarwinOwnerValue {
		t.Fatal("invalid URL not sanitized")
	}
}
