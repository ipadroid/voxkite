package services

import (
	"context"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/ipadroid/voxkite/internal/wake"
)

// All lifecycle operations are serialized by voiceWriteMu. Reports from the
// listener use a separate mutex so shutdown can join it without a lock cycle.
type wakeController struct {
	mu          sync.RWMutex
	status      WakeStatus
	cancel      context.CancelFunc
	done        chan struct{}
	closed      bool
	playback    *SynthesisService
	sessionOpen func() bool
	progress    func(ModelProgressEvent)
	activeOp    *ModelProgressEvent
	opSeq       uint64
	downloadFn  func(ctx context.Context, dir string, onProgress func(done, total int64)) error
}

func (s *DictationService) wakeDir() string {
	root := ""
	if s.speech != nil && s.speech.runtime != nil {
		root = s.speech.runtime.GetModelCacheDir()
	}
	if root == "" {
		root = defaultModelCacheDir()
	}
	if !filepath.IsAbs(root) {
		return ""
	}
	return filepath.Join(root, wake.ModelID, wake.Version)
}

func (s *DictationService) wakeExternal() bool {
	if s.speech == nil || s.speech.runtime == nil {
		return false
	}
	rt := s.speech.runtime
	rt.mu.RLock()
	owner := rt.snapshot.Ownership
	rt.mu.RUnlock()
	return owner == OwnershipExternal
}

func (s *DictationService) wakeEnabledPref() bool {
	return s.prefs != nil && s.prefs.mgr != nil && s.prefs.mgr.GetPreferences().Dictation.WakeEnabled
}

func (s *DictationService) wakeBaseWithInstalled(installed bool) WakeStatus {
	p := s.voicePhrases()
	st := WakeStatus{ZHPhrase: p.ZH.Wake, ENPhrase: p.EN.Wake, Phase: "off", Installed: installed}
	st.Enabled = s.wakeEnabledPref()
	if runtime.GOOS != "darwin" {
		st.Phase, st.Reason = "error", "unsupported"
	}
	return st
}

func (s *DictationService) wakeBase() WakeStatus {
	dir := s.wakeDir()
	return s.wakeBaseWithInstalled(checkWakeInstallDirSafe(dir) == nil && wake.Valid(dir))
}

// syncWakeInstalled 将实际完整性同步到缓存状态，不触发 dictation.wake 事件以避免回环。
func (s *DictationService) syncWakeInstalled(installed bool) WakeStatus {
	s.wake.mu.Lock()
	st := s.wake.status
	if st.Phase == "" {
		s.wake.mu.Unlock()
		return s.wakeBaseWithInstalled(installed)
	}
	if st.Phase != "installing" {
		st.Installed = installed
		s.wake.status = st
	}
	s.wake.mu.Unlock()
	return st
}

// GetWakeStatus reports actual state independently of the persisted opt-in.
func (s *DictationService) GetWakeStatus() WakeStatus {
	s.wake.mu.RLock()
	st := s.wake.status
	s.wake.mu.RUnlock()
	if st.Phase == "" {
		return s.wakeBase()
	}
	return st
}

func (s *DictationService) publishWake(st WakeStatus) WakeStatus {
	s.wake.mu.Lock()
	changed := s.wake.status != st
	s.wake.status = st
	s.wake.mu.Unlock()
	if changed {
		s.mu.RLock()
		emit := s.emit
		s.mu.RUnlock()
		if emit != nil {
			emit("dictation.wake", st)
		}
	}
	return st
}

func (s *DictationService) stopWakeLocked() {
	if s.wake.cancel != nil {
		s.wake.cancel()
		<-s.wake.done
		s.wake.cancel = nil
		s.wake.done = nil
	}
}

func (s *DictationService) wakeBlocked() string {
	if !s.wake.sessionOpen() {
		return "locked"
	}
	if s.prefs == nil || s.prefs.checker == nil || !s.prefs.checker.CheckMicrophone().Granted {
		return "permission"
	}
	if synth := s.wake.playback; synth != nil {
		synth.mu.Lock()
		playing := synth.activeTask != nil
		synth.mu.Unlock()
		if playing {
			return "playback"
		}
	}
	if s.speech == nil || s.speech.runtime == nil {
		return "device"
	}
	rt := s.speech.runtime
	rt.mu.RLock()
	owner, state := rt.snapshot.Ownership, rt.snapshot.ConnState
	rt.mu.RUnlock()
	if owner == OwnershipExternal {
		return "external"
	}
	if owner != OwnershipManaged || state != ConnConnected {
		return "busy"
	}
	return ""
}

