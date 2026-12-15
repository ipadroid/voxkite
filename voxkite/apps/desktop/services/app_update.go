package services

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// AppUpdateStatus contains presentation data, never trusted URLs, feed keys
// or install instructions. No executable handoff is part of this service.
type AppUpdateStatus struct {
	Version    string            `json:"version"`
	Build      string            `json:"build"`
	Commit     string            `json:"commit"`
	Channel    string            `json:"channel"`
	Arch       string            `json:"arch"`
	Configured bool              `json:"configured"`
	Automatic  bool              `json:"automatic"`
	State      string            `json:"state"`
	CheckedAt  string            `json:"checkedAt,omitempty"`
	Notify     bool              `json:"notify"`
	CanOpen    bool              `json:"canOpen"`
	Release    *AppReleaseNotice `json:"release,omitempty"`
}

type AppReleaseNotice struct {
	Version string    `json:"version"`
	Build   int       `json:"build"`
	Bytes   int64     `json:"download_bytes"`
	Notes   string    `json:"notes"`
	Expires time.Time `json:"expiresAt"`
}

type appUpdateRecord struct {
	Schema    int              `json:"schema"`
	Automatic bool             `json:"automatic"`
	Attempted time.Time        `json:"attempted"`
	Checked   time.Time        `json:"checked"`
	Remind    time.Time        `json:"remind"`
	Problem   string           `json:"problem,omitempty"`
	Accepted  *appSignedNotice `json:"accepted,omitempty"`
	notice    appAnnouncement
}

// AppUpdateService checks for desktop release notices, never for models.
type AppUpdateService struct {
	config       appUpdateConfig
	enabled      bool
	mu           sync.Mutex
	record       appUpdateRecord
	storageError bool
	flight       chan struct{}
}

func NewAppUpdateService(rt *RuntimeService, dictation *DictationService, open func(string) error, changed func(AppUpdateStatus)) *AppUpdateService {
	cfg := appUpdateConfig{
		version: appVersion, build: appBuild, channel: appChannel, commit: appCommit, arch: runtime.GOARCH, osVersion: desktopOSVersion(),
		url: appAnnouncementURL, key: appAnnouncementKey, page: appReleasePage,
		dir:       filepath.Join(rt.cfg.DataDir, "app-updates", appChannel, runtime.GOARCH),
		transport: catalogTransport.Clone(), now: time.Now, open: open, changed: changed,
		idle: func() bool {
			snap := rt.currentSnapshot()
			return snap.ConnState != ConnConnecting && snap.Resources.ActiveTasks == 0 &&
				snap.Resources.AudioBudget.ActiveLeases == 0 && !dictationStateIsActive(dictation.GetState().State)
		},
	}
	return newAppUpdateService(cfg)
}

func newAppUpdateService(cfg appUpdateConfig) *AppUpdateService {
	s := &AppUpdateService{config: cfg, enabled: cfg.valid()}
	if s.enabled {
		rec, err := s.read()
		s.record = rec
		s.storageError = err != nil
	}
	return s
}

var (
	errUpdateStore  = errors.New("cannot verify or save update settings")
	errUpdateAction = errors.New("update action unavailable")
)

func (s *AppUpdateService) read() (appUpdateRecord, error) {
	data, err := readCatalogFile(filepath.Join(s.config.dir, "state.json"), 2*appNoticeLimit)
	var rec appUpdateRecord
	if errors.Is(err, os.ErrNotExist) {
		return appUpdateRecord{Schema: 1}, nil
	}
	if err != nil || json.Unmarshal(data, &rec) != nil || rec.Schema != 1 || (rec.Accepted == nil && !rec.Checked.IsZero()) {
		return appUpdateRecord{}, errUpdateStore
	}
	if rec.Accepted != nil {
		signed, problem := s.config.decode(*rec.Accepted)
		if problem != "" {
			return appUpdateRecord{}, errUpdateStore
		}
		rec.notice = signed
	}
	return rec, nil
}

// Called under mu. This file lock belongs only to the app update directory,
// not the AI daemon. No network operation holds a lock. Re-read the signed
// floor before committing so two app instances cannot lower it.
func (s *AppUpdateService) change(edit func(*appUpdateRecord) bool) error {
	if !s.enabled {
		return errUpdateAction
	}
	lock, err := acquireDaemonLock(s.config.dir)
	if err != nil {
		s.storageError = true
		return errUpdateStore
	}
	defer lock.release()
	rec, err := s.read()
	if err == nil && edit(&rec) {
		var data []byte
		data, err = json.Marshal(rec)
		if err == nil {
			err = writeFileAtomic(filepath.Join(s.config.dir, "state.json"), data, 0600)
		}
	}
	s.storageError = err != nil
	if err != nil {
		return errUpdateStore
	}
	s.record = rec
	return nil
}

