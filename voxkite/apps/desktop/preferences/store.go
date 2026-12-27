package preferences

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/ipadroid/voxkite/internal/wake"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	preferencesFileName = "preferences.json"
	vocabularyFileName  = "vocabulary.json"
	historyFileName     = "history.json"
)

// DefaultHistoryPruneInterval 是运行中定期清理过期本地历史的默认间隔。
const DefaultHistoryPruneInterval = time.Hour

type vocabularyStoreFile struct {
	Version   int              `json:"version"`
	Terms     []VocabularyTerm `json:"terms"`
	UpdatedAt time.Time        `json:"updatedAt"`
}

type historyStoreFile struct {
	Version int           `json:"version"`
	Config  HistoryConfig `json:"config"`
	Items   []HistoryItem `json:"items"`
}

// Manager 负责桌面端本地设置、个人词典与可选本地历史的线程安全持久化。
type Manager struct {
	mu      sync.RWMutex
	baseDir string

	prefs      Preferences
	terms      []VocabularyTerm
	historyCfg HistoryConfig
	history    []HistoryItem
	nowFn      func() time.Time

	// pruneStop/pruneDone 守护定期清理定时器；pruneErr 保存最近一次清理落盘失败（受 mu 保护）。
	pruneStop chan struct{}
	pruneDone chan struct{}
	pruneErr  error
}

// DefaultConfigDir 返回规范的桌面端配置目录（os.UserConfigDir()/VoxkiteDesktop）。
func DefaultConfigDir() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}
	return filepath.Join(root, AppConfigDirName), nil
}

// NewManager 初始化配置管理器；若 baseDir 为空则使用默认 UserConfigDir。
func NewManager(baseDir string) (*Manager, error) {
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

	m := &Manager{
		baseDir:    baseDir,
		prefs:      DefaultPreferences(),
		historyCfg: DefaultHistoryConfig(),
		nowFn:      time.Now,
	}

	if err := m.loadPreferences(); err != nil {
		return nil, err
	}
	if err := m.loadVocabulary(); err != nil {
		return nil, err
	}
	if err := m.loadHistory(); err != nil {
		return nil, err
	}
	return m, nil
}

// BaseDir 返回当前存储根目录。
func (m *Manager) BaseDir() string {
	return m.baseDir
}

// GetPreferences 返回当前配置的副本。
func (m *Manager) GetPreferences() Preferences {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.prefs
}

