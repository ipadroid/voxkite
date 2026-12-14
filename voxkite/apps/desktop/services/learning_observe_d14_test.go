package services

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

// ---------- D14 可控假平台绑定（字段模型 + 独立保留读取器） ----------

func d14UTF16Len(s string) int { return len(utf16.Encode([]rune(s))) }

func d14UTF16Slice(s string, loc, length int) string {
	u := utf16.Encode([]rune(s))
	if loc < 0 || length < 0 || loc+length > len(u) {
		return "\uFFFD"
	}
	return string(utf16.Decode(u[loc : loc+length]))
}

// d14Field 模拟一个可编辑文本控件：以 UTF-16 位置表达选区/光标。
type d14Field struct {
	mu            sync.Mutex
	text          string
	selLoc        int
	selLen        int
	secure        bool
	broken        bool // 模拟控件切换/关闭后不可验证
	switched      bool // 模拟当前目标已不是投递目标（应用不一致）
	windowMissing bool // 模拟无原始窗口引用：保留必须拒绝
	current       platform.TargetInfo
	rangeGate     chan struct{}
	rangeEntered  chan struct{}
	rangeGateOnce sync.Once
}

func d14NewField(current platform.TargetInfo, initial string, selLoc int) *d14Field {
	if selLoc < 0 {
		selLoc = d14UTF16Len(initial)
	}
	return &d14Field{text: initial, selLoc: selLoc, current: current}
}

func (f *d14Field) setSelection(loc, length int) {
	f.mu.Lock()
	f.selLoc, f.selLen = loc, length
	f.mu.Unlock()
}

func (f *d14Field) appendTextAtEnd(s string) {
	f.mu.Lock()
	f.text += s
	f.selLoc = d14UTF16Len(f.text)
	f.selLen = 0
	f.mu.Unlock()
}

func (f *d14Field) insertAtUTF16(pos int, s string) {
	f.mu.Lock()
	before := d14UTF16Slice(f.text, 0, pos)
	after := d14UTF16Slice(f.text, pos, d14UTF16Len(f.text)-pos)
	f.text = before + s + after
	f.selLoc = pos + d14UTF16Len(s)
	f.selLen = 0
	f.mu.Unlock()
}

func (f *d14Field) snapshot() (text string, selLoc, selLen int, secure, broken, switched bool, current platform.TargetInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text, f.selLoc, f.selLen, f.secure, f.broken, f.switched, f.current
}

// insertAtSelection 在虚假投递时把文本插入当前选区并折叠光标到插入末尾（粘贴语义）。
func (f *d14Field) insertAtSelection(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	before := d14UTF16Slice(f.text, 0, f.selLoc)
	after := d14UTF16Slice(f.text, f.selLoc+f.selLen, d14UTF16Len(f.text)-f.selLoc-f.selLen)
	f.text = before + text + after
	f.selLoc += d14UTF16Len(text)
	f.selLen = 0
}

// replaceUTF16Range 模拟用户在已插入范围内替换一段文字并折叠光标。
func (f *d14Field) replaceRange(loc, length int, replacement string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	before := d14UTF16Slice(f.text, 0, loc)
	after := d14UTF16Slice(f.text, loc+length, d14UTF16Len(f.text)-loc-length)
	f.text = before + replacement + after
	f.selLoc = loc + d14UTF16Len(replacement)
	f.selLen = 0
}

func (f *d14Field) setSecure(v bool) {
	f.mu.Lock()
	f.secure = v
	f.mu.Unlock()
}

func (f *d14Field) setSwitched(v bool) {
	f.mu.Lock()
	f.switched = v
	f.mu.Unlock()
}

func (f *d14Field) textNow() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.text
}

// editWord 把字段中首次出现的 old 替换为 replacement（光标折叠在替换末尾）。
func (f *d14Field) editWord(old, replacement string) bool {
	text, _, _, _, _, _, _ := f.snapshot()
	idx := strings.Index(text, old)
	if idx < 0 {
		return false
	}
	prefix := text[:idx]
	f.replaceRange(d14UTF16Len(prefix), d14UTF16Len(old), replacement)
	return true
}

// d14Reader 是独立保留的插入范围读取器（实现 platform.InsertedRangeReader）。
type d14Reader struct {
	field        *d14Field
	mu           sync.Mutex
	released     bool
	releaseCalls atomic.Int32
	stateReads   atomic.Int32
	rangeReads   atomic.Int32
	reqMu        sync.Mutex
	requests     [][2]int
}

func (r *d14Reader) baseSnapshot() platform.InsertedRangeSnapshot {
	text, selLoc, selLen, secure, broken, switched, current := r.field.snapshot()
	snap := platform.InsertedRangeSnapshot{
		SelectionLocation:  selLoc,
		SelectionLength:    selLen,
		NumberOfCharacters: d14UTF16Len(text),
		Current:            current,
		Verified:           true,
	}
	if secure {
		snap.Verified = false
		snap.Reason = "secure_field"
		cur := current
		cur.IsSecureField = true
		snap.Current = cur
		return snap
	}
	if broken {
		snap.Verified = false
		snap.Reason = "target_changed"
		return snap
	}
	if switched {
		snap.Current = platform.TargetInfo{
			PID: 2002, BundleID: "com.other.app", AppName: "OtherApp",
			IsEditable: true, Verified: true,
		}
	}
	return snap
}

func (r *d14Reader) InsertedRangeState() platform.InsertedRangeSnapshot {
	r.mu.Lock()
	if r.released {
		r.mu.Unlock()
		return platform.InsertedRangeSnapshot{Verified: false, Reason: "released"}
	}
	r.mu.Unlock()
	r.stateReads.Add(1)
	return r.baseSnapshot()
}

