package httpapi

import (
	"context"
	"errors"
	"math"
	"sync"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Downloads have their own bounded FIFO; a large transfer must not prevent
// loading / unloading another model. Callers join an identical active job.
const speechKitID = "dictation-basic"

type downloadQueue struct {
	mu       sync.Mutex
	pending  []*downloadJob // first item is running, if any
	opts     ModelAdminOptions
	registry *operationRegistry
}
type downloadJob struct {
	id, target string
	entries    []model.Entry
	ctx        context.Context
	cancel     context.CancelFunc
	progress   downloadProgress
}
type downloadProgress struct {
	ModelID string `json:"model_id,omitempty"`
	Stage   string `json:"stage,omitempty"`
	Done    int64  `json:"bytes_done,omitempty"`
	Total   int64  `json:"bytes_total,omitempty"`
}
type inventoryItem struct {
	Version      string `json:"version"`
	Installed    bool   `json:"installed"`
	Downloadable bool   `json:"downloadable"`
	Transfer     int64  `json:"transfer_bytes"`
	Size         int64  `json:"installed_bytes"`
}
type modelInventory struct {
	Items  map[string]inventoryItem `json:"items"`
	Active map[string]string        `json:"active"`
}

func (q *downloadQueue) inventory(ctx context.Context) modelInventory {
	out := modelInventory{Items: map[string]inventoryItem{}, Active: map[string]string{}}
	for _, e := range q.opts.Catalog.Entries {
		if ctx.Err() != nil {
			break
		}
		_, unique := q.opts.Catalog.Find(e.ID, "")
		info := inventoryItem{Version: e.Version, Transfer: e.TransferBytes(), Downloadable: unique && e.CheckDownload(q.opts.Policy) == nil && q.opts.Download != nil}
		if unique && q.opts.Store != nil {
			info.Installed = q.opts.Store.Inspect(ctx, e) == nil
		}
		for _, f := range e.Files {
			if f.Size < 0 || f.Size > math.MaxInt64-info.Size {
				info.Size = 0
				break
			}
			info.Size += f.Size
		}
		out.Items[e.ID] = info
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, job := range q.pending {
		out.Active[job.target] = job.id
	}
	return out
}

func (q *downloadQueue) submit(target string, entries []model.Entry) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, job := range q.pending {
		if job.target == target {
			return job.id, nil
		}
		for _, a := range job.entries {
			for _, b := range entries {
				if a.ID == b.ID {
					return "", speech.ErrModelNotReady
				}
			}
		}
	}
	if len(q.pending) >= 16 {
		return "", speech.ErrResourceExhausted
	}
	op, err := q.registry.create()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(q.opts.Lifecycle)
	j := &downloadJob{id: op.ID, target: target, entries: entries, ctx: ctx, cancel: cancel,
		progress: downloadProgress{ModelID: target, Stage: "queued", Total: -1}}
	q.pending = append(q.pending, j)
	if len(q.pending) == 1 {
		go q.drain()
	}
	return op.ID, nil
}

func (q *downloadQueue) snapshot(id string) (operation, downloadProgress, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	op, ok := q.registry.get(id)
	for _, j := range q.pending {
		if j.id == id {
			return op, j.progress, ok
		}
	}
	return op, op.Progress, ok
}

func (q *downloadQueue) cancel(id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, j := range q.pending {
		if j.id != id {
			continue
		}
		if j.progress.Stage == "publishing" {
			return speech.ErrModelNotReady
		}
		j.progress.Stage = "canceling"
		j.cancel()
		if i != 0 {
			q.pending = append(q.pending[:i], q.pending[i+1:]...)
			q.registry.finishDownload(id, operationCanceled, "", j.progress)
		}
		return nil
	}
	op, ok := q.registry.get(id)
	if !ok {
		return speech.ErrModelNotFound
	}
	if op.State == operationCanceled && op.Progress.ModelID != "" {
		return nil
	}
	return speech.ErrModelNotReady
}

func (q *downloadQueue) drain() {
	for {
		q.mu.Lock()
		j := q.pending[0]
		q.registry.transition(j.id, operationRunning, "")
		q.mu.Unlock()
		err := q.run(j)
		j.cancel()
		state, code := operationCompleted, speech.Code("")
		if err != nil {
			if errors.Is(err, context.Canceled) || speech.CodeOf(err) == speech.CodeCanceled {
				state = operationCanceled
			} else {
				state = operationFailed
				code = speech.CodeOf(err)
			}
		}
		q.mu.Lock()
		q.pending = q.pending[1:]
		q.registry.finishDownload(j.id, state, code, j.progress)
		empty := len(q.pending) == 0
		q.mu.Unlock()
		if empty {
			return
		}
	}
}

func (q *downloadQueue) run(j *downloadJob) error {
	ctx, cancel := context.WithTimeout(j.ctx, q.opts.DownloadTimeout)
	defer cancel()
	var total int64
	sizes := make([]int64, len(j.entries))
	for i, e := range j.entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if q.opts.Store != nil && q.opts.Store.Inspect(ctx, e) == nil {
			continue
		}
		n := e.TransferBytes()
		if n <= 0 || n > math.MaxInt64-total {
			return speech.ErrInvalidArgument
		}
		total += n
		sizes[i] = n
	}
	q.mu.Lock()
	j.progress.Total = total
	q.mu.Unlock()
	setStage := func(stage string) {
		q.mu.Lock()
		defer q.mu.Unlock()
		if j.ctx.Err() == nil {
			j.progress.Stage = stage
		}
	}
	ctx = model.WithDownloadObserver(ctx, model.DownloadObserver{
		Bytes:      func(n int64) { q.mu.Lock(); defer q.mu.Unlock(); j.progress.Done += min(n, total-j.progress.Done) },
		Verifying:  func() { setStage("verifying") },
		Publishing: func() { setStage("publishing") },
	})
	var done int64
	for i, e := range j.entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if sizes[i] == 0 {
			setStage("verifying")
		} else {
			setStage("downloading")
		}
		// Pull rechecks installed models under the cross-process download lock.
		if err := q.opts.Download(ctx, e); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		done += sizes[i]
		q.mu.Lock()
		j.progress.Done = done
		q.mu.Unlock()
	}
	return nil
}

func (r *operationRegistry) finishDownload(id string, state operationState, code speech.Code, p downloadProgress) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.entries[id]
	if state == operationFailed && !code.Valid() {
		code = speech.CodeInternal
	}
	p.Stage = string(state)
	entry.operation.Progress = p
	entry.operation.State = state
	entry.operation.ErrorCode = code
	entry.terminalAt = r.clock.Now()
	r.entries[id] = entry
}
