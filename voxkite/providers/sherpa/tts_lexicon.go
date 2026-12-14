package sherpa

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
)

const lexiconFileLimit = 16 * 1024 * 1024
const lexiconLineLimit = 64 * 1024

type kokoroLexicon struct {
	entries     map[string][]string
	tokens      map[string]struct{}
	maxHanRunes int
}

func lexiconError(ctx context.Context) error {
	if ctx.Err() != nil {
		return speech.NewError(speech.CodeCanceled, "sherpa: lexicon load canceled")
	}
	return speech.NewError(speech.CodeModelNotReady, "sherpa: lexicon data unavailable or invalid")
}

type lexiconReader struct {
	ctx context.Context
	r   io.Reader
	n   int64
}

func (r *lexiconReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(p)
	r.n += int64(n)
	return n, err
}

func scanLexiconFile(ctx context.Context, path string, visit func(string)) (result error) {
	if ctx.Err() != nil {
		return lexiconError(ctx)
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > lexiconFileLimit {
		return lexiconError(ctx)
	}
	f, err := os.Open(path)
	if err != nil {
		return lexiconError(ctx)
	}
	defer func() {
		if err := f.Close(); err != nil && result == nil {
			result = lexiconError(ctx)
		}
	}()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > lexiconFileLimit {
		return lexiconError(ctx)
	}
	r := &lexiconReader{ctx: ctx, r: io.LimitReader(f, lexiconFileLimit+1)}
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), lexiconLineLimit+2)
	for s.Scan() {
		if ctx.Err() != nil || len(s.Bytes()) > lexiconLineLimit || !utf8.Valid(s.Bytes()) {
			return lexiconError(ctx)
		}
		visit(s.Text())
	}
	if s.Err() != nil || r.n > lexiconFileLimit || ctx.Err() != nil {
		return lexiconError(ctx)
	}
	return nil
}

func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}

func loadKokoroLexicon(ctx context.Context, modelDir string) (*kokoroLexicon, error) {
	l := &kokoroLexicon{entries: make(map[string][]string), tokens: make(map[string]struct{})}
	err := scanLexiconFile(ctx, filepath.Join(modelDir, "tokens.txt"), func(line string) {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			return
		}
		var token, id string
		switch len(fields) {
		case 1:
			token, id = " ", fields[0]
		case 2:
			token, id = fields[0], fields[1]
		default:
			return
		}
		if value, err := strconv.ParseInt(id, 10, 32); err == nil && value >= 0 {
			l.tokens[token] = struct{}{}
		}
	})
	if err != nil {
		return nil, err
	}
	if len(l.tokens) == 0 {
		return nil, lexiconError(ctx)
	}
	for _, name := range []string{"lexicon-us-en.txt", "lexicon-zh.txt"} {
		count := 0
		err = scanLexiconFile(ctx, filepath.Join(modelDir, name), func(line string) {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				return
			}
			var key string
			var phones []string
			if i := strings.Index(line, "||"); i >= 0 {
				key = strings.TrimSpace(line[:i])
				phones = strings.Fields(line[i+2:])
			} else {
				fields := strings.Fields(line)
				if len(fields) < 2 {
					return
				}
				key = fields[0]
				phones = fields[1:]
			}
			if key == "" || len(phones) == 0 {
				return
			}
			split := make([]string, 0, len(phones))
			for _, phone := range phones {
				r := []rune(phone)
				last := r[len(r)-1]
				if len(r) == 1 || last >= '0' && last <= '9' || last >= 'a' && last <= 'z' || last >= 'A' && last <= 'Z' {
					split = append(split, phone)
				} else {
					for _, c := range r {
						split = append(split, string(c))
					}
				}
			}
			l.entries[asciiLower(key)] = split
			hanCount := 0
			for _, r := range key {
				if !unicode.Is(unicode.Han, r) {
					hanCount = 0
					break
				}
				hanCount++
			}
			if hanCount > l.maxHanRunes {
				l.maxHanRunes = hanCount
			}
			count++
		})
		if err != nil {
			return nil, err
		}
		if count == 0 {
			return nil, lexiconError(ctx)
		}
	}
	return l, nil
}

func (l *kokoroLexicon) lookup(key string) ([]string, bool) {
	v, ok := l.entries[asciiLower(key)]
	if !ok {
		return nil, false
	}
	for _, token := range v {
		if !l.hasToken(token) {
			return nil, false
		}
	}
	return append([]string(nil), v...), true
}
func (l *kokoroLexicon) hasToken(token string) bool { _, ok := l.tokens[token]; return ok }
