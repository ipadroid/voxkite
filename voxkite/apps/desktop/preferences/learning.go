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
	"unicode/utf8"
)

const (
	learningFileName    = "learning_state.json"
	learningFileVersion = 1

	// DefaultLearningMaxEntries 默认最大已学习词条数。
	DefaultLearningMaxEntries = 200
	// DefaultLearningMaxCandidates 默认最大待审核候选数。
	DefaultLearningMaxCandidates = 100
	// DefaultLearningRetentionDays 默认 TTL 保留天数。
	DefaultLearningRetentionDays = 30
	// DefaultLearningMinOccurrences 默认自动晋升所需的重复纠错次数。
	DefaultLearningMinOccurrences = 2
)

// LearningConfig 描述自动词汇学习与上下文感知的持久化配置（默认全部关闭）。
type LearningConfig struct {
	AutoLearnEnabled    bool      `json:"autoLearnEnabled"`
	ContextAwareEnabled bool      `json:"contextAwareEnabled"`
	MaxEntries          int       `json:"maxEntries"`
	MaxCandidates       int       `json:"maxCandidates"`
	RetentionDays       int       `json:"retentionDays"`
	MinOccurrences      int       `json:"minOccurrences"`
	UpdatedAt           time.Time `json:"updatedAt,omitempty"`
}

// DefaultLearningConfig 返回严格默认关闭的 D14 配置。
func DefaultLearningConfig() LearningConfig {
	return LearningConfig{
		AutoLearnEnabled:    false,
		ContextAwareEnabled: false,
		MaxEntries:          DefaultLearningMaxEntries,
		MaxCandidates:       DefaultLearningMaxCandidates,
		RetentionDays:       DefaultLearningRetentionDays,
		MinOccurrences:      DefaultLearningMinOccurrences,
	}
}

