package wake

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Commands contains the three independently configurable actions in one language.
type Commands struct {
	Wake   string `json:"wake"`
	Finish string `json:"finish"`
	Cancel string `json:"cancel"`
}

// Phrases keeps both language profiles regardless of the selected language.
type Phrases struct {
	ZH Commands `json:"zh"`
	EN Commands `json:"en"`
}

// Defaults returns a fresh set of built-in phrases.
func Defaults() Phrases {
	return Phrases{ZH: Commands{Chinese, "结束输入", "取消输入"}, EN: Commands{English, "Finish dictation", "Cancel dictation"}}
}

// PhraseError identifies an invalid field without echoing user text.
type PhraseError struct{ Field, Code string }

var (
	han     = regexp.MustCompile(`^\p{Han}+$`)
	english = regexp.MustCompile(`^[A-Za-z]+('[A-Za-z]+)*( [A-Za-z]+('[A-Za-z]+)*)*$`)
)

// Validate normalizes whitespace and prevents ambiguous or unmatchable commands.
func (p *Phrases) Validate() *PhraseError {
	for _, lang := range []struct {
		id string
		c  *Commands
	}{{"zh", &p.ZH}, {"en", &p.EN}} {
		c := lang.c
		seen := make(map[string]bool)
		for i, f := range []*string{&c.Wake, &c.Finish, &c.Cancel} {
			name := lang.id + "." + []string{"wake", "finish", "cancel"}[i]
			if len(*f) > 256 {
				return &PhraseError{name, "invalid"}
			}
			*f = strings.Join(strings.Fields(*f), " ")
			if lang.id == "zh" {
				n := utf8.RuneCountInString(*f)
				if !han.MatchString(*f) || n < 2 || n > 16 || i == 0 && (n < 3 || n > 12) {
					return &PhraseError{name, "invalid"}
				}
			} else {
				n := len(strings.Fields(*f))
				if !english.MatchString(*f) || len(*f) > 64 || n > 8 || i == 0 && n < 2 {
					return &PhraseError{name, "invalid"}
				}
			}
			key := strings.ToLower(*f)
			if seen[key] || lang.id == "en" && strings.EqualFold(strings.Join(strings.Fields(c.Finish), " "), Defaults().EN.Finish) && key == "stop dictation" {
				return &PhraseError{name, "duplicate"}
			}
			seen[key] = true
		}
	}
	return nil
}
