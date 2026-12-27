package services

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/internal/wake"
)

// VoicePhraseConfig gives the editor a canonical snapshot even after a failed save.
type VoicePhraseConfig struct {
	Current  wake.Phrases `json:"current"`
	Defaults wake.Phrases `json:"defaults"`
	Field    string       `json:"field,omitempty"`
	Error    string       `json:"error,omitempty"`
}

func (s *DictationService) voicePhrases() wake.Phrases {
	if s.prefs == nil || s.prefs.mgr == nil {
		return wake.Defaults()
	}
	return s.prefs.mgr.GetPreferences().Dictation.VoicePhrases
}

// GetVoicePhrases returns both languages so editing one never resets the other.
func (s *DictationService) GetVoicePhrases() VoicePhraseConfig {
	return VoicePhraseConfig{Current: s.voicePhrases(), Defaults: wake.Defaults()}
}

// SetVoicePhrases validates the entire edit before replacing any active keyword.
func (s *DictationService) SetVoicePhrases(p wake.Phrases) VoicePhraseConfig {
	s.voiceWriteMu.Lock()
	defer s.voiceWriteMu.Unlock()
	res := s.GetVoicePhrases()
	if err := p.Validate(); err != nil {
		res.Field, res.Error = err.Field, err.Code
		return res
	}
	changed := res.Current.ZH.Wake != p.ZH.Wake || res.Current.EN.Wake != p.EN.Wake
	if changed && (p.ZH.Wake != wake.Chinese || p.EN.Wake != wake.English) {
		dir := s.wakeDir()
		if !wake.Valid(dir) {
			res.Error = "model"
			return res
		}
		if _, _, field := wakePhones(dir, p); field != "" {
			res.Error, res.Field = "pronunciation", field
			return res
		}
	}
	if s.prefs == nil || s.prefs.mgr == nil || s.prefs.mgr.SetVoicePhrases(p) != nil {
		res.Error = "storage"
		return res
	}
	res.Current = p
	if changed {
		s.refreshWakeLocked()
	}
	return res
}

// Translate only the two short wake phrases. The English lexicon is streamed
// on changes, not kept resident while listening.
func wakePhones(dir string, p wake.Phrases) (zh, en, field string) {
	zh = "x iǎo zh ù sh ǒu k āi sh ǐ t īng x iě"
	en = "HH AH0 L OW1 V OY1 S AH0 S IH1 S T AH0 N T"
	if p.ZH.Wake != wake.Chinese {
		syllables := strings.Fields(wakePinyin(p.ZH.Wake))
		if len(syllables) != utf8.RuneCountInString(p.ZH.Wake) {
			return "", "", "zh.wake"
		}
		var toks []string
		for _, syllable := range syllables {
			for _, initial := range []string{"zh", "ch", "sh", "b", "p", "m", "f", "d", "t", "n", "l", "g", "k", "h", "j", "q", "x", "r", "z", "c", "s", "y", "w"} {
				if strings.HasPrefix(syllable, initial) {
					toks = append(toks, initial)
					syllable = strings.TrimPrefix(syllable, initial)
					break
				}
			}
			if syllable == "" {
				return "", "", "zh.wake"
			}
			toks = append(toks, syllable)
		}
		zh = strings.Join(toks, " ")
	}
	if !strings.EqualFold(p.EN.Wake, wake.English) {
		words := strings.Fields(strings.ToUpper(p.EN.Wake))
		lookup := map[string]string{}
		for _, w := range words {
			lookup[w] = ""
		}
		f, err := os.Open(filepath.Join(dir, wake.Lexicon))
		if err != nil {
			return "", "", "en.wake"
		}
		defer f.Close()
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			w, phones, ok := strings.Cut(scanner.Text(), " ")
			if old, needed := lookup[w]; needed && old == "" && ok {
				lookup[w] = strings.TrimSpace(phones)
			}
		}
		if scanner.Err() != nil {
			return "", "", "en.wake"
		}
		for i, w := range words {
			if lookup[w] == "" {
				return "", "", "en.wake"
			}
			words[i] = lookup[w]
		}
		en = strings.Join(words, " ")
	}
	if !wake.ValidPhones(dir, zh) {
		return "", "", "zh.wake"
	}
	if !wake.ValidPhones(dir, en) {
		return "", "", "en.wake"
	}
	return zh, en, ""
}
