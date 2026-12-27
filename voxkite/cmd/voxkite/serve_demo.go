package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	embeddingprovider "github.com/ipadroid/voxkite/providers/embedding"
	"github.com/ipadroid/voxkite/providers/llamacpp"
	"github.com/ipadroid/voxkite/runtime/embedded"
	"github.com/ipadroid/voxkite/server/httpapi"
)

// qwen35DemoModelID is the pinned unverified LLM the managed rewriter may
// use from a verified local installation (see internal/rewriter). The demo
// applies the same explicit local opt-in to direct generation.
const qwen35DemoModelID = "qwen3.5-0.8b-q4-k-m"

// demoRuntimeDir returns the installed llama.cpp runtime directory, using
// the same layout as the managed cleanup provider.
func demoRuntimeDir() (string, error) {
	installer, err := llmruntime.NewInstaller(llmruntime.InstallerOptions{})
	if err != nil {
		return "", err
	}
	root := installer.Root()
	build, err := llmruntime.ReadCurrent(root)
	if err != nil {
		return "", err
	}
	if build == "" {
		build = llmruntime.Build
	}
	candidates, err := filepath.Glob(filepath.Join(root, build, "*", llmruntime.ServerEntrypoint))
	if err != nil {
		return "", err
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return filepath.Dir(candidate), nil
		}
	}
	return "", speech.NewError(speech.CodeUnavailable, "llama.cpp runtime is not installed")
}

// buildDemoLLM creates the demo generator when the demo is enabled. A
// missing runtime leaves the generator nil and records the reason; the
// server keeps running and only the LLM panel reports it.
func (r *serveRuntime) buildDemoLLM() {
	if !r.webDemo {
		return
	}
	rt, ok := r.Runtime.(*embedded.Runtime)
	if !ok {
		r.demoLLMNote = "Worker 模式的重任务调度器位于子进程，当前 Demo LLM 无法使用。请用 --runtime embedded --web-demo 启动服务。"
		return
	}
	dir, err := demoRuntimeDir()
	if err != nil {
		r.demoLLMNote = "未找到本机 llama.cpp 运行时：先安装 llama.cpp 运行时后重启服务。"
		return
	}
	ctxSize := r.config.Text.Cleanup.CtxSize
	if ctxSize < 2048 {
		ctxSize = 2048
	}
	if ctxSize > 8192 {
		ctxSize = 8192
	}
	generator, err := llamacpp.NewDemoGenerator(llamacpp.DemoOptions{
		WorkerPath:   desktopOwnerPath(),
		RuntimeDir:   dir,
		Threads:      r.config.Text.Cleanup.Threads,
		CtxSize:      ctxSize,
		IdleUnload:   r.config.Text.Cleanup.IdleUnload.Std(),
		ResolveModel: r.resolveDemoLLMModel,
		Schedule:     rt.RunDemoGeneration,
	})
	if err != nil {
		r.demoLLMNote = "演示生成不可用。"
		return
	}
	r.demoLLM = generator
}

// demoLLMUsable reports whether an LLM catalog entry may be used for demo
// generation from its verified local installation.
// 对于本地已存在且未被封禁（VerificationBlocked）的 LLM 模型，均允许在本地校验通过后加载。
func (r *serveRuntime) demoLLMUsable(entry model.Entry) bool {
	return entry.Task == "llm" && entry.Verification != model.VerificationBlocked
}

// resolveDemoLLMModel maps a model id to its verified GGUF path. It never
// accepts a path from the request and never downloads.
func (r *serveRuntime) resolveDemoLLMModel(ctx context.Context, modelID string) (string, error) {
	if r.catalog == nil || r.store == nil {
		return "", speech.NewError(speech.CodeUnavailable, "model catalog is unavailable")
	}
	entry, ok := r.catalog.Find(modelID, "")
	if !ok || entry.Task != "llm" {
		return "", speech.NewError(speech.CodeModelNotFound, "model not found")
	}
	if !r.demoLLMUsable(entry) {
		return "", speech.NewError(speech.CodeModelNotFound, "model not found")
	}
	if !r.store.Exists(entry) {
		return "", speech.NewError(speech.CodeModelNotFound, "model not found")
	}
	if len(entry.Files) != 1 {
		return "", speech.NewError(speech.CodeModelNotReady, "model is not ready")
	}
	if err := r.store.Verify(ctx, entry); err != nil {
		return "", err
	}
	return r.store.Path(entry, entry.Files[0].RelativePath)
}

