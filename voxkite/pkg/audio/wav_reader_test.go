package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// wavChunk is a raw RIFF chunk used to build test files.
type wavChunk struct {
	id   string
	body []byte
}

// wavOpts describes a WAV file for the test builder.
type wavOpts struct {
	rate       int
	channels   int
	bits       int
	formatTag  uint16
	fmtExtra   []byte
	beforeData []wavChunk
	data       []byte
	// dataSize overrides the size written in the data chunk header.
	// A nil value means "use len(data)".
	dataSize *int64
	// riffSize overrides the size written in the RIFF header.
	// A nil value means "compute it".
	riffSize *int64
}

// int64Ptr returns a pointer to v.
func int64Ptr(v int64) *int64 { return &v }

func writeChunkHeader(buf *bytes.Buffer, id string, size uint32) {
	buf.WriteString(id)
	var tmp [4]byte
	binary.LittleEndian.PutUint32(tmp[:], size)
	buf.Write(tmp[:])
}

func writeChunk(buf *bytes.Buffer, id string, body []byte) {
	writeChunkHeader(buf, id, uint32(len(body)))
	buf.Write(body)
	if len(body)%2 == 1 {
		buf.WriteByte(0)
	}
}

// buildWAV assembles a RIFF/WAVE file from the given options.
func buildWAV(o wavOpts) []byte {
	if o.dataSize == nil {
		o.dataSize = int64Ptr(int64(len(o.data)))
	}
	if o.bits == 0 {
		o.bits = 16
	}
	if o.formatTag == 0 {
		o.formatTag = 1
	}
	var body bytes.Buffer
	body.WriteString("WAVE")

	fmtBody := make([]byte, 0, 16+len(o.fmtExtra))
	fmtBody = binary.LittleEndian.AppendUint16(fmtBody, o.formatTag)
	fmtBody = binary.LittleEndian.AppendUint16(fmtBody, uint16(o.channels))
	fmtBody = binary.LittleEndian.AppendUint32(fmtBody, uint32(o.rate))
	fmtBody = binary.LittleEndian.AppendUint32(fmtBody, uint32(o.rate*o.channels*o.bits/8))
	fmtBody = binary.LittleEndian.AppendUint16(fmtBody, uint16(o.channels*o.bits/8))
	fmtBody = binary.LittleEndian.AppendUint16(fmtBody, uint16(o.bits))
	fmtBody = append(fmtBody, o.fmtExtra...)
	writeChunk(&body, "fmt ", fmtBody)

	for _, c := range o.beforeData {
		writeChunk(&body, c.id, c.body)
	}

	writeChunkHeader(&body, "data", uint32(*o.dataSize))
	body.Write(o.data)

	out := make([]byte, 0, body.Len()+8)
	out = append(out, "RIFF"...)
	// The RIFF size counts every byte after the size field itself.
	riffSize := uint32(body.Len())
	if o.riffSize != nil {
		riffSize = uint32(*o.riffSize)
	}
	out = binary.LittleEndian.AppendUint32(out, riffSize)
	out = append(out, body.Bytes()...)
	return out
}

// pcmBytes renders samples as little-endian PCM16.
func pcmBytes(samples []float32) []byte {
	out := make([]byte, len(samples)*2)
	for i, s := range samples {
		v := int16(math.Round(float64(s) * 32768))
		if v > 32767 {
			v = 32767
		} else if v < -32768 {
			v = -32768
		}
		binary.LittleEndian.PutUint16(out[2*i:], uint16(v))
	}
	return out
}

func readAll(t *testing.T, w *WAVReader) []float32 {
	t.Helper()
	var out []float32
	buf := make([]float32, 257)
	for {
		n, err := w.Read(buf)
		out = append(out, buf[:n]...)
		if err != nil {
			if err == io.EOF {
				return out
			}
			t.Fatalf("Read: %v", err)
		}
	}
}

