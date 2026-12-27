package services

import (
	"context"
	"github.com/ipadroid/voxkite/internal/wake"
)

// WakeStatus reports opt-in and actual microphone state separately, never audio.
type WakeStatus struct {
	Enabled   bool   `json:"enabled"`
	Installed bool   `json:"installed"`
	Phase     string `json:"phase"`
	Reason    string `json:"reason"`
	ZHPhrase  string `json:"zhPhrase"`
	ENPhrase  string `json:"enPhrase"`
}

// Wake detectors accept exactly 40 ms of mono 16 kHz little-endian PCM16 per call.
// Canceling the factory context interrupts any pending detection or startup.
type wakeDetector interface {
	Detect([]byte) (bool, error)
	Close() error
}
type wakeDetectorFactory func(context.Context) (wakeDetector, error)

const wakeFrameBytes = wake.FrameBytes
