package services

import (
	"strings"

	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// preferenceService 安全读取 RuntimeService 中持有的 PreferenceService，避免空指针与并发竞态。
func (s *SpeechService) preferenceService() *PreferenceService {
	if s == nil || s.runtime == nil {
		return nil
	}
	s.runtime.mu.RLock()
	prefSvc := s.runtime.cfg.Preferences
	s.runtime.mu.RUnlock()
	return prefSvc
}

func isAllowedVocabMode(mode speech.Mode) bool {
	return mode == speech.ModeFast || mode == speech.ModeSmart || mode == speech.ModeRewrite
}

// isTranscriptionFallback 基于 Core applyProcessed 与 assessment 的结构化语义判定原文回退：
// 存在警告、最终文本与原文一致，且对应模式应生成的整理输出为空时，判定为回退并保留原文。
func isTranscriptionFallback(effectiveMode speech.Mode, tr speech.Transcript) bool {
	if len(tr.Warnings) == 0 || tr.SelectedText != tr.RawText {
		return false
	}
	switch effectiveMode {
	case speech.ModeFast:
		return strings.TrimSpace(tr.NormalizedText) == ""
	case speech.ModeSmart, speech.ModeRewrite:
		return strings.TrimSpace(tr.RewrittenText) == ""
	default:
		return true
	}
}

// withTranscriptionVocabulary 在 Transcript 值副本上单次应用已启用的全局个人词典，
// 原始请求为 raw/未知模式，或返回 raw/assessment/未知模式、空文本、结构化回退时均保持原样。
func (s *SpeechService) withTranscriptionVocabulary(reqMode speech.Mode, tr speech.Transcript) speech.Transcript {
	if reqMode != "" && !isAllowedVocabMode(reqMode) {
		return tr
	}
	if tr.Purpose == speech.PurposeAssessment {
		return tr
	}
	if tr.Mode != "" && !isAllowedVocabMode(tr.Mode) {
		return tr
	}

	effectiveMode := tr.Mode
	if effectiveMode == "" {
		effectiveMode = reqMode
	}
	if effectiveMode == "" {
		effectiveMode = speech.ModeFast
	}
	if !isAllowedVocabMode(effectiveMode) {
		return tr
	}
	if strings.TrimSpace(tr.SelectedText) == "" {
		return tr
	}
	if isTranscriptionFallback(effectiveMode, tr) {
		return tr
	}

	prefSvc := s.preferenceService()
	if prefSvc == nil {
		return tr
	}
	applied, err := prefSvc.ApplyEnabledTerms(tr.SelectedText, preferences.GlobalScope)
	if err != nil {
		return tr
	}
	tr.SelectedText = applied
	return tr
}

// finalizeRealtimeTranscript 统一处理实时会话终态结果的词典应用、字幕标点显示稿装配与事件转换。
func (s *SpeechService) finalizeRealtimeTranscript(h *realtimeSessionHandle, tr speech.Transcript) ASRTextEvent {
	if h != nil && h.applyVocabulary {
		tr = s.withTranscriptionVocabulary(h.reqMode, tr)
	}
	ev := transcriptToASREvent(h.sessionID, "", h.generation, tr)
	if h != nil && h.captionProc != nil {
		displayText, warnings := h.captionProc.FinalizeTranscript(tr)
		ev.Text = displayText
		ev.SelectedText = displayText
		ev.Warnings = warnings
		h.mu.Lock()
		canceled := h.canceled
		h.mu.Unlock()
		if !canceled && h.captions != nil {
			h.captions.Update(displayText, true)
		}
	}
	return ev
}
