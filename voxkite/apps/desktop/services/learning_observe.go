package services

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

// defaultLearningPollInterval 是投递后范围观察的默认轮询间隔。
const defaultLearningPollInterval = 250 * time.Millisecond

// maxExclusiveChangeUTF16 是控件原为空时允许的长度变化上限（UTF-16 单位）：
// 超出此上限的增删（大段追加/粘贴）直接放弃，不读取扩展范围。
const maxExclusiveChangeUTF16 = 48

// maxCandidateUTF16 是候选范围读取的绝对上限，防止异常大控件的无界读取。
const maxCandidateUTF16 = 8192

// deliveryObservationState 描述一次投递后的短期观察（独立持有范围读取器）。
type deliveryObservationState struct {
	ctx           context.Context
	cancel        context.CancelFunc
	sessionID     string
	generation    uint64
	epoch         uint64
	deliveredText string
	target        platform.TargetInfo
	deliveredAt   time.Time
	reader        platform.InsertedRangeReader
	// 投递前元数据（零正文）：插入起点即投递前选区起点。
	preLoc      int
	preLen      int
	preNum      int
	exclusive   bool // 投递前控件为空、本次插入独占控件
	releaseOnce sync.Once
}

func (o *deliveryObservationState) releaseReader() {
	o.releaseOnce.Do(func() {
		if o.reader != nil {
			o.reader.Release()
		}
	})
}

func (s *LearningService) now() time.Time {
	if s != nil && s.nowFn != nil {
		return s.nowFn().UTC()
	}
	return time.Now().UTC()
}

func (s *LearningService) pollDur() time.Duration {
	if s != nil && s.pollInterval > 0 {
		return s.pollInterval
	}
	return defaultLearningPollInterval
}

// autoLearnEnabled 实时读取自动学习开关（默认关闭；上下文感知开关不连带启用）。
func (s *LearningService) autoLearnEnabled() bool {
	if s == nil || s.learningMgr == nil {
		return false
	}
	return s.learningMgr.GetState().Config.AutoLearnEnabled
}

// deliveryLearningEpoch 返回当前观察代次（Coordinator 在保留引用时捕获）。
func (s *LearningService) deliveryLearningEpoch() uint64 {
	if s == nil {
		return 0
	}
	s.observeMu.Lock()
	defer s.observeMu.Unlock()
	return s.observeEpoch
}