// SavePreferences 校验并原子保存配置；强制维持隐私边界（不保存原始音频、无遥测/云同步）。
func (m *Manager) SavePreferences(in Preferences) (Preferences, error) {
	normalized, err := normalizeAndValidatePreferences(in, m.nowFn().UTC())
	if err != nil {
		return Preferences{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// A settings draft may predate independent HUD or voice command changes.
	normalized.Dictation.VoiceCommandLanguage = m.prefs.Dictation.VoiceCommandLanguage
	normalized.Dictation.HUDStyle = m.prefs.Dictation.HUDStyle
	normalized.Dictation.VoiceCommands = m.prefs.Dictation.VoiceCommands
	normalized.Dictation.VoicePhrases = m.prefs.Dictation.VoicePhrases
	normalized.Dictation.WakeEnabled = m.prefs.Dictation.WakeEnabled
	// 旧偏好保存（缺 rewriteProtection 字段）不可误重置已选 balanced。
	if strings.TrimSpace(in.TextProcessing.RewriteProtection) == "" && m.prefs.TextProcessing.RewriteProtection != "" {
		normalized.TextProcessing.RewriteProtection = m.prefs.TextProcessing.RewriteProtection
	}
	if err := writeJSONAtomic(filepath.Join(m.baseDir, preferencesFileName), normalized); err != nil {
		return Preferences{}, err
	}
	m.prefs = normalized
	return m.prefs, nil
}

func validVoiceCommands(language string) bool {
	switch language {
	case "off", "zh", "en", "zh-en":
		return true
	}
	return false
}

// SetVoiceCommands atomically changes the next dictation's command language.
func (m *Manager) SetVoiceCommands(language string) error {
	if !validVoiceCommands(language) {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.prefs.Dictation.VoiceCommands == language {
		return nil
	}
	next := m.prefs
	next.Dictation.VoiceCommands = language
	if language != "off" {
		next.Dictation.VoiceCommandLanguage = language
	} else {
		next.Dictation.WakeEnabled = false
	}
	next.UpdatedAt = m.nowFn().UTC()
	if err := writeJSONAtomic(filepath.Join(m.baseDir, preferencesFileName), next); err != nil {
		return err
	}
	m.prefs = next
	return nil
}

// SetWakeEnabled persists consent separately from general preferences and language.
func (m *Manager) SetWakeEnabled(enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.prefs
	if enabled && next.Dictation.VoiceCommands == "off" {
		return ErrInvalidArgument
	}
	if next.Dictation.WakeEnabled == enabled {
		return nil
	}
	next.Dictation.WakeEnabled = enabled
	next.UpdatedAt = m.nowFn().UTC()
	if err := writeJSONAtomic(filepath.Join(m.baseDir, preferencesFileName), next); err != nil {
		return err
	}
	m.prefs = next
	return nil
}

// SetVoicePhrases saves all six phrases together without changing microphone consent.
func (m *Manager) SetVoicePhrases(p wake.Phrases) error {
	if p.Validate() != nil {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.prefs
	next.Dictation.VoicePhrases = p
	next.UpdatedAt = m.nowFn().UTC()
	if err := writeJSONAtomic(filepath.Join(m.baseDir, preferencesFileName), next); err != nil {
		return err
	}
	m.prefs = next
	return nil
}

func validHUDStyle(style string) bool {
	switch style {
	case "capsule", "ink", "frost", "blue":
		return true
	}
	return false
}

// SetHUDStyle updates only the overlay without applying unrelated preferences.
func (m *Manager) SetHUDStyle(style string) error {
	if !validHUDStyle(style) {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.prefs
	next.Dictation.HUDStyle = style
	if err := writeJSONAtomic(filepath.Join(m.baseDir, preferencesFileName), next); err != nil {
		return err
	}
	m.prefs = next
	return nil
}

// ListTerms 按查询关键词过滤并返回词典列表（空 query 返回全部）。
func (m *Manager) ListTerms(query string) []VocabularyTerm {
	m.mu.RLock()
	defer m.mu.RUnlock()

	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]VocabularyTerm, 0, len(m.terms))
	for _, t := range m.terms {
		if q != "" {
			if !strings.Contains(strings.ToLower(t.Source), q) &&
				!strings.Contains(strings.ToLower(t.Target), q) &&
				!strings.Contains(strings.ToLower(t.Scope), q) &&
				!strings.Contains(strings.ToLower(t.Note), q) {
				continue
			}
		}
		out = append(out, t)
	}
	return out
}

// UpsertTerm 新增或更新一条个人词典条目，执行长度、总量与同 Scope 冲突校验。
func (m *Manager) UpsertTerm(in VocabularyTerm) (VocabularyTerm, error) {
	source := strings.TrimSpace(in.Source)
	target := strings.TrimSpace(in.Target)
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = GlobalScope
	}
	note := strings.TrimSpace(in.Note)

	if source == "" {
		return VocabularyTerm{}, fmt.Errorf("%w: 常见误识别（source）不能为空", ErrInvalidArgument)
	}
	if target == "" {
		return VocabularyTerm{}, fmt.Errorf("%w: 正确词汇（target）不能为空", ErrInvalidArgument)
	}
	if n := utf8.RuneCountInString(source); n > MaxTermLength {
		return VocabularyTerm{}, fmt.Errorf("%w: source 长度 %d 超过上限 %d runes", ErrInvalidArgument, n, MaxTermLength)
	}
	if n := utf8.RuneCountInString(target); n > MaxTermLength {
		return VocabularyTerm{}, fmt.Errorf("%w: target 长度 %d 超过上限 %d runes", ErrInvalidArgument, n, MaxTermLength)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.nowFn().UTC()
	candidateKey := termDedupeKey(scope, source, in.CaseSensitive)

	existingIdx := -1
	for i, t := range m.terms {
		if in.ID != "" && t.ID == in.ID {
			existingIdx = i
			continue
		}
		if termDedupeKey(t.Scope, t.Source, t.CaseSensitive || in.CaseSensitive) == candidateKey ||
			termDedupeKey(t.Scope, t.Source, false) == termDedupeKey(scope, source, false) && (!t.CaseSensitive || !in.CaseSensitive) {
			return VocabularyTerm{}, fmt.Errorf("%w: 词条 %q 在作用域 %q 中已存在", ErrConflict, source, scope)
		}
	}

	if existingIdx == -1 && len(m.terms) >= MaxVocabularyEntries {
		return VocabularyTerm{}, fmt.Errorf("%w: 词典条目已达上限 %d", ErrInvalidArgument, MaxVocabularyEntries)
	}

	var saved VocabularyTerm
	nextTerms := make([]VocabularyTerm, len(m.terms))
	copy(nextTerms, m.terms)

	if existingIdx >= 0 {
		prev := nextTerms[existingIdx]
		saved = VocabularyTerm{
			ID:            prev.ID,
			Source:        source,
			Target:        target,
			Scope:         scope,
			CaseSensitive: in.CaseSensitive,
			Enabled:       in.Enabled,
			Note:          note,
			CreatedAt:     prev.CreatedAt,
			UpdatedAt:     now,
		}
		nextTerms[existingIdx] = saved
	} else {
		id := in.ID
		if id == "" {
			id = newID("term")
		}
		saved = VocabularyTerm{
			ID:            id,
			Source:        source,
			Target:        target,
			Scope:         scope,
			CaseSensitive: in.CaseSensitive,
			Enabled:       in.Enabled,
			Note:          note,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		nextTerms = append([]VocabularyTerm{saved}, nextTerms...)
	}

	if err := m.persistVocabularyLocked(nextTerms, now); err != nil {
		return VocabularyTerm{}, err
	}
	m.terms = nextTerms
	return saved, nil
}

// DeleteTerm 按 ID 删除个人词典条目。
func (m *Manager) DeleteTerm(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: id 不能为空", ErrInvalidArgument)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	idx := -1
	for i, t := range m.terms {
		if t.ID == id {
			idx = i
			break
		}
	}
	if idx == -1 {
		return fmt.Errorf("%w: 未找到词条 %s", ErrNotFound, id)
	}

	next := make([]VocabularyTerm, 0, len(m.terms)-1)
	next = append(next, m.terms[:idx]...)
	next = append(next, m.terms[idx+1:]...)

	if err := m.persistVocabularyLocked(next, m.nowFn().UTC()); err != nil {
		return err
	}
	m.terms = next
	return nil
}

// ToggleTerm 启用或停用指定词典条目。
func (m *Manager) ToggleTerm(id string, enabled bool) (VocabularyTerm, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return VocabularyTerm{}, fmt.Errorf("%w: id 不能为空", ErrInvalidArgument)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	idx := -1
	for i, t := range m.terms {
		if t.ID == id {
			idx = i
			break
		}
	}
	if idx == -1 {
		return VocabularyTerm{}, fmt.Errorf("%w: 未找到词条 %s", ErrNotFound, id)
	}

	next := make([]VocabularyTerm, len(m.terms))
	copy(next, m.terms)
	now := m.nowFn().UTC()
	next[idx].Enabled = enabled
	next[idx].UpdatedAt = now

	if err := m.persistVocabularyLocked(next, now); err != nil {
		return VocabularyTerm{}, err
	}
	m.terms = next
	return next[idx], nil
}

// ExportVocabularyRules 导出所有已启用的词典规则，供 D05/D06 实时生效。
func (m *Manager) ExportVocabularyRules() []VocabRule {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return filterEnabledRules(m.terms)
}

// ApplyEnabledTerms 对文本执行确定性词典替换（仅生效已启用词条）。
func (m *Manager) ApplyEnabledTerms(text string, scope string) (string, []VocabChange) {
	rules := m.ExportVocabularyRules()
	return applyVocabularyRules(rules, text, scope)
}

// GetHistoryConfig 返回本地历史开关与保留策略配置。
func (m *Manager) GetHistoryConfig() HistoryConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.historyCfg
}

// SetHistoryEnabled 切换本地历史开关；当 clearExisting=true 时立即清空已有历史。
func (m *Manager) SetHistoryEnabled(enabled bool, clearExisting bool) (HistoryConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	nextCfg := m.historyCfg
	nextCfg.Enabled = enabled
	nextCfg.UpdatedAt = m.nowFn().UTC()

	nextItems := m.history
	if clearExisting {
		nextItems = nil
	}

	if err := m.persistHistoryLocked(nextCfg, nextItems); err != nil {
		return HistoryConfig{}, err
	}
	m.historyCfg = nextCfg
	m.history = nextItems
	return m.historyCfg, nil
}

// SetHistoryRetention 更新本地历史保留期（天）与最大条数，并立即裁剪过期数据。
func (m *Manager) SetHistoryRetention(retentionDays int, maxEntries int) (HistoryConfig, error) {
	if retentionDays < 0 || retentionDays > 3650 {
		return HistoryConfig{}, fmt.Errorf("%w: retentionDays 必须在 0 到 3650 之间", ErrInvalidArgument)
	}
	if maxEntries <= 0 || maxEntries > 10000 {
		return HistoryConfig{}, fmt.Errorf("%w: maxEntries 必须在 1 到 10000 之间", ErrInvalidArgument)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.nowFn().UTC()

	// 延长期限（含改为永久）之前必须先按旧期限清理并原子落盘，
	// 已过期条目绝不能因新期限更宽而复活；清理落盘失败时保持旧配置并返回可见错误。
	if _, err := m.pruneExpiredLocked(now); err != nil {
		return HistoryConfig{}, err
	}

	nextCfg := m.historyCfg
	nextCfg.RetentionDays = retentionDays
	nextCfg.MaxEntries = maxEntries
	nextCfg.UpdatedAt = now

	pruned := pruneHistory(m.history, nextCfg, now)
	if err := m.persistHistoryLocked(nextCfg, pruned); err != nil {
		return HistoryConfig{}, err
	}
	m.historyCfg = nextCfg
	m.history = pruned
	m.pruneErr = nil
	return m.historyCfg, nil
}

// PruneExpiredHistory 按当前保留期限立即清理过期本地历史并原子落盘；
// 无过期条目时不写盘。落盘失败返回可见错误，内存中已过期条目仍被移除（不得复活）。
func (m *Manager) PruneExpiredHistory() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, err := m.pruneExpiredLocked(m.nowFn().UTC())
	return err
}

// HistoryCleanupError 返回最近一次过期清理落盘失败（成功清理后为 nil），供上层展示。
func (m *Manager) HistoryCleanupError() error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.pruneErr
}

// StartHistoryPruner 启动运行中定期清理定时器（重复调用无操作）。
func (m *Manager) StartHistoryPruner(interval time.Duration) {
	if interval <= 0 {
		interval = DefaultHistoryPruneInterval
	}
	m.mu.Lock()
	if m.pruneStop != nil {
		m.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	m.pruneStop = stop
	m.pruneDone = done
	m.mu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				_ = m.PruneExpiredHistory()
			}
		}
	}()
}

