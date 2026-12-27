package preferences

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLearningManager_DefaultsAndPermissions(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewLearningManager(dir)
	if err != nil {
		t.Fatalf("NewLearningManager failed: %v", err)
	}

	state := mgr.GetState()
	if state.Config.AutoLearnEnabled {
		t.Fatalf("期望 AutoLearnEnabled 默认关闭，实际为 true")
	}
	if state.Config.ContextAwareEnabled {
		t.Fatalf("期望 ContextAwareEnabled 默认关闭，实际为 true")
	}
	if state.Config.RetentionDays != DefaultLearningRetentionDays {
		t.Fatalf("期望默认保留期 %d，实际为 %d", DefaultLearningRetentionDays, state.Config.RetentionDays)
	}
	if state.Config.MaxEntries != DefaultLearningMaxEntries {
		t.Fatalf("期望默认最大词条 %d，实际为 %d", DefaultLearningMaxEntries, state.Config.MaxEntries)
	}
	if state.Config.MinOccurrences != DefaultLearningMinOccurrences {
		t.Fatalf("期望默认最小重复次数 %d，实际为 %d", DefaultLearningMinOccurrences, state.Config.MinOccurrences)
	}

	// 未开启时记录候选应被忽略，不落盘
	cand, promoted, recorded, err := mgr.RecordCandidate("kubernets", "Kubernetes", "Notes", "com.apple.Notes")
	if err != nil {
		t.Fatalf("RecordCandidate failed: %v", err)
	}
	if recorded || cand.ID != "" || promoted != nil {
		t.Fatalf("默认关闭时不应记录候选")
	}

	// 开启后持久化文件权限必须为 0600
	cfg := state.Config
	cfg.AutoLearnEnabled = true
	if _, err := mgr.UpdateConfig(cfg); err != nil {
		t.Fatalf("UpdateConfig failed: %v", err)
	}

	filePath := filepath.Join(dir, learningFileName)
	info, err := os.Stat(filePath)
	if err != nil {
		t.Fatalf("Stat learning_state.json failed: %v", err)
	}
	if info.Mode().Perm() != FilePermission {
		t.Fatalf("期望文件权限 %o，实际 %o", FilePermission, info.Mode().Perm())
	}
}

