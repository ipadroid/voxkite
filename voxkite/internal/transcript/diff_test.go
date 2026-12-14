package transcript

import (
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

// diffTimeLimit is the budget of the large input tests.
//
// The requirement is that a 10000 rune diff finishes in two seconds. The
// race detector instruments every memory access and slows the dynamic
// program down by about twenty times, so the budget is scaled when the test
// binary is race instrumented.
func diffTimeLimit() time.Duration {
	if raceDetectorEnabled() {
		return 30 * time.Second
	}
	return 2 * time.Second
}

// raceDetectorEnabled reports whether the test binary was built with the
// race detector.
func raceDetectorEnabled() bool {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return false
	}
	for _, s := range info.Settings {
		if s.Key == "-race" && s.Value == "true" {
			return true
		}
	}
	return false
}

func TestDiffIdentical(t *testing.T) {
	ops := Diff("hello world", "hello world")
	if HasChanges(ops) {
		t.Fatalf("ops = %+v, want no change", ops)
	}
	if len(ops) != 1 || ops[0].Kind != OpEqual || ops[0].Text != "hello world" {
		t.Fatalf("ops = %+v", ops)
	}
}

func TestDiffEmpty(t *testing.T) {
	if ops := Diff("", ""); len(ops) != 0 {
		t.Fatalf("Diff(\"\", \"\") = %+v, want none", ops)
	}
	ops := Diff("", "abc")
	if len(ops) != 1 || ops[0].Kind != OpInsert || ops[0].Text != "abc" {
		t.Fatalf("ops = %+v", ops)
	}
	ops = Diff("abc", "")
	if len(ops) != 1 || ops[0].Kind != OpDelete || ops[0].Text != "abc" {
		t.Fatalf("ops = %+v", ops)
	}
}

func TestDiffInsertDeleteReplace(t *testing.T) {
	cases := []struct {
		name          string
		before, after string
		want          []Op
	}{
		{
			name:   "insert",
			before: "ac",
			after:  "abc",
			want:   []Op{{OpEqual, "a"}, {OpInsert, "b"}, {OpEqual, "c"}},
		},
		{
			name:   "delete",
			before: "abc",
			after:  "ac",
			want:   []Op{{OpEqual, "a"}, {OpDelete, "b"}, {OpEqual, "c"}},
		},
		{
			name:   "replace",
			before: "abc",
			after:  "axc",
			want:   []Op{{OpEqual, "a"}, {OpDelete, "b"}, {OpInsert, "x"}, {OpEqual, "c"}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Diff(c.before, c.after)
			if len(got) != len(c.want) {
				t.Fatalf("ops = %+v, want %+v", got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("ops = %+v, want %+v", got, c.want)
				}
			}
			if !HasChanges(got) {
				t.Fatalf("HasChanges = false, want true")
			}
		})
	}
}

func TestDiffIsRuneBased(t *testing.T) {
	got := Diff("你好世界", "你好地球")
	if len(got) != 3 {
		t.Fatalf("ops = %+v", got)
	}
	if got[0].Kind != OpEqual || got[0].Text != "你好" {
		t.Errorf("ops[0] = %+v", got[0])
	}
	if got[1].Kind != OpDelete || got[1].Text != "世界" {
		t.Errorf("ops[1] = %+v", got[1])
	}
	if got[2].Kind != OpInsert || got[2].Text != "地球" {
		t.Errorf("ops[2] = %+v", got[2])
	}
}

func TestDiffEmojiIsRuneBased(t *testing.T) {
	got := Diff("a🙂b", "a😀b")
	if len(got) != 4 {
		t.Fatalf("ops = %+v", got)
	}
	if got[1].Kind != OpDelete || got[1].Text != "🙂" {
		t.Errorf("ops[1] = %+v", got[1])
	}
	if got[2].Kind != OpInsert || got[2].Text != "😀" {
		t.Errorf("ops[2] = %+v", got[2])
	}
}

