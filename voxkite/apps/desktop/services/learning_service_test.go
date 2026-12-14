package services

import (
	"reflect"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

type stubLearningFocus struct {
	target platform.TargetInfo
	err    error
}

func (f *stubLearningFocus) CaptureTarget() (platform.TargetInfo, error) {
	return f.target, f.err
}

func (f *stubLearningFocus) VerifyTarget(expected platform.TargetInfo) (platform.TargetVerifyResult, error) {
	return platform.TargetVerifyResult{
		Valid:   f.target.Verified && !f.target.IsSecureField,
		Blocked: f.target.IsSecureField,
		Current: f.target,
	}, f.err
}

func TestLearningService_EndToEndLifecycleAndVocabSync(t *testing.T) {
	dir := t.TempDir()
	prefMgr, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	learnMgr, err := preferences.NewLearningManager(dir)
	if err != nil {
		t.Fatalf("NewLearningManager failed: %v", err)
	}

	verifiedTarget := platform.TargetInfo{
		PID:        1001,
		BundleID:   "com.apple.Notes",
		AppName:    "Notes",
		IsEditable: true,
		Verified:   true,
	}
	focus := &stubLearningFocus{target: verifiedTarget}
	svc := NewLearningService(learnMgr, prefMgr, focus)

	events := 0
	svc.SetEmitFunc(func(eventName string, payload any) {
		if eventName == EventLearningUpdated {
			events++
		}
	})

	// 1. 默认关闭检查
	st, err := svc.GetState()
	if err != nil {
		t.Fatalf("GetState failed: %v", err)
	}
	if st.Config.AutoLearnEnabled || st.Config.ContextAwareEnabled {
		t.Fatalf("期望默认全部关闭")
	}

	// 2. 开启自动词汇学习
	st, err = svc.SetAutoLearnEnabled(true)
	if err != nil || !st.Config.AutoLearnEnabled {
		t.Fatalf("SetAutoLearnEnabled(true) failed: %v", err)
	}

	now := time.Now().UTC()
	obs := dictation.DeliveryObservation{
		SessionID:     "s1",
		DeliveredText: "今天在沃克斯凯特上测试一下",
		Target:        verifiedTarget,
		DeliveredAt:   now,
		Window:        dictation.DefaultObserveWindow,
	}

	// 第 1 次观察：进入候选池
	res1, err := svc.observeCorrection(observeCorrectionRequest{
		Observation:   obs,
		CurrentTarget: verifiedTarget,
		EditedText:    "今天在Voxkite上测试一下",
		ObservedAt:    now.Add(2 * time.Second),
	})
	if err != nil || !res1.Allowed || len(res1.Pairs) != 1 {
		t.Fatalf("第 1 次观察预期成功提取候选: res=%+v err=%v", res1, err)
	}

	st, _ = svc.GetState()
	if len(st.Candidates) != 1 || st.Candidates[0].Original != "沃克斯凯特" || st.Candidates[0].Corrected != "Voxkite" {
		t.Fatalf("候选列表异常: %+v", st.Candidates)
	}

	// 手动一键采纳并验证个人词典已同步写入
	adopted, err := svc.AdoptCandidate(st.Candidates[0].ID)
	if err != nil {
		t.Fatalf("AdoptCandidate failed: %v", err)
	}
	vocabTerms := prefMgr.ListTerms("Voxkite")
	if len(vocabTerms) != 1 || vocabTerms[0].Source != "沃克斯凯特" || vocabTerms[0].Target != "Voxkite" {
		t.Fatalf("个人词典未同步写入采纳词条: %+v", vocabTerms)
	}

	// 验证个人词典实际生效
	applied, _ := prefMgr.ApplyEnabledTerms("打开沃克斯凯特", "global")
	if applied != "打开Voxkite" {
		t.Fatalf("期望个人词典替换生效，实际 %q", applied)
	}

	// 3. 禁用该词条 -> 个人词典同步停用
	if _, err := svc.ToggleLearnedTerm(adopted.ID, false); err != nil {
		t.Fatalf("ToggleLearnedTerm(false) failed: %v", err)
	}
	appliedDisabled, _ := prefMgr.ApplyEnabledTerms("打开沃克斯凯特", "global")
	if appliedDisabled != "打开沃克斯凯特" {
		t.Fatalf("禁用后不应替换，实际 %q", appliedDisabled)
	}

	// 4. 一键撤销 -> 立即从个人词典移除并失效
	if err := svc.RevokeLearnedTerm(adopted.ID); err != nil {
		t.Fatalf("RevokeLearnedTerm failed: %v", err)
	}
	if len(prefMgr.ListTerms("Voxkite")) != 0 {
		t.Fatalf("撤销后个人词典应同步删除对应词条")
	}

	// 5. 密码框拦截上下文读取
	if _, err := svc.SetContextAwareEnabled(true); err != nil {
		t.Fatalf("SetContextAwareEnabled failed: %v", err)
	}
	focus.target = platform.TargetInfo{
		PID:           999,
		BundleID:      "com.apple.Safari",
		AppName:       "Safari",
		ElementRole:   "AXSecureTextField",
		IsSecureField: true,
		Verified:      true,
	}
	pkt, err := svc.PreviewControlledContext(ContextPreviewRequest{
		SampleText: "secret context",
	})
	if err != nil {
		t.Fatalf("PreviewControlledContext failed: %v", err)
	}
	if pkt.Allowed || pkt.BlockedReason != "secure_field_blocked" {
		t.Fatalf("密码框下必须拦截上下文读取，实际 %+v", pkt)
	}

	// 6. Fast 模式零上下文、Smart 模式带隔离数据块
	focus.target = verifiedTarget
	fastOut, err := svc.BuildControlledRewriteInput("测试", "fast", "Kubernetes doc")
	if err != nil || fastOut.LLMAllowed || fastOut.AttachContext {
		t.Fatalf("fast 模式严禁允许 LLM 或附带上下文: %+v err=%v", fastOut, err)
	}
	smartOut, err := svc.BuildControlledRewriteInput("测试", "smart", "Kubernetes doc")
	if err != nil || !smartOut.LLMAllowed || !smartOut.AttachContext || smartOut.ContextPacket == nil {
		t.Fatalf("smart 模式开启上下文时应附带受控数据包: %+v err=%v", smartOut, err)
	}

	if events == 0 {
		t.Fatalf("期望触发 learning.updated 事件通知")
	}
}

func TestLearningObservationIsNotAWailsMethod(t *testing.T) {
	if _, ok := reflect.TypeOf((*DictationService)(nil)).MethodByName("SetLearningService"); ok {
		t.Fatal("learning wiring must not be exposed to Wails")
	}
	if _, ok := reflect.TypeOf((*LearningService)(nil)).MethodByName("ObserveCorrection"); ok {
		t.Fatal("frontend must not submit its own verified target or delivery event")
	}
}
