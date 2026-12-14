package audio

import (
	"encoding/binary"
	"errors"
	"math"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// assertSentinel checks that err is exactly the wanted sentinel. The
// speech.Error.Is method compares by code only, so several sentinels of this
// package share CodeInvalidArgument; the message check keeps the assertions
// meaningful.
func assertSentinel(t *testing.T, err error, want error) {
	t.Helper()
	if err == nil {
		t.Fatalf("got nil error, want %v", want)
	}
	if !errors.Is(err, want) {
		t.Fatalf("got error %v, want errors.Is(_, %v)", err, want)
	}
	if err.Error() != want.Error() {
		t.Fatalf("got error %q, want %q", err.Error(), want.Error())
	}
}

func TestPCM16ToFloat32Values(t *testing.T) {
	in := []int16{0, -32768, 32767, 1, -1, 16384, -16384}
	pcm := make([]byte, len(in)*2)
	for i, s := range in {
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(s))
	}
	out, err := PCM16ToFloat32(pcm, nil)
	if err != nil {
		t.Fatalf("PCM16ToFloat32: %v", err)
	}
	want := []float32{0, -1, 32767.0 / 32768.0, 1.0 / 32768.0, -1.0 / 32768.0, 0.5, -0.5}
	for i := range want {
		if out[i] != want[i] {
			t.Errorf("sample %d = %v, want %v", i, out[i], want[i])
		}
	}
	if math.Abs(float64(out[1])-(-1)) > 1e-9 {
		t.Errorf("full scale negative = %v, want -1", out[1])
	}
	if out[2] >= 1 {
		t.Errorf("full scale positive = %v, want < 1", out[2])
	}
}

func TestPCM16ToFloat32OddLength(t *testing.T) {
	dst := []float32{9, 9, 9}
	before := append([]float32(nil), dst...)
	out, err := PCM16ToFloat32([]byte{1, 2, 3}, dst)
	assertSentinel(t, err, ErrOddLength)
	if out != nil {
		t.Errorf("out = %v, want nil", out)
	}
	for i := range before {
		if dst[i] != before[i] {
			t.Fatalf("dst was modified: %v", dst)
		}
	}
}

func TestPCM16ToFloat32ReusesDst(t *testing.T) {
	pcm := []byte{1, 0, 2, 0}
	dst := make([]float32, 4, 8)
	out, err := PCM16ToFloat32(pcm, dst)
	if err != nil {
		t.Fatalf("PCM16ToFloat32: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("len(out) = %d, want 2", len(out))
	}
	if &out[0] != &dst[:1][0] {
		t.Error("dst buffer was not reused")
	}
	if cap(out) != 8 {
		t.Errorf("cap(out) = %d, want 8", cap(out))
	}
}

func TestPCM16ToFloat32AllocatesWhenTooSmall(t *testing.T) {
	pcm := []byte{1, 0, 2, 0, 3, 0}
	dst := make([]float32, 1, 1)
	out, err := PCM16ToFloat32(pcm, dst)
	if err != nil {
		t.Fatalf("PCM16ToFloat32: %v", err)
	}
	if len(out) != 3 {
		t.Fatalf("len(out) = %d, want 3", len(out))
	}
	if &out[0] == &dst[0] {
		t.Error("expected a fresh allocation for a too small dst")
	}
}

func TestFloat32ToPCM16Values(t *testing.T) {
	cases := []struct {
		in   float32
		want int16
	}{
		{0, 0},
		{1, 32767},
		{-1, -32768},
		{0.5, 16384},
		{-0.5, -16384},
	}
	src := make([]float32, len(cases))
	for i, c := range cases {
		src[i] = c.in
	}
	out, err := Float32ToPCM16(src, nil)
	if err != nil {
		t.Fatalf("Float32ToPCM16: %v", err)
	}
	for i, c := range cases {
		got := int16(binary.LittleEndian.Uint16(out[2*i:]))
		if got != c.want {
			t.Errorf("sample %d (%v) = %d, want %d", i, c.in, got, c.want)
		}
	}
}

func TestFloat32ToPCM16Clamps(t *testing.T) {
	src := []float32{2, -2, 1.0000001}
	out, err := Float32ToPCM16(src, nil)
	if err != nil {
		t.Fatalf("Float32ToPCM16: %v", err)
	}
	want := []int16{32767, -32768, 32767}
	for i, w := range want {
		got := int16(binary.LittleEndian.Uint16(out[2*i:]))
		if got != w {
			t.Errorf("sample %d = %d, want %d", i, got, w)
		}
	}
}

func TestFloat32ToPCM16NonFinite(t *testing.T) {
	for _, bad := range []float32{float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1))} {
		dst := []byte{7, 7, 7, 7}
		before := append([]byte(nil), dst...)
		out, err := Float32ToPCM16([]float32{0.25, bad}, dst)
		assertSentinel(t, err, ErrNonFinite)
		if out != nil {
			t.Errorf("out = %v, want nil", out)
		}
		for i := range before {
			if dst[i] != before[i] {
				t.Fatalf("dst was modified for %v", bad)
			}
		}
	}
}