func TestWAVReaderValidRatesAndChannels(t *testing.T) {
	cases := []struct {
		rate     int
		channels int
	}{
		{8000, 1},
		{16000, 1},
		{44100, 1},
		{48000, 1},
		{16000, 2},
		{48000, 2},
	}
	for _, c := range cases {
		samples := make([]float32, 64*c.channels)
		for i := range samples {
			samples[i] = float32(i) / float32(len(samples))
		}
		data := buildWAV(wavOpts{rate: c.rate, channels: c.channels, data: pcmBytes(samples)})
		r, err := NewWAVReader(bytes.NewReader(data), 0)
		if err != nil {
			t.Fatalf("NewWAVReader(%d Hz, %d ch): %v", c.rate, c.channels, err)
		}
		info := r.Info()
		if info.SampleRate != c.rate || info.Channels != c.channels || info.BitsPerSample != 16 {
			t.Errorf("info = %+v, want rate=%d channels=%d bits=16", info, c.rate, c.channels)
		}
		if info.DataBytes != int64(len(data)-44) {
			t.Errorf("data bytes = %d, want %d", info.DataBytes, len(data)-44)
		}
		got := readAll(t, r)
		if len(got) != len(samples) {
			t.Fatalf("read %d samples, want %d", len(got), len(samples))
		}
		for i := range samples {
			want := float32(int16(math.Round(float64(samples[i])*32768))) / 32768
			if math.Abs(float64(got[i]-want)) > 1e-6 {
				t.Fatalf("sample %d = %v, want %v", i, got[i], want)
			}
		}
	}
}

func TestWAVReaderSkipsUnknownChunks(t *testing.T) {
	samples := []float32{0.25, -0.25}
	data := buildWAV(wavOpts{
		rate:     16000,
		channels: 1,
		beforeData: []wavChunk{
			{id: "LIST", body: []byte("INFOIARTsome metadata")},
			{id: "fact", body: []byte{0, 0, 0, 2}},
			{id: "junk", body: []byte{1, 2, 3}},
		},
		data: pcmBytes(samples),
	})
	r, err := NewWAVReader(bytes.NewReader(data), 0)
	if err != nil {
		t.Fatalf("NewWAVReader: %v", err)
	}
	got := readAll(t, r)
	if len(got) != 2 {
		t.Fatalf("read %d samples, want 2", len(got))
	}
}

func TestWAVReaderUnknownDataSize(t *testing.T) {
	for _, size := range []int64{0, 0xFFFFFFFF} {
		samples := []float32{0.5, 0.25, -0.5}
		data := buildWAV(wavOpts{rate: 16000, channels: 1, data: pcmBytes(samples), dataSize: int64Ptr(size)})
		r, err := NewWAVReader(bytes.NewReader(data), 0)
		if err != nil {
			t.Fatalf("NewWAVReader(dataSize=%d): %v", size, err)
		}
		if r.Info().DataBytes != -1 {
			t.Errorf("data size %d: DataBytes = %d, want -1", size, r.Info().DataBytes)
		}
		got := readAll(t, r)
		if len(got) != len(samples) {
			t.Fatalf("data size %d: read %d samples, want %d", size, len(got), len(samples))
		}
	}
}