func TestLearningManager_PromoteRevokeBlacklistAndTTL(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	mgr, err := NewLearningManager(dir)
	if err != nil {
		t.Fatalf("NewLearningManager failed: %v", err)
	}
	mgr.nowFn = func() time.Time { return now }

	cfg := mgr.GetState().Config
	cfg.AutoLearnEnabled = true
	cfg.MinOccurrences = 2
	cfg.MaxCandidates = 3
	cfg.MaxEntries = 2
	cfg.RetentionDays = 7
	if _, err := mgr.UpdateConfig(cfg); err != nil {
		t.Fatalf("UpdateConfig failed: %v", err)
	}

	// 第 1 次纠错仅进入候选
	cand1, promoted1, recorded, err := mgr.RecordCandidate("kubernets", "Kubernetes", "Notes", "com.apple.Notes")
	if err != nil || !recorded || cand1.Occurrences != 1 || promoted1 != nil {
		t.Fatalf("第 1 次纠错预期仅进入候选: cand=%+v promoted=%v recorded=%v err=%v", cand1, promoted1, recorded, err)
	}

	// 第 2 次纠错达到 MinOccurrences 自动晋升
	_, promoted2, recorded, err := mgr.RecordCandidate("kubernets", "Kubernetes", "Notes", "com.apple.Notes")
	if err != nil || !recorded || promoted2 == nil {
		t.Fatalf("第 2 次纠错预期自动晋升: promoted=%v recorded=%v err=%v", promoted2, recorded, err)
	}
	if !promoted2.AutoPromoted || promoted2.Corrected != "Kubernetes" {
		t.Fatalf("自动晋升字段异常: %+v", promoted2)
	}

	// 绑定 vocabTermID 并撤销：应移除词条并加入黑名单，短期内不再重复推荐
	if err := mgr.BindVocabTermID(promoted2.ID, "voc_1"); err != nil {
		t.Fatalf("BindVocabTermID failed: %v", err)
	}
	revoked, err := mgr.RevokeLearnedTerm(promoted2.ID)
	if err != nil {
		t.Fatalf("RevokeLearnedTerm failed: %v", err)
	}
	if revoked.VocabTermID != "voc_1" {
		t.Fatalf("期望返回关联 vocabTermId=voc_1，实际 %q", revoked.VocabTermID)
	}

	// 黑名单拦截重复推荐
	_, _, recordedAfterRevoke, err := mgr.RecordCandidate("kubernets", "Kubernetes", "Notes", "com.apple.Notes")
	if err != nil {
		t.Fatalf("RecordCandidate after revoke failed: %v", err)
	}
	if recordedAfterRevoke {
		t.Fatalf("已撤销词条在黑名单有效期内不应被再次推荐")
	}

	// 测试手动采纳与 MaxEntries LRU 裁剪
	cA, _, _, _ := mgr.RecordCandidate("沃克斯凯特", "Voxkite", "Notes", "com.apple.Notes")
	if _, err := mgr.AdoptCandidate(cA.ID, "voc_a"); err != nil {
		t.Fatalf("AdoptCandidate A failed: %v", err)
	}
	now = now.Add(time.Minute)
	cB, _, _, _ := mgr.RecordCandidate("库伯内蒂斯", "Kubernetes", "Notes", "com.apple.Notes")
	if _, err := mgr.AdoptCandidate(cB.ID, "voc_b"); err != nil {
		t.Fatalf("AdoptCandidate B failed: %v", err)
	}
	now = now.Add(time.Minute)
	cC, _, _, _ := mgr.RecordCandidate("维斯珀", "Whisper", "Notes", "com.apple.Notes")
	if _, err := mgr.AdoptCandidate(cC.ID, "voc_c"); err != nil {
		t.Fatalf("AdoptCandidate C failed: %v", err)
	}

	state := mgr.GetState()
	if len(state.Learned) != 2 {
		t.Fatalf("期望 MaxEntries=2 裁剪后保留 2 条，实际 %d", len(state.Learned))
	}

	// 推进时间超过 RetentionDays=7，验证 TTL 自动过期清理
	now = now.Add(8 * 24 * time.Hour)
	stateAfterTTL := mgr.GetState()
	if len(stateAfterTTL.Learned) != 0 || len(stateAfterTTL.Candidates) != 0 || stateAfterTTL.RevokedCount != 0 {
		t.Fatalf("TTL 过期后应全部清理，实际 learned=%d candidates=%d revoked=%d",
			len(stateAfterTTL.Learned), len(stateAfterTTL.Candidates), stateAfterTTL.RevokedCount)
	}
}

func TestLearningManager_ClearAllAndReload(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewLearningManager(dir)
	if err != nil {
		t.Fatalf("NewLearningManager failed: %v", err)
	}
	cfg := mgr.GetState().Config
	cfg.AutoLearnEnabled = true
	if _, err := mgr.UpdateConfig(cfg); err != nil {
		t.Fatalf("UpdateConfig failed: %v", err)
	}
	c, _, _, _ := mgr.RecordCandidate("openai", "OpenAI", "TextEdit", "com.apple.TextEdit")
	if _, err := mgr.AdoptCandidate(c.ID, "voc_openai"); err != nil {
		t.Fatalf("AdoptCandidate failed: %v", err)
	}

	// 重新从磁盘加载验证
	reloaded, err := NewLearningManager(dir)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if len(reloaded.GetState().Learned) != 1 {
		t.Fatalf("期望持久化后重载存在 1 条已学习词条")
	}

	vocabIDs, err := reloaded.ClearAll()
	if err != nil {
		t.Fatalf("ClearAll failed: %v", err)
	}
	if len(vocabIDs) != 1 || vocabIDs[0] != "voc_openai" {
		t.Fatalf("期望返回待删除 vocabTermId=[voc_openai]，实际 %v", vocabIDs)
	}
	if len(reloaded.GetState().Learned) != 0 {
		t.Fatalf("ClearAll 后应为空")
	}
}

