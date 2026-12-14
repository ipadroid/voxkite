package micsmoke

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// WavInfo describes the header of a PCM RIFF/WAVE file.
type WavInfo struct {
	// SampleRate is the sample rate in Hz.
	SampleRate int
	// Channels is the channel count.
	Channels int
	// BitsPerSample is the number of bits per sample.
	BitsPerSample int
	// DataOffset is the byte offset of the data chunk payload.
	DataOffset int
	// DataBytes is the size of the data chunk payload.
	DataBytes int
}

// EncodeWAV encodes a little-endian PCM16 buffer as a RIFF/WAVE file.
//
// It fails when the sample rate or the channel count is not positive, or when
// the buffer does not hold a whole number of 16 bit samples.
func EncodeWAV(sampleRate, channels int, pcm []byte) ([]byte, error) {
	if sampleRate <= 0 {
		return nil, fmt.Errorf("micsmoke: invalid sample rate %d", sampleRate)
	}
	if channels <= 0 {
		return nil, fmt.Errorf("micsmoke: invalid channel count %d", channels)
	}
	if len(pcm)%2 != 0 {
		return nil, fmt.Errorf("micsmoke: pcm buffer of %d bytes is not a whole number of 16 bit samples", len(pcm))
	}

	const headerSize = 44
	blockAlign := channels * 2

	out := make([]byte, headerSize+len(pcm))

	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+len(pcm)))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(out[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(out[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(out[28:32], uint32(sampleRate*blockAlign))
	binary.LittleEndian.PutUint16(out[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(out[34:36], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(len(pcm)))
	copy(out[44:], pcm)

	return out, nil
}

// ParseWAV parses the header of a RIFF/WAVE file and returns its format.
//
// It is deliberately written with the standard library only, so that it does
// not share code with the encoder and can act as an independent check that the
// written file really is a standard PCM wave file.
func ParseWAV(data []byte) (WavInfo, error) {
	if len(data) < 12 {
		return WavInfo{}, errors.New("micsmoke: file is too short to be a RIFF file")
	}
	if string(data[0:4]) != "RIFF" {
		return WavInfo{}, fmt.Errorf("micsmoke: missing RIFF magic, got %q", string(data[0:4]))
	}
	if string(data[8:12]) != "WAVE" {
		return WavInfo{}, fmt.Errorf("micsmoke: missing WAVE magic, got %q", string(data[8:12]))
	}

	var info WavInfo
	offset := 12
	for offset+8 <= len(data) {
		id := string(data[offset : offset+4])
		size := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		body := offset + 8
		if body+size > len(data) {
			return WavInfo{}, fmt.Errorf("micsmoke: chunk %q declares %d bytes but only %d are present", id, size, len(data)-body)
		}
		switch id {
		case "fmt ":
			if size < 16 {
				return WavInfo{}, fmt.Errorf("micsmoke: fmt chunk is %d bytes, want at least 16", size)
			}
			format := binary.LittleEndian.Uint16(data[body : body+2])
			if format != 1 {
				return WavInfo{}, fmt.Errorf("micsmoke: audio format %d is not PCM", format)
			}
			info.Channels = int(binary.LittleEndian.Uint16(data[body+2 : body+4]))
			info.SampleRate = int(binary.LittleEndian.Uint32(data[body+4 : body+8]))
			info.BitsPerSample = int(binary.LittleEndian.Uint16(data[body+14 : body+16]))
		case "data":
			info.DataOffset = body
			info.DataBytes = size
		}
		offset = body + size
		if size%2 == 1 {
			offset++ // RIFF chunks are word aligned.
		}
	}

	if info.Channels == 0 || info.SampleRate == 0 || info.BitsPerSample == 0 {
		return WavInfo{}, errors.New("micsmoke: file has no usable fmt chunk")
	}
	if info.DataOffset == 0 {
		return WavInfo{}, errors.New("micsmoke: file has no data chunk")
	}
	return info, nil
}
