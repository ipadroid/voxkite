package main

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/llamacpp"
	"github.com/ipadroid/voxkite/server/httpapi"
)

type lifecycleCleanup struct {
	s06Rewriter
	resident    bool
	active      int
	unloads     int
	blockUnload func()
}

func (r *lifecycleCleanup) ManagedCapable(id string) bool {
	return id == "cleanup"
}

func (r *lifecycleCleanup) ManagedStatus(id string) (string, int, time.Time, time.Time) {
	if id != "cleanup" || !r.resident {
		return "ABSENT", 0, time.Time{}, time.Time{}
	}
	return "READY", r.active, time.Time{}, time.Time{}
}

func (r *lifecycleCleanup) UnloadManaged(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if id == "cleanup" && r.resident {
		if r.active > 0 {
			return speech.ErrModelNotReady
		}
		if r.blockUnload != nil {
			r.blockUnload()
		}
		r.unloads++
		r.resident = false
	}
	return nil
}

func TestManagedRewriteModelAdmin(t *testing.T) {
	rw := &lifecycleCleanup{resident: true, active: 1}
	chat, err := llamacpp.NewChatService(llamacpp.ChatOptions{ResolveModel: func(context.Context, string) (string, error) {
		t.Fatal("unload must not start a model")
		return "", speech.ErrUnsupported
	}})
	if err != nil {
		t.Fatal(err)
	}
	r := &serveRuntime{chatLLM: chat, rewriter: rw, catalog: &model.Catalog{Entries: []model.Entry{
		{ID: "cleanup", Task: "llm", Version: "1"},
		{ID: "other", Task: "llm", Version: "1"},
	}}}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	r.wireLLMModelControl()
	ctx := context.Background()
	check := func(state string, refs int) {
		t.Helper()
		status, err := r.status(ctx, "cleanup")
		if err != nil || string(status.State) != state || status.RefCount != refs {
			t.Fatalf("status=%+v err=%v, want %s/%d", status, err, state, refs)
		}
	}
	check("READY", 1)
	if err := r.unload(ctx, "cleanup"); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("busy unload: %v", err)
	}
	rw.active = 0
	if err := r.unload(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	check("READY", 0)
	for i := 0; i < 2; i++ {
		if err := r.unload(ctx, "cleanup"); err != nil {
			t.Fatal(err)
		}
	}
	check("ABSENT", 0)
	if rw.unloads != 1 || rw.closes != 0 {
		t.Fatalf("retirements=%d closes=%d", rw.unloads, rw.closes)
	}
}

func TestBundledOwnerPath(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Darwin app paths")
	}
	for _, tt := range []struct{ exe, want string }{
		{"/Applications/Voxkite.app/Contents/MacOS/voxkite", "/Applications/Voxkite.app/Contents/MacOS/voxkite-worker"},
		{"/Volumes/VoxKite/Voxkite.app/Contents/MacOS/voxkite", "/Volumes/VoxKite/Voxkite.app/Contents/MacOS/voxkite-worker"},
		{"./voxkite-worker", ""},
		{"/tmp/bin/voxkite", ""},
		{"/tmp/Contents/MacOS/voxkite", ""},
	} {
		if got := bundledOwnerPath(tt.exe); got != tt.want {
			t.Fatalf("exe %q owner=%q want %q", tt.exe, got, tt.want)
		}
	}
}