// StopHistoryPruner 停止定期清理定时器并等待协程退出（可重复调用）。
func (m *Manager) StopHistoryPruner() {
	m.mu.Lock()
	stop := m.pruneStop
	done := m.pruneDone
	m.pruneStop = nil
	m.pruneDone = nil
	m.mu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
}

// pruneExpiredLocked 按当前期限清理过期条目；有变化时以当前配置原子落盘。
// 落盘失败时内存仍移除过期条目（fail-closed，防复活），错误同时记入 pruneErr 并返回。
func (m *Manager) pruneExpiredLocked(now time.Time) (bool, error) {
	pruned := pruneHistory(m.history, m.historyCfg, now)
	if len(pruned) == len(m.history) && m.pruneErr == nil {
		return false, nil
	}
	if err := m.persistHistoryLocked(m.historyCfg, pruned); err != nil {
		m.history = pruned
		m.pruneErr = err
		return true, err
	}
	m.history = pruned
	m.pruneErr = nil
	return true, nil
}

// AppendHistory 记录一条文本历史；当历史功能关闭时严格不落盘，直接返回 Skipped=true。
func (m *Manager) AppendHistory(req AppendHistoryRequest) (AppendHistoryResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.historyCfg.Enabled {
		return AppendHistoryResult{
			Saved:   false,
			Skipped: true,
			Reason:  "history_disabled",
		}, nil
	}

	text := strings.TrimSpace(req.Text)
	if text == "" {
		return AppendHistoryResult{
			Saved:   false,
			Skipped: true,
			Reason:  "empty_text",
		}, nil
	}

	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = DefaultTextMode
	}
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = "dictation"
	}
	status := strings.TrimSpace(req.Status)
	if status == "" {
		status = "completed"
	}

	now := m.nowFn().UTC()
	// 写入前先按当前期限清理过期条目，落盘失败时可见失败且不写入新条目。
	if _, err := m.pruneExpiredLocked(now); err != nil {
		return AppendHistoryResult{}, err
	}
	item := HistoryItem{
		ID:        newID("hist"),
		Text:      text,
		Mode:      mode,
		Source:    source,
		Status:    status,
		TargetApp: strings.TrimSpace(req.TargetApp),
		CreatedAt: now,
	}

	nextItems := make([]HistoryItem, 0, len(m.history)+1)
	nextItems = append(nextItems, item)
	nextItems = append(nextItems, m.history...)
	nextItems = pruneHistory(nextItems, m.historyCfg, now)

	if err := m.persistHistoryLocked(m.historyCfg, nextItems); err != nil {
		return AppendHistoryResult{}, err
	}
	m.history = nextItems
	return AppendHistoryResult{
		Saved:   true,
		Skipped: false,
		Item:    &item,
	}, nil
}

