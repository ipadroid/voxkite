package audio

import (
	"encoding/binary"
	"io"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// wavHeaderSize is the size of a standard RIFF/WAVE PCM16 header.
const wavHeaderSize = 44

// WAVWriter writes a RIFF/WAVE file with 16-bit PCM samples.
//
// When the underlying writer also implements io.Seeker, Close backfills the
// RIFF and data sizes. Otherwise both size fields hold 0xFFFFFFFF, which
// marks a stream of unknown length.
type WAVWriter struct {
	w          io.Writer
	seeker     io.WriteSeeker
	sampleRate int
	channels   int
	dataBytes  int64
	closed     bool
}

// NewWAVWriter creates a writer and emits the 44 byte RIFF/WAVE header.
//
// The sample rate must be between 8000 and 96000 Hz and the channel count
// must be one or two, otherwise a *speech.Error with CodeInvalidArgument is
// returned.
func NewWAVWriter(w io.Writer, sampleRate, channels int) (*WAVWriter, error) {
	if w == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "audio: nil writer")
	}
	if sampleRate < 8000 || sampleRate > 96000 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "audio: unsupported sample rate %d", sampleRate)
	}
	if channels < 1 || channels > 2 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "audio: unsupported channel count %d", channels)
	}
	ww := &WAVWriter{w: w, sampleRate: sampleRate, channels: channels}
	if seeker, ok := w.(io.WriteSeeker); ok {
		ww.seeker = seeker
	}
	riffSize := uint32(0xFFFFFFFF)
	dataSize := uint32(0xFFFFFFFF)
	if ww.seeker != nil {
		riffSize = 0
		dataSize = 0
	}
	if _, err := w.Write(ww.header(riffSize, dataSize)); err != nil {
		return nil, speech.WrapError(speech.CodeInternal, err, "audio: write header failed")
	}
	return ww, nil
}

// header builds the 44 byte RIFF/WAVE header.
func (w *WAVWriter) header(riffSize, dataSize uint32) []byte {
	buf := make([]byte, 0, wavHeaderSize)
	buf = append(buf, "RIFF"...)
	buf = binary.LittleEndian.AppendUint32(buf, riffSize)
	buf = append(buf, "WAVE"...)
	buf = append(buf, "fmt "...)
	buf = binary.LittleEndian.AppendUint32(buf, 16)
	buf = binary.LittleEndian.AppendUint16(buf, 1) // PCM
	buf = binary.LittleEndian.AppendUint16(buf, uint16(w.channels))
	buf = binary.LittleEndian.AppendUint32(buf, uint32(w.sampleRate))
	buf = binary.LittleEndian.AppendUint32(buf, uint32(w.sampleRate*w.channels*2))
	buf = binary.LittleEndian.AppendUint16(buf, uint16(w.channels*2))
	buf = binary.LittleEndian.AppendUint16(buf, 16)
	buf = append(buf, "data"...)
	buf = binary.LittleEndian.AppendUint32(buf, dataSize)
	return buf
}

// WritePCM16 appends little-endian PCM16 samples.
//
// The length must be a multiple of the frame size (two bytes per channel);
// otherwise ErrOddLength is returned and nothing is written.
func (w *WAVWriter) WritePCM16(pcm []byte) error {
	if w.closed {
		return speech.NewError(speech.CodeInvalidArgument, "audio: writer is closed")
	}
	if len(pcm)%(2*w.channels) != 0 {
		return ErrOddLength
	}
	if len(pcm) == 0 {
		return nil
	}
	n, err := w.w.Write(pcm)
	w.dataBytes += int64(n)
	if err != nil {
		return speech.WrapError(speech.CodeInternal, err, "audio: write failed")
	}
	if n != len(pcm) {
		return speech.WrapError(speech.CodeInternal, io.ErrShortWrite, "audio: write failed")
	}
	return nil
}

// WriteFloat32 appends float32 samples converted to PCM16.
//
// Only a mono writer accepts float32 samples; for any other channel count a
// *speech.Error with CodeInvalidArgument is returned.
func (w *WAVWriter) WriteFloat32(samples []float32) error {
	if w.closed {
		return speech.NewError(speech.CodeInvalidArgument, "audio: writer is closed")
	}
	if w.channels != 1 {
		return speech.NewError(speech.CodeInvalidArgument, "audio: float32 samples require a mono writer")
	}
	pcm, err := Float32ToPCM16(samples, nil)
	if err != nil {
		return err
	}
	return w.WritePCM16(pcm)
}

// Close finishes the file.
//
// For a seekable writer the RIFF and data sizes are backfilled. Close is
// idempotent.
func (w *WAVWriter) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	if w.seeker == nil {
		return nil
	}
	current, err := w.seeker.Seek(0, io.SeekCurrent)
	if err != nil {
		return speech.WrapError(speech.CodeInternal, err, "audio: seek failed")
	}
	if _, err := w.seeker.Seek(4, io.SeekStart); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "audio: seek failed")
	}
	if _, err := w.seeker.Write(binary.LittleEndian.AppendUint32(nil, uint32(36+w.dataBytes))); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "audio: write failed")
	}
	if _, err := w.seeker.Seek(40, io.SeekStart); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "audio: seek failed")
	}
	if _, err := w.seeker.Write(binary.LittleEndian.AppendUint32(nil, uint32(w.dataBytes))); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "audio: write failed")
	}
	if _, err := w.seeker.Seek(current, io.SeekStart); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "audio: seek failed")
	}
	return nil
}
