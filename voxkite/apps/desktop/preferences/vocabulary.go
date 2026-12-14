package preferences

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 与 Core internal/transcript/vocabulary.go 保持完全一致的边界常量。
const (
	MaxVocabularyEntries = 10000
	MaxTermLength        = 64
	GlobalScope          = "global"
)

// VocabRule 对应 Core transcript.Term 的结构契约，供 D05/D06 导出使用。
type VocabRule struct {
	Source        string `json:"source"`
	Target        string `json:"target"`
	Scope         string `json:"scope"`
	CaseSensitive bool   `json:"caseSensitive"`
}

// VocabChange 描述一次词典替换的变更详情（UTF-8 字节偏移）。
type VocabChange struct {
	Rule   string `json:"rule"`
	Start  int    `json:"start"`
	End    int    `json:"end"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type compiledEntry struct {
	rule    VocabRule
	lower   string
	runeLen int
}

type compiledGroup struct {
	entries []*compiledEntry
	starts  map[byte]bool
}

// applyVocabularyRules 使用与 Core Vocabulary.Apply 相同的确定性语义执行单次左到右最长匹配替换。
func applyVocabularyRules(rules []VocabRule, text string, scope string) (string, []VocabChange) {
	if len(rules) == 0 || text == "" {
		return text, nil
	}
	sc := strings.TrimSpace(scope)
	if sc == "" {
		sc = GlobalScope
	}

	groups := make(map[string]*compiledGroup)
	for _, r := range rules {
		ruleScope := strings.TrimSpace(r.Scope)
		if ruleScope == "" {
			ruleScope = GlobalScope
		}
		if ruleScope != sc && ruleScope != GlobalScope {
			continue
		}
		entry := &compiledEntry{
			rule: VocabRule{
				Source:        r.Source,
				Target:        r.Target,
				Scope:         ruleScope,
				CaseSensitive: r.CaseSensitive,
			},
			lower:   strings.ToLower(r.Source),
			runeLen: utf8.RuneCountInString(r.Source),
		}
		g := groups[ruleScope]
		if g == nil {
			g = &compiledGroup{starts: make(map[byte]bool)}
			groups[ruleScope] = g
		}
		g.entries = append(g.entries, entry)
		markRuleStart(g, entry)
	}

	for _, g := range groups {
		sort.SliceStable(g.entries, func(i, j int) bool {
			if g.entries[i].runeLen != g.entries[j].runeLen {
				return g.entries[i].runeLen > g.entries[j].runeLen
			}
			return g.entries[i].rule.Source < g.entries[j].rule.Source
		})
	}

	scopedGroup := groups[sc]
	globalGroup := groups[GlobalScope]

	var b strings.Builder
	b.Grow(len(text))
	var changes []VocabChange
	i := 0
	for i < len(text) {
		var e *compiledEntry
		var n int
		if sc != GlobalScope {
			e, n = matchGroup(scopedGroup, text, i)
		}
		if e == nil {
			e, n = matchGroup(globalGroup, text, i)
		}
		if e == nil {
			_, size := utf8.DecodeRuneInString(text[i:])
			if size <= 0 {
				size = 1
			}
			b.WriteString(text[i : i+size])
			i += size
			continue
		}
		b.WriteString(e.rule.Target)
		changes = append(changes, VocabChange{
			Rule:   "vocab:" + e.rule.Source,
			Start:  i,
			End:    i + n,
			Before: text[i : i+n],
			After:  e.rule.Target,
		})
		i += n
	}
	return b.String(), changes
}

func markRuleStart(g *compiledGroup, e *compiledEntry) {
	src := e.rule.Source
	if src == "" {
		return
	}
	g.starts[src[0]] = true
	r, _ := utf8.DecodeRuneInString(src)
	if !e.rule.CaseSensitive {
		if r < utf8.RuneSelf {
			if r >= 'a' && r <= 'z' {
				g.starts[byte(r-'a'+'A')] = true
			} else if r >= 'A' && r <= 'Z' {
				g.starts[byte(r-'A'+'a')] = true
			}
			return
		}
		lr := unicode.ToLower(r)
		if utf8.RuneLen(lr) == utf8.RuneLen(r) {
			g.starts[string(lr)[0]] = true
		}
	}
}

func matchGroup(g *compiledGroup, text string, pos int) (*compiledEntry, int) {
	if g == nil || len(g.entries) == 0 || pos >= len(text) {
		return nil, 0
	}
	if !g.starts[text[pos]] {
		return nil, 0
	}
	for _, e := range g.entries {
		if n, ok := matchRuleAt(text, pos, e); ok {
			return e, n
		}
	}
	return nil, 0
}

func matchRuleAt(text string, pos int, e *compiledEntry) (int, bool) {
	if e.rule.CaseSensitive {
		if strings.HasPrefix(text[pos:], e.rule.Source) {
			return len(e.rule.Source), true
		}
		return 0, false
	}
	ti, li := pos, 0
	for li < len(e.lower) {
		tr, ts := utf8.DecodeRuneInString(text[ti:])
		lr, ls := utf8.DecodeRuneInString(e.lower[li:])
		if (tr == utf8.RuneError && ts <= 1) || (lr == utf8.RuneError && ls <= 1) {
			return 0, false
		}
		if unicode.ToLower(tr) != unicode.ToLower(lr) {
			return 0, false
		}
		ti += ts
		li += ls
	}
	return ti - pos, true
}
