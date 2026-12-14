package llmruntime

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

type receiptResult struct {
	data []byte
	err  error
}
type receiptReader struct {
	results   []receiptResult
	bytesRead int
}

func (r *receiptReader) Read(p []byte) (int, error) {
	if len(r.results) == 0 {
		return 0, io.EOF
	}
	result := r.results[0]
	r.results = r.results[1:]
	n := copy(p, result.data)
	r.bytesRead += n
	return n, result.err
}

type receiptWriter struct {
	n    int
	err  error
	data []byte
}

func (w *receiptWriter) Write(p []byte) (int, error) {
	w.data = append(w.data, p...)
	return w.n, w.err
}

func TestDarwinOwnerCleanupReceiptRead(t *testing.T) {
	secret := errors.New("secret path and token")
	cases := []struct {
		name    string
		results []receiptResult
		success bool
	}{
		{"valid split EOF", []receiptResult{{[]byte{1}, nil}, {nil, io.EOF}}, true},
		{"valid with EOF", []receiptResult{{[]byte{1}, io.EOF}}, true},
		{"empty", []receiptResult{{nil, io.EOF}}, false},
		{"wrong", []receiptResult{{[]byte{2}, io.EOF}}, false},
		{"extra same read", []receiptResult{{[]byte{1, 2, 3}, nil}}, false},
		{"extra separate", []receiptResult{{[]byte{1}, nil}, {[]byte{2}, io.EOF}}, false},
		{"read error", []receiptResult{{nil, secret}}, false},
		{"data with error", []receiptResult{{[]byte{1}, secret}}, false},
		{"error after byte", []receiptResult{{[]byte{1}, nil}, {nil, secret}}, false},
		{"unexpected EOF", []receiptResult{{[]byte{1}, io.ErrUnexpectedEOF}}, false},
	}
	var fixed string
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &receiptReader{results: tc.results}
			err := ReadDarwinOwnerCleanupReceipt(r)
			if tc.success {
				if err != nil {
					t.Fatalf("valid receipt: %v", err)
				}
				return
			}
			if err == nil || strings.Contains(err.Error(), "secret") {
				t.Fatalf("expected sanitized error: %v", err)
			}
			if fixed == "" {
				fixed = err.Error()
			} else if err.Error() != fixed {
				t.Fatalf("non-fixed error: %v", err)
			}
			if r.bytesRead > 2 {
				t.Fatalf("read %d bytes", r.bytesRead)
			}
		})
	}
}
func TestDarwinOwnerCleanupReceiptWrite(t *testing.T) {
	var b bytes.Buffer
	if err := WriteDarwinOwnerCleanupReceipt(&b); err != nil || !bytes.Equal(b.Bytes(), []byte{1}) {
		t.Fatalf("write: %x %v", b.Bytes(), err)
	}
	secret := errors.New("secret path and token")
	for _, w := range []*receiptWriter{{n: 0}, {n: 0, err: secret}, {n: 1, err: secret}} {
		err := WriteDarwinOwnerCleanupReceipt(w)
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("expected sanitized error: %v", err)
		}
		if len(w.data) != 1 || w.data[0] != 1 {
			t.Fatalf("unexpected output: %x", w.data)
		}
	}
}
