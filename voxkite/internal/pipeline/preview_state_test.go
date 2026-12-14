package pipeline

import (
	"math"
	"testing"
)

// TestPreviewStateZeroValueIsNoop 覆盖零值：预览默认关闭，所有调用都是
// 无副作用的空操作。
func TestPreviewStateZeroValueIsNoop(t *testing.T) {
	var p previewState

	if p.begin(1) {
		t.Fatal("begin: the zero value must not accept a segment")
	}
	rev, ok := p.next(1)
	if ok || rev != 0 {
		t.Fatalf("next: the zero value returned (%d, %v), want (0, false)", rev, ok)
	}
	p.end(1)
	p.cancel()
	if p != (previewState{}) {
		t.Fatalf("disabled zero value changed: %+v", p)
	}
}

// TestPreviewStateDisabledIsNoop 覆盖显式禁用：newPreviewState(false) 与零值
// 行为一致。
func TestPreviewStateDisabledIsNoop(t *testing.T) {
	p := newPreviewState(false)

	if p.begin(1) {
		t.Fatal("begin: the disabled state must not accept a segment")
	}
	rev, ok := p.next(1)
	if ok || rev != 0 {
		t.Fatalf("next: the disabled state returned (%d, %v), want (0, false)", rev, ok)
	}
	p.end(1)
	if p.begin(2) {
		t.Fatal("begin: the disabled state must not accept a segment after end")
	}
	p.cancel()
	if p != newPreviewState(false) {
		t.Fatalf("explicitly disabled state changed: %+v", p)
	}
}

// TestPreviewStateEnabledRevisions 覆盖启用后的正常路径：begin 接受 ID，
// next 从 1 起递增。
func TestPreviewStateEnabledRevisions(t *testing.T) {
	p := newPreviewState(true)

	if !p.begin(1) {
		t.Fatal("begin: the enabled state must accept the first segment")
	}
	rev, ok := p.next(1)
	if !ok || rev != 1 {
		t.Fatalf("next: got (%d, %v), want (1, true)", rev, ok)
	}
	rev, ok = p.next(1)
	if !ok || rev != 2 {
		t.Fatalf("next: got (%d, %v), want (2, true)", rev, ok)
	}
	rev, ok = p.next(2)
	if ok || rev != 0 {
		t.Fatalf("next: an inactive segment returned (%d, %v), want (0, false)", rev, ok)
	}
}

// TestPreviewStateBeginRejectsNonIncreasing 覆盖 begin 的准入规则：只接受
// 严格递增的正 ID；重复或落后的 begin 不重置 revision。
func TestPreviewStateBeginRejectsNonIncreasing(t *testing.T) {
	p := newPreviewState(true)

	if p.begin(0) {
		t.Fatal("begin: the zero ID must be refused")
	}
	if p.begin(-1) {
		t.Fatal("begin: a negative ID must be refused")
	}
	if !p.begin(1) {
		t.Fatal("begin: the first segment must be accepted")
	}
	if _, ok := p.next(1); !ok {
		t.Fatal("next: the active segment must yield a revision")
	}
	if p.begin(1) {
		t.Fatal("begin: a repeated ID must be refused")
	}
	rev, ok := p.next(1)
	if !ok || rev != 2 {
		t.Fatalf("next: a refused begin reset the revision, got (%d, %v), want (2, true)", rev, ok)
	}
	if !p.begin(2) {
		t.Fatal("begin: a strictly greater ID must be accepted")
	}
	if p.begin(1) {
		t.Fatal("begin: a lagging ID must be refused")
	}
}

