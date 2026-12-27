package services

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	// defaultCaptionPCMWindowBytes 为流式高精度复识别的有界环形 PCM 缓存上限（60s @ 16kHz PCM16）。
	defaultCaptionPCMWindowBytes = 60 * audio.DefaultSampleRate * 2
	defaultCaptionPostTimeout    = 4 * time.Second
	defaultCaptionDrainTimeout   = 5 * time.Second
	defaultCaptionQueueSize      = 16
)

type punctuateFunc func(ctx context.Context, req speech.PunctuationRequest) (speech.PunctuationResponse, error)

// boundedPCMBuffer 使用固定大小环形缓冲区维护已发送的 16kHz 单声道 PCM16 滑动窗口，
// 避免长会话内存增长与全量拷贝开销。
type boundedPCMBuffer struct {
	mu           sync.Mutex
	maxBytes     int
	ring         []byte
	writePos     int
	size         int
	totalSamples int64
}

func newBoundedPCMBuffer(maxBytes int) *boundedPCMBuffer {
	if maxBytes <= 0 {
		maxBytes = defaultCaptionPCMWindowBytes
	}
	maxBytes &^= 1 // 保持 2 字节对齐
	if maxBytes < 2 {
		maxBytes = 2
	}
	return &boundedPCMBuffer{
		maxBytes: maxBytes,
		ring:     make([]byte, maxBytes),
	}
}

func (b *boundedPCMBuffer) Append(pcm []byte) {
	aligned := len(pcm) &^ 1
	if aligned == 0 {
		return
	}
	data := pcm[:aligned]

	b.mu.Lock()
	defer b.mu.Unlock()

	n := len(data)
	b.totalSamples += int64(n) / 2

	if n >= b.maxBytes {
		copy(b.ring, data[n-b.maxBytes:])
		b.writePos = 0
		b.size = b.maxBytes
		return
	}

	first := min(n, b.maxBytes-b.writePos)
	copy(b.ring[b.writePos:], data[:first])
	if first < n {
		copy(b.ring[0:], data[first:])
	}
	b.writePos = (b.writePos + n) % b.maxBytes
	b.size = min(b.maxBytes, b.size+n)
}

func (b *boundedPCMBuffer) Slice(startSample, endSample int64) ([]byte, bool) {
	if startSample < 0 || endSample <= startSample {
		return nil, false
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	baseSample := b.totalSamples - int64(b.size)/2
	if startSample < baseSample || endSample > b.totalSamples {
		return nil, false
	}

	needBytes := int(endSample-startSample) * 2
	if needBytes <= 0 || needBytes > b.size {
		return nil, false
	}

	oldestPos := (b.writePos - b.size + b.maxBytes) % b.maxBytes
	startOffset := int(startSample-baseSample) * 2
	ringStart := (oldestPos + startOffset) % b.maxBytes

	out := make([]byte, needBytes)
	first := min(needBytes, b.maxBytes-ringStart)
	copy(out, b.ring[ringStart:ringStart+first])
	if first < needBytes {
		copy(out[first:], b.ring[:needBytes-first])
	}
	return out, true
}

func (b *boundedPCMBuffer) SampleRange() (int64, int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	baseSample := b.totalSamples - int64(b.size)/2
	return baseSample, b.totalSamples
}

// buildPCM16WAV 在内存中构造标准 44 字节 RIFF/WAVE 头与 16kHz 单声道 PCM16 载荷（无落盘）。
func buildPCM16WAV(pcm []byte) []byte {
	dataSize := uint32(len(pcm))
	wav := make([]byte, 44+len(pcm))
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], 36+dataSize)
	copy(wav[8:12], "WAVE")
	copy(wav[12:16], "fmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(wav[22:24], audio.DefaultChannels)
	binary.LittleEndian.PutUint32(wav[24:28], audio.DefaultSampleRate)
	byteRate := uint32(audio.DefaultSampleRate * audio.DefaultChannels * 2)
	binary.LittleEndian.PutUint32(wav[28:32], byteRate)
	binary.LittleEndian.PutUint16(wav[32:34], audio.DefaultChannels*2)
	binary.LittleEndian.PutUint16(wav[34:36], 16)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], dataSize)
	copy(wav[44:], pcm)
	return wav
}

