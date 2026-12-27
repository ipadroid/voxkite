package main

import (
	"context"
	"strings"
	"sync"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// llmAdmission 在进程内按模型 ID 互斥协调显式 load/unload 与隐式懒加载推理。
// 发生冲突时立即返回 false（映射为 MODEL_NOT_READY），不排队等待，也不跨模型加锁。
type llmAdmission struct {
	mu   sync.Mutex
	byID map[string]modelUse
}

type modelUse struct {
	active int
	state  model.ModelState
}

func (g *llmAdmission) begin(id string, state model.ModelState) bool {
	id = strings.TrimSpace(id)
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, busy := g.byID[id]; busy {
		return false
	}
	if g.byID == nil {
		g.byID = make(map[string]modelUse)
	}
	g.byID[id] = modelUse{state: state}
	return true
}

func (g *llmAdmission) finish(id string) {
	id = strings.TrimSpace(id)
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.byID, id)
}

func (g *llmAdmission) status(id string) (model.Status, bool) {
	id = strings.TrimSpace(id)
	g.mu.Lock()
	defer g.mu.Unlock()
	phase := g.byID[id].state
	return model.Status{ModelID: id, State: phase}, phase != ""
}

func (g *llmAdmission) acquire(id string) bool {
	id = strings.TrimSpace(id)
	g.mu.Lock()
	defer g.mu.Unlock()
	use := g.byID[id]
	if use.state != "" {
		return false
	}
	if g.byID == nil {
		g.byID = make(map[string]modelUse)
	}
	use.active++
	g.byID[id] = use
	return true
}

func (g *llmAdmission) release(id string) {
	id = strings.TrimSpace(id)
	g.mu.Lock()
	defer g.mu.Unlock()
	use := g.byID[id]
	use.active--
	if use.active <= 0 {
		delete(g.byID, id)
	} else {
		g.byID[id] = use
	}
}

type admittedCleanup struct {
	id    string
	gate  *llmAdmission
	inner rewrite.Rewriter
}

// inferenceRewriter 仅为本地托管的文本润色 rewriter 包装按模型准入门控，
// 保持 r.rewriter 原实例不变以供 managedCleanupControl 直接访问。
func (r *serveRuntime) inferenceRewriter() rewrite.Rewriter {
	control := r.managedCleanupControl()
	if control == nil || !managedCleanupCapable(control, r.config.Text.Cleanup.Model) || r.config.Text.Cleanup.Endpoint != "" {
		return r.rewriter
	}
	return admittedCleanup{id: r.config.Text.Cleanup.Model, gate: &r.llmControl, inner: r.rewriter}
}

func (c admittedCleanup) Rewrite(ctx context.Context, req rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	if req.Mode == speech.ModeRaw || req.Mode == "" {
		return rewrite.RewriteResult{Text: req.Text}, speech.ErrAssessmentPolicy
	}
	if !c.gate.acquire(c.id) {
		return rewrite.RewriteResult{Text: req.Text}, speech.ErrModelNotReady
	}
	defer c.gate.release(c.id)
	return c.inner.Rewrite(ctx, req)
}