// LearningCandidate 表示待用户审核或累积观察中的词汇纠错候选。
type LearningCandidate struct {
	ID          string    `json:"id"`
	Original    string    `json:"original"`
	Corrected   string    `json:"corrected"`
	SourceApp   string    `json:"sourceApp"`
	BundleID    string    `json:"bundleId,omitempty"`
	Occurrences int       `json:"occurrences"`
	FirstSeenAt time.Time `json:"firstSeenAt"`
	LastSeenAt  time.Time `json:"lastSeenAt"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

// LearnedTerm 表示已采纳并联动个人词典的已学习词条。
type LearnedTerm struct {
	ID           string    `json:"id"`
	VocabTermID  string    `json:"vocabTermId,omitempty"`
	Original     string    `json:"original"`
	Corrected    string    `json:"corrected"`
	SourceApp    string    `json:"sourceApp"`
	BundleID     string    `json:"bundleId,omitempty"`
	Occurrences  int       `json:"occurrences"`
	Enabled      bool      `json:"enabled"`
	AutoPromoted bool      `json:"autoPromoted"`
	AdoptedAt    time.Time `json:"adoptedAt"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

// RevokedEntry 表示已撤销或已忽略词条的短期防重复黑名单记录。
type RevokedEntry struct {
	Key       string    `json:"key"`
	Original  string    `json:"original"`
	Corrected string    `json:"corrected"`
	RevokedAt time.Time `json:"revokedAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// LearningState 为返回给服务与前端的完整学习状态快照。
type LearningState struct {
	Config       LearningConfig      `json:"config"`
	Candidates   []LearningCandidate `json:"candidates"`
	Learned      []LearnedTerm       `json:"learned"`
	RevokedCount int                 `json:"revokedCount"`
	UpdatedAt    time.Time           `json:"updatedAt"`
}

type learningStoreFile struct {
	Version    int                 `json:"version"`
	Config     LearningConfig      `json:"config"`
	Candidates []LearningCandidate `json:"candidates"`
	Learned    []LearnedTerm       `json:"learned"`
	Revoked    []RevokedEntry      `json:"revoked"`
	UpdatedAt  time.Time           `json:"updatedAt"`
}

// LearningManager 管理自动词汇学习配置、候选池、已学习词条与撤销黑名单的 0600 原子持久化。
type LearningManager struct {
	mu         sync.RWMutex
	baseDir    string
	config     LearningConfig
	candidates []LearningCandidate
	learned    []LearnedTerm
	revoked    []RevokedEntry
	updatedAt  time.Time
	nowFn      func() time.Time
}

// NewLearningManager 初始化学习状态管理器并加载磁盘数据。
func NewLearningManager(baseDir string) (*LearningManager, error) {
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
	lm := &LearningManager{
		baseDir: baseDir,
		config:  DefaultLearningConfig(),
		nowFn:   time.Now,
	}
	if err := lm.load(); err != nil {
		return nil, err
	}
	return lm, nil
}

// GetState 清理过期记录后返回当前学习状态快照。
func (lm *LearningManager) GetState() LearningState {
	lm.mu.Lock()
	defer lm.mu.Unlock()

	now := lm.nowFn().UTC()
	if lm.pruneExpiredLocked(now) {
		_ = lm.persistLocked(now)
	}
	return lm.snapshotLocked()
}

// UpdateConfig 校验并持久化学习与上下文配置。
func (lm *LearningManager) UpdateConfig(cfg LearningConfig) (LearningConfig, error) {
	normalized, err := normalizeLearningConfig(cfg)
	if err != nil {
		return LearningConfig{}, err
	}
	lm.mu.Lock()
	defer lm.mu.Unlock()

	now := lm.nowFn().UTC()
	normalized.UpdatedAt = now
	lm.config = normalized
	lm.pruneExpiredLocked(now)
	lm.trimCapacityLocked()
	if err := lm.persistLocked(now); err != nil {
		return LearningConfig{}, err
	}
	return lm.config, nil
}

// RecordCandidate 记录一次经安全校验后的纠错对；若达到 MinOccurrences 则自动晋升。
func (lm *LearningManager) RecordCandidate(original, corrected, sourceApp, bundleID string) (LearningCandidate, *LearnedTerm, bool, error) {
	orig := strings.TrimSpace(original)
	corr := strings.TrimSpace(corrected)
	if orig == "" || corr == "" || orig == corr {
		return LearningCandidate{}, nil, false, nil
	}

	lm.mu.Lock()
	defer lm.mu.Unlock()

	if !lm.config.AutoLearnEnabled {
		return LearningCandidate{}, nil, false, nil
	}

	now := lm.nowFn().UTC()
	lm.pruneExpiredLocked(now)

	pairKey := makePairKey(orig, corr)
	if lm.isRevokedLocked(pairKey) || lm.isAlreadyLearnedLocked(pairKey) {
		return LearningCandidate{}, nil, false, nil
	}

	ttl := time.Duration(lm.config.RetentionDays) * 24 * time.Hour
	expiresAt := now.Add(ttl)
	app := strings.TrimSpace(sourceApp)
	if app == "" {
		app = strings.TrimSpace(bundleID)
	}

	idx := -1
	for i := range lm.candidates {
		if makePairKey(lm.candidates[i].Original, lm.candidates[i].Corrected) == pairKey {
			idx = i
			break
		}
	}

	var cand LearningCandidate
	if idx >= 0 {
		lm.candidates[idx].Occurrences++
		lm.candidates[idx].LastSeenAt = now
		lm.candidates[idx].ExpiresAt = expiresAt
		if app != "" {
			lm.candidates[idx].SourceApp = app
		}
		if bundleID != "" {
			lm.candidates[idx].BundleID = strings.TrimSpace(bundleID)
		}
		cand = lm.candidates[idx]
	} else {
		cand = LearningCandidate{
			ID:          newID("lc_"),
			Original:    orig,
			Corrected:   corr,
			SourceApp:   app,
			BundleID:    strings.TrimSpace(bundleID),
			Occurrences: 1,
			FirstSeenAt: now,
			LastSeenAt:  now,
			ExpiresAt:   expiresAt,
		}
		lm.candidates = append(lm.candidates, cand)
		idx = len(lm.candidates) - 1
	}

	var promoted *LearnedTerm
	// 单字原词（1 个 Unicode 码点）不自动晋升，避免误替换其他包含该字的词，需手动确认。
	if utf8.RuneCountInString(orig) > 1 && cand.Occurrences >= lm.config.MinOccurrences {
		term := LearnedTerm{
			ID:           newID("lt_"),
			Original:     cand.Original,
			Corrected:    cand.Corrected,
			SourceApp:    cand.SourceApp,
			BundleID:     cand.BundleID,
			Occurrences:  cand.Occurrences,
			Enabled:      true,
			AutoPromoted: true,
			AdoptedAt:    now,
			ExpiresAt:    expiresAt,
		}
		lm.candidates = append(lm.candidates[:idx], lm.candidates[idx+1:]...)
		lm.learned = append(lm.learned, term)
		promoted = &term
	}

	lm.trimCapacityLocked()
	if err := lm.persistLocked(now); err != nil {
		return LearningCandidate{}, nil, false, err
	}
	return cand, promoted, true, nil
}

// AdoptCandidate 手动采纳候选词条并移入已学习列表。
func (lm *LearningManager) AdoptCandidate(candidateID string, vocabTermID string) (LearnedTerm, error) {
	id := strings.TrimSpace(candidateID)
	if id == "" {
		return LearnedTerm{}, fmt.Errorf("%w: candidateId 不能为空", ErrInvalidArgument)
	}

	lm.mu.Lock()
	defer lm.mu.Unlock()

	now := lm.nowFn().UTC()
	lm.pruneExpiredLocked(now)

	idx := -1
	for i, c := range lm.candidates {
		if c.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return LearnedTerm{}, fmt.Errorf("%w: 候选词条不存在 %s", ErrNotFound, id)
	}

	cand := lm.candidates[idx]
	ttl := time.Duration(lm.config.RetentionDays) * 24 * time.Hour
	term := LearnedTerm{
		ID:           newID("lt_"),
		VocabTermID:  strings.TrimSpace(vocabTermID),
		Original:     cand.Original,
		Corrected:    cand.Corrected,
		SourceApp:    cand.SourceApp,
		BundleID:     cand.BundleID,
		Occurrences:  cand.Occurrences,
		Enabled:      true,
		AutoPromoted: false,
		AdoptedAt:    now,
		ExpiresAt:    now.Add(ttl),
	}
	lm.candidates = append(lm.candidates[:idx], lm.candidates[idx+1:]...)
	lm.learned = append(lm.learned, term)
	lm.trimCapacityLocked()
	if err := lm.persistLocked(now); err != nil {
		return LearnedTerm{}, err
	}
	return term, nil
}

// BindVocabTermID 为已学习词条关联个人词典条目 ID，以便撤销时联动删除。
func (lm *LearningManager) BindVocabTermID(learnedID string, vocabTermID string) error {
	id := strings.TrimSpace(learnedID)
	vid := strings.TrimSpace(vocabTermID)
	if id == "" || vid == "" {
		return nil
	}
	lm.mu.Lock()
	defer lm.mu.Unlock()

	for i := range lm.learned {
		if lm.learned[i].ID == id {
			lm.learned[i].VocabTermID = vid
			return lm.persistLocked(lm.nowFn().UTC())
		}
	}
	return fmt.Errorf("%w: 已学习词条不存在 %s", ErrNotFound, id)
}

// DismissCandidate 忽略候选词条并将其加入短期防重复黑名单。
func (lm *LearningManager) DismissCandidate(candidateID string) error {
	id := strings.TrimSpace(candidateID)
	if id == "" {
		return fmt.Errorf("%w: candidateId 不能为空", ErrInvalidArgument)
	}
	lm.mu.Lock()
	defer lm.mu.Unlock()

	idx := -1
	for i, c := range lm.candidates {
		if c.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("%w: 候选词条不存在 %s", ErrNotFound, id)
	}
	cand := lm.candidates[idx]
	now := lm.nowFn().UTC()
	lm.candidates = append(lm.candidates[:idx], lm.candidates[idx+1:]...)
	lm.addRevokedLocked(cand.Original, cand.Corrected, now)
	return lm.persistLocked(now)
}

// ToggleLearnedTerm 启用或禁用单条已学习词条。
func (lm *LearningManager) ToggleLearnedTerm(id string, enabled bool) (LearnedTerm, error) {
	targetID := strings.TrimSpace(id)
	if targetID == "" {
		return LearnedTerm{}, fmt.Errorf("%w: id 不能为空", ErrInvalidArgument)
	}
	lm.mu.Lock()
	defer lm.mu.Unlock()

	for i := range lm.learned {
		if lm.learned[i].ID == targetID {
			lm.learned[i].Enabled = enabled
			now := lm.nowFn().UTC()
			if err := lm.persistLocked(now); err != nil {
				return LearnedTerm{}, err
			}
			return lm.learned[i], nil
		}
	}
	return LearnedTerm{}, fmt.Errorf("%w: 已学习词条不存在 %s", ErrNotFound, targetID)
}

// RevokeLearnedTerm 一键撤销已学习词条并加入黑名单，返回被撤销条目以便联动删除个人词典。
func (lm *LearningManager) RevokeLearnedTerm(id string) (LearnedTerm, error) {
	targetID := strings.TrimSpace(id)
	if targetID == "" {
		return LearnedTerm{}, fmt.Errorf("%w: id 不能为空", ErrInvalidArgument)
	}
	lm.mu.Lock()
	defer lm.mu.Unlock()

	idx := -1
	for i, item := range lm.learned {
		if item.ID == targetID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return LearnedTerm{}, fmt.Errorf("%w: 已学习词条不存在 %s", ErrNotFound, targetID)
	}

	removed := lm.learned[idx]
	now := lm.nowFn().UTC()
	lm.learned = append(lm.learned[:idx], lm.learned[idx+1:]...)
	lm.addRevokedLocked(removed.Original, removed.Corrected, now)
	if err := lm.persistLocked(now); err != nil {
		return LearnedTerm{}, err
	}
	return removed, nil
}

// ClearAll 清空全部候选、已学习记录和黑名单，并返回关联的个人词典条目 ID 列表。
func (lm *LearningManager) ClearAll() ([]string, error) {
	lm.mu.Lock()
	defer lm.mu.Unlock()

	vocabIDs := make([]string, 0, len(lm.learned))
	for _, item := range lm.learned {
		if strings.TrimSpace(item.VocabTermID) != "" {
			vocabIDs = append(vocabIDs, item.VocabTermID)
		}
	}
	lm.candidates = nil
	lm.learned = nil
	lm.revoked = nil
	now := lm.nowFn().UTC()
	if err := lm.persistLocked(now); err != nil {
		return nil, err
	}
	return vocabIDs, nil
}

// PruneExpired 显式清理过期候选、过期已学习记录与过期黑名单。
func (lm *LearningManager) PruneExpired() (int, error) {
	lm.mu.Lock()
	defer lm.mu.Unlock()

	now := lm.nowFn().UTC()
	before := len(lm.candidates) + len(lm.learned) + len(lm.revoked)
	changed := lm.pruneExpiredLocked(now)
	after := len(lm.candidates) + len(lm.learned) + len(lm.revoked)
	if changed {
		if err := lm.persistLocked(now); err != nil {
			return 0, err
		}
	}
	return before - after, nil
}

func (lm *LearningManager) addRevokedLocked(original, corrected string, now time.Time) {
	key := makePairKey(original, corrected)
	ttl := time.Duration(lm.config.RetentionDays) * 24 * time.Hour
	expiresAt := now.Add(ttl)
	for i := range lm.revoked {
		if lm.revoked[i].Key == key {
			lm.revoked[i].RevokedAt = now
			lm.revoked[i].ExpiresAt = expiresAt
			return
		}
	}
	lm.revoked = append(lm.revoked, RevokedEntry{
		Key:       key,
		Original:  original,
		Corrected: corrected,
		RevokedAt: now,
		ExpiresAt: expiresAt,
	})
}

func (lm *LearningManager) isRevokedLocked(key string) bool {
	for _, r := range lm.revoked {
		if r.Key == key {
			return true
		}
	}
	return false
}

func (lm *LearningManager) isAlreadyLearnedLocked(key string) bool {
	for _, l := range lm.learned {
		if makePairKey(l.Original, l.Corrected) == key {
			return true
		}
	}
	return false
}

func (lm *LearningManager) pruneExpiredLocked(now time.Time) bool {
	changed := false

	nextCands := lm.candidates[:0]
	for _, c := range lm.candidates {
		if !c.ExpiresAt.IsZero() && !now.Before(c.ExpiresAt) {
			changed = true
			continue
		}
		nextCands = append(nextCands, c)
	}
	lm.candidates = nextCands

	nextLearned := lm.learned[:0]
	for _, l := range lm.learned {
		if !l.ExpiresAt.IsZero() && !now.Before(l.ExpiresAt) {
			changed = true
			continue
		}
		nextLearned = append(nextLearned, l)
	}
	lm.learned = nextLearned

	nextRevoked := lm.revoked[:0]
	for _, r := range lm.revoked {
		if !r.ExpiresAt.IsZero() && !now.Before(r.ExpiresAt) {
			changed = true
			continue
		}
		nextRevoked = append(nextRevoked, r)
	}
	lm.revoked = nextRevoked

	return changed
}

func (lm *LearningManager) trimCapacityLocked() {
	if len(lm.candidates) > lm.config.MaxCandidates {
		sort.SliceStable(lm.candidates, func(i, j int) bool {
			return lm.candidates[i].LastSeenAt.Before(lm.candidates[j].LastSeenAt)
		})
		drop := len(lm.candidates) - lm.config.MaxCandidates
		lm.candidates = append([]LearningCandidate(nil), lm.candidates[drop:]...)
	}
	if len(lm.learned) > lm.config.MaxEntries {
		sort.SliceStable(lm.learned, func(i, j int) bool {
			return lm.learned[i].AdoptedAt.Before(lm.learned[j].AdoptedAt)
		})
		drop := len(lm.learned) - lm.config.MaxEntries
		lm.learned = append([]LearnedTerm(nil), lm.learned[drop:]...)
	}
}

func (lm *LearningManager) snapshotLocked() LearningState {
	cands := make([]LearningCandidate, len(lm.candidates))
	copy(cands, lm.candidates)
	sort.SliceStable(cands, func(i, j int) bool {
		return cands[i].LastSeenAt.After(cands[j].LastSeenAt)
	})

	learned := make([]LearnedTerm, len(lm.learned))
	copy(learned, lm.learned)
	sort.SliceStable(learned, func(i, j int) bool {
		return learned[i].AdoptedAt.After(learned[j].AdoptedAt)
	})

	return LearningState{
		Config:       lm.config,
		Candidates:   cands,
		Learned:      learned,
		RevokedCount: len(lm.revoked),
		UpdatedAt:    lm.updatedAt,
	}
}

func (lm *LearningManager) load() error {
	path := filepath.Join(lm.baseDir, learningFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("读取 %s 失败: %w", learningFileName, err)
	}
	var file learningStoreFile
	if err := json.Unmarshal(data, &file); err != nil {
		return fmt.Errorf("解析 %s 失败: %w", learningFileName, err)
	}
	cfg, err := normalizeLearningConfig(file.Config)
	if err != nil {
		cfg = DefaultLearningConfig()
	}
	lm.config = cfg
	lm.candidates = file.Candidates
	lm.learned = file.Learned
	lm.revoked = file.Revoked
	lm.updatedAt = file.UpdatedAt
	now := lm.nowFn().UTC()
	lm.pruneExpiredLocked(now)
	lm.trimCapacityLocked()
	return nil
}

func (lm *LearningManager) persistLocked(now time.Time) error {
	lm.updatedAt = now
	payload := learningStoreFile{
		Version:    learningFileVersion,
		Config:     lm.config,
		Candidates: lm.candidates,
		Learned:    lm.learned,
		Revoked:    lm.revoked,
		UpdatedAt:  now,
	}
	return writeJSONAtomic(filepath.Join(lm.baseDir, learningFileName), payload)
}

func normalizeLearningConfig(cfg LearningConfig) (LearningConfig, error) {
	if cfg.MaxEntries == 0 {
		cfg.MaxEntries = DefaultLearningMaxEntries
	}
	if cfg.MaxCandidates == 0 {
		cfg.MaxCandidates = DefaultLearningMaxCandidates
	}
	if cfg.RetentionDays == 0 {
		cfg.RetentionDays = DefaultLearningRetentionDays
	}
	if cfg.MinOccurrences == 0 {
		cfg.MinOccurrences = DefaultLearningMinOccurrences
	}
	if cfg.MaxEntries < 1 || cfg.MaxEntries > 1000 {
		return LearningConfig{}, fmt.Errorf("%w: maxEntries 必须在 1 到 1000 之间", ErrInvalidArgument)
	}
	if cfg.MaxCandidates < 1 || cfg.MaxCandidates > 500 {
		return LearningConfig{}, fmt.Errorf("%w: maxCandidates 必须在 1 到 500 之间", ErrInvalidArgument)
	}
	if cfg.RetentionDays < 1 || cfg.RetentionDays > 365 {
		return LearningConfig{}, fmt.Errorf("%w: retentionDays 必须在 1 到 365 之间", ErrInvalidArgument)
	}
	if cfg.MinOccurrences < 1 || cfg.MinOccurrences > 10 {
		return LearningConfig{}, fmt.Errorf("%w: minOccurrences 必须在 1 到 10 之间", ErrInvalidArgument)
	}
	return cfg, nil
}

func makePairKey(original, corrected string) string {
	return strings.ToLower(strings.TrimSpace(original)) + "->" + strings.TrimSpace(corrected)
}
