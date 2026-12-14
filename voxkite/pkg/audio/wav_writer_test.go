package audio

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// writeOnly hides the io.Seeker implementation of a bytes.Buffer.
type writeOnly struct{ buf *bytes.Buffer }

func (w writeOnly) Write(p []byte) (int, error) { return w.buf.Write(p) }

func TestWAVWriterSeekableHeader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.wav")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	w, err := NewWAVWriter(f, 16000, 1)
	if err != nil {
		t.Fatalf("NewWAVWriter: %v", err)
	}
	pcm := []byte{1, 0, 2, 0, 3, 0}
	if err := w.WritePCM16(pcm); err != nil {
		t.Fatalf("WritePCM16: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close file: %v", err)
	}
	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if len(out) != 44+len(pcm) {
		t.Fatalf("file size = %d, want %d", len(out), 44+len(pcm))
	}
	if string(out[0:4]) != "RIFF" || string(out[8:12]) != "WAVE" {
		t.Errorf("bad RIFF/WAVE identifiers: %q %q", out[0:4], out[8:12])
	}
	if string(out[12:16]) != "fmt " || string(out[36:40]) != "data" {
		t.Errorf("bad chunk identifiers: %q %q", out[12:16], out[36:40])
	}
	if got := binary.LittleEndian.Uint16(out[20:22]); got != 1 {
		t.Errorf("format tag = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint16(out[22:24]); got != 1 {
		t.Errorf("channels = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint32(out[24:28]); got != 16000 {
		t.Errorf("sample rate = %d, want 16000", got)
	}
	if got := binary.LittleEndian.Uint32(out[28:32]); got != 32000 {
		t.Errorf("byte rate = %d, want 32000", got)
	}
	if got := binary.LittleEndian.Uint16(out[32:34]); got != 2 {
		t.Errorf("block align = %d, want 2", got)
	}
	if got := binary.LittleEndian.Uint16(out[34:36]); got != 16 {
		t.Errorf("bits per sample = %d, want 16", got)
	}
	if got := binary.LittleEndian.Uint32(out[4:8]); got != uint32(36+len(pcm)) {
		t.Errorf("riff size = %d, want %d", got, 36+len(pcm))
	}
	if got := binary.LittleEndian.Uint32(out[40:44]); got != uint32(len(pcm)) {
		t.Errorf("data size = %d, want %d", got, len(pcm))
	}
}

func TestWAVWriterStreamingHeader(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWAVWriter(writeOnly{buf: &buf}, 16000, 1)
	if err != nil {
		t.Fatalf("NewWAVWriter: %v", err)
	}
	if err := w.WritePCM16([]byte{1, 0}); err != nil {
		t.Fatalf("WritePCM16: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	out := buf.Bytes()
	if got := binary.LittleEndian.Uint32(out[4:8]); got != 0xFFFFFFFF {
		t.Errorf("riff size = %#x, want 0xFFFFFFFF", got)
	}
	if got := binary.LittleEndian.Uint32(out[40:44]); got != 0xFFFFFFFF {
		t.Errorf("data size = %#x, want 0xFFFFFFFF", got)
	}
}

func TestWAVWriterRoundTrip(t *testing.T) {
	cases := []struct {
		rate     int
		channels int
	}{
		{16000, 1},
		{44100, 1},
		{48000, 2},
	}
	for _, c := range cases {
		samples := make([]float32, 128*c.channels)
		for i := range samples {
			samples[i] = float32(i%97) / 97
		}
		pcm, err := Float32ToPCM16(samples, nil)
		if err != nil {
			t.Fatalf("Float32ToPCM16: %v", err)
		}
		var buf bytes.Buffer
		w, err := NewWAVWriter(&buf, c.rate, c.channels)
		if err != nil {
			t.Fatalf("NewWAVWriter: %v", err)
		}
		if err := w.WritePCM16(pcm); err != nil {
			t.Fatalf("WritePCM16: %v", err)
		}
		if err := w.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		r, err := NewWAVReader(bytes.NewReader(buf.Bytes()), 0)
		if err != nil {
			t.Fatalf("NewWAVReader: %v", err)
		}
		info := r.Info()
		if info.SampleRate != c.rate || info.Channels != c.channels {
			t.Errorf("info = %+v, want rate=%d channels=%d", info, c.rate, c.channels)
		}
		got := readAll(t, r)
		if len(got) != len(samples) {
			t.Fatalf("read %d samples, want %d", len(got), len(samples))
		}
		for i := range samples {
			// PCM16 quantization allows half a least significant bit.
			if math.Abs(float64(got[i]-samples[i])) > 1.0/32768 {
				t.Fatalf("sample %d = %v, want %v", i, got[i], samples[i])
			}
		}
	}
}

func TestWAVWriterCloseIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.wav")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	w, err := NewWAVWriter(f, 16000, 1)
	if err != nil {
		t.Fatalf("NewWAVWriter: %v", err)
	}
	if err := w.WritePCM16([]byte{1, 0}); err != nil {
		t.Fatalf("WritePCM16: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := w.Close(); err != nil {
			t.Fatalf("Close %d: %v", i, err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close file: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if got := binary.LittleEndian.Uint32(data[4:8]); got != uint32(36+2) {
		t.Errorf("riff size = %d, want %d", got, 36+2)
	}
}

func TestWAVWriterRejectsOddLength(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWAVWriter(&buf, 16000, 1)
	if err != nil {
		t.Fatalf("NewWAVWriter: %v", err)
	}
	if err := w.WritePCM16([]byte{1, 0, 2}); err == nil {
		t.Fatal("expected an error for an odd byte length")
	} else {
		assertSentinel(t, err, ErrOddLength)
	}
}

func TestWAVWriterRejectsUnalignedStereo(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWAVWriter(&buf, 16000, 2)
	if err != nil {
		t.Fatalf("NewWAVWriter: %v", err)
	}
	// Two channels need four bytes per frame.
	if err := w.WritePCM16([]byte{1, 0, 2, 0, 3}); err == nil {
		t.Fatal("expected an error for an unaligned frame")
	} else {
		assertSentinel(t, err, ErrOddLength)
	}
}

func TestWAVWriterWriteFloat32RequiresMono(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWAVWriter(&buf, 16000, 2)
	if err != nil {
		t.Fatalf("NewWAVWriter: %v", err)
	}
	err = w.WriteFloat32([]float32{0.5, 0.25})
	if err == nil {
		t.Fatal("expected an error for a stereo writer")
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Errorf("code = %q, want %q", speech.CodeOf(err), speech.CodeInvalidArgument)
	}
}

func TestWAVWriterWriteFloat32(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWAVWriter(&buf, 16000, 1)
	if err != nil {
		t.Fatalf("NewWAVWriter: %v", err)
	}
	if err := w.WriteFloat32([]float32{0.5, -0.5}); err != nil {
		t.Fatalf("WriteFloat32: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	r, err := NewWAVReader(bytes.NewReader(buf.Bytes()), 0)
	if err != nil {
		t.Fatalf("NewWAVReader: %v", err)
	}
	got := readAll(t, r)
	if len(got) != 2 || got[0] != 0.5 || got[1] != -0.5 {
		t.Errorf("samples = %v, want [0.5 -0.5]", got)
	}
}

func TestWAVWriterRejectsInvalidParameters(t *testing.T) {
	var buf bytes.Buffer
	if _, err := NewWAVWriter(&buf, 0, 1); err == nil {
		t.Error("expected an error for a zero sample rate")
	} else if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Errorf("code = %q, want %q", speech.CodeOf(err), speech.CodeInvalidArgument)
	}
	if _, err := NewWAVWriter(&buf, 16000, 0); err == nil {
		t.Error("expected an error for a zero channel count")
	} else if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Errorf("code = %q, want %q", speech.CodeOf(err), speech.CodeInvalidArgument)
	}
}
