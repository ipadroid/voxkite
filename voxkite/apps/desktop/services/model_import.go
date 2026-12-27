package services

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// ModelImportItem is a catalog match, never a guessed model or executable path.
type ModelImportItem struct {
	ID                string             `json:"id"`
	Version           string             `json:"version"`
	Token             string             `json:"token"`
	Verification      model.Verification `json:"verification"`
	License           string             `json:"license"`
	LicenseURL        string             `json:"licenseUrl"`
	CommercialWarning bool               `json:"commercialWarning"`
	Size              int64              `json:"size"`
	Installed         bool               `json:"installed"`
	Allowed           bool               `json:"allowed"`
}

// ModelImportPreview describes a read-only scan of the inbox or native selection.
type ModelImportPreview struct {
	Location string            `json:"location"`
	Inbox    string            `json:"inbox"`
	Items    []ModelImportItem `json:"items"`
	Canceled bool              `json:"canceled,omitempty"`
}

type modelImportSession struct {
	mu            sync.Mutex
	pick          func() (string, error)
	open          func(string) error
	source, cache string
	candidates    map[string]model.ImportCandidate
}

// Keep the CLI's default in sync when no --model-cache was passed. Custom
// collections get a dedicated inbox *inside* their selected folder.
func (s *ModelService) importPaths() (string, string, error) {
	cache := s.effectiveCacheDir()
	var platform, library string
	if dir, err := os.UserCacheDir(); err == nil {
		platform = filepath.Join(dir, "voxkite", "models")
	}
	if dir, err := os.UserConfigDir(); err == nil {
		library = filepath.Join(dir, "Voxkite", "model-library", "store")
	}
	if cache == "" {
		cache = platform
	}
	if !filepath.IsAbs(cache) {
		return "", "", &ServiceError{Code: "INVALID_ARGUMENT", Message: "请先选择本机模型存储目录"}
	}
	cache = filepath.Clean(cache)
	if cache == library || cache == platform {
		return cache, filepath.Join(filepath.Dir(cache), "imports"), nil
	}
	return cache, filepath.Join(cache, "imports"), nil
}

// OpenImportInbox creates and reveals only the app's import folder. It is never
// called implicitly while scanning or at launch.
func (s *ModelService) OpenImportInbox() error {
	session := &s.imports
	if !session.mu.TryLock() {
		return importBusy()
	}
	defer session.mu.Unlock()
	_, inbox, err := s.importPaths()
	if err != nil {
		return err
	}
	unavailable := &ServiceError{Code: "UNAVAILABLE", Message: "无法打开导入目录，请检查文件夹权限"}
	if session.open == nil || os.MkdirAll(inbox, 0700) != nil {
		return unavailable
	}
	info, err := os.Lstat(inbox)
	if err != nil || !info.IsDir() || session.open(inbox) != nil {
		return unavailable
	}
	return nil
}

func (s *ModelService) importAllowed(e model.Entry) bool {
	if e.Verification == model.VerificationBlocked || s.isWakeModel(e.ID) {
		return false
	}
	if s.runtime == nil {
		return e.Verification == model.VerificationVerified
	}
	rt := s.runtime
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	if rt.snapshot.Ownership == OwnershipExternal {
		return false
	}
	if e.Verification == model.VerificationVerified {
		return true
	}
	if e.Verification != model.VerificationUnverified || strings.TrimSpace(e.Evidence) == "" || rt.snapshot.Ownership != OwnershipManaged {
		return false
	}
	if e.ID == parakeetModelID {
		return rt.localParakeetActive
	}
	return rt.allowLocalUnverified
}

func (s *ModelService) importCatalog() (*model.Catalog, error) {
	path := s.catalogPath
	if path == "" {
		path = resolveCatalogPath(s.voxkiteBinary)
	}
	c, err := model.Load(path)
	if err != nil {
		return nil, &ServiceError{Code: "UNAVAILABLE", Message: "无法读取受信任的模型清单，请检查应用资源"}
	}
	return c, nil
}

func importBusy() error {
	return &ServiceError{Code: "BUSY", Message: "模型操作尚未完成，请稍后重试", Retryable: true}
}