func TestDiffReconstruct(t *testing.T) {
	cases := []struct {
		before, after string
	}{
		{"hello world", "hello brave world"},
		{"hello world", "hello"},
		{"hello", "hello world"},
		{"", "hello"},
		{"hello", ""},
		{"你好世界", "你好地球世界"},
		{"a🙂b", "a😀b"},
		{"the quick brown fox", "the slow brown fox jumps"},
	}
	for _, c := range cases {
		ops := Diff(c.before, c.after)
		old := Reconstruct(ops, func(k OpKind) bool { return k == OpEqual || k == OpDelete })
		new := Reconstruct(ops, func(k OpKind) bool { return k == OpEqual || k == OpInsert })
		if old != c.before {
			t.Errorf("Reconstruct(before) = %q, want %q (ops %+v)", old, c.before, ops)
		}
		if new != c.after {
			t.Errorf("Reconstruct(after) = %q, want %q (ops %+v)", new, c.after, ops)
		}
		if all := Reconstruct(ops, nil); all == "" && c.before != "" {
			t.Errorf("Reconstruct(nil) = %q", all)
		}
	}
}

func TestReconstructNilIncludeKeepsEverything(t *testing.T) {
	ops := Diff("abc", "axc")
	all := Reconstruct(ops, nil)
	if all != "abxc" {
		t.Fatalf("Reconstruct = %q, want %q", all, "abxc")
	}
}

func TestHasChanges(t *testing.T) {
	if HasChanges(nil) {
		t.Error("HasChanges(nil) = true")
	}
	if HasChanges([]Op{{Kind: OpEqual, Text: "x"}}) {
		t.Error("HasChanges(equal only) = true")
	}
	if !HasChanges([]Op{{Kind: OpEqual, Text: "x"}, {Kind: OpInsert, Text: "y"}}) {
		t.Error("HasChanges(insert) = false")
	}
	if !HasChanges([]Op{{Kind: OpDelete, Text: "y"}}) {
		t.Error("HasChanges(delete) = false")
	}
}

func TestDiffLargeInputIsFast(t *testing.T) {
	before := strings.Repeat("hello 世界 ", 1000)[:10000]
	after := strings.Repeat("hello 世界 ", 1000)[:9999] + "!"
	start := time.Now()
	ops := Diff(before, after)
	elapsed := time.Since(start)
	if limit := diffTimeLimit(); elapsed > limit {
		t.Fatalf("Diff of 10000 runes took %v, want less than %v", elapsed, limit)
	}
	if !HasChanges(ops) {
		t.Fatalf("expected a change")
	}
	if got := Reconstruct(ops, func(k OpKind) bool { return k == OpEqual || k == OpDelete }); got != before {
		t.Fatalf("Reconstruct(before) mismatch")
	}
	if got := Reconstruct(ops, func(k OpKind) bool { return k == OpEqual || k == OpInsert }); got != after {
		t.Fatalf("Reconstruct(after) mismatch")
	}
}

func TestDiffLargeUnrelatedInputIsFast(t *testing.T) {
	before := strings.Repeat("abcdefgh", 1250)
	after := strings.Repeat("zyxwvuts", 1250)
	start := time.Now()
	ops := Diff(before, after)
	elapsed := time.Since(start)
	if limit := diffTimeLimit(); elapsed > limit {
		t.Fatalf("Diff of 10000 unrelated runes took %v, want less than %v", elapsed, limit)
	}
	if !HasChanges(ops) {
		t.Fatalf("expected a change")
	}
	if got := Reconstruct(ops, func(k OpKind) bool { return k == OpEqual || k == OpDelete }); got != before {
		t.Fatalf("Reconstruct(before) mismatch")
	}
	if got := Reconstruct(ops, func(k OpKind) bool { return k == OpEqual || k == OpInsert }); got != after {
		t.Fatalf("Reconstruct(after) mismatch")
	}
}