func (r *d14Reader) ReadRange(location, length, expectSelLoc, expectSelLen, expectNum int) platform.InsertedRangeSnapshot {
	r.mu.Lock()
	if r.released {
		r.mu.Unlock()
		return platform.InsertedRangeSnapshot{Verified: false, Reason: "released"}
	}
	r.mu.Unlock()
	// 慢首读门控：首次范围读取阻塞，供取消时序测试注入。
	if gate := r.field.rangeGate; gate != nil {
		r.field.rangeGateOnce.Do(func() {
			if r.field.rangeEntered != nil {
				r.field.rangeEntered <- struct{}{}
			}
			<-gate
		})
	}
	r.mu.Lock()
	if r.released {
		r.mu.Unlock()
		return platform.InsertedRangeSnapshot{Verified: false, Reason: "released"}
	}
	r.mu.Unlock()
	r.rangeReads.Add(1)
	r.reqMu.Lock()
	r.requests = append(r.requests, [2]int{location, length})
	r.reqMu.Unlock()
	snap := r.baseSnapshot()
	if !snap.Verified {
		return snap
	}
	if location < 0 || length < 0 || location+length > snap.NumberOfCharacters {
		snap.Verified = false
		snap.Reason = "range_invalid"
		return snap
	}
	// C 内核对期望选区/总数：不符时不返回正文。
	if snap.SelectionLocation != expectSelLoc || snap.SelectionLength != expectSelLen || snap.NumberOfCharacters != expectNum {
		snap.Verified = false
		snap.Reason = "changed_during_read"
		snap.Text = ""
		return snap
	}
	text, _, _, _, _, _, _ := r.field.snapshot()
	snap.Text = d14UTF16Slice(text, location, length)
	return snap
}

func (r *d14Reader) requestsSnapshot() [][2]int {
	r.reqMu.Lock()
	defer r.reqMu.Unlock()
	return append([][2]int(nil), r.requests...)
}

func (r *d14Reader) Release() {
	r.releaseCalls.Add(1)
	r.mu.Lock()
	r.released = true
	r.mu.Unlock()
}

// d14SessionFocus 是每会话独立绑定替身：投递前可独立保留插入范围读取器。
type d14SessionFocus struct {
	field       *d14Field
	target      platform.TargetInfo
	retainCalls atomic.Int32
	lastReader  atomic.Pointer[d14Reader]
}

func (f *d14SessionFocus) CaptureTarget() (platform.TargetInfo, error) { return f.target, nil }

func (f *d14SessionFocus) VerifyTarget(platform.TargetInfo) (platform.TargetVerifyResult, error) {
	return platform.TargetVerifyResult{Valid: true}, nil
}

func (f *d14SessionFocus) RetainInsertedRangeReader(platform.TargetInfo) (platform.InsertedRangeReader, platform.InsertedRangeSnapshot, bool) {
	f.retainCalls.Add(1)
	f.field.mu.Lock()
	windowMissing := f.field.windowMissing
	f.field.mu.Unlock()
	if windowMissing {
		// 无原始窗口引用：直接拒绝，不以当前窗口替代，不创建读取器。
		return nil, platform.InsertedRangeSnapshot{}, false
	}
	r := &d14Reader{field: f.field}
	pre := r.baseSnapshot()
	if !pre.Verified {
		return nil, platform.InsertedRangeSnapshot{}, false
	}
	f.lastReader.Store(r)
	return r, pre, true
}

type d14Deliverer struct {
	focus        *d14SessionFocus
	status       func() platform.DeliveryStatus
	calls        atomic.Int32
	gate         chan struct{}
	entered      chan struct{}
	enterOnce    sync.Once
	postCursor   int
	postCursorOn bool
}

func (d *d14Deliverer) Deliver(_ platform.TargetInfo, text string, _ platform.DeliveryStrategy) platform.DeliveryResult {
	d.calls.Add(1)
	if d.gate != nil {
		d.enterOnce.Do(func() {
			if d.entered != nil {
				d.entered <- struct{}{}
			}
		})
		<-d.gate
	}
	st := d.status()
	if d.postCursorOn && st != platform.DeliveryStatusFailed && st != platform.DeliveryStatusBlocked {
		defer d.focus.field.setSelection(d.postCursor, 0)
	}
	switch st {
	case platform.DeliveryStatusDelivered:
		d.focus.field.insertAtSelection(text)
		return platform.DeliveryResult{Status: platform.DeliveryStatusDelivered, Method: "paste"}
	case platform.DeliveryStatusUnknown:
		// 未知：可能已插入，但状态未知，学习侧必须一概不学。
		d.focus.field.insertAtSelection(text)
		return platform.DeliveryResult{Status: st, Method: "paste", Reason: "unknown", RetainedForCopy: true}
	default: // failed / blocked：未插入
		return platform.DeliveryResult{Status: st, Method: "none", Reason: "blocked", RetainedForCopy: true}
	}
}

// d14FocusFactory 模拟 platform 每会话绑定工厂。
type d14FocusFactory struct {
	mu             sync.Mutex
	target         platform.TargetInfo
	status         platform.DeliveryStatus
	sessions       []*d14SessionFocus
	initial        string
	initialSelLoc  int
	initialSelSet  bool
	windowMissing  bool
	rangeGate      chan struct{}
	rangeEntered   chan struct{}
	deliverGate    chan struct{}
	deliverEntered chan struct{}
	postCursor     int
	postCursorOn   bool
}

func (f *d14FocusFactory) CaptureTarget() (platform.TargetInfo, error) { return f.target, nil }

func (f *d14FocusFactory) VerifyTarget(platform.TargetInfo) (platform.TargetVerifyResult, error) {
	return platform.TargetVerifyResult{Valid: true}, nil
}

func (f *d14FocusFactory) NewSessionBinding() (platform.FocusInspector, platform.TextDeliverer, func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	selLoc := -1
	if f.initialSelSet {
		selLoc = f.initialSelLoc
	}
	field := d14NewField(f.target, f.initial, selLoc)
	field.windowMissing = f.windowMissing
	field.rangeGate = f.rangeGate
	field.rangeEntered = f.rangeEntered
	sess := &d14SessionFocus{field: field, target: f.target}
	del := &d14Deliverer{focus: sess, status: func() platform.DeliveryStatus {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.status
	}, gate: f.deliverGate, entered: f.deliverEntered, postCursor: f.postCursor, postCursorOn: f.postCursorOn}
	f.sessions = append(f.sessions, sess)
	return sess, del, func() {}
}