func TestWAVReaderBadHeaders(t *testing.T) {
	valid := buildWAV(wavOpts{rate: 16000, channels: 1, data: pcmBytes([]float32{0, 0})})
	t.Run("bad riff id", func(t *testing.T) {
		bad := append([]byte(nil), valid...)
		bad[0] = 'X'
		_, err := NewWAVReader(bytes.NewReader(bad), 0)
		assertSentinel(t, err, ErrBadHeader)
	})
	t.Run("bad wave id", func(t *testing.T) {
		bad := append([]byte(nil), valid...)
		bad[8] = 'X'
		_, err := NewWAVReader(bytes.NewReader(bad), 0)
		assertSentinel(t, err, ErrBadHeader)
	})
	t.Run("truncated header", func(t *testing.T) {
		for _, n := range []int{0, 4, 8, 11} {
			_, err := NewWAVReader(bytes.NewReader(valid[:n]), 0)
			assertSentinel(t, err, ErrBadHeader)
		}
	})
	t.Run("truncated fmt chunk", func(t *testing.T) {
		_, err := NewWAVReader(bytes.NewReader(valid[:20]), 0)
		assertSentinel(t, err, ErrBadHeader)
	})
	t.Run("fmt chunk too small", func(t *testing.T) {
		data := buildWAV(wavOpts{rate: 16000, channels: 1, data: nil})
		// Shrink the fmt chunk size field to 8.
		binary.LittleEndian.PutUint32(data[16:20], 8)
		_, err := NewWAVReader(bytes.NewReader(data), 0)
		assertSentinel(t, err, ErrBadHeader)
	})
	t.Run("chunk out of bounds", func(t *testing.T) {
		// The RIFF size covers only a part of the file, so the data chunk
		// does not fit inside it.
		data := buildWAV(wavOpts{rate: 16000, channels: 1, data: pcmBytes([]float32{0, 0}), riffSize: int64Ptr(20)})
		_, err := NewWAVReader(bytes.NewReader(data), 0)
		assertSentinel(t, err, ErrBadHeader)
	})
	t.Run("illegal sample rate", func(t *testing.T) {
		data := buildWAV(wavOpts{rate: 0, channels: 1, data: pcmBytes([]float32{0})})
		_, err := NewWAVReader(bytes.NewReader(data), 0)
		assertSentinel(t, err, ErrBadHeader)
	})
	t.Run("illegal channel count", func(t *testing.T) {
		data := buildWAV(wavOpts{rate: 16000, channels: 0, data: pcmBytes([]float32{0})})
		_, err := NewWAVReader(bytes.NewReader(data), 0)
		assertSentinel(t, err, ErrBadHeader)
	})
}

func TestWAVReaderUnsupportedFormats(t *testing.T) {
	cases := []struct {
		name      string
		formatTag uint16
		bits      int
	}{
		{"float format", 3, 16},
		{"extensible", 0xFFFE, 16},
		{"8 bit", 1, 8},
		{"24 bit", 1, 24},
		{"32 bit", 1, 32},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			data := buildWAV(wavOpts{rate: 16000, channels: 1, bits: c.bits, formatTag: c.formatTag, data: []byte{0, 0}})
			_, err := NewWAVReader(bytes.NewReader(data), 0)
			assertSentinel(t, err, ErrUnsupportedWAV)
		})
	}
}

func TestWAVReaderMaxDurationRejectsKnownSize(t *testing.T) {
	// 16000 samples at 16 kHz is one second.
	data := buildWAV(wavOpts{rate: 16000, channels: 1, data: pcmBytes(make([]float32, 16000))})
	_, err := NewWAVReader(bytes.NewReader(data), 500*time.Millisecond)
	assertSentinel(t, err, ErrLimitExceeded)
	if speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Errorf("code = %q, want %q", speech.CodeOf(err), speech.CodeResourceExhausted)
	}
}

func TestWAVReaderMaxDurationRejectsUnknownSizeWhileReading(t *testing.T) {
	data := buildWAV(wavOpts{
		rate:     16000,
		channels: 1,
		data:     pcmBytes(make([]float32, 16000)),
		dataSize: int64Ptr(0xFFFFFFFF),
	})
	r, err := NewWAVReader(bytes.NewReader(data), 500*time.Millisecond)
	if err != nil {
		t.Fatalf("NewWAVReader: %v", err)
	}
	buf := make([]float32, 4096)
	var got error
	for {
		_, err := r.Read(buf)
		if err != nil {
			got = err
			break
		}
	}
	assertSentinel(t, got, ErrLimitExceeded)
}