// SearchHistory 搜索本地文本历史，按时间倒序返回。
func (m *Manager) SearchHistory(query string) []HistoryItem {
	m.mu.RLock()
	defer m.mu.RUnlock()

	now := m.nowFn().UTC()
	valid := pruneHistory(m.history, m.historyCfg, now)
	q := strings.ToLower(strings.TrimSpace(query))

	out := make([]HistoryItem, 0, len(valid))
	for _, item := range valid {
		if q != "" {
			if !strings.Contains(strings.ToLower(item.Text), q) &&
				!strings.Contains(strings.ToLower(item.Mode), q) &&
				!strings.Contains(strings.ToLower(item.Source), q) &&
				!strings.Contains(strings.ToLower(item.TargetApp), q) {
				continue
			}
		}
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// DeleteHistoryItem 按 ID 删除单条本地历史。
func (m *Manager) DeleteHistoryItem(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("%w: id 不能为空", ErrInvalidArgument)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	idx := -1
	for i, item := range m.history {
		if item.ID == id {
			idx = i
			break
		}
	}
	if idx == -1 {
		return fmt.Errorf("%w: 未找到历史记录 %s", ErrNotFound, id)
	}

	next := make([]HistoryItem, 0, len(m.history)-1)
	next = append(next, m.history[:idx]...)
	next = append(next, m.history[idx+1:]...)

	if err := m.persistHistoryLocked(m.historyCfg, next); err != nil {
		return err
	}
	m.history = next
	return nil
}

// ClearHistory 彻底清除全部本地历史记录。
func (m *Manager) ClearHistory() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.persistHistoryLocked(m.historyCfg, nil); err != nil {
		return err
	}
	m.history = nil
	return nil
}

func (m *Manager) loadPreferences() error {
	path := filepath.Join(m.baseDir, preferencesFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read preferences: %w", err)
	}
	var parsed Preferences
	if err := json.Unmarshal(data, &parsed); err != nil {
		return fmt.Errorf("parse preferences: %w", err)
	}
	normalized, err := normalizeAndValidatePreferences(parsed, m.nowFn().UTC())
	if err != nil {
		return err
	}
	m.prefs = normalized
	return nil
}

func (m *Manager) loadVocabulary() error {
	path := filepath.Join(m.baseDir, vocabularyFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read vocabulary: %w", err)
	}
	var parsed vocabularyStoreFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return fmt.Errorf("parse vocabulary: %w", err)
	}
	m.terms = parsed.Terms
	return nil
}