func (f *d14FocusFactory) setStatus(st platform.DeliveryStatus) {
	f.mu.Lock()
	f.status = st
	f.mu.Unlock()
}

func (f *d14FocusFactory) session(idx int) *d14SessionFocus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions[idx]
}

func (f *d14FocusFactory) sessionCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sessions)
}

type d14Speech struct {
	mu   sync.Mutex
	stop string
	next atomic.Int32
}

func (s *d14Speech) StartRealtime(_ context.Context, _, _, _, _ string) (string, error) {
	return "backend", nil
}

func (s *d14Speech) StopRealtime(_ string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stop, nil
}

func (s *d14Speech) CancelRealtime(_ string) error { return nil }

func (s *d14Speech) setStop(text string) {
	s.mu.Lock()
	s.stop = text
	s.mu.Unlock()
}

// d14Clock 是可控时钟：与真实时间同速推进，可人工跳进。
type d14Clock struct {
	mu       sync.Mutex
	baseReal time.Time
	baseFake time.Time
	offset   time.Duration
}

func newD14Clock() *d14Clock {
	now := time.Now().UTC()
	return &d14Clock{baseReal: now, baseFake: now}
}

func (c *d14Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.baseFake.Add(c.offset).Add(time.Since(c.baseReal))
}

func (c *d14Clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.offset += d
	c.mu.Unlock()
}

var d14Target = platform.TargetInfo{
	PID: 1001, BundleID: "com.apple.Notes", AppName: "Notes",
	IsEditable: true, Verified: true,
}

type d14Harness struct {
	dir      string
	prefMgr  *preferences.Manager
	learnMgr *preferences.LearningManager
	learning *LearningService
	coord    *dictation.Coordinator
	factory  *d14FocusFactory
	speech   *d14Speech
	clock    *d14Clock
}

func newD14Harness(t *testing.T) *d14Harness {
	t.Helper()
	dir := t.TempDir()
	prefMgr, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	learnMgr, err := preferences.NewLearningManager(dir)
	if err != nil {
		t.Fatalf("NewLearningManager: %v", err)
	}
	clock := newD14Clock()
	learning := NewLearningService(learnMgr, prefMgr, nil)
	learning.nowFn = clock.Now
	learning.pollInterval = 5 * time.Millisecond

	factory := &d14FocusFactory{target: d14Target, status: platform.DeliveryStatusDelivered}
	speech := &d14Speech{stop: "今天在沃克斯凯特上测试一下"}
	coord := dictation.NewCoordinator(dictation.Dependencies{
		Focus:     factory,
		Deliverer: &d14Deliverer{}, // 工厂配套投递器在每会话创建
		Speech:    speech,
	}, dictation.DefaultConfig())
	coord.SetLearningObserver(&deliveryLearningAdapter{svc: learning})

	h := &d14Harness{
		dir:     dir,
		prefMgr: prefMgr, learnMgr: learnMgr, learning: learning,
		coord: coord, factory: factory, speech: speech, clock: clock,
	}
	t.Cleanup(func() { _ = coord.Close() })
	return h
}

