package services

import (
	"slices"
	"strings"

	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"github.com/ipadroid/voxkite/internal/model"
)

const defaultStreamingASR = "zipformer-streaming-zh-en"

func isStreamingASREntry(m ModelResidencyInfo) bool {
	if m.Verification == "blocked" {
		return false
	}
	return m.Task == "asr_online" || (m.Task == "asr" && (slices.Contains(m.Capabilities, "true_streaming") || len(m.Capabilities) == 0 && m.ID == defaultStreamingASR))
}
func isOfflineASREntry(m ModelResidencyInfo) bool {
	return m.Task == "asr" && m.Verification != "blocked" && !isStreamingASREntry(m) && (len(m.Capabilities) == 0 || slices.Contains(m.Capabilities, "offline"))
}

// Prefer the running service's metadata. Before it is connected (or on a
// cold model), use exactly the catalog that will be passed to the daemon.
func (s *RuntimeService) catalogASRChoice(id string) (ModelResidencyInfo, bool) {
	if s != nil {
		s.mu.RLock()
		path := s.cfg.CatalogPath
		for _, m := range s.snapshot.Models {
			if m.ID == id {
				s.mu.RUnlock()
				return m, true
			}
		}
		s.mu.RUnlock()
		if path != "" {
			if cat, err := model.Load(path); err == nil {
				if entry, ok := cat.Find(id, ""); ok {
					return ModelResidencyInfo{ID: entry.ID, Task: entry.Task, Capabilities: entry.Capabilities, Verification: string(entry.Verification)}, true
				}
			}
		}
	}
	// Compatibility for pre-catalog clients which only know the built-in default.
	if id == defaultStreamingASR {
		return ModelResidencyInfo{ID: id, Task: "asr", Capabilities: []string{"true_streaming"}}, true
	}
	return ModelResidencyInfo{}, false
}

func (s *RuntimeService) offlineChoice(id string) (string, error) {
	if m, ok := s.catalogASRChoice(id); ok && !isOfflineASREntry(m) {
		return "", &ServiceError{Code: "INVALID_ARGUMENT", Message: "普通识别与分段字幕需要可用的离线识别模型"}
	}
	// Models absent from an older snapshot may still be known to the daemon.
	return id, nil
}

func (s *RuntimeService) streamingChoice(requested string) (string, error) {
	id := strings.TrimSpace(requested)
	if id == "" || s == nil {
		id = s.audioDefaults().CaptionModel
	}
	if id == "" {
		id = defaultStreamingASR
	}
	if m, ok := s.catalogASRChoice(id); !ok || !isStreamingASREntry(m) {
		return "", &ServiceError{Code: "INVALID_ARGUMENT", Message: "请在设置的音频页选择可用的实时字幕模型"}
	}
	return id, nil
}

func (s *PreferenceService) validateASRChoices(prev, next preferences.AudioPreferences) error {
	if s.runtime == nil {
		return nil
	}
	if next.CaptionModel != "" && next.CaptionModel != prev.CaptionModel {
		if _, err := s.runtime.streamingChoice(next.CaptionModel); err != nil {
			return err
		}
	}
	for _, pair := range [][2]string{{prev.ASRModel, next.ASRModel}, {prev.DictationModel, next.DictationModel}} {
		if pair[0] != pair[1] && pair[1] != "" {
			if _, err := s.runtime.offlineChoice(pair[1]); err != nil {
				return err
			}
		}
	}
	if next.TTSModel != "" && next.TTSModel != prev.TTSModel {
		if m, ok := s.runtime.catalogASRChoice(next.TTSModel); ok && m.Task != "tts" {
			return &ServiceError{Code: "INVALID_ARGUMENT", Message: "请选择语音朗读模型"}
		}
	}
	return nil
}