func TestWAVReaderMaxDurationAcceptsShortInput(t *testing.T) {
	data := buildWAV(wavOpts{rate: 16000, channels: 1, data: pcmBytes(make([]float32, 1000))})
	r, err := NewWAVReader(bytes.NewReader(data), time.Second)
	if err != nil {
		t.Fatalf("NewWAVReader: %v", err)
	}
	if got := readAll(t, r); len(got) != 1000 {
		t.Fatalf("read %d samples, want 1000", len(got))
	}
}

func TestWAVReaderChunkedReadsMatchSingleRead(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	cases := []struct {
		channels int
		chunks   []int
	}{
		{1, []int{1, 3, 17, 512, 4096}},
		{2, []int{2, 6, 34, 512, 4096}},
	}
	for _, c := range cases {
		samples := make([]float32, 5000*c.channels)
		for i := range samples {
			samples[i] = rng.Float32()*2 - 1
		}
		data := buildWAV(wavOpts{rate: 44100, channels: c.channels, data: pcmBytes(samples)})

		whole, err := NewWAVReader(bytes.NewReader(data), 0)
		if err != nil {
			t.Fatalf("NewWAVReader: %v", err)
		}
		want := readAll(t, whole)
		if len(want) != len(samples) {
			t.Fatalf("read %d samples, want %d", len(want), len(samples))
		}

		for _, chunk := range c.chunks {
			r, err := NewWAVReader(bytes.NewReader(data), 0)
			if err != nil {
				t.Fatalf("NewWAVReader: %v", err)
			}
			var got []float32
			buf := make([]float32, chunk)
			for {
				n, err := r.Read(buf)
				got = append(got, buf[:n]...)
				if err != nil {
					if err == io.EOF {
						break
					}
					t.Fatalf("Read: %v", err)
				}
			}
			if len(got) != len(want) {
				t.Fatalf("chunk %d: read %d samples, want %d", chunk, len(got), len(want))
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("chunk %d: sample %d = %v, want %v", chunk, i, got[i], want[i])
				}
			}
		}
	}
}

func TestWAVReaderReadMono(t *testing.T) {
	// Two channels: both channels carry 0.5 -> mono 0.5.
	data := buildWAV(wavOpts{rate: 16000, channels: 2, data: pcmBytes([]float32{0.5, 0.5, -0.5, -0.5})})
	r, err := NewWAVReader(bytes.NewReader(data), 0)
	if err != nil {
		t.Fatalf("NewWAVReader: %v", err)
	}
	out := make([]float32, 8)
	n, err := r.ReadMono(out)
	if err != nil {
		t.Fatalf("ReadMono: %v", err)
	}
	if n != 2 {
		t.Fatalf("ReadMono n = %d, want 2", n)
	}
	if math.Abs(float64(out[0]-0.5)) > 1e-4 || math.Abs(float64(out[1]-(-0.5))) > 1e-4 {
		t.Errorf("mono = %v, want [0.5 -0.5]", out[:n])
	}
}

// TestWAVReaderBoundedAllocations reads a 1 MiB file and checks that the
// reader does not allocate proportionally to the file size.
func TestWAVReaderBoundedAllocations(t *testing.T) {
	samples := make([]float32, 600*1024)
	for i := range samples {
		samples[i] = float32(i%1000) / 1000
	}
	data := buildWAV(wavOpts{rate: 16000, channels: 1, data: pcmBytes(samples)})
	if len(data) < 1<<20 {
		t.Fatalf("test file is %d bytes, want at least 1 MiB", len(data))
	}
	buf := make([]float32, 4096)
	allocs := testing.AllocsPerRun(1, func() {
		r, err := NewWAVReader(bytes.NewReader(data), 0)
		if err != nil {
			t.Fatalf("NewWAVReader: %v", err)
		}
		for {
			_, err := r.Read(buf)
			if err != nil {
				return
			}
		}
	})
	if allocs > 10 {
		t.Errorf("allocations per run = %v, want <= 10", allocs)
	}
}

type wavReadFunc func([]byte) (int, error)

func (f wavReadFunc) Read(p []byte) (int, error) { return f(p) }

