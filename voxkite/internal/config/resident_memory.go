package config

import (
	"math"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// ResidentMemoryConfig specifies an optional logical resident memory budget.
type ResidentMemoryConfig struct {
	LimitBytes int64                 `yaml:"limit_bytes"`
	Models     []ResidentMemoryModel `yaml:"models,omitempty"`
}

// ResidentMemoryModel specifies byte estimates for one exact model version.
type ResidentMemoryModel struct {
	ID                 string `yaml:"id"`
	Version            string `yaml:"version"`
	ModelBytes         int64  `yaml:"model_bytes"`
	OfflineDecodeBytes int64  `yaml:"offline_decode_bytes"`
	OnlineStreamBytes  int64  `yaml:"online_stream_bytes"`
	VADSessionBytes    int64  `yaml:"vad_session_bytes"`
	SynthesisBytes     int64  `yaml:"synthesis_bytes"`
}

// Validate checks the budget and estimates without creating runtime resources.
func (p ResidentMemoryConfig) Validate() error {
	invalid := func() error {
		return speech.NewError(speech.CodeInvalidArgument, "config: resources.resident_memory: invalid resident memory profile")
	}
	if p.LimitBytes == 0 && len(p.Models) == 0 {
		return nil
	}
	if p.LimitBytes <= 0 || len(p.Models) == 0 {
		return invalid()
	}
	seen := make(map[[2]string]bool, len(p.Models))
	for _, m := range p.Models {
		if m.ID == "" || strings.TrimSpace(m.ID) != m.ID || m.Version == "" || strings.TrimSpace(m.Version) != m.Version || m.ModelBytes <= 0 {
			return invalid()
		}
		for _, n := range []int64{m.OfflineDecodeBytes, m.OnlineStreamBytes, m.VADSessionBytes, m.SynthesisBytes} {
			if n < 0 || n > math.MaxInt64-m.ModelBytes {
				return invalid()
			}
		}
		k := [2]string{m.ID, m.Version}
		if seen[k] {
			return invalid()
		}
		seen[k] = true
	}
	return nil
}
