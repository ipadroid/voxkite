package scheduler

import "time"

// pickHeavyLocked selects the next task of the heavy lane.
//
// The selection follows three rules:
//
//  1. The effective priority of a session is the priority of its
//     head-of-line task plus an aging bonus of at most MaxAgingBoost.
//  2. The session with the highest effective priority wins.
//  3. Ties are broken by the session that started least recently; a session
//     that never started is the oldest. Remaining ties are broken by the
//     submission order of the head-of-line task and finally by the session
//     ID, so the choice is deterministic.
//
// Inside the winning session the head-of-line task is returned, which means
// tasks of one session run in submission order.
//
// The caller holds the scheduler lock.
func (s *Scheduler) pickHeavyLocked() *taskState {
	if len(s.heavyQ) == 0 {
		return nil
	}
	now := s.clk.Now()

	heads := make(map[string]*taskState, len(s.heavyQ))
	for _, ts := range s.heavyQ {
		head, ok := heads[ts.sessionID]
		if !ok || ts.seq < head.seq {
			heads[ts.sessionID] = ts
		}
	}

	var best *taskState
	var bestKey string
	for key, head := range heads {
		if best == nil {
			best, bestKey = head, key
			continue
		}
		if s.headBeatsLocked(head, s.sessionLocked(key), best, s.sessionLocked(bestKey), now) {
			best, bestKey = head, key
		}
	}
	return best
}

// headBeatsLocked reports whether the candidate head of line task wins
// against the current best one. The caller holds the scheduler lock.
func (s *Scheduler) headBeatsLocked(cand *taskState, candSess *sessionState, cur *taskState, curSess *sessionState, now time.Time) bool {
	candPriority := s.effectivePriorityLocked(cand, now)
	curPriority := s.effectivePriorityLocked(cur, now)
	if candPriority != curPriority {
		return candPriority > curPriority
	}

	// Fair round robin: the session that started least recently wins. A
	// session that never started is older than every session that did.
	if candSess.started != curSess.started {
		return !candSess.started
	}
	if candSess.started {
		if !candSess.lastStart.Equal(curSess.lastStart) {
			return candSess.lastStart.Before(curSess.lastStart)
		}
		if candSess.lastSeq != curSess.lastSeq {
			return candSess.lastSeq < curSess.lastSeq
		}
	}

	if cand.seq != cur.seq {
		return cand.seq < cur.seq
	}
	return cand.sessionID < cur.sessionID
}

// effectivePriorityLocked returns the priority of a task plus its aging
// bonus. The bonus grows by one point per AgingInterval of queue wait and
// is capped at MaxAgingBoost. The caller holds the scheduler lock.
func (s *Scheduler) effectivePriorityLocked(ts *taskState, now time.Time) int {
	wait := now.Sub(ts.enqueuedAt)
	if wait < 0 {
		wait = 0
	}
	boost := int(wait / s.opts.AgingInterval)
	if boost > s.opts.MaxAgingBoost {
		boost = s.opts.MaxAgingBoost
	}
	return ts.priority + boost
}

// pickLightLocked selects the next task of the light lane: highest priority
// first, submission order second. The caller holds the scheduler lock.
func (s *Scheduler) pickLightLocked() *taskState {
	var best *taskState
	for _, ts := range s.lightQ {
		if best == nil || ts.priority > best.priority {
			best = ts
		}
	}
	return best
}

// removeHeavyLocked drops a task from the heavy queue. The caller holds the
// scheduler lock.
func (s *Scheduler) removeHeavyLocked(ts *taskState) {
	for i, q := range s.heavyQ {
		if q == ts {
			s.heavyQ = append(s.heavyQ[:i], s.heavyQ[i+1:]...)
			return
		}
	}
}

// removeLightLocked drops a task from the light queue. The caller holds the
// scheduler lock.
func (s *Scheduler) removeLightLocked(ts *taskState) {
	for i, q := range s.lightQ {
		if q == ts {
			s.lightQ = append(s.lightQ[:i], s.lightQ[i+1:]...)
			return
		}
	}
}

// aheadAudioSecondsLocked returns the audio seconds of the heavy tasks that
// are queued at this moment. It is the amount of work a newly submitted
// heavy task has to wait behind. The caller holds the scheduler lock.
func (s *Scheduler) aheadAudioSecondsLocked() float64 {
	var total float64
	for _, ts := range s.heavyQ {
		total += ts.audioSeconds
	}
	return total
}