// observeDeliveredDelivery 接管一次已确认投递的观察交接（内部调用，不经 Wails）。
// 未开启、目标不可信、文本敏感、预投递元数据无效或交接代次已过期时零读取并立即释放。
// 代次检查与安装在同一临界区内，与取消/清空串行：旧代次不顶替新代次。
func (s *LearningService) observeDeliveredDelivery(ctx dictation.DeliveredDeliveryContext) {
	if ctx.Reader == nil {
		return
	}
	pre := ctx.PreDelivery
	if !s.autoLearnEnabled() || strings.TrimSpace(ctx.DeliveredText) == "" ||
		dictation.IsSensitiveText(ctx.DeliveredText) || !learningTargetTrustworthy(ctx.Target) ||
		pre.Text != "" || !learningSnapshotTrustworthy(pre, ctx.Target) ||
		!learningPreBoundsValid(pre) {
		ctx.Reader.Release()
		return
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	state := &deliveryObservationState{
		ctx:           cancelCtx,
		cancel:        cancel,
		sessionID:     ctx.SessionID,
		generation:    ctx.Generation,
		epoch:         ctx.Epoch,
		deliveredText: ctx.DeliveredText,
		target:        ctx.Target,
		deliveredAt:   ctx.DeliveredAt,
		reader:        ctx.Reader,
		preLoc:        pre.SelectionLocation,
		preLen:        pre.SelectionLength,
		preNum:        pre.NumberOfCharacters,
		exclusive:     pre.NumberOfCharacters == 0,
	}
	s.observeMu.Lock()
	if ctx.Epoch != s.observeEpoch {
		s.observeMu.Unlock()
		cancel()
		ctx.Reader.Release()
		return
	}
	if prev := s.activeObservation; prev != nil && ctx.Generation < prev.generation {
		// 旧代次会话不得顶替已安装的新代次观察。
		s.observeMu.Unlock()
		cancel()
		ctx.Reader.Release()
		return
	}
	prev := s.activeObservation
	s.activeObservation = state
	s.observeMu.Unlock()
	if prev != nil {
		prev.cancel()
		prev.releaseReader()
	}
	go s.runDeliveryObservation(state)
}

// cancelDeliveryObservation 取消在途观察：推进代次（使在途慢投递的交接失效）、
// 停止读取并释放引用；迟到结果禁止回写。
func (s *LearningService) cancelDeliveryObservation() {
	if s == nil {
		return
	}
	s.observeMu.Lock()
	s.observeEpoch++
	state := s.activeObservation
	s.activeObservation = nil
	s.observeMu.Unlock()
	if state != nil {
		state.cancel()
		state.releaseReader()
	}
}

// observationGate 在每次读取前后复核取消、超时与开关（含慢首读返回路径）。
func (s *LearningService) observationGate(state *deliveryObservationState) bool {
	if state.ctx.Err() != nil || !s.autoLearnEnabled() {
		return false
	}
	now := s.now()
	if now.Before(state.deliveredAt) || now.Sub(state.deliveredAt) > dictation.DefaultObserveWindow {
		return false
	}
	return true
}

// runDeliveryObservation 在限定窗口内轮询刚插入的范围；确认一次稳定局部纠错后恰一次回写并结束。
func (s *LearningService) runDeliveryObservation(state *deliveryObservationState) {
	defer state.releaseReader()
	defer func() {
		s.observeMu.Lock()
		if s.activeObservation == state {
			s.activeObservation = nil
		}
		s.observeMu.Unlock()
	}()

	loc, baseNumChars, ok := s.establishBaseline(state)
	if !ok {
		return
	}
	deliveredUTF16 := learningUTF16Len(state.deliveredText)

	ticker := time.NewTicker(s.pollDur())
	defer ticker.Stop()
	var pending string
	stable := 0
	for {
		select {
		case <-state.ctx.Done():
			return
		case <-ticker.C:
		}
		if !s.observationGate(state) {
			return
		}
		st := state.reader.InsertedRangeState()
		if !s.observationGate(state) {
			return
		}
		if !learningSnapshotTrustworthy(st, state.target) {
			// 控件/应用已切换、窗口关闭、字段不可验证：立即放弃。
			return
		}
		// 长度规则：已有前后文时仅接受总长不变的局部修改；长度改变直接放弃（不扩展读取）。
		// 仅当插入独占原空控件且变化在严格上限内时，才允许变长候选范围。
		wantLen := deliveredUTF16
		if st.NumberOfCharacters != baseNumChars {
			if !state.exclusive {
				return
			}
			delta := st.NumberOfCharacters - baseNumChars
			if delta > maxExclusiveChangeUTF16 || delta < -maxExclusiveChangeUTF16 {
				return
			}
			wantLen = deliveredUTF16 + delta
			if wantLen <= 0 || wantLen > maxCandidateUTF16 {
				return
			}
		}
		if loc+wantLen > st.NumberOfCharacters {
			return
		}
		// 光标/选区证明：折叠光标须在候选范围内，或选区恰覆盖候选范围；
		// 部分选区必须严格位于候选范围内，越界立即结束观察。
		selLoc, selLen := st.SelectionLocation, st.SelectionLength
		if selLen == 0 {
			if selLoc < loc || selLoc > loc+wantLen {
				return
			}
		} else if selLen == wantLen && selLoc == loc {
			// 选区恰覆盖候选范围：可信。
		} else {
			if selLoc < loc || selLoc+selLen > loc+wantLen {
				return
			}
			// 部分选区为选中待替换片段的中间态：本轮不读取，继续观察至稳定或超时。
			pending, stable = "", 0
			continue
		}
		if !s.observationGate(state) {
			return
		}
		if wantLen > deliveredUTF16 {
			// 空控件继续输入时，光标通常在末尾。即使光标移回，也先在原范围内
			// 确认确有修改，避免将新追加的内容作为候选范围读取。
			if selLen != 0 || selLoc <= loc || selLoc >= loc+deliveredUTF16 {
				return
			}
			prefix := state.reader.ReadRange(loc, deliveredUTF16, selLoc, selLen, st.NumberOfCharacters)
			if !s.observationGate(state) || !learningSnapshotTrustworthy(prefix, state.target) ||
				prefix.SelectionLocation != selLoc || prefix.SelectionLength != selLen ||
				prefix.NumberOfCharacters != st.NumberOfCharacters || prefix.Text == state.deliveredText ||
				learningUTF16Len(prefix.Text) != deliveredUTF16 {
				return
			}
		}
		rd := state.reader.ReadRange(loc, wantLen, st.SelectionLocation, st.SelectionLength, st.NumberOfCharacters)
		if !s.observationGate(state) {
			return
		}
		if !learningSnapshotTrustworthy(rd, state.target) {
			if rd.Reason == "changed_during_read" {
				pending, stable = "", 0
				continue
			}
			return
		}
		if rd.SelectionLocation != st.SelectionLocation || rd.SelectionLength != st.SelectionLength || rd.NumberOfCharacters != st.NumberOfCharacters {
			pending, stable = "", 0
			continue
		}
		edited := rd.Text
		if edited == state.deliveredText {
			pending, stable = "", 0
			continue
		}
		// 须连续两次轮询读到相同文本才视为稳定局部修正（防误判中间态）。
		if edited == pending {
			stable++
		} else {
			pending, stable = edited, 1
		}
		if stable < 2 {
			continue
		}
		// 最后检查与写入在 observeMu 内串行（相对取消/清空），事件与日志在锁外处理，
		// 避免 check-unlock-写入 窗口被取消穿透，也避免事件回调死锁。
		req := observeCorrectionRequest{
			Observation: dictation.DeliveryObservation{
				SessionID:     state.sessionID,
				DeliveredText: state.deliveredText,
				Target:        state.target,
				DeliveredAt:   state.deliveredAt,
				Window:        dictation.DefaultObserveWindow,
			},
			CurrentTarget: rd.Current,
			EditedText:    edited,
		}
		s.observeMu.Lock()
		if s.activeObservation != state || s.observeEpoch != state.epoch || state.ctx.Err() != nil || !s.autoLearnEnabled() {
			s.observeMu.Unlock()
			return
		}
		req.ObservedAt = s.now()
		if req.ObservedAt.Before(state.deliveredAt) || req.ObservedAt.Sub(state.deliveredAt) > dictation.DefaultObserveWindow {
			s.observeMu.Unlock()
			return
		}
		_, changed, recErr := s.recordCorrection(req)
		s.observeMu.Unlock()
		if recErr != nil {
			s.logObserveFailure(recErr)
		}
		if changed {
			s.emitUpdated()
		}
		return
	}
}

// establishBaseline 依据投递前元数据验证本次替换：总数变化与投递后选区须符合预期，
// 符合后才读取插入范围并确认首读恰等于投递文本；任一环节不可信立即放弃。
// 每次范围读取前后均检查取消、超时与开关（覆盖慢首读迟到返回）。
func (s *LearningService) establishBaseline(state *deliveryObservationState) (loc int, numChars int, ok bool) {
	deliveredUTF16 := learningUTF16Len(state.deliveredText)
	if deliveredUTF16 <= 0 || deliveredUTF16 > maxCandidateUTF16 {
		return 0, 0, false
	}
	if !s.observationGate(state) {
		return 0, 0, false
	}
	st := state.reader.InsertedRangeState()
	if !s.observationGate(state) {
		return 0, 0, false
	}
	if !learningSnapshotTrustworthy(st, state.target) {
		return 0, 0, false
	}
	loc, ok = postDeliveryRange(state.preLoc, state.preLen, state.preNum, deliveredUTF16, st)
	if !ok {
		return 0, 0, false
	}
	if !s.observationGate(state) {
		return 0, 0, false
	}
	rd := state.reader.ReadRange(loc, deliveredUTF16, st.SelectionLocation, st.SelectionLength, st.NumberOfCharacters)
	if !s.observationGate(state) {
		return 0, 0, false
	}
	if !learningSnapshotTrustworthy(rd, state.target) {
		return 0, 0, false
	}
	if rd.Text != state.deliveredText {
		return 0, 0, false
	}
	if rd.SelectionLocation != st.SelectionLocation || rd.SelectionLength != st.SelectionLength {
		return 0, 0, false
	}
	if rd.NumberOfCharacters != st.NumberOfCharacters {
		return 0, 0, false
	}
	return loc, rd.NumberOfCharacters, true
}

// postDeliveryRange 验证投递后状态与“替换投递前选区”的预期一致后返回插入范围起点。
// 总数须满足 preNum - preLen + deliveredUTF16；选区须为恰覆盖插入范围，
// 或折叠光标位于插入范围末尾。禁止由当前光标倒推范围（会读到无关文字）。
func postDeliveryRange(preLoc, preLen, preNum, deliveredUTF16 int, post platform.InsertedRangeSnapshot) (int, bool) {
	if preLoc < 0 || preLen < 0 || preNum < 0 || preLoc+preLen > preNum {
		return 0, false
	}
	if deliveredUTF16 <= 0 || post.NumberOfCharacters != preNum-preLen+deliveredUTF16 {
		return 0, false
	}
	if post.SelectionLength == deliveredUTF16 && post.SelectionLocation == preLoc {
		return preLoc, true
	}
	if post.SelectionLength == 0 && post.SelectionLocation == preLoc+deliveredUTF16 {
		return preLoc, true
	}
	return 0, false
}

func learningPreBoundsValid(pre platform.InsertedRangeSnapshot) bool {
	return pre.SelectionLocation >= 0 && pre.SelectionLength >= 0 &&
		pre.NumberOfCharacters >= 0 &&
		pre.SelectionLocation+pre.SelectionLength <= pre.NumberOfCharacters
}

// logObserveFailure 仅记录无文本、无敏感信息的失败码（固定映射，绝不记录 err 原文）。
func (s *LearningService) logObserveFailure(err error) {
	code := observeFailureCode(err)
	if s.observeErrLog != nil {
		s.observeErrLog(code)
		return
	}
	log.Printf("learning observe correction failed: code=%s", code)
}

func observeFailureCode(err error) string {
	var se *ServiceError
	if errors.As(err, &se) && se.Code != "" {
		return se.Code
	}
	switch {
	case errors.Is(err, preferences.ErrNotFound):
		return "NOT_FOUND"
	case errors.Is(err, preferences.ErrConflict):
		return "CONFLICT"
	case errors.Is(err, preferences.ErrInvalidArgument):
		return "INVALID_ARGUMENT"
	default:
		return "OBSERVE_FAILED"
	}
}

func learningUTF16Len(s string) int {
	return len(utf16.Encode([]rune(s)))
}

func learningSecureRole(t platform.TargetInfo) bool {
	return t.IsSecureField ||
		strings.EqualFold(strings.TrimSpace(t.ElementRole), "AXSecureTextField") ||
		strings.EqualFold(strings.TrimSpace(t.ElementSubrole), "AXSecureTextField")
}

// learningTargetTrustworthy 判定投递目标是否可信、可编辑且非敏感字段。
func learningTargetTrustworthy(t platform.TargetInfo) bool {
	return t.Verified && t.IsEditable && !learningSecureRole(t)
}

// learningSnapshotTrustworthy 复核一次范围读取的当前目标仍与投递目标同元素同应用。
func learningSnapshotTrustworthy(snap platform.InsertedRangeSnapshot, expected platform.TargetInfo) bool {
	if !snap.Verified || !learningTargetTrustworthy(snap.Current) {
		return false
	}
	if !learningSameTarget(expected, snap.Current) {
		return false
	}
	if snap.Text != "" && dictation.IsSensitiveText(snap.Text) {
		return false
	}
	return true
}

func learningSameTarget(a, b platform.TargetInfo) bool {
	if a.BundleID != "" && b.BundleID != "" {
		if !strings.EqualFold(strings.TrimSpace(a.BundleID), strings.TrimSpace(b.BundleID)) {
			return false
		}
	}
	if a.PID > 0 && b.PID > 0 && a.PID != b.PID {
		return false
	}
	if a.BundleID == "" && b.BundleID == "" && a.PID == 0 && b.PID == 0 {
		return strings.EqualFold(strings.TrimSpace(a.AppName), strings.TrimSpace(b.AppName))
	}
	return true
}