func newTestWAVReader(t *testing.T, raw io.Reader) *WAVReader {
	t.Helper()
	r, err := NewWAVReader(raw, 0)
	if err != nil {
		t.Fatalf("NewWAVReader: %v", err)
	}
	return r
}

func TestWAVReaderOneByteAtATime(t *testing.T) {
	for _, tc := range []struct {
		name     string
		channels int
		size     int64
		withEOF  bool
		want     []float32
	}{
		{"mono known", 1, 6, false, []float32{0.5, -0.25, 0.125}},
		{"stereo known with final EOF", 2, 12, true, []float32{0.5, -0.25, 0.125, -0.5, 0.25, 0.75}},
		{"stereo unknown with final EOF", 2, wavUnknownSize, true, []float32{0.5, -0.25, 0.125, -0.5, 0.25, 0.75}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := bytes.NewReader(buildWAV(wavOpts{
				rate: 16000, channels: tc.channels, data: pcmBytes(tc.want), dataSize: &tc.size,
			}))
			source := wavReadFunc(func(p []byte) (int, error) {
				n, err := raw.Read(p[:min(1, len(p))])
				if tc.withEOF && raw.Len() == 0 {
					return n, io.EOF
				}
				return n, err
			})
			r := newTestWAVReader(t, source)
			frame := make([]float32, tc.channels)
			for start := 0; start < len(tc.want); start += tc.channels {
				n, err := r.Read(frame)
				if n != len(frame) || err != nil || !slices.Equal(frame, tc.want[start:start+tc.channels]) {
					t.Fatalf("sample %d: Read = (%d, %v), samples = %v", start, n, err, frame)
				}
			}
			if n, err := r.Read(frame); n != 0 || err != io.EOF {
				t.Fatalf("final Read = (%d, %v), want (0, EOF)", n, err)
			}
		})
	}
}

func TestWAVReaderIncompleteData(t *testing.T) {
	for _, tc := range []struct {
		name    string
		size    int64
		missing int
	}{
		{"known missing whole frame", 8, 4},
		{"known missing half frame", 8, 2},
		{"unknown partial frame", wavUnknownSize, 1},
		{"declared partial frame", 6, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := buildWAV(wavOpts{
				rate: 16000, channels: 2, data: pcmBytes([]float32{0.75, -0.25, 0.125, 0.5}), dataSize: &tc.size,
			})
			r := newTestWAVReader(t, bytes.NewReader(raw[:len(raw)-tc.missing]))
			out := []float32{0, -1}
			n, err := r.ReadMono(out)
			if n != 1 || speech.CodeOf(err) != speech.CodeInvalidArgument || !slices.Equal(out, []float32{0.25, -1}) {
				t.Fatalf("ReadMono = (%d, %v), samples = %v, want one intact frame and INVALID_ARGUMENT", n, err, out)
			}
			if n, err := r.ReadMono(out); n != 0 || speech.CodeOf(err) != speech.CodeInvalidArgument {
				t.Fatalf("repeated ReadMono = (%d, %v), want (0, INVALID_ARGUMENT)", n, err)
			}
		})
	}
}