func (m *Manager) loadHistory() error {
	path := filepath.Join(m.baseDir, historyFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read history: %w", err)
	}
	var parsed historyStoreFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return fmt.Errorf("parse history: %w", err)
	}
	if parsed.Config.MaxEntries <= 0 {
		parsed.Config.MaxEntries = DefaultMaxHistoryEntries
	}
	if parsed.Config.RetentionDays < 0 {
		parsed.Config.RetentionDays = DefaultRetentionDays
	}
	m.historyCfg = parsed.Config
	// 启动按旧期限清理过期条目并原子落盘，落盘失败时启动失败（fail-closed，绝不让过期数据在盘上滞留待复活）。
	pruned := pruneHistory(parsed.Items, m.historyCfg, m.nowFn().UTC())
	m.history = pruned
	m.pruneErr = nil
	if len(pruned) != len(parsed.Items) {
		if err := m.persistHistoryLocked(m.historyCfg, pruned); err != nil {
			m.pruneErr = err
			return fmt.Errorf("prune expired history on load: %w", err)
		}
	}
	return nil
}

func (m *Manager) persistVocabularyLocked(terms []VocabularyTerm, now time.Time) error {
	payload := vocabularyStoreFile{
		Version:   1,
		Terms:     terms,
		UpdatedAt: now,
	}
	return writeJSONAtomic(filepath.Join(m.baseDir, vocabularyFileName), payload)
}