func TestFloat32ToPCM16ReusesDst(t *testing.T) {
	dst := make([]byte, 8, 8)
	out, err := Float32ToPCM16([]float32{0.1, 0.2}, dst)
	if err != nil {
		t.Fatalf("Float32ToPCM16: %v", err)
	}
	if &out[0] != &dst[0] {
		t.Error("dst buffer was not reused")
	}
}

func TestPCMRoundTrip(t *testing.T) {
	pcm := make([]byte, 2*256)
	for i := 0; i < 256; i++ {
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(int16(i*257-32768)))
	}
	f, err := PCM16ToFloat32(pcm, nil)
	if err != nil {
		t.Fatalf("PCM16ToFloat32: %v", err)
	}
	back, err := Float32ToPCM16(f, nil)
	if err != nil {
		t.Fatalf("Float32ToPCM16: %v", err)
	}
	for i := range pcm {
		if back[i] != pcm[i] {
			t.Fatalf("byte %d = %d, want %d", i, back[i], pcm[i])
		}
	}
}

func TestDownmixToMono(t *testing.T) {
	in := []float32{1, -1, 0.5, 0.5, -0.5, 0.25}
	out, err := DownmixToMono(in, 2)
	if err != nil {
		t.Fatalf("DownmixToMono: %v", err)
	}
	want := []float32{0, 0.5, -0.125}
	for i := range want {
		if math.Abs(float64(out[i]-want[i])) > 1e-6 {
			t.Errorf("frame %d = %v, want %v", i, out[i], want[i])
		}
	}
}

func TestDownmixToMonoErrors(t *testing.T) {
	if _, err := DownmixToMono([]float32{1, 2, 3}, 2); err == nil {
		t.Error("expected an error for a length that is not a multiple of channels")
	} else {
		assertSentinel(t, err, ErrOddLength)
	}
	if _, err := DownmixToMono([]float32{1, 2}, 0); err == nil {
		t.Error("expected an error for channels < 1")
	} else {
		assertSentinel(t, err, ErrOddLength)
	}
}

func TestDecodeFramePCM16Mono(t *testing.T) {
	pcm := []byte{0, 0, 0, 128, 0, 0}
	frame := speech.AudioFrame{
		Format:      speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 16000, Channels: 1},
		Data:        pcm,
		StartSample: 42,
	}
	buf, err := DecodeFrame(frame)
	if err != nil {
		t.Fatalf("DecodeFrame: %v", err)
	}
	if buf.Format.Encoding != speech.EncodingFloat32 {
		t.Errorf("encoding = %q, want %q", buf.Format.Encoding, speech.EncodingFloat32)
	}
	if buf.Format.SampleRate != 16000 {
		t.Errorf("sample rate = %d, want 16000", buf.Format.SampleRate)
	}
	if buf.Format.Channels != 1 {
		t.Errorf("channels = %d, want 1", buf.Format.Channels)
	}
	if buf.StartSample != 42 {
		t.Errorf("start sample = %d, want 42", buf.StartSample)
	}
	if len(buf.Samples) != 3 {
		t.Fatalf("len(samples) = %d, want 3", len(buf.Samples))
	}
	if buf.Samples[1] != float32(-32768)/32768.0 {
		t.Errorf("sample 1 = %v", buf.Samples[1])
	}
}

