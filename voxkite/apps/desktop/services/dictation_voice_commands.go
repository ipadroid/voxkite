package services

import (
	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// buildDictationStopResult 将 ASRTextEvent 转为供 Coordinator 复核分段身份的 StopResult。
func buildDictationStopResult(mode string, ev ASRTextEvent) dictation.StopResult {
	raw, selected := selectDictationStopText(mode, ev)
	segs := make([]speech.Segment, 0, len(ev.Segments))
	for _, seg := range ev.Segments {
		segs = append(segs, speech.Segment{
			SegmentID:   seg.SegmentID,
			Revision:    seg.Revision,
			StartSample: seg.StartSample,
			EndSample:   seg.EndSample,
			Text:        seg.Text,
			Language:    seg.Language,
		})
	}
	return dictation.StopResult{
		RawText:      raw,
		SelectedText: selected,
		Segments:     segs,
	}
}

// StopRealtimeWithSegments 返回真正原文、模式选中文本及原始分段列表，供语音指令收尾复核。
func (a *speechServiceAdapter) StopRealtimeWithSegments(backendSessionID string) (dictation.StopResult, error) {
	mode, ev, err := a.stopWithEvent(backendSessionID)
	if err != nil {
		return dictation.StopResult{}, err
	}
	return buildDictationStopResult(mode, ev), nil
}