// TestPreviewStateNewSegmentInvalidatesOld 覆盖新片段生效后旧 ID 失效，且新
// 片段的 revision 重新从 1 起。
func TestPreviewStateNewSegmentInvalidatesOld(t *testing.T) {
	p := newPreviewState(true)

	if !p.begin(1) {
		t.Fatal("begin: the first segment must be accepted")
	}
	if _, ok := p.next(1); !ok {
		t.Fatal("next: the active segment must yield a revision")
	}
	if !p.begin(2) {
		t.Fatal("begin: the second segment must be accepted")
	}
	if rev, ok := p.next(1); ok || rev != 0 {
		t.Fatalf("next: the superseded segment returned (%d, %v), want (0, false)", rev, ok)
	}
	rev, ok := p.next(2)
	if !ok || rev != 1 {
		t.Fatalf("next: got (%d, %v), want (1, true)", rev, ok)
	}
}

// TestPreviewStateEndClosesOnlyActive 覆盖 end：只让匹配的活跃 ID 失效，错误
// 的 ID 不能关闭新片段，迟到的 next 被拒绝。
func TestPreviewStateEndClosesOnlyActive(t *testing.T) {
	p := newPreviewState(true)

	if !p.begin(1) {
		t.Fatal("begin: the first segment must be accepted")
	}
	if !p.begin(2) {
		t.Fatal("begin: the second segment must be accepted")
	}
	p.end(1)
	if rev, ok := p.next(2); !ok || rev != 1 {
		t.Fatalf("next: an end with a stale ID closed the active segment, got (%d, %v)", rev, ok)
	}
	p.end(2)
	if rev, ok := p.next(2); ok || rev != 0 {
		t.Fatalf("next: the closed segment returned (%d, %v), want (0, false)", rev, ok)
	}
	if rev, ok := p.next(2); ok || rev != 0 {
		t.Fatalf("next: a late callback returned (%d, %v), want (0, false)", rev, ok)
	}
}

// TestPreviewStateEndKeepsIDClosed 覆盖结束的片段不能重新打开。
func TestPreviewStateEndKeepsIDClosed(t *testing.T) {
	p := newPreviewState(true)

	if !p.begin(1) {
		t.Fatal("begin: the first segment must be accepted")
	}
	p.end(1)
	if p.begin(1) {
		t.Fatal("begin: a closed segment must not be reopened")
	}
	if !p.begin(2) {
		t.Fatal("begin: a new segment must still be accepted after end")
	}
	if p.begin(1) {
		t.Fatal("begin: a closed segment must not be reopened after a new segment")
	}
}

// TestPreviewStateCancelIsPermanent 覆盖 cancel：清空活跃片段，并永久拒绝该
// 会话的预览；cancel 幂等。
func TestPreviewStateCancelIsPermanent(t *testing.T) {
	p := newPreviewState(true)

	if !p.begin(1) {
		t.Fatal("begin: the first segment must be accepted")
	}
	p.cancel()
	p.cancel()
	if p.begin(1) {
		t.Fatal("begin: a canceled session must not accept a segment")
	}
	if p.begin(2) {
		t.Fatal("begin: a canceled session must not accept a new segment")
	}
	if rev, ok := p.next(1); ok || rev != 0 {
		t.Fatalf("next: a canceled session returned (%d, %v), want (0, false)", rev, ok)
	}
	if rev, ok := p.next(2); ok || rev != 0 {
		t.Fatalf("next: a canceled session returned (%d, %v), want (0, false)", rev, ok)
	}
}

// TestPreviewStateRevisionOverflow 覆盖 revision 溢出：达到上限后拒绝继续
// 分配，且不再增长。
func TestPreviewStateRevisionOverflow(t *testing.T) {
	p := newPreviewState(true)

	if !p.begin(1) {
		t.Fatal("begin: the first segment must be accepted")
	}
	p.revision = math.MaxInt
	rev, ok := p.next(1)
	if ok || rev != 0 {
		t.Fatalf("next: the overflow returned (%d, %v), want (0, false)", rev, ok)
	}
	if p.revision != math.MaxInt {
		t.Fatalf("next: the overflow grew the revision to %d", p.revision)
	}
}