func normalizeCaptionPunctuationStrategy(raw string) string {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case preferences.CaptionPunctuationRaw:
		return preferences.CaptionPunctuationRaw
	case preferences.CaptionPunctuationAccurate:
		return preferences.CaptionPunctuationAccurate
	default:
		return preferences.CaptionPunctuationAuto
	}
}

type captionSegmentRecord struct {
	segmentID   int
	rawText     string
	displayText string
	succeeded   bool
}

type captionJob struct {
	seq uint64
	idx int
	seg speech.Segment
}

type captionProcessor struct {
	strategy   string
	sessionID  string
	generation uint64
	client     SpeechClient
	punctuate  punctuateFunc
	pcm        *boundedPCMBuffer
	captions   platform.CaptionWindow
	emitASR    func(eventName string, payload ASRTextEvent)
	reqTimeout time.Duration

	ctx       context.Context
	cancel    context.CancelFunc
	queue     chan captionJob
	done      chan struct{}
	closeOnce sync.Once

	mu            sync.Mutex
	latestSeq     uint64
	closed        bool
	drainDeadline time.Time
	segments      []captionSegmentRecord
	warnings      []string
}

func newCaptionProcessor(
	parent context.Context,
	strategy string,
	sessionID string,
	generation uint64,
	client SpeechClient,
	punctuate punctuateFunc,
	pcm *boundedPCMBuffer,
	captions platform.CaptionWindow,
	emitASR func(eventName string, payload ASRTextEvent),
	reqTimeout time.Duration,
) *captionProcessor {
	if reqTimeout <= 0 {
		reqTimeout = defaultCaptionPostTimeout
	}
	ctx, cancel := context.WithCancel(parent)
	p := &captionProcessor{
		strategy:   strategy,
		sessionID:  sessionID,
		generation: generation,
		client:     client,
		punctuate:  punctuate,
		pcm:        pcm,
		captions:   captions,
		emitASR:    emitASR,
		reqTimeout: reqTimeout,
		ctx:        ctx,
		cancel:     cancel,
		queue:      make(chan captionJob, defaultCaptionQueueSize),
		done:       make(chan struct{}),
	}
	go p.worker()
	return p
}

// MarkPartial 在互斥锁内推进序号并更新悬浮窗，防止异步 final 覆盖新 partial。
func (p *captionProcessor) MarkPartial(text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.latestSeq++
	if !p.closed && p.ctx.Err() == nil && p.captions != nil {
		p.captions.Update(text, false)
	}
}

// SubmitFinal 仅由事件泵 goroutine 调用，在队列满时非阻塞降级保留原文。
func (p *captionProcessor) SubmitFinal(seg speech.Segment) {
	p.mu.Lock()
	p.latestSeq++
	seq := p.latestSeq
	idx := len(p.segments)
	p.segments = append(p.segments, captionSegmentRecord{
		segmentID:   seg.SegmentID,
		rawText:     seg.Text,
		displayText: seg.Text,
	})
	closed := p.closed
	p.mu.Unlock()

	if closed || p.ctx.Err() != nil {
		return
	}

	job := captionJob{seq: seq, idx: idx, seg: seg}
	select {
	case <-p.ctx.Done():
		return
	case p.queue <- job:
	default:
		warn := "字幕后处理队列繁忙，已保留原文"
		p.mu.Lock()
		p.addWarningLocked(warn)
		p.mu.Unlock()

		if p.ctx.Err() != nil {
			return
		}
		if p.emitASR != nil {
			p.emitASR(EventASRFinal, ASRTextEvent{
				SessionID:   p.sessionID,
				Generation:  p.generation,
				Kind:        "final",
				Revision:    seg.Revision,
				SegmentID:   seg.SegmentID,
				Text:        seg.Text,
				RawText:     seg.Text,
				StartSample: seg.StartSample,
				EndSample:   seg.EndSample,
				Warnings:    []string{warn},
			})
		}
		p.mu.Lock()
		if p.latestSeq == seq && !p.closed && p.ctx.Err() == nil && p.captions != nil {
			p.captions.Update(seg.Text, true)
		}
		p.mu.Unlock()
	}
}

