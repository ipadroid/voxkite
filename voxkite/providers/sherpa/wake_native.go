//go:build native

package sherpa

import (
	"encoding/binary"
	"errors"
	"io"
	"path/filepath"

	"github.com/ipadroid/voxkite/internal/wake"
	native "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

// SpotWakeWord serves a single local desktop listener. No PCM, tokens or
// recognized text leave this process. An EOF or first hit ends the session.
func SpotWakeWord(dir, language string, in io.Reader, out io.Writer) error {
	if (language != "zh" && language != "en" && language != "zh-en") || !wake.Valid(dir) {
		return errors.New("invalid wake model or language")
	}
	// A bounded, private header avoids exposing user phrases in process arguments.
	words := ""
	for _, lang := range []string{"zh", "en"} {
		if language != lang && language != "zh-en" {
			continue
		}
		var n uint16
		if err := binary.Read(in, binary.LittleEndian, &n); err != nil {
			return err
		}
		if n == 0 || n > 1024 {
			return errors.New("invalid phone count")
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(in, buf); err != nil {
			return err
		}
		if !wake.ValidPhones(dir, string(buf)) {
			return errors.New("unsupported wake phones")
		}
		words += string(buf) + " @" + lang + "\n"
	}
	var cfg native.KeywordSpotterConfig
	cfg.FeatConfig.SampleRate = 16000
	cfg.FeatConfig.FeatureDim = 80
	cfg.ModelConfig.NumThreads = 1
	cfg.ModelConfig.Provider = "cpu"
	cfg.ModelConfig.Tokens = filepath.Join(dir, wake.Tokens)
	cfg.ModelConfig.Transducer.Encoder = filepath.Join(dir, wake.Encoder)
	cfg.ModelConfig.Transducer.Decoder = filepath.Join(dir, wake.Decoder)
	cfg.ModelConfig.Transducer.Joiner = filepath.Join(dir, wake.Joiner)
	cfg.MaxActivePaths = 4
	cfg.KeywordsBuf = words
	cfg.KeywordsBufSize = len(words)
	cfg.KeywordsScore = 2
	cfg.KeywordsThreshold = 0.25
	model := native.NewKeywordSpotter(&cfg)
	if model == nil {
		return errors.New("wake detector unavailable")
	}
	defer native.DeleteKeywordSpotter(model)
	stream := native.NewKeywordStream(model)
	if stream == nil {
		return errors.New("wake stream unavailable")
	}
	defer native.DeleteOnlineStream(stream)
	var frame [wake.FrameBytes]byte
	var pcm [wake.FrameBytes / 2]float32
	reply := []byte{wake.Ready}
	for {
		if _, err := out.Write(reply); err != nil {
			return err
		}
		if reply[0] == wake.Hit {
			return nil
		}
		if _, err := io.ReadFull(in, frame[:]); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		for i := range pcm {
			pcm[i] = float32(int16(binary.LittleEndian.Uint16(frame[2*i:]))) / 32768
		}
		stream.AcceptWaveform(16000, pcm[:])
		reply[0] = wake.Miss
		for model.IsReady(stream) {
			model.Decode(stream)
			if result := model.GetResult(stream); result != nil && result.Keyword != "" {
				reply[0] = wake.Hit
				break
			}
		}
	}
}
