// Package mock provides deterministic test doubles for the Voxkite provider
// SPIs: a mock ASR provider, a mock VAD provider with the three capability
// shapes, a mock TTS provider, a mock rewriter and a fake clock.
//
// Every mock is completely deterministic: the same input always produces the
// same output. No mock starts a goroutine, reads the wall clock or touches
// the network. Delays are waited out on an injected clock.Clock, which the
// tests replace with a FakeClock.
//
// The mocks are test scaffolding, not a model: their transcripts, speech
// probabilities and audio are synthetic and must never be used as evidence
// about recognition accuracy or model quality.
package mock

import (
	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/tts"
	"github.com/ipadroid/voxkite/pkg/vad"
)

// Compile time assertions: the mocks implement the public provider SPIs.
var (
	_ asr.ASRProvider    = (*ASRProvider)(nil)
	_ asr.ASRModel       = (*ASRModel)(nil)
	_ asr.ASRStream      = (*ASRStream)(nil)
	_ vad.VADProvider    = (*VADProvider)(nil)
	_ vad.VADModel       = (*VADModel)(nil)
	_ vad.VADSession     = (*VADSession)(nil)
	_ tts.TTSProvider    = (*TTSProvider)(nil)
	_ tts.TTSModel       = (*TTSModel)(nil)
	_ speech.AudioStream = (*TTSStream)(nil)
	_ rewrite.Rewriter   = (*Rewriter)(nil)
	_ clock.Clock        = (*FakeClock)(nil)
)
