package preferences

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

const (
	profilesFileName    = "app_profiles.json"
	profilesFileVersion = 1

	FallbackReasonSecureField      = "secure_field_fallback"
	FallbackReasonUnverifiedTarget = "unverified_target_fallback"
	FallbackReasonNoMatch          = "no_matching_profile"
)

// AppProfile 定义用户显式配置的应用级转写/文本处理规则。
type AppProfile struct {
	ID        string    `json:"id"`
	BundleID  string    `json:"bundleId"`
	AppName   string    `json:"appName"`
	TextMode  string    `json:"textMode"` // raw / fast / smart / rewrite
	Language  string    `json:"language,omitempty"`
	VocabTag  string    `json:"vocabTag,omitempty"`
	Enabled   bool      `json:"enabled"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// ResolvedProfile 描述解析当前前台应用后的安全执行策略。
type ResolvedProfile struct {
	Matched        bool   `json:"matched"`
	ProfileID      string `json:"profileId,omitempty"`
	AppName        string `json:"appName,omitempty"`
	BundleID       string `json:"bundleId,omitempty"`
	TextMode       string `json:"textMode"`
	Language       string `json:"language,omitempty"`
	VocabTag       string `json:"vocabTag,omitempty"`
	UsesLLM        bool   `json:"usesLlm"`
	FallbackReason string `json:"fallbackReason,omitempty"`
}

type profilesStoreFile struct {
	Version   int          `json:"version"`
	Profiles  []AppProfile `json:"profiles"`
	UpdatedAt time.Time    `json:"updatedAt"`
}

// ProfileManager 管理应用 Profile 规则的 0600 原子持久化与安全解析。
type ProfileManager struct {
	mu       sync.RWMutex
	baseDir  string
	profiles []AppProfile
	nowFn    func() time.Time
}

// NewProfileManager 初始化应用 Profile 管理器。
func NewProfileManager(baseDir string) (*ProfileManager, error) {
	if strings.TrimSpace(baseDir) == "" {
		dir, err := DefaultConfigDir()
		if err != nil {
			return nil, err
		}
		baseDir = dir
	}
	if err := ensureSecureDir(baseDir); err != nil {
		return nil, err
	}
	pm := &ProfileManager{
		baseDir: baseDir,
		nowFn:   time.Now,
	}
	if err := pm.load(); err != nil {
		return nil, err
	}
	return pm, nil
}

// ListProfiles 返回所有应用 Profile 副本（按应用名与 BundleID 稳定排序）。
func (pm *ProfileManager) ListProfiles() []AppProfile {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	out := make([]AppProfile, len(pm.profiles))
	copy(out, pm.profiles)
	return out
}

// UpsertProfile 新增或更新一条应用 Profile 规则并原子持久化到 0600 文件。
func (pm *ProfileManager) UpsertProfile(in AppProfile) (AppProfile, error) {
	bundleID := strings.TrimSpace(in.BundleID)
	appName := strings.TrimSpace(in.AppName)
	if bundleID == "" && appName == "" {
		return AppProfile{}, errors.New("bundleId 和 appName 不能同时为空")
	}
	mode, ok := normalizeProfileTextMode(in.TextMode)
	if !ok {
		return AppProfile{}, fmt.Errorf("不支持的文本处理模式 %q，仅支持 raw/fast/smart/rewrite", in.TextMode)
	}
	now := pm.nowFn().UTC()
	item := AppProfile{
		ID:        strings.TrimSpace(in.ID),
		BundleID:  bundleID,
		AppName:   appName,
		TextMode:  mode,
		Language:  strings.TrimSpace(in.Language),
		VocabTag:  strings.TrimSpace(in.VocabTag),
		Enabled:   in.Enabled,
		UpdatedAt: now,
	}
	if item.AppName == "" {
		item.AppName = item.BundleID
	}

	pm.mu.Lock()
	defer pm.mu.Unlock()

	updatedIdx := -1
	for i, existing := range pm.profiles {
		if item.ID != "" && existing.ID == item.ID {
			updatedIdx = i
			break
		}
		if item.ID == "" && item.BundleID != "" && strings.EqualFold(existing.BundleID, item.BundleID) {
			item.ID = existing.ID
			updatedIdx = i
			break
		}
	}
	if item.ID == "" {
		item.ID = newID("prof_")
	}

	next := make([]AppProfile, len(pm.profiles))
	copy(next, pm.profiles)
	if updatedIdx >= 0 {
		next[updatedIdx] = item
	} else {
		next = append(next, item)
	}
	sortProfiles(next)

	if err := pm.persistLocked(next, now); err != nil {
		return AppProfile{}, err
	}
	pm.profiles = next
	return item, nil
}

// DeleteProfile 删除指定 ID 的应用 Profile。
func (pm *ProfileManager) DeleteProfile(id string) error {
	targetID := strings.TrimSpace(id)
	if targetID == "" {
		return errors.New("profile id 不能为空")
	}
	pm.mu.Lock()
	defer pm.mu.Unlock()

	next := make([]AppProfile, 0, len(pm.profiles))
	found := false
	for _, p := range pm.profiles {
		if p.ID == targetID {
			found = true
			continue
		}
		next = append(next, p)
	}
	if !found {
		return fmt.Errorf("未找到应用 Profile: %s", targetID)
	}
	if err := pm.persistLocked(next, pm.nowFn().UTC()); err != nil {
		return err
	}
	pm.profiles = next
	return nil
}

// ToggleProfile 启停指定 ID 的应用 Profile。
func (pm *ProfileManager) ToggleProfile(id string, enabled bool) (AppProfile, error) {
	targetID := strings.TrimSpace(id)
	if targetID == "" {
		return AppProfile{}, errors.New("profile id 不能为空")
	}
	pm.mu.Lock()
	defer pm.mu.Unlock()

	next := make([]AppProfile, len(pm.profiles))
	copy(next, pm.profiles)
	now := pm.nowFn().UTC()
	var updated AppProfile
	found := false
	for i := range next {
		if next[i].ID == targetID {
			next[i].Enabled = enabled
			next[i].UpdatedAt = now
			updated = next[i]
			found = true
			break
		}
	}
	if !found {
		return AppProfile{}, fmt.Errorf("未找到应用 Profile: %s", targetID)
	}
	if err := pm.persistLocked(next, now); err != nil {
		return AppProfile{}, err
	}
	pm.profiles = next
	return updated, nil
}

// ResolveProfile 根据前台目标安全解析应用 Profile。
// 当目标为空、未通过安全验证、属于密码框，或未命中启用规则时，一律强制回退默认 fast 模式。
func (pm *ProfileManager) ResolveProfile(target platform.TargetInfo) ResolvedProfile {
	if target.IsSecureField || strings.EqualFold(strings.TrimSpace(target.ElementSubrole), "AXSecureTextField") {
		return ResolvedProfile{
			Matched:        false,
			AppName:        target.AppName,
			BundleID:       target.BundleID,
			TextMode:       "fast",
			UsesLLM:        false,
			FallbackReason: FallbackReasonSecureField,
		}
	}
	if !target.Verified || (strings.TrimSpace(target.BundleID) == "" && strings.TrimSpace(target.AppName) == "") {
		return ResolvedProfile{
			Matched:        false,
			AppName:        target.AppName,
			BundleID:       target.BundleID,
			TextMode:       "fast",
			UsesLLM:        false,
			FallbackReason: FallbackReasonUnverifiedTarget,
		}
	}

	pm.mu.RLock()
	defer pm.mu.RUnlock()

	var matched *AppProfile
	if bundle := strings.TrimSpace(target.BundleID); bundle != "" {
		for i := range pm.profiles {
			p := &pm.profiles[i]
			if p.Enabled && p.BundleID != "" && strings.EqualFold(p.BundleID, bundle) {
				matched = p
				break
			}
		}
	}
	if matched == nil {
		if app := strings.TrimSpace(target.AppName); app != "" {
			for i := range pm.profiles {
				p := &pm.profiles[i]
				if p.Enabled && p.AppName != "" && strings.EqualFold(p.AppName, app) {
					matched = p
					break
				}
			}
		}
	}

	if matched == nil {
		return ResolvedProfile{
			Matched:        false,
			AppName:        target.AppName,
			BundleID:       target.BundleID,
			TextMode:       "fast",
			UsesLLM:        false,
			FallbackReason: FallbackReasonNoMatch,
		}
	}

	mode, ok := normalizeProfileTextMode(matched.TextMode)
	if !ok {
		mode = "fast"
	}
	return ResolvedProfile{
		Matched:   true,
		ProfileID: matched.ID,
		AppName:   matched.AppName,
		BundleID:  matched.BundleID,
		TextMode:  mode,
		Language:  matched.Language,
		VocabTag:  matched.VocabTag,
		UsesLLM:   mode == "smart" || mode == "rewrite",
	}
}

func (pm *ProfileManager) load() error {
	path := filepath.Join(pm.baseDir, profilesFileName)
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			pm.profiles = nil
			return nil
		}
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s 不是常规文件", profilesFileName)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var payload profilesStoreFile
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("解析 %s 失败: %w", profilesFileName, err)
	}
	out := make([]AppProfile, 0, len(payload.Profiles))
	for _, p := range payload.Profiles {
		mode, ok := normalizeProfileTextMode(p.TextMode)
		if !ok {
			mode = "fast"
		}
		p.TextMode = mode
		out = append(out, p)
	}
	sortProfiles(out)
	pm.profiles = out
	return nil
}

func (pm *ProfileManager) persistLocked(profiles []AppProfile, now time.Time) error {
	payload := profilesStoreFile{
		Version:   profilesFileVersion,
		Profiles:  profiles,
		UpdatedAt: now,
	}
	return writeJSONAtomic(filepath.Join(pm.baseDir, profilesFileName), payload)
}

func normalizeProfileTextMode(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "raw":
		return "raw", true
	case "fast":
		return "fast", true
	case "smart":
		return "smart", true
	case "rewrite":
		return "rewrite", true
	default:
		return "", false
	}
}

func sortProfiles(items []AppProfile) {
	sort.SliceStable(items, func(i, j int) bool {
		li := strings.ToLower(items[i].AppName)
		lj := strings.ToLower(items[j].AppName)
		if li != lj {
			return li < lj
		}
		return strings.ToLower(items[i].BundleID) < strings.ToLower(items[j].BundleID)
	})
}
