package transcript

import (
	"strings"
)

// OpKind names the kind of a diff operation.
type OpKind int

const (
	// OpEqual is a run of text that is present in both texts.
	OpEqual OpKind = iota
	// OpInsert is a run of text that is only present in the new text.
	OpInsert
	// OpDelete is a run of text that is only present in the old text.
	OpDelete
)

// Op is one operation of a diff.
type Op struct {
	// Kind is the kind of the operation.
	Kind OpKind
	// Text is the text the operation applies to.
	Text string
}

// Diff returns the rune level difference between before and after.
//
// The difference is computed from the longest common subsequence of the two
// texts, so the operations are rune based and never split a multi-byte
// character. Consecutive operations of the same kind are merged.
//
// The longest common subsequence is computed with a one dimensional dynamic
// program and rolling rows: the time complexity is O(n*m) and the working
// memory is O(min(n,m)), where n and m are the rune counts of the two texts.
func Diff(before, after string) []Op {
	b := []rune(before)
	a := []rune(after)
	if len(b) == 0 && len(a) == 0 {
		return nil
	}
	if len(b) == 0 {
		return []Op{{Kind: OpInsert, Text: after}}
	}
	if len(a) == 0 {
		return []Op{{Kind: OpDelete, Text: before}}
	}
	// Strip the common prefix and the common suffix, they never differ.
	prefix := 0
	for prefix < len(b) && prefix < len(a) && b[prefix] == a[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(b)-prefix && suffix < len(a)-prefix && b[len(b)-1-suffix] == a[len(a)-1-suffix] {
		suffix++
	}
	midB := b[prefix : len(b)-suffix]
	midA := a[prefix : len(a)-suffix]
	ops := make([]Op, 0, 4)
	if prefix > 0 {
		ops = append(ops, Op{Kind: OpEqual, Text: string(b[:prefix])})
	}
	ops = append(ops, diffRunes(midB, midA)...)
	if suffix > 0 {
		ops = append(ops, Op{Kind: OpEqual, Text: string(b[len(b)-suffix:])})
	}
	return mergeOps(ops)
}

// diffRunes returns the operations that turn b into a.
func diffRunes(b, a []rune) []Op {
	if len(b) == 0 && len(a) == 0 {
		return nil
	}
	if len(b) == 0 {
		return []Op{{Kind: OpInsert, Text: string(a)}}
	}
	if len(a) == 0 {
		return []Op{{Kind: OpDelete, Text: string(b)}}
	}
	lcs := lcsRunes(b, a)
	ops := make([]Op, 0, 8)
	bi, ai := 0, 0
	for _, c := range lcs {
		for bi < len(b) && b[bi] != c {
			ops = append(ops, Op{Kind: OpDelete, Text: string(b[bi])})
			bi++
		}
		for ai < len(a) && a[ai] != c {
			ops = append(ops, Op{Kind: OpInsert, Text: string(a[ai])})
			ai++
		}
		ops = append(ops, Op{Kind: OpEqual, Text: string(c)})
		bi++
		ai++
	}
	for bi < len(b) {
		ops = append(ops, Op{Kind: OpDelete, Text: string(b[bi])})
		bi++
	}
	for ai < len(a) {
		ops = append(ops, Op{Kind: OpInsert, Text: string(a[ai])})
		ai++
	}
	return mergeOps(ops)
}

// mergeOps merges consecutive operations of the same kind.
func mergeOps(ops []Op) []Op {
	if len(ops) == 0 {
		return nil
	}
	out := make([]Op, 0, len(ops))
	for _, op := range ops {
		if op.Text == "" {
			continue
		}
		if n := len(out); n > 0 && out[n-1].Kind == op.Kind {
			out[n-1].Text += op.Text
			continue
		}
		out = append(out, op)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// lcsRunes returns the longest common subsequence of a and b.
//
// The algorithm is Hirschberg's: the sequence is split in the middle and the
// split point of the second sequence is chosen with two rolling rows of the
// dynamic program. It runs in O(n*m) time and uses O(min(n,m)) memory.
func lcsRunes(a, b []rune) []rune {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	if len(a) == 1 {
		for _, r := range b {
			if r == a[0] {
				return []rune{a[0]}
			}
		}
		return nil
	}
	if len(b) == 1 {
		for _, r := range a {
			if r == b[0] {
				return []rune{b[0]}
			}
		}
		return nil
	}
	if len(b) > len(a) {
		// Keep the second sequence the shorter one to bound the memory.
		return lcsRunes(b, a)
	}
	mid := len(a) / 2
	fwd := lcsPrefixRow(a[:mid], b)
	bwd := lcsSuffixRow(a[mid:], b)
	best, bestK := -1, 0
	for k := 0; k <= len(b); k++ {
		if v := fwd[k] + bwd[k]; v > best {
			best, bestK = v, k
		}
	}
	fwd = nil
	bwd = nil
	left := lcsRunes(a[:mid], b[:bestK])
	right := lcsRunes(a[mid:], b[bestK:])
	out := make([]rune, 0, len(left)+len(right))
	out = append(out, left...)
	out = append(out, right...)
	return out
}

// lcsPrefixRow returns a row where row[j] is the length of the longest
// common subsequence of x and b[:j].
func lcsPrefixRow(x, b []rune) []int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for i := 0; i < len(x); i++ {
		xi := x[i]
		cur[0] = 0
		for j := 1; j <= len(b); j++ {
			if xi == b[j-1] {
				cur[j] = prev[j-1] + 1
				continue
			}
			if prev[j] >= cur[j-1] {
				cur[j] = prev[j]
			} else {
				cur[j] = cur[j-1]
			}
		}
		prev, cur = cur, prev
	}
	return prev
}

// lcsSuffixRow returns a row where row[j] is the length of the longest
// common subsequence of x and b[j:].
func lcsSuffixRow(x, b []rune) []int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for i := len(x) - 1; i >= 0; i-- {
		xi := x[i]
		cur[len(b)] = 0
		for j := len(b) - 1; j >= 0; j-- {
			if xi == b[j] {
				cur[j] = prev[j+1] + 1
				continue
			}
			if prev[j] >= cur[j+1] {
				cur[j] = prev[j]
			} else {
				cur[j] = cur[j+1]
			}
		}
		prev, cur = cur, prev
	}
	return prev
}

// HasChanges reports whether ops contains an insertion or a deletion.
func HasChanges(ops []Op) bool {
	for _, op := range ops {
		if op.Kind == OpInsert || op.Kind == OpDelete {
			return true
		}
	}
	return false
}

// Reconstruct rebuilds a text from ops.
//
// The equal operations are always included. The other operations are included
// when include accepts their kind; a nil include accepts everything.
func Reconstruct(ops []Op, include func(OpKind) bool) string {
	var b strings.Builder
	for _, op := range ops {
		switch op.Kind {
		case OpEqual:
			b.WriteString(op.Text)
		case OpInsert:
			if include == nil || include(OpInsert) {
				b.WriteString(op.Text)
			}
		case OpDelete:
			if include == nil || include(OpDelete) {
				b.WriteString(op.Text)
			}
		}
	}
	return b.String()
}