// RestoreLocalWake is called once after the app has wired playback and service discovery.
func RestoreLocalWake(s *DictationService, tts *SynthesisService) {
	s.voiceWriteMu.Lock()
	defer s.voiceWriteMu.Unlock()
	if s.wake.closed {
		return
	}
	s.wake.playback = tts
	if s.prefs != nil && s.prefs.mgr != nil && s.prefs.mgr.GetPreferences().Dictation.WakeEnabled {
		s.refreshWakeLocked()
	}
}

func (s *DictationService) refreshWakeLocked() WakeStatus {
	if s.GetWakeStatus().Phase == "installing" {
		return s.GetWakeStatus()
	}
	s.stopWakeLocked()
	st := s.wakeBase()
	if !st.Enabled || s.wake.closed || st.Phase == "error" {
		return s.publishWake(st)
	}
	if !st.Installed {
		st.Phase, st.Reason = "error", "model"
		return s.publishWake(st)
	}
	if s.speech == nil || s.speech.runtime == nil {
		st.Phase, st.Reason = "error", "device"
		return s.publishWake(st)
	}
	rt := s.speech.runtime
	rt.mu.RLock()
	bin := rt.cfg.VoxkiteBinary
	rt.mu.RUnlock()
	dir, lang, p := s.wakeDir(), s.voiceCommands(), s.voicePhrases()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.wake.cancel, s.wake.done = cancel, done
	st.Phase = "starting"
	s.publishWake(st)
	go func() {
		defer close(done)
		s.runWakeListener(ctx, func(c context.Context) (wakeDetector, error) {
			return startWakeProcess(c, bin, dir, lang, p)
		}, s.wakeBlocked, func(phase, reason string) {
			if ctx.Err() != nil {
				return
			}
			next := st
			next.Phase, next.Reason = phase, reason
			if phase == "error" && !wake.Valid(dir) {
				next.Installed = false
				next.Reason = "model"
			}
			s.publishWake(next)
		})
	}()
	return s.GetWakeStatus()
}

// SetWakeEnabled is the only opt-in route. Disabling joins the listener,
// even on disk failure, but never stops an already handed-off dictation.
func (s *DictationService) SetWakeEnabled(enabled bool) WakeStatus {
	s.voiceWriteMu.Lock()
	defer s.voiceWriteMu.Unlock()
	st := s.GetWakeStatus()
	if s.wake.closed || st.Phase == "installing" || runtime.GOOS != "darwin" {
		return st
	}
	if enabled {
		st = s.wakeBase()
		if s.voiceCommands() == "off" {
			st.Phase, st.Reason = "error", "commands"
			return s.publishWake(st)
		}
		if !st.Installed {
			st.Phase, st.Reason = "error", "model"
			s.stopWakeLocked()
			return s.publishWake(st)
		}
	} else {
		s.stopWakeLocked()
	}
	if s.prefs == nil || s.prefs.mgr == nil || s.prefs.mgr.SetWakeEnabled(enabled) != nil {
		st.Phase, st.Reason = "error", "storage"
		return s.publishWake(st)
	}
	return s.refreshWakeLocked()
}

// InstallWakeModel downloads only on explicit request. It never opts into listening.
func (s *DictationService) InstallWakeModel() WakeStatus {
	_, err := s.installWakeLibrary()
	st := s.GetWakeStatus()
	if err != nil && st.Phase == "off" && !st.Installed {
		st.Phase, st.Reason = "error", "download"
		if s.wakeExternal() {
			st.Reason = "external"
		}
	}
	return st
}

// CancelWakeInstall cannot accidentally interrupt a running dictation or listener.
func (s *DictationService) CancelWakeInstall() WakeStatus {
	s.voiceWriteMu.Lock()
	defer s.voiceWriteMu.Unlock()
	if s.GetWakeStatus().Phase == "installing" {
		s.stopWakeLocked()
	}
	return s.GetWakeStatus()
}