func (p *captionProcessor) worker() {
	defer close(p.done)
	for {
		select {
		case <-p.ctx.Done():
			return
		case job, ok := <-p.queue:
			if !ok {
				return
			}
			if p.ctx.Err() != nil {
				return
			}

			jobCtx, cancel := context.WithTimeout(p.ctx, p.reqTimeout)
			displayText, warn, succeeded := p.processSegment(jobCtx, job.seg)
			cancel()

			if p.ctx.Err() != nil {
				return
			}

			p.mu.Lock()
			p.segments[job.idx].displayText = displayText
			p.segments[job.idx].succeeded = succeeded
			if warn != "" {
				p.addWarningLocked(warn)
			}
			p.mu.Unlock()

			var segWarnings []string
			if warn != "" {
				segWarnings = []string{warn}
			}
			if p.emitASR != nil {
				p.emitASR(EventASRFinal, ASRTextEvent{
					SessionID:   p.sessionID,
					Generation:  p.generation,
					Kind:        "final",
					Revision:    job.seg.Revision,
					SegmentID:   job.seg.SegmentID,
					Text:        displayText,
					RawText:     job.seg.Text,
					StartSample: job.seg.StartSample,
					EndSample:   job.seg.EndSample,
					Warnings:    segWarnings,
				})
			}

			// 在同一互斥锁内原子检查序号并更新悬浮窗，避免先查序号再被新 partial 抢先
			p.mu.Lock()
			if p.latestSeq == job.seq && !p.closed && p.ctx.Err() == nil && p.captions != nil {
				p.captions.Update(displayText, true)
			}
			p.mu.Unlock()
		}
	}
}

func (p *captionProcessor) processSegment(ctx context.Context, seg speech.Segment) (string, string, bool) {
	if strings.TrimSpace(seg.Text) == "" {
		return seg.Text, "", true
	}
	if ctx.Err() != nil {
		return seg.Text, formatCaptionFallbackWarning("字幕后处理超时或取消", ctx.Err()), false
	}
	switch p.strategy {
	case preferences.CaptionPunctuationAuto:
		if utf8.RuneCountInString(seg.Text) > speech.MaxPunctuationRunes {
			return seg.Text, "分段文本超过标点长度上限，已保留原文", false
		}
		if p.punctuate == nil {
			return seg.Text, "本地标点服务未就绪（UNAVAILABLE），已保留原文", false
		}
		resp, err := p.punctuate(ctx, speech.PunctuationRequest{
			Text:    seg.Text,
			Purpose: speech.PurposeGeneral,
		})
		if err != nil {
			return seg.Text, formatCaptionFallbackWarning("字幕标点不可用", err), false
		}
		if strings.TrimSpace(resp.Text) == "" {
			return seg.Text, "字幕标点返回空结果，已保留原文", false
		}
		return resp.Text, "", true

	case preferences.CaptionPunctuationAccurate:
		if p.pcm == nil || p.client == nil {
			return seg.Text, "高精度复识别未就绪（UNAVAILABLE），已保留原文", false
		}
		pcmSlice, ok := p.pcm.Slice(seg.StartSample, seg.EndSample)
		if !ok || len(pcmSlice) == 0 {
			return seg.Text, "音频片段超出缓存窗口或时间范围无效，已保留原文", false
		}
		wav := buildPCM16WAV(pcmSlice)
		tr, err := p.client.Transcribe(ctx, speech.TranscribeRequest{
			Model:   "sensevoice-int8",
			Mode:    speech.ModeRaw,
			Purpose: speech.PurposeGeneral,
			Audio:   bytes.NewReader(wav),
		})
		if err != nil {
			return seg.Text, formatCaptionFallbackWarning("高精度复识别不可用", err), false
		}
		out := strings.TrimSpace(tr.SelectedText)
		if out == "" {
			out = strings.TrimSpace(tr.RawText)
		}
		if out == "" {
			return seg.Text, "高精度复识别返回空结果，已保留原文", false
		}
		return out, "", true

	default:
		return seg.Text, "", true
	}
}