func (m *Manager) persistHistoryLocked(cfg HistoryConfig, items []HistoryItem) error {
	if items == nil {
		items = []HistoryItem{}
	}
	payload := historyStoreFile{
		Version: 1,
		Config:  cfg,
		Items:   items,
	}
	return writeJSONAtomic(filepath.Join(m.baseDir, historyFileName), payload)
}

func normalizeAndValidatePreferences(in Preferences, now time.Time) (Preferences, error) {
	def := DefaultPreferences()
	out := in
	switch out.Audio.LLMModel {
	case "", "qwen3-0.6b-q4-k-m", "qwen3.5-0.8b-q4-k-m", "qwen2.5-0.5b-instruct-q4-k-m", "qwen3-0.6b-q8_0":
	default:
		return Preferences{}, fmt.Errorf("%w: 不支持的润色模型", ErrInvalidArgument)
	}
	switch out.Audio.CaptionPunctuation {
	case "":
		out.Audio.CaptionPunctuation = def.Audio.CaptionPunctuation
	case CaptionPunctuationRaw, CaptionPunctuationAuto, CaptionPunctuationAccurate:
	default:
		return Preferences{}, fmt.Errorf("%w: 不支持的字幕标点策略 %q", ErrInvalidArgument, out.Audio.CaptionPunctuation)
	}
	for _, id := range []string{out.Audio.CaptionModel, out.Audio.ASRModel, out.Audio.DictationModel, out.Audio.TTSModel} {
		if len(id) > 160 || strings.ContainsAny(id, "/\\\n\r\t ") || id == "." || id == ".." {
			return Preferences{}, fmt.Errorf("%w: 无效模型", ErrInvalidArgument)
		}
	}
	if out.Version == 0 {
		out.Version = def.Version
	}

	switch out.General.Language {
	case "":
		out.General.Language = def.General.Language
	case "zh-CN", "en":
	default:
		return Preferences{}, fmt.Errorf("%w: 不支持的语言 %q", ErrInvalidArgument, out.General.Language)
	}

	switch out.General.Theme {
	case "":
		out.General.Theme = def.General.Theme
	case "light", "system":
	default:
		return Preferences{}, fmt.Errorf("%w: 不支持的主题 %q", ErrInvalidArgument, out.General.Theme)
	}

	// 字体大小未设置或超出合法范围 [15, 22] 时回退默认 17px
	if out.General.FontSize < MinFontSize || out.General.FontSize > MaxFontSize {
		out.General.FontSize = DefaultFontSize
	}

	// 自定义本地服务端口：0 表示使用默认 9981，非 0 须在 [1024, 65535]
	if out.General.ServicePort != 0 && (out.General.ServicePort < MinServicePort || out.General.ServicePort > MaxServicePort) {
		return Preferences{}, fmt.Errorf("%w: 服务端口须为 0 或位于 %d–%d 之间", ErrInvalidArgument, MinServicePort, MaxServicePort)
	}

	switch out.Performance.Profile {
	case "":
		out.Performance.Profile = def.Performance.Profile
	case "eco", "balanced":
	default:
		return Preferences{}, fmt.Errorf("%w: 不支持的性能模式 %q", ErrInvalidArgument, out.Performance.Profile)
	}

	if out.Performance.IdleUnloadSeconds < 0 {
		return Preferences{}, fmt.Errorf("%w: idleUnloadSeconds 不能为负数", ErrInvalidArgument)
	}
	// 启用空闲卸载时秒数必须为正；0 表示未设置，回退默认 300 秒（Core 配置要求 > 0）。
	if out.Performance.IdleUnloadEnabled && out.Performance.IdleUnloadSeconds == 0 {
		out.Performance.IdleUnloadSeconds = DefaultIdleUnloadSeconds
	}

	switch out.TextProcessing.DefaultMode {
	case "":
		out.TextProcessing.DefaultMode = def.TextProcessing.DefaultMode
	case "raw", "fast", "smart", "rewrite":
	default:
		return Preferences{}, fmt.Errorf("%w: 不支持的文本处理模式 %q", ErrInvalidArgument, out.TextProcessing.DefaultMode)
	}

	out.TextProcessing.RewriteProtection = strings.TrimSpace(out.TextProcessing.RewriteProtection)
	switch out.TextProcessing.RewriteProtection {
	case "":
		out.TextProcessing.RewriteProtection = def.TextProcessing.RewriteProtection
	case RewriteProtectionStrict, RewriteProtectionBalanced, RewriteProtectionOff:
	default:
		return Preferences{}, fmt.Errorf("%w: 不支持的智能改写保护策略 %q", ErrInvalidArgument, out.TextProcessing.RewriteProtection)
	}

	if out.Dictation.VoicePhrases.Validate() != nil {
		out.Dictation.VoicePhrases = wake.Defaults()
		out.Dictation.WakeEnabled = false
	}
	if !validVoiceCommands(out.Dictation.VoiceCommands) {
		out.Dictation.VoiceCommands = "off"
	}
	if out.Dictation.VoiceCommands == "off" {
		out.Dictation.WakeEnabled = false
	}
	if out.Dictation.VoiceCommands != "off" {
		out.Dictation.VoiceCommandLanguage = out.Dictation.VoiceCommands
	} else if lang := out.Dictation.VoiceCommandLanguage; lang == "off" || !validVoiceCommands(lang) {
		out.Dictation.VoiceCommandLanguage = def.Dictation.VoiceCommandLanguage
	}
	if !validHUDStyle(out.Dictation.HUDStyle) {
		out.Dictation.HUDStyle = def.Dictation.HUDStyle
	}
	if strings.TrimSpace(out.Dictation.PTTHotkey) == "" {
		out.Dictation.PTTHotkey = def.Dictation.PTTHotkey
	}
	if strings.TrimSpace(out.Dictation.ToggleHotkey) == "" {
		out.Dictation.ToggleHotkey = def.Dictation.ToggleHotkey
	}
	out.General.ModelCacheDir = strings.TrimSpace(out.General.ModelCacheDir)
	if out.General.ModelCacheDir != "" {
		out.General.ModelCacheDir = filepath.Clean(out.General.ModelCacheDir)
	}
	out.General.AutoLoadModels = sanitizeStringSlice(out.General.AutoLoadModels)

	// 强制隐私边界：绝不保存原始音频、绝不开启遥测与云同步。
	out.Privacy.SaveAudio = false
	out.Privacy.TelemetryEnabled = false
	out.Privacy.CloudSyncEnabled = false
	out.UpdatedAt = now
	return out, nil
}