func TestLearningManager_SingleRuneOriginalNeverAutoPromotes(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewLearningManager(dir)
	if err != nil {
		t.Fatalf("NewLearningManager failed: %v", err)
	}
	cfg := mgr.GetState().Config
	cfg.AutoLearnEnabled = true
	cfg.MinOccurrences = 1
	if _, err := mgr.UpdateConfig(cfg); err != nil {
		t.Fatalf("UpdateConfig failed: %v", err)
	}

	// 单字原词（普通汉字、扩展汉字、英文数字）即使阈值=1且重复多次也只保留为候选，不自动晋升
	cases := []struct {
		orig string
		corr string
	}{
		{"日", "世"},
		{"𠮷", "吉"},
		{"a", "Alpha"},
		{"7", "Seven"},
	}
	for _, tc := range cases {
		for i := 1; i <= 2; i++ {
			cand, promoted, recorded, err := mgr.RecordCandidate(tc.orig, tc.corr, "Notes", "com.apple.Notes")
			if err != nil {
				t.Fatalf("RecordCandidate(%q) round %d failed: %v", tc.orig, i, err)
			}
			if !recorded {
				t.Fatalf("RecordCandidate(%q) round %d expected recorded=true", tc.orig, i)
			}
			if promoted != nil {
				t.Fatalf("单字原词 %q 不应自动晋升，但 round %d 返回 promoted=%+v", tc.orig, i, promoted)
			}
			if cand.Occurrences != i {
				t.Fatalf("单字原词 %q round %d 期望 occurrences=%d，实际=%d", tc.orig, i, i, cand.Occurrences)
			}
		}
	}

	// 多字原词仍正常自动晋升
	_, multiPromoted, multiRecorded, err := mgr.RecordCandidate("kubernets", "Kubernetes", "Notes", "com.apple.Notes")
	if err != nil || !multiRecorded || multiPromoted == nil {
		t.Fatalf("多字原词阈值=1应正常自动晋升: recorded=%v promoted=%+v err=%v", multiRecorded, multiPromoted, err)
	}

	state := mgr.GetState()
	if len(state.Candidates) != len(cases) {
		t.Fatalf("期望保留 %d 个单字候选，实际 %d", len(cases), len(state.Candidates))
	}
	if len(state.Learned) != 1 {
		t.Fatalf("期望仅多字原词自动晋升为 1 条已学习词条，实际 %d", len(state.Learned))
	}

	// 手动采纳单字候选仍允许，并可持久化重载
	var sunCandID string
	for _, c := range state.Candidates {
		if c.Original == "日" {
			sunCandID = c.ID
			break
		}
	}
	if sunCandID == "" {
		t.Fatalf("未找到单字候选 '日'")
	}
	adopted, err := mgr.AdoptCandidate(sunCandID, "voc_sun")
	if err != nil {
		t.Fatalf("手动采纳单字候选失败: %v", err)
	}
	if adopted.AutoPromoted {
		t.Fatalf("手动采纳应标记 AutoPromoted=false")
	}

	reloaded, err := NewLearningManager(dir)
	if err != nil {
		t.Fatalf("NewLearningManager reload failed: %v", err)
	}
	reloadedState := reloaded.GetState()
	if len(reloadedState.Learned) != 2 || len(reloadedState.Candidates) != len(cases)-1 {
		t.Fatalf("重载后状态不符: learned=%d candidates=%d", len(reloadedState.Learned), len(reloadedState.Candidates))
	}
}