// PreviewImports accepts only a source selector, not an arbitrary webview path.
// Choosing a new source invalidates old approvals. Canceling a chooser keeps
// the previous results and does not change the user's model preferences.
func (s *ModelService) PreviewImports(ctx context.Context, origin string) (ModelImportPreview, error) {
	var result ModelImportPreview
	session := &s.imports
	if !session.mu.TryLock() {
		return result, importBusy()
	}
	defer session.mu.Unlock()
	cache, inbox, err := s.importPaths()
	if err != nil {
		return result, err
	}
	source := inbox
	switch origin {
	case "inbox":
	case "choose":
		if session.pick == nil {
			return result, &ServiceError{Code: "UNSUPPORTED", Message: "当前环境不支持文件选择器"}
		}
		selected, err := session.pick()
		if err != nil {
			return result, &ServiceError{Code: "UNAVAILABLE", Message: "无法打开文件选择器"}
		}
		if selected == "" {
			result.Canceled = true
			return result, nil
		}
		source = filepath.Clean(selected)
	case "rescan":
		if session.cache == cache && session.source != "" {
			source = session.source
		}
	default:
		return result, &ServiceError{Code: "INVALID_ARGUMENT", Message: "请选择导入来源"}
	}
	session.candidates = make(map[string]model.ImportCandidate)
	session.source, session.cache = source, cache
	result = ModelImportPreview{Location: source, Inbox: inbox, Items: []ModelImportItem{}}
	if source == inbox {
		if _, err := os.Lstat(source); errors.Is(err, os.ErrNotExist) {
			return result, nil
		}
	}
	catalog, err := s.importCatalog()
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	candidates, err := model.DiscoverImports(ctx, catalog, cache, source)
	if err != nil {
		if errors.Is(err, speech.ErrResourceExhausted) {
			return result, &ServiceError{Code: "RESOURCE_EXHAUSTED", Message: "此目录项目超过 1024 个，请直接选择模型文件或子目录"}
		}
		return result, &ServiceError{Code: "UNAVAILABLE", Message: "无法扫描此位置，请检查文件或选择其他目录", Retryable: true}
	}
	for _, candidate := range candidates {
		e := candidate.Entry
		row := ModelImportItem{ID: e.ID, Version: e.Version, Verification: e.Verification, License: e.License, LicenseURL: e.LicenseURL, CommercialWarning: e.CommercialUse != model.PermissionAllowed, Installed: candidate.Installed, Allowed: s.importAllowed(e)}
		for _, f := range e.Files {
			row.Size += f.Size
		}
		if row.Allowed && !row.Installed {
			row.Token = rand.Text()
			session.candidates[row.Token] = candidate
		}
		result.Items = append(result.Items, row)
	}
	return result, nil
}

// ImportModel consumes a confirmed preview only. The install is offline and
// never changes the catalog, license policy, current model or startup options.
func (s *ModelService) ImportModel(ctx context.Context, token string, acceptedLicense bool) error {
	if !acceptedLicense {
		return &ServiceError{Code: "LICENSE_REQUIRED", Message: "请确认已阅读并同意模型许可"}
	}
	session := &s.imports
	if !session.mu.TryLock() {
		return importBusy()
	}
	defer session.mu.Unlock()
	cache, _, err := s.importPaths()
	if err != nil {
		return err
	}
	c, ok := session.candidates[token]
	if !ok || session.cache != cache {
		return &ServiceError{Code: "INVALID_ARGUMENT", Message: "导入预览已失效，请重新扫描"}
	}
	if s.isWakeModel(c.Entry.ID) {
		return wakeLifecycleError()
	}
	if !s.importAllowed(c.Entry) {
		return &ServiceError{Code: "FORBIDDEN", Message: "当前服务不允许导入此模型"}
	}
	if _, busy := s.installer.starting.LoadOrStore(c.Entry.ID, struct{}{}); busy {
		return importBusy()
	}
	defer s.installer.starting.Delete(c.Entry.ID)
	if _, busy := s.findInstallerOpID(c.Entry.ID); busy {
		return importBusy()
	}
	catalog, err := s.importCatalog()
	if err != nil {
		return err
	}
	store, err := model.NewStore(model.StoreOptions{Root: cache})
	if err != nil {
		return &ServiceError{Code: "UNAVAILABLE", Message: "无法写入模型目录，请检查文件夹权限"}
	}
	if free, _ := probeDiskSpace(cache); free != nil && !store.Exists(c.Entry) {
		room := *free - (128 << 20)
		if c.Archive {
			room -= c.Entry.Archive.Size
		}
		for _, f := range c.Entry.Files {
			if f.Size > room {
				return &ServiceError{Code: "DISK_FULL", Message: "磁盘空间不足，请清理后重试"}
			}
			room -= f.Size
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	if err := store.InstallImport(ctx, catalog, c, s.importAllowed(c.Entry) && c.Entry.Verification == model.VerificationUnverified); err != nil {
		return &ServiceError{Code: "IMPORT_FAILED", Message: "导入未完成，请检查文件完整性、目录权限和可用空间后重新扫描", Retryable: true}
	}
	delete(session.candidates, token)
	return nil
}