func TestWAVReaderNoProgress(t *testing.T) {
	header := buildWAV(wavOpts{rate: 16000, channels: 1})
	t.Run("payload", func(t *testing.T) {
		emptyReads := 0
		raw := io.MultiReader(bytes.NewReader(header), wavReadFunc(func([]byte) (int, error) {
			emptyReads++
			if emptyReads > 100 {
				t.Fatal("Read exceeded the empty-read bound")
			}
			return 0, nil
		}))
		r := newTestWAVReader(t, raw)
		if n, err := r.Read(make([]float32, 1)); n != 0 || !errors.Is(err, io.ErrNoProgress) || speech.CodeOf(err) != speech.CodeInternal {
			t.Fatalf("Read = (%d, %v), want (0, INTERNAL wrapping io.ErrNoProgress)", n, err)
		}
	})
	t.Run("header", func(t *testing.T) {
		emptyReads := 0
		_, err := NewWAVReader(wavReadFunc(func([]byte) (int, error) {
			emptyReads++
			if emptyReads > 100 {
				t.Fatal("NewWAVReader exceeded the empty-read bound")
			}
			return 0, nil
		}), 0)
		assertSentinel(t, err, ErrBadHeader)
	})
	t.Run("temporary empty read", func(t *testing.T) {
		raw := io.MultiReader(bytes.NewReader(header), wavReadFunc(func([]byte) (int, error) {
			return 0, nil
		}))
		source := wavReadFunc(func(p []byte) (int, error) {
			n, err := raw.Read(p)
			if n == 0 && err == nil {
				raw = bytes.NewReader(pcmBytes([]float32{0.5}))
			}
			return n, err
		})
		r := newTestWAVReader(t, source)
		out := make([]float32, 2)
		if n, err := r.Read(out); n != 1 || err != nil || out[0] != 0.5 {
			t.Fatalf("Read = (%d, %v), samples = %v, want 0.5", n, err, out)
		}
		if n, err := r.Read(out); n != 0 || err != io.EOF {
			t.Fatalf("final Read = (%d, %v), want (0, EOF)", n, err)
		}
	})
}

func TestWAVReaderEmptyData(t *testing.T) {
	for _, size := range []int64{0, wavUnknownSize} {
		raw := buildWAV(wavOpts{rate: 16000, channels: 1, dataSize: &size})
		r := newTestWAVReader(t, bytes.NewReader(raw))
		if n, err := r.ReadMono(make([]float32, 1)); n != 0 || err != io.EOF {
			t.Errorf("size %d: ReadMono = (%d, %v), want (0, EOF)", size, n, err)
		}
	}
}

func TestWAVReaderDataReadError(t *testing.T) {
	cause := errors.New("test transport error")
	for _, samples := range [][]float32{nil, {0.5}} {
		header := buildWAV(wavOpts{rate: 16000, channels: 1})
		raw := io.MultiReader(bytes.NewReader(header), wavReadFunc(func(p []byte) (int, error) {
			return copy(p, pcmBytes(samples)), cause
		}))
		r := newTestWAVReader(t, raw)
		out := make([]float32, 2)
		n, err := r.Read(out)
		if n != len(samples) || !slices.Equal(out[:n], samples) || !errors.Is(err, cause) || speech.CodeOf(err) != speech.CodeInternal {
			t.Errorf("samples %v: Read = (%d, %v), samples = %v, want original samples and wrapped cause", samples, n, err, out[:n])
		}
	}
}

func TestWAVReaderFrameBufferBound(t *testing.T) {
	channels := wavReadBufferSize / 2
	samples := make([]float32, channels)
	samples[0], samples[len(samples)-1] = 0.5, -0.25
	raw := bytes.NewReader(buildWAV(wavOpts{rate: 16000, channels: channels, data: pcmBytes(samples)}))
	r := newTestWAVReader(t, wavReadFunc(func(p []byte) (int, error) {
		if len(p) > wavReadBufferSize {
			t.Fatalf("source asked for %d bytes, buffer bound is %d", len(p), wavReadBufferSize)
		}
		return raw.Read(p[:min(len(p), wavReadBufferSize-1)])
	}))
	out := make([]float32, channels)
	if n, err := r.Read(out); n != channels || err != nil || !slices.Equal(out, samples) {
		t.Errorf("buffer-sized frame: Read = (%d, %v), sample match = %t", n, err, slices.Equal(out, samples))
	}
	if n, err := r.Read(out); n != 0 || err != io.EOF {
		t.Errorf("final Read = (%d, %v), want (0, EOF)", n, err)
	}

	tooWide := buildWAV(wavOpts{rate: 16000, channels: channels + 1})
	_, err := NewWAVReader(bytes.NewReader(tooWide), 0)
	assertSentinel(t, err, ErrUnsupportedWAV)
}
