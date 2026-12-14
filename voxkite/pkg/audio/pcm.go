package audio

import (
	"encoding/binary"
	"math"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Sentinel errors of this package. Compare them with errors.Is: speech.Error
// treats every error with the same code as equal, so ErrOddLength,
// ErrNonFinite and ErrBadHeader share CodeInvalidArgument while
// ErrUnsupportedWAV, ErrLimitExceeded and ErrRingFull are unique.
var (
	// ErrOddLength reports a byte length that is not a whole number of
	// samples or frames.
	ErrOddLength = speech.NewError(speech.CodeInvalidArgument, "audio: odd byte length")
	// ErrNonFinite reports a NaN or infinite sample.
	ErrNonFinite = speech.NewError(speech.CodeInvalidArgument, "audio: non-finite sample")
	// ErrBadHeader reports a malformed RIFF/WAVE header.
	ErrBadHeader = speech.NewError(speech.CodeInvalidArgument, "audio: malformed WAV header")
	// ErrUnsupportedWAV reports a WAV variant this package cannot decode.
	ErrUnsupportedWAV = speech.NewError(speech.CodeUnsupported, "audio: unsupported WAV format")
	// ErrLimitExceeded reports that a configured limit was reached.
	ErrLimitExceeded = speech.NewError(speech.CodeResourceExhausted, "audio: limit exceeded")
	// ErrRingFull reports that a ring buffer has no room left.
	ErrRingFull = speech.NewError(speech.CodeBackpressure, "audio: ring buffer full")
)

// pcm16Scale maps the signed 16-bit range onto [-1, 1].
const pcm16Scale = 32768.0

// PCM16ToFloat32 converts little-endian signed 16-bit PCM into float32
// samples in [-1, 1] by dividing by 32768.
//
// A pcm length that is not a multiple of two returns ErrOddLength and leaves
// dst untouched. When dst has enough capacity it is reused, otherwise a new
// slice is allocated.
func PCM16ToFloat32(pcm []byte, dst []float32) ([]float32, error) {
	if len(pcm)%2 != 0 {
		return nil, ErrOddLength
	}
	n := len(pcm) / 2
	if cap(dst) < n {
		dst = make([]float32, n)
	} else {
		dst = dst[:n]
	}
	for i := 0; i < n; i++ {
		s := int16(binary.LittleEndian.Uint16(pcm[2*i : 2*i+2]))
		dst[i] = float32(s) / pcm16Scale
	}
	return dst, nil
}

// Float32ToPCM16 converts float32 samples into little-endian signed 16-bit
// PCM. Samples outside [-1, 1] are clamped.
//
// A NaN or infinite sample returns ErrNonFinite and leaves dst untouched.
// When dst has enough capacity it is reused, otherwise a new slice is
// allocated.
func Float32ToPCM16(src []float32, dst []byte) ([]byte, error) {
	for _, v := range src {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil, ErrNonFinite
		}
	}
	n := len(src) * 2
	if cap(dst) < n {
		dst = make([]byte, n)
	} else {
		dst = dst[:n]
	}
	for i, v := range src {
		x := float64(v)
		if x > 1 {
			x = 1
		} else if x < -1 {
			x = -1
		}
		s := int32(math.Round(x * pcm16Scale))
		if s > 32767 {
			s = 32767
		} else if s < -32768 {
			s = -32768
		}
		binary.LittleEndian.PutUint16(dst[2*i:2*i+2], uint16(int16(s)))
	}
	return dst, nil
}

// DownmixToMono mixes interleaved multi-channel float32 samples into mono by
// averaging the channels of every frame.
//
// A channel count below one, or a length that is not a multiple of the
// channel count, returns ErrOddLength.
func DownmixToMono(interleaved []float32, channels int) ([]float32, error) {
	if channels < 1 || len(interleaved)%channels != 0 {
		return nil, ErrOddLength
	}
	frames := len(interleaved) / channels
	out := make([]float32, frames)
	scale := float32(channels)
	for f := 0; f < frames; f++ {
		var sum float32
		base := f * channels
		for c := 0; c < channels; c++ {
			sum += interleaved[base+c]
		}
		out[f] = sum / scale
	}
	return out, nil
}

// DecodeFrame validates a frame and converts it into a mono float32
// AudioBuffer.
//
// Only pcm_s16le and pcm_f32le with one or two channels are accepted; an
// unsupported format returns a *speech.Error with CodeInvalidArgument. Data
// that is not a whole number of frames returns ErrOddLength, and non-finite
// float32 input returns ErrNonFinite.
//
// The returned buffer never references frame.Data. Its format is float32,
// mono (Channels == 1) at the input sample rate, whatever the input channel
// count was.
func DecodeFrame(frame speech.AudioFrame) (speech.AudioBuffer, error) {
	format := frame.Format
	if err := format.Validate(); err != nil {
		return speech.AudioBuffer{}, err
	}
	bytesPerFrame := format.BytesPerFrame()
	if len(frame.Data)%bytesPerFrame != 0 {
		return speech.AudioBuffer{}, ErrOddLength
	}
	frames := len(frame.Data) / bytesPerFrame
	interleaved := make([]float32, frames*format.Channels)
	switch format.Encoding {
	case speech.EncodingPCM16:
		for i := 0; i < frames*format.Channels; i++ {
			s := int16(binary.LittleEndian.Uint16(frame.Data[2*i : 2*i+2]))
			interleaved[i] = float32(s) / pcm16Scale
		}
	case speech.EncodingFloat32:
		for i := 0; i < frames*format.Channels; i++ {
			bits := binary.LittleEndian.Uint32(frame.Data[4*i : 4*i+4])
			v := math.Float32frombits(bits)
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				return speech.AudioBuffer{}, ErrNonFinite
			}
			interleaved[i] = v
		}
	default:
		return speech.AudioBuffer{}, speech.NewError(speech.CodeInvalidArgument, "audio: unsupported audio encoding %q", format.Encoding)
	}
	mono, err := DownmixToMono(interleaved, format.Channels)
	if err != nil {
		return speech.AudioBuffer{}, err
	}
	return speech.AudioBuffer{
		Format: speech.AudioFormat{
			Encoding:   speech.EncodingFloat32,
			SampleRate: format.SampleRate,
			Channels:   1,
		},
		Samples:     mono,
		StartSample: frame.StartSample,
	}, nil
}