// runSession 走真实 Coordinator 手动路径：StartManual → Recording → StopManual → 终态。
func (h *d14Harness) runSession(t *testing.T) dictation.SessionSnapshot {
	t.Helper()
	if err := h.coord.StartManual(); err != nil {
		t.Fatalf("StartManual: %v", err)
	}
	h.waitState(t, dictation.StateRecording)
	if err := h.coord.StopManual(); err != nil {
		t.Fatalf("StopManual: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := h.coord.StateSnapshot()
		if snap.State == dictation.StateCompleted || snap.State == dictation.StateFailed || snap.State == dictation.StateCancelled {
			return snap
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("session did not terminate; last=%+v", h.coord.StateSnapshot())
	return dictation.SessionSnapshot{}
}

func (h *d14Harness) waitState(t *testing.T, want dictation.State) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if h.coord.StateSnapshot().State == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("state never became %s; last=%s", want, h.coord.StateSnapshot().State)
}

// waitBaseline 等待观察已建立基线（至少发生过范围读取）或观察被放弃（读取器被释放）。
func (h *d14Harness) waitBaseline(t *testing.T, sess *d14SessionFocus) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if r := sess.lastReader.Load(); r != nil {
			if r.rangeReads.Load() >= 1 {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("observation baseline never established (reads=0)")
}

func (h *d14Harness) waitCandidate(t *testing.T, occurrences int) preferences.LearningState {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := h.learnMgr.GetState()
		for _, c := range st.Candidates {
			if c.Original == "沃克斯凯特" && c.Corrected == "Voxkite" && c.Occurrences == occurrences {
				return st
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("candidate 沃克斯凯特->Voxkite x%d never appeared; state=%+v", occurrences, h.learnMgr.GetState())
	return preferences.LearningState{}
}

func (h *d14Harness) waitCandidatePair(t *testing.T, original, corrected string, occurrences int) preferences.LearningState {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := h.learnMgr.GetState()
		for _, c := range st.Candidates {
			if c.Original == original && c.Corrected == corrected && c.Occurrences == occurrences {
				return st
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("candidate %s->%s x%d never appeared; state=%+v", original, corrected, occurrences, h.learnMgr.GetState())
	return preferences.LearningState{}
}

func (h *d14Harness) waitLearned(t *testing.T) preferences.LearningState {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := h.learnMgr.GetState()
		if len(st.Learned) == 1 {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("learned term never promoted; state=%+v", h.learnMgr.GetState())
	return preferences.LearningState{}
}

// waitLearnedBound 等待晋升且个人词典同步绑定完成（同步在记录后异步完成）。
func (h *d14Harness) waitLearnedBound(t *testing.T) preferences.LearningState {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := h.learnMgr.GetState()
		if len(st.Learned) == 1 && st.Learned[0].VocabTermID != "" {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("learned term never bound; state=%+v", h.learnMgr.GetState())
	return preferences.LearningState{}
}

func (h *d14Harness) waitReleased(t *testing.T, r *d14Reader) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if r.releaseCalls.Load() >= 1 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("reader never released")
}

func TestD14_RealCoordinatorDeliveryLearnsAfterTwoDeliveries(t *testing.T) {
	h := newD14Harness(t)
	if _, err := h.learning.SetAutoLearnEnabled(true); err != nil {
		t.Fatalf("enable auto learn: %v", err)
	}

	// 第 1 次真实投递 + 用户局部纠错 → 仅进入候选，重复轮询不得晋升。
	snap := h.runSession(t)
	if snap.DeliveryResult.Status != platform.DeliveryStatusDelivered {
		t.Fatalf("session1 delivery=%q want delivered", snap.DeliveryResult.Status)
	}
	sess1 := h.factory.session(0)
	if sess1.retainCalls.Load() != 1 {
		t.Fatalf("session1 retainCalls=%d want 1（投递前独立保留）", sess1.retainCalls.Load())
	}
	h.waitBaseline(t, sess1)
	if !sess1.field.editWord("沃克斯凯特", "Voxkite") {
		t.Fatalf("field1 edit failed: %q", sess1.field.textNow())
	}
	st := h.waitCandidate(t, 1)
	if len(st.Learned) != 0 {
		t.Fatalf("一次投递不得晋升: %+v", st.Learned)
	}
	reader1 := sess1.lastReader.Load()
	h.waitReleased(t, reader1)
	// 让轮询继续跑一段时间，确认不会重复计数晋升。
	time.Sleep(250 * time.Millisecond)
	st = h.learnMgr.GetState()
	if len(st.Candidates) != 1 || st.Candidates[0].Occurrences != 1 || len(st.Learned) != 0 {
		t.Fatalf("重复轮询不得重复记录: candidates=%+v learned=%+v", st.Candidates, st.Learned)
	}
	if got := reader1.releaseCalls.Load(); got != 1 {
		t.Fatalf("reader1 releaseCalls=%d want 恰 1", got)
	}
	if applied, _ := h.prefMgr.ApplyEnabledTerms("打开沃克斯凯特", "global"); applied != "打开沃克斯凯特" {
		t.Fatalf("晋升前词典不应生效, got %q", applied)
	}

	// 第 2 次独立投递 + 相同纠错 → 达到阈值真实入词典并生效。
	snap = h.runSession(t)
	if snap.DeliveryResult.Status != platform.DeliveryStatusDelivered {
		t.Fatalf("session2 delivery=%q want delivered", snap.DeliveryResult.Status)
	}
	sess2 := h.factory.session(1)
	h.waitBaseline(t, sess2)
	if !sess2.field.editWord("沃克斯凯特", "Voxkite") {
		t.Fatalf("field2 edit failed: %q", sess2.field.textNow())
	}
	st = h.waitLearnedBound(t)
	if st.Learned[0].Original != "沃克斯凯特" || st.Learned[0].Corrected != "Voxkite" || !st.Learned[0].Enabled {
		t.Fatalf("learned term unexpected: %+v", st.Learned[0])
	}
	if st.Learned[0].VocabTermID == "" {
		t.Fatalf("晋升词条未绑定个人词典 ID: %+v", st.Learned[0])
	}
	if applied, _ := h.prefMgr.ApplyEnabledTerms("打开沃克斯凯特", "global"); applied != "打开Voxkite" {
		t.Fatalf("词典未真实生效, got %q", applied)
	}
}

func TestD14_DefaultOffZeroReadsEvenWhenContextAwareOn(t *testing.T) {
	h := newD14Harness(t)
	// 上下文感知开启不得连带启用学习读取；自动学习保持默认关闭。
	if _, err := h.learning.SetContextAwareEnabled(true); err != nil {
		t.Fatalf("enable context: %v", err)
	}
	snap := h.runSession(t)
	if snap.DeliveryResult.Status != platform.DeliveryStatusDelivered {
		t.Fatalf("delivery=%q want delivered", snap.DeliveryResult.Status)
	}
	sess := h.factory.session(0)
	if !sess.field.editWord("沃克斯凯特", "Voxkite") {
		t.Fatalf("edit failed")
	}
	time.Sleep(300 * time.Millisecond)
	if got := sess.retainCalls.Load(); got != 0 {
		t.Fatalf("默认关闭时 retainCalls=%d want 0（零新增读取）", got)
	}
	if r := sess.lastReader.Load(); r != nil {
		t.Fatalf("默认关闭时不应创建读取器")
	}
	st := h.learnMgr.GetState()
	if !st.Config.ContextAwareEnabled || st.Config.AutoLearnEnabled {
		t.Fatalf("config unexpected: %+v", st.Config)
	}
	if len(st.Candidates) != 0 || len(st.Learned) != 0 {
		t.Fatalf("默认关闭时不得学习: %+v", st)
	}
}

func TestD14_NonDeliveredStatusesNeverLearn(t *testing.T) {
	for _, status := range []platform.DeliveryStatus{
		platform.DeliveryStatusFailed,
		platform.DeliveryStatusUnknown,
		platform.DeliveryStatusBlocked,
	} {
		t.Run(string(status), func(t *testing.T) {
			h := newD14Harness(t)
			if _, err := h.learning.SetAutoLearnEnabled(true); err != nil {
				t.Fatalf("enable: %v", err)
			}
			h.factory.setStatus(status)
			snap := h.runSession(t)
			if snap.DeliveryResult.Status != status {
				t.Fatalf("delivery=%q want %q", snap.DeliveryResult.Status, status)
			}
			sess := h.factory.session(0)
			// 用户事后在字段里打出纠错文本，也不得被学习（状态不是 Delivered）。
			sess.field.replaceRange(0, d14UTF16Len(sess.field.textNow()), "今天在Voxkite上测试一下")
			time.Sleep(300 * time.Millisecond)
			if r := sess.lastReader.Load(); r != nil {
				if r.stateReads.Load() != 0 || r.rangeReads.Load() != 0 {
					t.Fatalf("非成功投递不得读取: state=%d range=%d", r.stateReads.Load(), r.rangeReads.Load())
				}
				if got := r.releaseCalls.Load(); got != 1 {
					t.Fatalf("reader releaseCalls=%d want 恰 1", got)
				}
			}
			st := h.learnMgr.GetState()
			if len(st.Candidates) != 0 || len(st.Learned) != 0 {
				t.Fatalf("状态 %s 不得学习: %+v", status, st)
			}
		})
	}
}

func TestD14_SensitiveDeliveredTextSkipsRetention(t *testing.T) {
	h := newD14Harness(t)
	if _, err := h.learning.SetAutoLearnEnabled(true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	h.speech.setStop("我的密钥是 sk-abcdefgh123456 请勿外泄")
	snap := h.runSession(t)
	if snap.DeliveryResult.Status != platform.DeliveryStatusDelivered {
		t.Fatalf("delivery=%q want delivered", snap.DeliveryResult.Status)
	}
	sess := h.factory.session(0)
	time.Sleep(250 * time.Millisecond)
	if got := sess.retainCalls.Load(); got != 0 {
		t.Fatalf("敏感投递文本 retainCalls=%d want 0", got)
	}
	st := h.learnMgr.GetState()
	if len(st.Candidates) != 0 || len(st.Learned) != 0 {
		t.Fatalf("敏感文本不得学习: %+v", st)
	}
}

func TestD14_SecureOrSwitchedAfterDeliveryAbandons(t *testing.T) {
	t.Run("secure", func(t *testing.T) {
		h := newD14Harness(t)
		_, _ = h.learning.SetAutoLearnEnabled(true)
		h.runSession(t)
		sess := h.factory.session(0)
		h.waitBaseline(t, sess)
		sess.field.setSecure(true)
		_ = sess.field.editWord("沃克斯凯特", "Voxkite")
		h.waitReleased(t, sess.lastReader.Load())
		time.Sleep(200 * time.Millisecond)
		if st := h.learnMgr.GetState(); len(st.Candidates) != 0 || len(st.Learned) != 0 {
			t.Fatalf("密码字段不得学习: %+v", st)
		}
	})
	t.Run("switched", func(t *testing.T) {
		h := newD14Harness(t)
		_, _ = h.learning.SetAutoLearnEnabled(true)
		h.runSession(t)
		sess := h.factory.session(0)
		h.waitBaseline(t, sess)
		sess.field.setSwitched(true)
		_ = sess.field.editWord("沃克斯凯特", "Voxkite")
		h.waitReleased(t, sess.lastReader.Load())
		time.Sleep(200 * time.Millisecond)
		if st := h.learnMgr.GetState(); len(st.Candidates) != 0 || len(st.Learned) != 0 {
			t.Fatalf("目标切换后不得学习: %+v", st)
		}
	})
}

func TestD14_ToggleOffTimeoutAndNewSessionCancelObservation(t *testing.T) {
	t.Run("toggle_off", func(t *testing.T) {
		h := newD14Harness(t)
		_, _ = h.learning.SetAutoLearnEnabled(true)
		h.runSession(t)
		sess := h.factory.session(0)
		h.waitBaseline(t, sess)
		if _, err := h.learning.SetAutoLearnEnabled(false); err != nil {
			t.Fatalf("disable: %v", err)
		}
		h.waitReleased(t, sess.lastReader.Load())
		_ = sess.field.editWord("沃克斯凯特", "Voxkite")
		time.Sleep(200 * time.Millisecond)
		if st := h.learnMgr.GetState(); len(st.Candidates) != 0 {
			t.Fatalf("关闭后迟到结果不得回写: %+v", st.Candidates)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		h := newD14Harness(t)
		_, _ = h.learning.SetAutoLearnEnabled(true)
		h.runSession(t)
		sess := h.factory.session(0)
		h.waitBaseline(t, sess)
		h.clock.Advance(dictation.DefaultObserveWindow + time.Second)
		_ = sess.field.editWord("沃克斯凯特", "Voxkite")
		h.waitReleased(t, sess.lastReader.Load())
		time.Sleep(200 * time.Millisecond)
		if st := h.learnMgr.GetState(); len(st.Candidates) != 0 {
			t.Fatalf("超时后不得学习: %+v", st.Candidates)
		}
	})
	t.Run("new_session", func(t *testing.T) {
		h := newD14Harness(t)
		_, _ = h.learning.SetAutoLearnEnabled(true)
		h.runSession(t)
		sess := h.factory.session(0)
		h.waitBaseline(t, sess)
		reader1 := sess.lastReader.Load()
		if err := h.coord.StartManual(); err != nil {
			t.Fatalf("start session2: %v", err)
		}
		h.waitReleased(t, reader1)
		_ = h.coord.Cancel()
		_ = sess.field.editWord("沃克斯凯特", "Voxkite")
		time.Sleep(200 * time.Millisecond)
		if st := h.learnMgr.GetState(); len(st.Candidates) != 0 {
			t.Fatalf("新会话取消后旧观察不得回写: %+v", st.Candidates)
		}
	})
}

func TestD14_ConflictAndHandEditedVocabPreserved(t *testing.T) {
	h := newD14Harness(t)
	_, _ = h.learning.SetAutoLearnEnabled(true)
	// 已有手工词条与将学习来源冲突：学习晋升不得覆盖它。
	manual, err := h.prefMgr.UpsertTerm(preferences.VocabularyTerm{
		Source: "沃克斯凯特", Target: "ManualKai", Scope: preferences.GlobalScope, Enabled: true,
	})
	if err != nil {
		t.Fatalf("manual term: %v", err)
	}
	for i := 0; i < 2; i++ {
		h.runSession(t)
		sess := h.factory.session(i)
		h.waitBaseline(t, sess)
		if !sess.field.editWord("沃克斯凯特", "Voxkite") {
			t.Fatalf("edit %d failed", i)
		}
		if i == 0 {
			// 第二会话开始会取消首次观察，须确认首次纠错已回写后才开始下一次投递。
			h.waitCandidate(t, 1)
		}
	}
	st := h.waitLearned(t)
	if applied, _ := h.prefMgr.ApplyEnabledTerms("打开沃克斯凯特", "global"); applied != "打开ManualKai" {
		t.Fatalf("冲突时手工词条应保留, got %q", applied)
	}
	// 撤销学习词条不得删除手工词条。
	if err := h.learning.RevokeLearnedTerm(st.Learned[0].ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	found := false
	for _, term := range h.prefMgr.ListTerms("") {
		if term.ID == manual.ID && term.Target == "ManualKai" {
			found = true
		}
	}
	if !found {
		t.Fatalf("撤销学习词条影响了手工词条: %+v", h.prefMgr.ListTerms(""))
	}
}

func TestD14_HandEditedBoundTermProtectedFromToggleAndRevoke(t *testing.T) {
	h := newD14Harness(t)
	_, _ = h.learning.SetAutoLearnEnabled(true)
	for i := 0; i < 2; i++ {
		h.runSession(t)
		sess := h.factory.session(i)
		h.waitBaseline(t, sess)
		if !sess.field.editWord("沃克斯凯特", "Voxkite") {
			t.Fatalf("edit %d failed", i)
		}
		if i == 0 {
			// 第二会话开始会取消首次观察，须确认首次纠错已回写后才开始下一次投递。
			h.waitCandidate(t, 1)
		}
	}
	st := h.waitLearnedBound(t)
	learned := st.Learned[0]
	if learned.VocabTermID == "" {
		t.Fatalf("expected bound vocab term, got %+v", learned)
	}
	// 用户手改已绑定词条的目标。
	if _, err := h.prefMgr.UpsertTerm(preferences.VocabularyTerm{
		ID: learned.VocabTermID, Source: "沃克斯凯特", Target: "UserEdited",
		Scope: preferences.GlobalScope, Enabled: true,
	}); err != nil {
		t.Fatalf("hand edit: %v", err)
	}
	// 停用/撤销学习侧不得改动用户手改词条。
	if _, err := h.learning.ToggleLearnedTerm(learned.ID, false); err != nil {
		t.Fatalf("toggle learned: %v", err)
	}
	if applied, _ := h.prefMgr.ApplyEnabledTerms("打开沃克斯凯特", "global"); applied != "打开UserEdited" {
		t.Fatalf("停用学习词条改动了手改词条, got %q", applied)
	}
	if err := h.learning.RevokeLearnedTerm(learned.ID); err != nil {
		t.Fatalf("revoke learned: %v", err)
	}
	found := false
	for _, term := range h.prefMgr.ListTerms("") {
		if term.ID == learned.VocabTermID && term.Target == "UserEdited" {
			found = true
		}
	}
	if !found {
		t.Fatalf("撤销学习词条删除了手改词条: %+v", h.prefMgr.ListTerms(""))
	}
}

// --- 主控回修追加：预投递元数据、长度规则、慢路径与代次串行 ---

func (h *d14Harness) assertNoCandidate(t *testing.T, msg string) {
	t.Helper()
	st := h.learnMgr.GetState()
	if len(st.Candidates) != 0 || len(st.Learned) != 0 {
		t.Fatalf("%s: candidates=%+v learned=%+v", msg, st.Candidates, st.Learned)
	}
}

func TestD14_MovedCursorAfterDeliveryNeverReadsRange(t *testing.T) {
	h := newD14Harness(t)
	_, _ = h.learning.SetAutoLearnEnabled(true)
	h.factory.initial = "备注："
	h.factory.postCursorOn = true
	h.factory.postCursor = 1 // 投递后光标被移入无关前缀位置
	h.speech.setStop("请用openai协议做推理")
	h.runSession(t)
	sess := h.factory.session(0)
	reader := sess.lastReader.Load()
	if reader == nil {
		t.Fatal("expected retained reader")
	}
	h.waitReleased(t, reader)
	time.Sleep(150 * time.Millisecond)
	if got := reader.rangeReads.Load(); got != 0 {
		t.Fatalf("移光标后 rangeReads=%d want 0（不得倒推读取无关文字）requests=%v", got, reader.requestsSnapshot())
	}
	_ = sess.field.editWord("openai", "OpenAI")
	time.Sleep(200 * time.Millisecond)
	h.assertNoCandidate(t, "移光标后不得学习")
}

func TestD14_WindowMissingRejectsRetention(t *testing.T) {
	h := newD14Harness(t)
	_, _ = h.learning.SetAutoLearnEnabled(true)
	h.factory.windowMissing = true
	h.runSession(t)
	sess := h.factory.session(0)
	if r := sess.lastReader.Load(); r != nil {
		t.Fatalf("无原窗口引用时不应创建读取器, got %+v", r)
	}
	_ = sess.field.editWord("沃克斯凯特", "Voxkite")
	time.Sleep(250 * time.Millisecond)
	h.assertNoCandidate(t, "无原窗口引用不得学习")
}

func TestD14_NonExclusiveLengthChangeAbandonsWithoutExpandedRead(t *testing.T) {
	h := newD14Harness(t)
	_, _ = h.learning.SetAutoLearnEnabled(true)
	h.factory.initial = "备注："
	h.speech.setStop("今天在沃克斯凯特上测试")
	h.runSession(t)
	sess := h.factory.session(0)
	h.waitBaseline(t, sess)
	reader := sess.lastReader.Load()
	deliveredUTF16 := d14UTF16Len("今天在沃克斯凯特上测试")
	if !sess.field.editWord("沃克斯凯特", "Voxkite") { // 长度 +2
		t.Fatal("edit failed")
	}
	h.waitReleased(t, reader)
	time.Sleep(150 * time.Millisecond)
	for _, req := range reader.requestsSnapshot() {
		if req[0] != 3 || req[1] != deliveredUTF16 {
			t.Fatalf("请求越界/扩展范围: %v want loc=3 len=%d", req, deliveredUTF16)
		}
	}
	h.assertNoCandidate(t, "已有前后文时长度变化必须放弃")
}

func TestD14_AppendOutsideAndMisalignmentAbandon(t *testing.T) {
	t.Run("append", func(t *testing.T) {
		h := newD14Harness(t)
		_, _ = h.learning.SetAutoLearnEnabled(true)
		h.factory.initial = "备注："
		h.speech.setStop("请用openai协议做推理")
		h.runSession(t)
		sess := h.factory.session(0)
		h.waitBaseline(t, sess)
		reader := sess.lastReader.Load()
		sess.field.appendTextAtEnd("后续追加的文字")
		h.waitReleased(t, reader)
		for _, req := range reader.requestsSnapshot() {
			if req[1] != d14UTF16Len("请用openai协议做推理") {
				t.Fatalf("追加后请求了扩展范围: %v", req)
			}
		}
		h.assertNoCandidate(t, "后续追加不得当纠错")
	})
	t.Run("misalign", func(t *testing.T) {
		h := newD14Harness(t)
		_, _ = h.learning.SetAutoLearnEnabled(true)
		h.factory.initial = "备注："
		h.speech.setStop("请用openai协议做推理")
		h.runSession(t)
		sess := h.factory.session(0)
		h.waitBaseline(t, sess)
		reader := sess.lastReader.Load()
		sess.field.insertAtUTF16(0, "插入")
		h.waitReleased(t, reader)
		for _, req := range reader.requestsSnapshot() {
			if req[1] != d14UTF16Len("请用openai协议做推理") {
				t.Fatalf("错位后请求了扩展范围: %v", req)
			}
		}
		h.assertNoCandidate(t, "错位不得学习")
	})
}

func TestD14_PartialSelectionOutOfBoundsEnds(t *testing.T) {
	h := newD14Harness(t)
	_, _ = h.learning.SetAutoLearnEnabled(true)
	h.factory.initial = "备注："
	h.speech.setStop("请用openai协议做推理")
	h.runSession(t)
	sess := h.factory.session(0)
	h.waitBaseline(t, sess)
	reader := sess.lastReader.Load()
	// 部分选区越过插入范围右界（loc=3, D=13 → 范围 [3,16)，选 [10,20) 越界）。
	sess.field.setSelection(10, 10)
	h.waitReleased(t, reader)
	_ = sess.field.editWord("openai", "OpenAI")
	time.Sleep(200 * time.Millisecond)
	h.assertNoCandidate(t, "部分选区越界必须立即结束")
}

func TestD14_SameLengthCorrectionWithContextAndEmoji(t *testing.T) {
	h := newD14Harness(t)
	_, _ = h.learning.SetAutoLearnEnabled(true)
	h.factory.initial = "备注："
	h.speech.setStop("用🚀openai协议做推理吧")
	h.runSession(t)
	sess := h.factory.session(0)
	h.waitBaseline(t, sess)
	if !sess.field.editWord("openai", "OpenAI") { // 同 UTF-16 长度，代理对在范围外
		t.Fatal("edit failed")
	}
	h.waitCandidatePair(t, "openai", "OpenAI", 1)
}

func TestD14_ExclusiveLargeAppendAbandonsAndSmallAppendNotLearned(t *testing.T) {
	t.Run("large", func(t *testing.T) {
		h := newD14Harness(t)
		_, _ = h.learning.SetAutoLearnEnabled(true)
		// 初始为空控件（独占插入）：大段追加必须在读取扩展范围前放弃。
		h.runSession(t)
		sess := h.factory.session(0)
		h.waitBaseline(t, sess)
		reader := sess.lastReader.Load()
		sess.field.appendTextAtEnd(strings.Repeat("追", 60))
		h.waitReleased(t, reader)
		for _, req := range reader.requestsSnapshot() {
			if req[1] != d14UTF16Len("今天在沃克斯凯特上测试一下") {
				t.Fatalf("大段追加请求了扩展范围: %v", req)
			}
		}
		h.assertNoCandidate(t, "大段追加不得学习")
	})
	t.Run("small_append", func(t *testing.T) {
		h := newD14Harness(t)
		_, _ = h.learning.SetAutoLearnEnabled(true)
		h.runSession(t)
		sess := h.factory.session(0)
		h.waitBaseline(t, sess)
		sess.field.appendTextAtEnd("追加")
		h.waitReleased(t, sess.lastReader.Load())
		for _, req := range sess.lastReader.Load().requestsSnapshot() {
			if req[1] > d14UTF16Len("今天在沃克斯凯特上测试一下") {
				t.Fatalf("短追加不应读取后续输入: %v", req)
			}
		}
		h.assertNoCandidate(t, "纯追加不得当纠错")
	})
}

func TestD14_UpdateConfigDisableCancelsObservation(t *testing.T) {
	h := newD14Harness(t)
	_, _ = h.learning.SetAutoLearnEnabled(true)
	h.runSession(t)
	sess := h.factory.session(0)
	h.waitBaseline(t, sess)
	cfg := h.learnMgr.GetState().Config
	cfg.AutoLearnEnabled = false
	if _, err := h.learning.UpdateConfig(cfg); err != nil {
		t.Fatalf("UpdateConfig disable: %v", err)
	}
	h.waitReleased(t, sess.lastReader.Load())
	_ = sess.field.editWord("沃克斯凯特", "Voxkite")
	time.Sleep(200 * time.Millisecond)
	h.assertNoCandidate(t, "UpdateConfig 关闭后迟到结果不得回写")
}

func TestD14_SlowDeliverToggleReopenDoesNotRestartObservation(t *testing.T) {
	h := newD14Harness(t)
	_, _ = h.learning.SetAutoLearnEnabled(true)
	h.factory.deliverGate = make(chan struct{})
	h.factory.deliverEntered = make(chan struct{}, 1)
	if err := h.coord.StartManual(); err != nil {
		t.Fatalf("StartManual: %v", err)
	}
	h.waitState(t, dictation.StateRecording)
	if err := h.coord.StopManual(); err != nil {
		t.Fatalf("StopManual: %v", err)
	}
	select {
	case <-h.factory.deliverEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("deliverer never entered gated Deliver")
	}
	sess := h.factory.session(0)
	reader := sess.lastReader.Load()
	if reader == nil {
		t.Fatal("reader must be retained before gated Deliver")
	}
	// 投递阻塞期间关闭再开启：旧代次交接必须被拒，不得重启观察。
	if _, err := h.learning.SetAutoLearnEnabled(false); err != nil {
		t.Fatalf("disable during deliver: %v", err)
	}
	if _, err := h.learning.SetAutoLearnEnabled(true); err != nil {
		t.Fatalf("re-enable during deliver: %v", err)
	}
	close(h.factory.deliverGate)
	snap := h.waitTerminal(t)
	if snap.DeliveryResult.Status != platform.DeliveryStatusDelivered {
		t.Fatalf("delivery=%q want delivered", snap.DeliveryResult.Status)
	}
	h.waitReleased(t, reader)
	_ = sess.field.editWord("沃克斯凯特", "Voxkite")
	time.Sleep(250 * time.Millisecond)
	if reader.stateReads.Load() != 0 || reader.rangeReads.Load() != 0 {
		t.Fatalf("旧代不得重启观察: state=%d range=%d", reader.stateReads.Load(), reader.rangeReads.Load())
	}
	h.assertNoCandidate(t, "慢投递旧代不得学习")
}

func (h *d14Harness) waitTerminal(t *testing.T) dictation.SessionSnapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := h.coord.StateSnapshot()
		if snap.State == dictation.StateCompleted || snap.State == dictation.StateFailed || snap.State == dictation.StateCancelled {
			return snap
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("session did not terminate")
	return dictation.SessionSnapshot{}
}

func TestD14_SlowFirstReadCancelDoesNotWrite(t *testing.T) {
	h := newD14Harness(t)
	_, _ = h.learning.SetAutoLearnEnabled(true)
	h.factory.rangeGate = make(chan struct{})
	h.factory.rangeEntered = make(chan struct{}, 1)
	h.runSession(t)
	sess := h.factory.session(0)
	reader := sess.lastReader.Load()
	if reader == nil {
		t.Fatal("expected reader")
	}
	select {
	case <-h.factory.rangeEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("first range read never entered gate")
	}
	if _, err := h.learning.SetAutoLearnEnabled(false); err != nil {
		t.Fatalf("disable during slow read: %v", err)
	}
	close(h.factory.rangeGate)
	h.waitReleased(t, reader)
	_ = sess.field.editWord("沃克斯凯特", "Voxkite")
	time.Sleep(200 * time.Millisecond)
	if got := reader.rangeReads.Load(); got > 1 {
		t.Fatalf("慢首读取消后 rangeReads=%d want 至多 1（仅门控那次）", got)
	}
	h.assertNoCandidate(t, "慢首读取消后不得回写")
}

func TestD14_ObserveFailureLogsCodeWithoutText(t *testing.T) {
	h := newD14Harness(t)
	_, _ = h.learning.SetAutoLearnEnabled(true)
	var mu sync.Mutex
	var codes []string
	h.learning.observeErrLog = func(code string) {
		mu.Lock()
		codes = append(codes, code)
		mu.Unlock()
	}
	h.runSession(t)
	sess := h.factory.session(0)
	h.waitBaseline(t, sess)
	// 以目录占用学习状态文件路径使原子 rename 失败（仅临时目录，不触真实配置）。
	if err := os.Remove(h.dir + "/learning_state.json"); err != nil {
		t.Fatalf("remove learning state file: %v", err)
	}
	if err := os.Mkdir(h.dir+"/learning_state.json", 0o700); err != nil {
		t.Fatalf("mkdir blocking path: %v", err)
	}
	if !sess.field.editWord("沃克斯凯特", "Voxkite") {
		t.Fatal("edit failed")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(codes)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(codes) == 0 {
		t.Fatal("observe failure was not logged with a code")
	}
	for _, code := range codes {
		if strings.Contains(code, "沃克斯凯特") || strings.Contains(code, "Voxkite") || strings.Contains(code, "今天在") {
			t.Fatalf("failure log leaked text via code %q", code)
		}
	}
}

func TestD14_HandEditedNoteProtectsBoundTerm(t *testing.T) {
	h := newD14Harness(t)
	_, _ = h.learning.SetAutoLearnEnabled(true)
	for i := 0; i < 2; i++ {
		h.runSession(t)
		sess := h.factory.session(i)
		h.waitBaseline(t, sess)
		if !sess.field.editWord("沃克斯凯特", "Voxkite") {
			t.Fatalf("edit %d failed", i)
		}
		if i == 0 {
			h.waitCandidate(t, 1)
		}
	}
	st := h.waitLearnedBound(t)
	learned := st.Learned[0]
	// 仅修改备注（含自动前缀追加文字）：完整比较应认定为手改。
	if _, err := h.prefMgr.UpsertTerm(preferences.VocabularyTerm{
		ID: learned.VocabTermID, Source: "沃克斯凯特", Target: "Voxkite",
		Scope: preferences.GlobalScope, CaseSensitive: true, Enabled: true,
		Note: "自动词汇学习(Notes) 用户备注",
	}); err != nil {
		t.Fatalf("hand edit note: %v", err)
	}
	if err := h.learning.RevokeLearnedTerm(learned.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	found := false
	for _, term := range h.prefMgr.ListTerms("") {
		if term.ID == learned.VocabTermID {
			found = true
		}
	}
	if !found {
		t.Fatalf("仅改备注的词条不应被撤销联动删除: %+v", h.prefMgr.ListTerms(""))
	}
}
