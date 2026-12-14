package scheduler

import (
	"math"
	"time"
)

// RecordDecodeRTF records the provider decode duration and audio length.
// Invalid samples return false without changing the stored EWMA. The first
// valid sample initializes it; subsequent samples use alpha 0.5.
func (s *Scheduler) RecordDecodeRTF(elapsed time.Duration, audioSeconds float64) (rtfEWMA float64, ok bool) {
	if elapsed < 0 || audioSeconds <= 0 || math.IsNaN(audioSeconds) || math.IsInf(audioSeconds, 0) {
		return 0, false
	}
	sample := elapsed.Seconds() / audioSeconds
	if math.IsInf(sample, 0) || math.IsNaN(sample) {
		return 0, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.decodeRTFValid {
		s.decodeRTF = sample
		s.decodeRTFValid = true
	} else {
		s.decodeRTF = s.decodeRTF*0.5 + sample*0.5
	}
	return s.decodeRTF, true
}

// DecodeRTF returns the instance's current decode RTF EWMA and whether a
// valid sample has been recorded.
func (s *Scheduler) DecodeRTF() (rtfEWMA float64, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.decodeRTF, s.decodeRTFValid
}