// Drain 仅由事件泵在收完所有 final 后调用，按有界超时排空队列并记录共享截止时间。
func (p *captionProcessor) Drain(timeout time.Duration) {
	if timeout <= 0 {
		timeout = defaultCaptionDrainTimeout
	}
	p.mu.Lock()
	if p.drainDeadline.IsZero() {
		p.drainDeadline = time.Now().Add(timeout)
	}
	deadline := p.drainDeadline
	p.mu.Unlock()

	p.closeQueue()
	remaining := time.Until(deadline)
	if remaining <= 0 {
		remaining = time.Millisecond
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case <-p.done:
	case <-timer.C:
		p.mu.Lock()
		p.addWarningLocked("字幕后处理超时（DEADLINE_EXCEEDED），已保留原文")
		p.mu.Unlock()
		p.cancel()
		<-p.done
	}
}

// Cancel 仅取消上下文并等待 worker 退出，不关闭 queue，避免与事件泵 SubmitFinal 竞态。
func (p *captionProcessor) Cancel() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.cancel()
	<-p.done
}

func (p *captionProcessor) closeQueue() {
	p.closeOnce.Do(func() {
		close(p.queue)
	})
}

func (p *captionProcessor) FinalizeTranscript(tr speech.Transcript) (string, []string) {
	p.mu.Lock()
	segs := append([]captionSegmentRecord(nil), p.segments...)
	warnings := append([]string(nil), p.warnings...)
	deadline := p.drainDeadline
	p.mu.Unlock()

	if deadline.IsZero() {
		deadline = time.Now().Add(defaultCaptionDrainTimeout)
	}

	if len(tr.Segments) > 0 {
		// O(n) 按 SegmentID 建索引匹配已处理段
		byID := make(map[int][]int, len(segs))
		for idx, rec := range segs {
			byID[rec.segmentID] = append(byID[rec.segmentID], idx)
		}

		texts := make([]string, len(tr.Segments))
		anySucceeded := false

		// 所有未命中段共享单一排空期限与会话取消信号
		remaining := time.Until(deadline)
		var remCtx context.Context
		var remCancel context.CancelFunc
		if remaining > 0 && p.ctx.Err() == nil {
			remCtx, remCancel = context.WithTimeout(p.ctx, remaining)
		}

		for i, seg := range tr.Segments {
			matchedIdx := -1
			if q := byID[seg.SegmentID]; len(q) > 0 {
				for pos, idx := range q {
					if segs[idx].rawText == seg.Text {
						matchedIdx = idx
						byID[seg.SegmentID] = append(q[:pos], q[pos+1:]...)
						break
					}
				}
			}
			if matchedIdx >= 0 {
				texts[i] = segs[matchedIdx].displayText
				if segs[matchedIdx].succeeded {
					anySucceeded = true
				}
				continue
			}

			if remCtx == nil || remCtx.Err() != nil {
				texts[i] = seg.Text
				warnings = appendUniqueWarning(warnings, "字幕后处理超时（DEADLINE_EXCEEDED），已保留原文")
				continue
			}
			disp, warn, ok := p.processSegment(remCtx, seg)
			texts[i] = disp
			if ok {
				anySucceeded = true
			}
			if warn != "" {
				warnings = appendUniqueWarning(warnings, warn)
			}
		}
		if remCancel != nil {
			remCancel()
		}

		// 原文完全回退时直接返回原始 tr.RawText，避免自行拼接改变空白与标点
		if !anySucceeded && strings.TrimSpace(tr.RawText) != "" {
			return tr.RawText, mergeUniqueWarnings(tr.Warnings, warnings)
		}
		return assembleCaptionTexts(texts), mergeUniqueWarnings(tr.Warnings, warnings)
	}

	if len(segs) > 0 {
		texts := make([]string, len(segs))
		anySucceeded := false
		for i, rec := range segs {
			texts[i] = rec.displayText
			if rec.succeeded {
				anySucceeded = true
			}
		}
		if !anySucceeded && strings.TrimSpace(tr.RawText) != "" {
			return tr.RawText, mergeUniqueWarnings(tr.Warnings, warnings)
		}
		return assembleCaptionTexts(texts), mergeUniqueWarnings(tr.Warnings, warnings)
	}

	if strings.TrimSpace(tr.RawText) != "" {
		var startSample, endSample int64
		if p.strategy == preferences.CaptionPunctuationAccurate && p.pcm != nil {
			startSample, endSample = p.pcm.SampleRange()
			// 无 Segments 仅有一整段 RawText 时，若缓存起点 > 0（早期已淘汰），
			// 绝不能用末尾 60 秒结果替换整稿，必须直接退回完整原文。
			if startSample > 0 {
				warnings = appendUniqueWarning(warnings, "音频片段超出缓存窗口，已保留原文")
				return tr.RawText, mergeUniqueWarnings(tr.Warnings, warnings)
			}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 || p.ctx.Err() != nil {
			warnings = appendUniqueWarning(warnings, "字幕后处理超时（DEADLINE_EXCEEDED），已保留原文")
			return tr.RawText, mergeUniqueWarnings(tr.Warnings, warnings)
		}
		ctx, cancel := context.WithTimeout(p.ctx, remaining)
		disp, warn, ok := p.processSegment(ctx, speech.Segment{
			SegmentID:   1,
			Text:        tr.RawText,
			StartSample: startSample,
			EndSample:   endSample,
		})
		cancel()
		if warn != "" {
			warnings = appendUniqueWarning(warnings, warn)
		}
		if !ok {
			return tr.RawText, mergeUniqueWarnings(tr.Warnings, warnings)
		}
		return disp, mergeUniqueWarnings(tr.Warnings, warnings)
	}

	return tr.SelectedText, mergeUniqueWarnings(tr.Warnings, warnings)
}

func (p *captionProcessor) addWarningLocked(warn string) {
	p.warnings = appendUniqueWarning(p.warnings, warn)
}

func appendUniqueWarning(list []string, warn string) []string {
	warn = strings.TrimSpace(warn)
	if warn == "" {
		return list
	}
	for _, item := range list {
		if item == warn {
			return list
		}
	}
	return append(list, warn)
}

func mergeUniqueWarnings(base, extra []string) []string {
	out := make([]string, 0, len(base)+len(extra))
	for _, w := range base {
		out = appendUniqueWarning(out, w)
	}
	for _, w := range extra {
		out = appendUniqueWarning(out, w)
	}
	return out
}

// formatCaptionFallbackWarning 仅保留固定分类错误码，避免暴露下游错误详情或本机路径。
func formatCaptionFallbackWarning(prefix string, err error) string {
	svcErr := mapSpeechError(err)
	if svcErr == nil || svcErr.Code == "" {
		return prefix + "（INTERNAL），已保留原文"
	}
	return fmt.Sprintf("%s（%s），已保留原文", prefix, svcErr.Code)
}

func assembleCaptionTexts(texts []string) string {
	var b strings.Builder
	prev := ""
	for _, text := range texts {
		if strings.TrimSpace(text) == "" {
			continue
		}
		if prev != "" && captionNeedsSpace(prev, text) {
			b.WriteByte(' ')
		}
		b.WriteString(text)
		prev = text
	}
	return b.String()
}

func captionNeedsSpace(prev, next string) bool {
	p, _ := utf8.DecodeLastRuneInString(prev)
	n, _ := utf8.DecodeRuneInString(next)
	if p < 0x80 && strings.ContainsRune(".!?:;", p) && n < 0x80 && (('a' <= n && n <= 'z') || ('A' <= n && n <= 'Z') || ('0' <= n && n <= '9')) {
		return true
	}
	if isCaptionCJK(p) || isCaptionCJK(n) {
		return false
	}
	if unicode.IsSpace(p) || strings.ContainsRune("([{/-–—'", p) {
		return false
	}
	if unicode.IsSpace(n) || strings.ContainsRune(",.;:!?)]}%", n) {
		return false
	}
	return true
}

func isCaptionCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}
