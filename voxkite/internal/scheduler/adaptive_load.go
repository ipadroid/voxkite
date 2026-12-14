package scheduler

import (
	"math"
	"time"
)

// AdaptiveLoadSnapshot captures heavy task load and occupancy at one instant.
// HeavyIdle is observational and does not reserve a heavy slot.
type AdaptiveLoadSnapshot struct {
	PendingAudio time.Duration
	QueueAge     time.Duration
	HeavyIdle    bool
}

// AdaptiveLoad snapshots runnable queued and still-running heavy audio, and
// the age of the oldest valid queued heavy task. Invalid audio lengths do not
// contribute to the total; totals exceeding a duration saturate.
func (s *Scheduler) AdaptiveLoad() (pendingAudio, queueAge time.Duration) {
	snapshot := s.SnapshotAdaptiveLoad()
	return snapshot.PendingAudio, snapshot.QueueAge
}

// SnapshotAdaptiveLoad captures load and heavy occupancy under the scheduler lock.
func (s *Scheduler) SnapshotAdaptiveLoad() AdaptiveLoadSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot := AdaptiveLoadSnapshot{HeavyIdle: true}
	now := s.clk.Now()
	var totalNanos float64
	add := func(seconds float64) {
		if seconds < 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
			return
		}
		totalNanos += seconds * float64(time.Second)
	}
	for ts := range s.running {
		if ts.lane == LaneHeavy {
			snapshot.HeavyIdle = false
			add(ts.audioSeconds)
		}
	}
	for _, ts := range s.heavyQ {
		if ts.submitCtx.Err() != nil || (ts.hasDeadline && !now.Before(ts.deadline)) {
			continue
		}
		snapshot.HeavyIdle = false
		add(ts.audioSeconds)
		if age := now.Sub(ts.enqueuedAt); age > snapshot.QueueAge {
			snapshot.QueueAge = age
		}
	}
	if totalNanos >= float64(math.MaxInt64) {
		snapshot.PendingAudio = time.Duration(math.MaxInt64)
	} else {
		snapshot.PendingAudio = time.Duration(totalNanos)
	}
	return snapshot
}
