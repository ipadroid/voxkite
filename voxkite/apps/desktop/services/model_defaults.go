package services

import "github.com/ipadroid/voxkite/apps/desktop/preferences"

func (s *RuntimeService) audioDefaults() preferences.AudioPreferences {
	if s != nil {
		s.mu.RLock()
		p := s.cfg.Preferences
		s.mu.RUnlock()
		if p != nil && p.mgr != nil {
			return p.mgr.GetPreferences().Audio
		}
	}
	return preferences.AudioPreferences{}
}

// Warm sessions should not wait for catalog, status or resource polling.
func (s *RuntimeService) needsASRLoad(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.snapshot.Ownership != OwnershipManaged {
		return false
	}
	for _, m := range s.snapshot.Models {
		if m.ID == id && isLoadedState(m.State) {
			return false
		}
	}
	return true
}