func filterEnabledRules(terms []VocabularyTerm) []VocabRule {
	rules := make([]VocabRule, 0, len(terms))
	for _, t := range terms {
		if !t.Enabled {
			continue
		}
		scope := t.Scope
		if scope == "" {
			scope = GlobalScope
		}
		rules = append(rules, VocabRule{
			Source:        t.Source,
			Target:        t.Target,
			Scope:         scope,
			CaseSensitive: t.CaseSensitive,
		})
	}
	return rules
}

func termDedupeKey(scope, source string, caseSensitive bool) string {
	if scope == "" {
		scope = GlobalScope
	}
	if caseSensitive {
		return scope + "\x00" + source
	}
	return scope + "\x00" + strings.ToLower(source)
}

func pruneHistory(items []HistoryItem, cfg HistoryConfig, now time.Time) []HistoryItem {
	if len(items) == 0 {
		return nil
	}
	var cutoff time.Time
	if cfg.RetentionDays > 0 {
		cutoff = now.Add(-time.Duration(cfg.RetentionDays) * 24 * time.Hour)
	}
	out := make([]HistoryItem, 0, len(items))
	for _, item := range items {
		if !cutoff.IsZero() && item.CreatedAt.Before(cutoff) {
			continue
		}
		out = append(out, item)
		if cfg.MaxEntries > 0 && len(out) >= cfg.MaxEntries {
			break
		}
	}
	return out
}

func ensureSecureDir(dir string) error {
	if err := os.MkdirAll(dir, DirPermission); err != nil {
		return fmt.Errorf("create config dir %s: %w", dir, err)
	}
	if err := os.Chmod(dir, DirPermission); err != nil {
		return fmt.Errorf("chmod config dir %s: %w", dir, err)
	}
	return nil
}

// writeJSONAtomic 通过同目录临时文件 + Sync + Rename 原子写入 JSON，并强制文件权限 0600。
func writeJSONAtomic(targetPath string, value any) error {
	dir := filepath.Dir(targetPath)
	if err := ensureSecureDir(dir); err != nil {
		return err
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal json: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(FilePermission); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("rename temp file: %w", err)
	}
	if err := os.Chmod(targetPath, FilePermission); err != nil {
		return fmt.Errorf("chmod target file: %w", err)
	}
	cleanup = false
	return nil
}

func newID(prefix string) string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return fmt.Sprintf("%s-%s", prefix, hex.EncodeToString(buf[:]))
}

// sanitizeStringSlice 对字符串切片执行去空白、过滤空值与保序去重。
func sanitizeStringSlice(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
