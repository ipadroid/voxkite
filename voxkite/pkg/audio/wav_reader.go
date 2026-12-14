package audio

import (
	"encoding/binary"
	"io"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Sizes and limits used while parsing a RIFF/WAVE file.
const (
	// wavRiffHeaderSize is the size of the "RIFF" + size + "WAVE" header.
	wavRiffHeaderSize = 12
	// wavChunkHeaderSize is the size of a chunk header (id plus size).
	wavChunkHeaderSize = 8
	// wavReadBufferSize is the fixed size of the internal sample buffer. The
	// reader never materializes a whole file.
	wavReadBufferSize = 32 * 1024
	// wavUnknownSize marks a data chunk whose length is not known.
	wavUnknownSize = int64(0xFFFFFFFF)
	// wavFmtSize is the minimum size of a fmt chunk.
	wavFmtSize = 16
	// wavMaxEmptyReads bounds consecutive reads that return neither bytes nor an error.
	wavMaxEmptyReads = 100
)

// WAVInfo describes the parsed header of a WAV file.
type WAVInfo struct {
	// SampleRate is the sample rate in Hz.
	SampleRate int
	// Channels is the channel count.
	Channels int
	// BitsPerSample is the bit depth of one sample.
	BitsPerSample int
	// DataBytes is the number of bytes declared by the data chunk. It is -1
	// when the length is unknown.
	DataBytes int64
}

// WAVReader streams the samples of a RIFF/WAVE file.
//
// Only uncompressed PCM with 16 bits per sample is supported. The header is
// parsed incrementally when the reader is created; the content of the data
// chunk is read on demand through a fixed size buffer.
type WAVReader struct {
	r           io.Reader
	info        WAVInfo
	maxDuration time.Duration
	maxFrames   int64
	// dataRemaining is the number of bytes left in the data chunk, or -1
	// when its length is unknown.
	dataRemaining int64
	// buf holds raw PCM16 bytes that were not decoded yet.
	buf []byte
	// have is the number of valid bytes in buf, pos the read position.
	have int
	pos  int
	// framesRead counts the frames handed out so far.
	framesRead int64
	// scratch holds interleaved samples for ReadMono.
	scratch []float32
	// readErr is reported after any complete buffered frames are decoded.
	readErr error
}

// NewWAVReader parses the RIFF/WAVE header of r.
//
// Unknown chunks in front of the data chunk are skipped. Only PCM (format
// tag 1) with 16 bits per sample is accepted; any other format tag or bit
// depth or a frame larger than the read buffer returns ErrUnsupportedWAV,
// while a malformed header or a chunk that does not fit inside the RIFF
// payload returns ErrBadHeader.
//
// The content of the data chunk is not read. When maxDuration is positive and
// the length of the data chunk is known, a file whose duration exceeds
// maxDuration is rejected with ErrLimitExceeded before any sample is read.
// A maxDuration of zero or less disables the limit.
func NewWAVReader(r io.Reader, maxDuration time.Duration) (*WAVReader, error) {
	if r == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "audio: nil reader")
	}
	r = wavProgressReader{r}
	var header [wavRiffHeaderSize]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, ErrBadHeader
	}
	if string(header[0:4]) != "RIFF" || string(header[8:12]) != "WAVE" {
		return nil, ErrBadHeader
	}
	// The RIFF size counts the bytes after the size field itself.
	limit := int64(-1)
	riffSize := int64(binary.LittleEndian.Uint32(header[4:8]))
	if riffSize != 0 && riffSize != wavUnknownSize {
		limit = 8 + riffSize
	}

	w := &WAVReader{
		r:             r,
		maxDuration:   maxDuration,
		maxFrames:     -1,
		dataRemaining: -1,
		buf:           make([]byte, wavReadBufferSize),
	}
	consumed := int64(wavRiffHeaderSize)
	haveFmt := false
	for {
		var chunkHeader [wavChunkHeaderSize]byte
		if _, err := io.ReadFull(r, chunkHeader[:]); err != nil {
			return nil, ErrBadHeader
		}
		consumed += wavChunkHeaderSize
		id := string(chunkHeader[0:4])
		size := int64(binary.LittleEndian.Uint32(chunkHeader[4:8]))
		known := size != 0 && size != wavUnknownSize
		padded := size
		if size%2 == 1 {
			padded++
		}
		if known && limit >= 0 && consumed+padded > limit {
			return nil, ErrBadHeader
		}
		switch id {
		case "fmt ":
			if size < wavFmtSize {
				return nil, ErrBadHeader
			}
			var fmt [wavFmtSize]byte
			if _, err := io.ReadFull(r, fmt[:]); err != nil {
				return nil, ErrBadHeader
			}
			consumed += wavFmtSize
			formatTag := binary.LittleEndian.Uint16(fmt[0:2])
			channels := int(binary.LittleEndian.Uint16(fmt[2:4]))
			sampleRate := int(binary.LittleEndian.Uint32(fmt[4:8]))
			bitsPerSample := int(binary.LittleEndian.Uint16(fmt[14:16]))
			if formatTag != 1 {
				return nil, ErrUnsupportedWAV
			}
			if bitsPerSample != 16 {
				return nil, ErrUnsupportedWAV
			}
			if channels < 1 {
				return nil, ErrBadHeader
			}
			if channels > len(w.buf)/2 {
				return nil, ErrUnsupportedWAV
			}
			if sampleRate <= 0 {
				return nil, ErrBadHeader
			}
			if rest := size - wavFmtSize; rest > 0 {
				if err := skipBytes(r, rest); err != nil {
					return nil, ErrBadHeader
				}
				consumed += rest
			}
			w.info.SampleRate = sampleRate
			w.info.Channels = channels
			w.info.BitsPerSample = bitsPerSample
			haveFmt = true
		case "data":
			if !haveFmt {
				return nil, ErrBadHeader
			}
			if !known {
				w.dataRemaining = -1
				w.info.DataBytes = -1
			} else {
				w.dataRemaining = size
				w.info.DataBytes = size
			}
			if maxDuration > 0 {
				maxFrames := int64(maxDuration) * int64(w.info.SampleRate) / int64(time.Second)
				w.maxFrames = maxFrames
				if w.info.DataBytes >= 0 {
					frames := w.info.DataBytes / int64(2*w.info.Channels)
					if frames > maxFrames {
						return nil, ErrLimitExceeded
					}
				}
			}
			return w, nil
		default:
			if err := skipBytes(r, size); err != nil {
				return nil, ErrBadHeader
			}
			consumed += size
			if size%2 == 1 {
				if err := skipBytes(r, 1); err != nil {
					return nil, ErrBadHeader
				}
				consumed++
			}
		}
	}
}