// 刻意阻塞模型解析或最终卸载属主，验证按模型互斥与拒绝懒加载，无需真实 llama 进程或睡眠。
func TestLLMControlExcludesOtherTransitionsAndLazyAcquire(t *testing.T) {
	for _, dir := range []model.ModelState{model.StateLoading, model.StateUnloading} {
		t.Run(string(dir), func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})
			defer close(release)
			block := func() { close(entered); <-release }
			rw := &lifecycleCleanup{resident: dir == model.StateUnloading}
			if dir == model.StateUnloading {
				rw.blockUnload = block
			}
			chat, err := llamacpp.NewChatService(llamacpp.ChatOptions{ResolveModel: func(context.Context, string) (string, error) {
				if dir == model.StateLoading {
					block()
				}
				return "", speech.ErrUnsupported
			}})
			if err != nil {
				t.Fatal(err)
			}
			r := &serveRuntime{chatLLM: chat, rewriter: rw, catalog: &model.Catalog{Entries: []model.Entry{{ID: "cleanup", Task: "llm"}, {ID: "other", Task: "llm"}}}}
			r.config.Text.Cleanup.Model = "cleanup"
			r.wireLLMModelControl()
			ctx := context.Background()
			done := make(chan error, 1)
			go func() {
				if dir == model.StateUnloading {
					done <- r.unload(ctx, "cleanup")
					return
				}
				done <- r.load(ctx, r.catalog.Entries[0])
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("unexpected early exit: %v", err)
			case <-time.After(3 * time.Second):
				t.Fatal("transition never started")
			}
			st, err := r.status(ctx, "cleanup")
			if err != nil || st.State != dir {
				t.Fatalf("status=%+v err=%v want %s", st, err, dir)
			}
			busy := func(label string, err error) {
				t.Helper()
				if speech.CodeOf(err) != speech.CodeModelNotReady {
					t.Fatalf("%s: wanted MODEL_NOT_READY got %v", label, err)
				}
			}
			busy("unload cleanup", r.unload(ctx, "cleanup"))
			busy("load cleanup", r.load(ctx, r.catalog.Entries[0]))
			// 其他模型保持独立门控，不跨模型加锁。
			if !r.llmControl.begin("other", model.StateLoading) {
				t.Fatal("cross-model lock")
			}
			r.llmControl.finish("other")
			out, err := r.inferenceRewriter().Rewrite(ctx, rewrite.RewriteRequest{Text: "original", Mode: speech.ModeSmart})
			busy("lazy cleanup", err)
			if out.Text != "original" || rw.calls != 0 {
				t.Fatalf("cleanup entered during mutation: %+v calls=%d", out, rw.calls)
			}
			adapter := chatLLMRuntimeAdapter{svc: chat, gate: &r.llmControl}
			_, err = adapter.Complete(ctx, httpapi.LLMChatRequest{Model: "cleanup"})
			busy("lazy chat", err)
			_, err = adapter.Stream(ctx, httpapi.LLMChatRequest{Model: " cleanup "}, nil)
			busy("lazy stream", err)
			release <- struct{}{}
			err = <-done
			if (dir == model.StateLoading && err == nil) || (dir == model.StateUnloading && err != nil) {
				t.Fatalf("unexpected final result: %v", err)
			}
			if _, err = r.inferenceRewriter().Rewrite(ctx, rewrite.RewriteRequest{Text: "next", Mode: speech.ModeSmart}); err != nil || rw.calls != 1 {
				t.Fatalf("gate not released: calls=%d err=%v", rw.calls, err)
			}
			if err = r.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLLMAdmissionKeysAndActiveInference(t *testing.T) {
	for _, id := range []string{"qwen3-0.6b-q4-k-m", "qwen3-0.6b-q8_0"} {
		t.Run(id, func(t *testing.T) {
			var gate llmAdmission
			if !gate.acquire(" "+id+" ") || gate.begin(id, model.StateUnloading) {
				t.Fatal("unload allowed during active inference")
			}
			gate.release(id)
			if !gate.begin(id, model.StateUnloading) || gate.begin(" "+id, model.StateLoading) || gate.acquire(id) {
				t.Fatal("conflicting transition on same model")
			}
			if !gate.acquire("independent") {
				t.Fatal("unrelated inference blocked")
			}
			gate.release("independent")
			gate.finish(id)
			if !gate.begin(id, model.StateLoading) || gate.begin(id, model.StateUnloading) {
				t.Fatal("unload admitted during load")
			}
			gate.finish(id)
			if len(gate.byID) != 0 {
				t.Fatal("leaked admission state")
			}
		})
	}
}