func (s *AppUpdateService) statusLocked() AppUpdateStatus {
	c, r := s.config, s.record
	status := AppUpdateStatus{Version: c.version, Build: c.build, Channel: c.channel, Commit: c.commit, Arch: c.arch, Configured: s.enabled, Automatic: r.Automatic, State: "idle"}
	if !r.Checked.IsZero() {
		status.CheckedAt = r.Checked.UTC().Format(time.RFC3339)
	}
	switch {
	case !s.enabled:
		status.State = "unconfigured"
	case s.storageError:
		status.State = "storage"
	case s.flight != nil:
		status.State = "checking"
	case r.Problem != "":
		status.State = r.Problem
	case r.Accepted != nil:
		a := r.notice
		status.State = c.classify(a)
		if status.State == "available" {
			status.Notify = !c.now().Before(r.Remind)
			status.CanOpen = true
			status.Release = &AppReleaseNotice{Version: a.Version, Build: a.Build, Bytes: a.Bytes, Notes: a.Notes, Expires: a.Expires}
		}
	}
	return status
}

func (s *AppUpdateService) GetUpdateStatus() AppUpdateStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked()
}

func (s *AppUpdateService) publish() AppUpdateStatus {
	state := s.GetUpdateStatus()
	if s.config.changed != nil {
		s.config.changed(state)
	}
	return state
}

func (s *AppUpdateService) SetAutomaticChecks(enabled bool) (AppUpdateStatus, error) {
	s.mu.Lock()
	err := s.change(func(r *appUpdateRecord) bool { r.Automatic = enabled; return true })
	s.mu.Unlock()
	return s.publish(), err
}

func (s *AppUpdateService) RemindLater() (AppUpdateStatus, error) {
	s.mu.Lock()
	err := s.change(func(r *appUpdateRecord) bool {
		if r.Accepted == nil || s.config.classify(r.notice) != "available" {
			return false
		}
		r.Remind = s.config.now().Add(24 * time.Hour)
		return true
	})
	s.mu.Unlock()
	return s.publish(), err
}

// Only the locally pinned release page can be opened, never a URL supplied by
// the renderer or publisher. Check validity again at click time.
func (s *AppUpdateService) OpenReleasePage() error {
	if !s.GetUpdateStatus().CanOpen || s.config.open == nil {
		return errUpdateAction
	}
	if err := s.config.open(s.config.page); err != nil {
		return errUpdateAction
	}
	return nil
}

func (s *AppUpdateService) CheckForUpdates(ctx context.Context) AppUpdateStatus {
	return s.check(ctx, false)
}

func (s *AppUpdateService) check(ctx context.Context, automatic bool) AppUpdateStatus {
	if !s.enabled || ctx.Err() != nil || (automatic && !s.config.idle()) {
		return s.GetUpdateStatus()
	}
	s.mu.Lock()
	if flight := s.flight; flight != nil {
		s.mu.Unlock()
		select {
		case <-flight:
		case <-ctx.Done():
		}
		return s.GetUpdateStatus()
	}
	now := s.config.now().UTC()
	start := false
	err := s.change(func(r *appUpdateRecord) bool {
		if automatic && (!r.Automatic || now.Before(r.Attempted.Add(24*time.Hour))) {
			return false
		}
		// Reserve the next daily slot before sending, even if the app quits or
		// the HTTP request fails. A manual check can always be retried.
		r.Attempted = now
		start = true
		return true
	})
	if err != nil || !start {
		s.mu.Unlock()
		return s.GetUpdateStatus()
	}
	s.flight = make(chan struct{})
	s.mu.Unlock()
	s.publish()

	pair, problem := s.config.fetch(ctx)
	var notice appAnnouncement
	if problem == "" {
		notice, problem = s.config.decode(pair)
	}
	s.mu.Lock()
	err = s.change(func(r *appUpdateRecord) bool {
		if ctx.Err() != nil || automatic && !r.Automatic {
			return false
		}
		if problem == "" {
			state := s.config.classify(notice)
			switch {
			case state == "expired" || state == "rollback":
				problem = state
			case r.Accepted != nil && !appNoticeAdvances(r.notice, notice, *r.Accepted, pair):
				problem = "rollback"
			default:
				if notice.Build != r.notice.Build {
					r.Remind = time.Time{}
				}
				r.Accepted = &pair
				r.notice = notice
				r.Checked = s.config.now().UTC()
			}
		}
		r.Problem = problem
		return true
	})
	if err != nil {
		s.storageError = true
	}
	close(s.flight)
	s.flight = nil
	s.mu.Unlock()
	return s.publish()
}

// RunAppUpdateChecks is not a bound service method. It only runs inside the
// desktop process. Missed checks never accumulate into catch-up requests.
func RunAppUpdateChecks(ctx context.Context, s *AppUpdateService) {
	if s == nil || !s.enabled {
		return
	}
	timer := time.NewTimer(time.Duration(45+rand.IntN(46)) * time.Second)
	defer timer.Stop()
	var badge bool
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			state := s.GetUpdateStatus()
			if state.Automatic && state.State != "checking" {
				s.mu.Lock()
				due := !s.config.now().Before(s.record.Attempted.Add(24 * time.Hour))
				s.mu.Unlock()
				if due {
					state = s.check(ctx, true)
				}
			}
			if state.Notify != badge {
				s.publish()
				badge = state.Notify
			}
			timer.Reset(time.Minute)
		}
	}
}