// wavProgressReader bounds empty reads during both header parsing and PCM reads.
type wavProgressReader struct{ io.Reader }

func (r wavProgressReader) Read(p []byte) (int, error) {
	for i := 0; i < wavMaxEmptyReads; i++ {
		n, err := r.Reader.Read(p)
		if n > 0 || err != nil {
			return n, err
		}
	}
	return 0, io.ErrNoProgress
}

// skipBytes discards n bytes from r.
func skipBytes(r io.Reader, n int64) error {
	if n <= 0 {
		return nil
	}
	buf := make([]byte, 4096)
	for n > 0 {
		m := int64(len(buf))
		if n < m {
			m = n
		}
		if _, err := io.ReadFull(r, buf[:m]); err != nil {
			return err
		}
		n -= m
	}
	return nil
}

// Info returns the parsed header information.
func (w *WAVReader) Info() WAVInfo { return w.info }

// Read decodes interleaved float32 samples into p.
//
// Every frame contributes Channels samples, so p must have room for at least
// one whole frame. Read leaves any leftover space in p untouched and returns
// the number of samples written. io.EOF marks the end of a complete data chunk.
// Truncated data and incomplete frames return INVALID_ARGUMENT. When maxDuration
// is positive and the number of frames read exceeds the limit, Read returns
// ErrLimitExceeded.
func (w *WAVReader) Read(p []float32) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	channels := w.info.Channels
	if channels < 1 {
		return 0, ErrBadHeader
	}
	frameBytes := 2 * channels
	total := 0
	for total+channels <= len(p) {
		if w.have-w.pos < frameBytes {
			if err := w.fill(frameBytes); err != nil {
				if err == io.EOF {
					break
				}
				return total, err
			}
		}
		for c := 0; c < channels; c++ {
			s := int16(binary.LittleEndian.Uint16(w.buf[w.pos : w.pos+2]))
			w.pos += 2
			p[total+c] = float32(s) / pcm16Scale
		}
		total += channels
		w.framesRead++
		if w.maxFrames >= 0 && w.framesRead > w.maxFrames {
			return total, ErrLimitExceeded
		}
	}
	if total == 0 {
		return 0, io.EOF
	}
	return total, nil
}

// fill preserves raw PCM bytes until there is a whole frame or a terminal error.
func (w *WAVReader) fill(frameBytes int) error {
	if w.pos > 0 {
		w.have = copy(w.buf, w.buf[w.pos:w.have])
		w.pos = 0
	}
	for w.have < frameBytes {
		if w.readErr != nil && w.readErr != io.EOF {
			return speech.WrapError(speech.CodeInternal, w.readErr, "audio: read failed")
		}
		if w.dataRemaining == 0 || w.readErr == io.EOF {
			if w.have != 0 || w.dataRemaining > 0 {
				return speech.NewError(speech.CodeInvalidArgument, "audio: incomplete WAV data")
			}
			return io.EOF
		}
		space := len(w.buf) - w.have
		if w.dataRemaining > 0 && int64(space) > w.dataRemaining {
			space = int(w.dataRemaining)
		}
		n, err := w.r.Read(w.buf[w.have : w.have+space])
		w.have += n
		if w.dataRemaining > 0 {
			w.dataRemaining -= int64(n)
		}
		w.readErr = err
	}
	return nil
}

// ReadMono reads interleaved samples and mixes them into mono.
//
// It returns the number of mono samples written into p.
func (w *WAVReader) ReadMono(p []float32) (int, error) {
	channels := w.info.Channels
	if channels < 1 {
		return 0, ErrBadHeader
	}
	if len(p) == 0 {
		return 0, nil
	}
	need := len(p) * channels
	if cap(w.scratch) < need {
		w.scratch = make([]float32, need)
	}
	interleaved := w.scratch[:need]
	n, err := w.Read(interleaved)
	if n == 0 {
		if err == nil {
			err = io.EOF
		}
		return 0, err
	}
	frames := n / channels
	scale := float32(channels)
	for f := 0; f < frames; f++ {
		var sum float32
		base := f * channels
		for c := 0; c < channels; c++ {
			sum += interleaved[base+c]
		}
		p[f] = sum / scale
	}
	return frames, err
}