// demoModels enumerates the models the running service can actually use:
// catalog entries with an installation marker that pass the same gate the
// runtime resolver applies, plus the mock models when a mock provider is
// in use. It reads no directory beyond the store marker check and downloads
// nothing.
func (r *serveRuntime) demoModels(ctx context.Context) (httpapi.DemoModels, error) {
	var out httpapi.DemoModels
	if r.catalog == nil || r.store == nil {
		return out, speech.NewError(speech.CodeUnavailable, "model catalog is unavailable")
	}
	policy := model.Policy{AllowUnverified: r.config.Models.AllowUnverified}
	installed := func(e model.Entry) bool { return r.store.Exists(e) }
	usable := func(e model.Entry) bool {
		if e.Verification == model.VerificationBlocked || !installed(e) {
			return false
		}
		if e.CheckDownload(policy) == nil || (r.config.Models.AllowLocalUnverified && len(e.Files) > 0) {
			return true
		}
		if e.Task == "embedding" && slices.Contains(embeddingprovider.SupportedModelIDs(r.catalog), e.ID) {
			return true
		}
		if e.Task == "llm" && r.demoLLMUsable(e) {
			return true
		}
		return false
	}

	// Read the active runtime once, including the Worker capability report.
	ttsCaps := make(map[string]speech.ModelCapabilities)
	if r.Runtime != nil {
		if caps, err := r.Runtime.Capabilities(ctx); err == nil {
			for _, entry := range r.callableASRModels(caps, true) {
				var streaming speech.Streaming
				if entry.IsOnlineASR() {
					streaming = speech.StreamingTrue
				}
				out.ASR = append(out.ASR, httpapi.DemoModel{
					Streaming: streaming, ID: entry.ID, Task: entry.Task, Version: entry.Version, Provider: entry.Provider,
					Default: entry.ID == r.config.ASR.Model || entry.ID == mockASRModelID,
				})
			}
			for i := range caps.Models {
				if caps.Models[i].Task == "tts" {
					ttsCaps[caps.Models[i].ID] = caps.Models[i]
				}
			}
		}
	}

	supportedEmbedding := embeddingprovider.SupportedModelIDs(r.catalog)
	for _, e := range r.catalog.Entries {
		switch e.Task {
		case "tts":
			capsTTS, ok := ttsCaps[e.ID]
			if !r.config.TTS.Enabled || !ok {
				continue
			}
			if capsTTS.ID == mockTTSModelID {
				continue
			}
			if !usable(e) {
				continue
			}
			voices := make([]string, 0, len(capsTTS.Voices))
			for _, v := range capsTTS.Voices {
				voices = append(voices, v.ID)
			}
			out.TTS = append(out.TTS, httpapi.DemoModel{
				ID: e.ID, Task: e.Task, Version: e.Version, Provider: e.Provider, Voices: voices,
				Default: e.ID == r.config.TTS.Model,
			})
		case "embedding":
			if r.embedding == nil || !slices.Contains(supportedEmbedding, e.ID) || !usable(e) {
				continue
			}
			out.Embedding = append(out.Embedding, httpapi.DemoModel{
				ID: e.ID, Task: e.Task, Version: e.Version, Provider: e.Provider,
				Default: e.ID == r.config.Embedding.Model,
			})
		case "llm":
			if r.demoLLM == nil || !usable(e) {
				continue
			}
			out.LLM = append(out.LLM, httpapi.DemoModel{
				ID: e.ID, Task: e.Task, Version: e.Version, Provider: e.Provider,
				Default: e.ID == r.config.Text.Cleanup.Model,
			})
		}
	}
	if _, ok := ttsCaps[mockTTSModelID]; r.config.TTS.Enabled && ok {
		out.TTS = append(out.TTS, httpapi.DemoModel{ID: mockTTSModelID, Task: "tts", Provider: "mock", Voices: []string{defaultSpeakVoice}, Default: true})
	}
	markFirstDefault(out.ASR)
	markFirstDefault(out.TTS)
	markFirstDefault(out.Embedding)
	if len(out.LLM) > 0 && !anyDefault(out.LLM) {
		for i := range out.LLM {
			if out.LLM[i].ID == "qwen3-0.6b-q4-k-m" {
				out.LLM[i].Default = true
				break
			}
		}
		markFirstDefault(out.LLM)
	}
	if r.demoLLM == nil && r.demoLLMNote != "" {
		out.LLMUnavailableReason = r.demoLLMNote
	}
	return out, nil
}

func anyDefault(models []httpapi.DemoModel) bool {
	for _, m := range models {
		if m.Default {
			return true
		}
	}
	return false
}

func markFirstDefault(models []httpapi.DemoModel) {
	if len(models) == 0 || anyDefault(models) {
		return
	}
	models[0].Default = true
}