func TestDecodeFrameStereoIsMixed(t *testing.T) {
	pcm := []byte{0, 0, 0, 0, 0, 128, 0, 0}
	frame := speech.AudioFrame{
		Format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 48000, Channels: 2},
		Data:   pcm,
	}
	buf, err := DecodeFrame(frame)
	if err != nil {
		t.Fatalf("DecodeFrame: %v", err)
	}
	if buf.Format.Channels != 1 {
		t.Errorf("channels = %d, want 1 (stereo input is downmixed to mono)", buf.Format.Channels)
	}
	if len(buf.Samples) != 2 {
		t.Fatalf("len(samples) = %d, want 2", len(buf.Samples))
	}
	if math.Abs(float64(buf.Samples[0])) > 1e-6 {
		t.Errorf("frame 0 = %v, want 0", buf.Samples[0])
	}
	if math.Abs(float64(buf.Samples[1]-(-0.5))) > 1e-6 {
		t.Errorf("frame 1 = %v, want -0.5", buf.Samples[1])
	}
}

func TestDecodeFrameFloat32(t *testing.T) {
	data := make([]byte, 8)
	binary.LittleEndian.PutUint32(data[0:], math.Float32bits(0.5))
	binary.LittleEndian.PutUint32(data[4:], math.Float32bits(-0.25))
	frame := speech.AudioFrame{
		Format: speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: 16000, Channels: 1},
		Data:   data,
	}
	buf, err := DecodeFrame(frame)
	if err != nil {
		t.Fatalf("DecodeFrame: %v", err)
	}
	if len(buf.Samples) != 2 || buf.Samples[0] != 0.5 || buf.Samples[1] != -0.25 {
		t.Errorf("samples = %v, want [0.5 -0.25]", buf.Samples)
	}
}

func TestDecodeFrameErrors(t *testing.T) {
	t.Run("unsupported encoding", func(t *testing.T) {
		frame := speech.AudioFrame{
			Format: speech.AudioFormat{Encoding: speech.Encoding("u8"), SampleRate: 16000, Channels: 1},
			Data:   []byte{0},
		}
		_, err := DecodeFrame(frame)
		if err == nil {
			t.Fatal("expected an error")
		}
		if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Errorf("code = %q, want %q", speech.CodeOf(err), speech.CodeInvalidArgument)
		}
	})
	t.Run("odd frame length", func(t *testing.T) {
		frame := speech.AudioFrame{
			Format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 16000, Channels: 1},
			Data:   []byte{0, 0, 0},
		}
		_, err := DecodeFrame(frame)
		assertSentinel(t, err, ErrOddLength)
	})
	t.Run("bad channel count", func(t *testing.T) {
		frame := speech.AudioFrame{
			Format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 16000, Channels: 3},
			Data:   make([]byte, 6),
		}
		_, err := DecodeFrame(frame)
		if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Errorf("code = %q, want %q", speech.CodeOf(err), speech.CodeInvalidArgument)
		}
	})
}

func TestDecodeFrameDoesNotAliasInput(t *testing.T) {
	data := []byte{0, 0, 0, 0}
	frame := speech.AudioFrame{
		Format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 16000, Channels: 1},
		Data:   data,
	}
	buf, err := DecodeFrame(frame)
	if err != nil {
		t.Fatalf("DecodeFrame: %v", err)
	}
	data[0] = 0xFF
	data[1] = 0xFF
	if buf.Samples[0] != 0 {
		t.Errorf("sample = %v, want 0 (buffer aliases frame.Data)", buf.Samples[0])
	}
}
