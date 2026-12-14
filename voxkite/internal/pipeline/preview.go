package pipeline

import (
	"fmt"
	"strings"

	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type previewPrefixer interface{ PreviewPrefix(int) (int64, []float32) }

// startPreview is called by the audio owner after closed segments are submitted.
func (e *engine) startPreview() {
	if !e.cfg.Preview || e.native {
		return
	}
	p, ok := e.seg.(previewPrefixer)
	if !ok {
		return
	}
	start, samples := p.PreviewPrefix(e.rate)
	if len(samples) != e.rate {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.canceled || e.flushing || e.finalized || (e.opts.Adaptive != nil && e.opts.Adaptive.State() != scheduler.StateNormal) {
		return
	}
	id := e.nextID + 1
	// Beginning records the attempt even when the slot or budget is unavailable.
	if !e.preview.begin(id) {
		return
	}
	if e.previewJob != nil {
		return
	}
	absolute := e.base + start
	buf := speech.AudioBuffer{Format: speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: e.rate, Channels: 1}, Samples: samples, StartSample: absolute}
	job, err := submitPreview(e.ctx, e.opts, e.sink.Budget(), fmt.Sprintf("%s#preview-%d", e.sink.SessionID(), id), e.sink.SessionID(), buf)
	if err != nil {
		return
	}
	e.previewJob = job
	go e.publishPreview(job, id, absolute, absolute+int64(len(samples)))
}

func (e *engine) publishPreview(job *previewJob, id int, start, end int64) {
	<-job.Done()
	result, err := job.Result()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.previewJob == job {
		e.previewJob = nil
	}
	if err != nil || strings.TrimSpace(result.Text) == "" || e.canceled || e.flushing || e.finalized || (e.opts.Adaptive != nil && e.opts.Adaptive.State() != scheduler.StateNormal) {
		return
	}
	revision, ok := e.preview.next(id)
	if !ok {
		return
	}
	_ = e.sink.Partial(speech.Segment{SegmentID: id, Revision: revision, StartSample: start, EndSample: end, Text: result.Text, Language: result.Language})
}

func (e *engine) stopPreview() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.preview.end(e.preview.activeID)
	if e.previewJob != nil {
		e.previewJob.Cancel()
	}
}

func (e *engine) waitPreview() {
	e.mu.Lock()
	job := e.previewJob
	e.mu.Unlock()
	if job != nil {
		<-job.Done()
	}
}
