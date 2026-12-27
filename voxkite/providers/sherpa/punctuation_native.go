//go:build native

package sherpa

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/speech"
	native "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

type punctNativeBinding interface {
	addPunct(text string) string
	close()
}

type sherpaPunctBinding struct {
	punc *native.OfflinePunctuation
}

func (b *sherpaPunctBinding) addPunct(text string) string {
	return b.punc.AddPunct(text)
}

func (b *sherpaPunctBinding) close() {
	if b.punc != nil {
		native.DeleteOfflinePunc(b.punc)
		b.punc = nil
	}
}

// PunctuationProvider 通过 sherpa-onnx 加载本地 CT-Transformer 标点模型。
type PunctuationProvider struct {
	opts PunctuationOptions
	open func(context.Context, *native.OfflinePunctuationConfig) (punctNativeBinding, error)
}

// NewPunctuationProvider 创建原生 Sherpa 标点提供方。
func NewPunctuationProvider(opts PunctuationOptions) *PunctuationProvider {
	return &PunctuationProvider{
		opts: opts,
		open: openSherpaPunctuation,
	}
}

// Name 返回稳定的提供方标识。
func (p *PunctuationProvider) Name() string { return ProviderName }

// Load 校验并加载 ct-transformer-zh-en-int8 (2024-04-12) 的 model.int8.onnx。
func (p *PunctuationProvider) Load(ctx context.Context, spec speech.ModelSpec) (PunctuationModel, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: the punctuation load was canceled")
	}
	if spec.ID != PunctuationModelID {
		return nil, speech.NewError(speech.CodeModelNotFound, "sherpa: unsupported punctuation model %q", spec.ID)
	}
	if spec.Version != PunctuationModelVersion {
		return nil, speech.NewError(speech.CodeModelNotFound, "sherpa: unsupported punctuation model version %q", spec.Version)
	}
	threads := p.opts.NumThreads
	if raw, ok := spec.Options["threads"]; ok {
		parsed, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || parsed < 1 {
			return nil, speech.NewError(speech.CodeInvalidArgument, "sherpa: the thread count is not valid")
		}
		threads = parsed
	}
	if threads < 1 {
		threads = 1
	}
	modelPath, err := resolvePunctuationModelFile(spec.Path)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: the punctuation load was canceled")
	}
	openFn := p.open
	if openFn == nil {
		openFn = openSherpaPunctuation
	}
	cfg := &native.OfflinePunctuationConfig{
		Model: native.OfflinePunctuationModelConfig{
			CtTransformer: modelPath,
			NumThreads:    threads,
			Provider:      "cpu",
		},
	}
	binding, err := openFn(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		if binding != nil {
			binding.close()
		}
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: the punctuation load was canceled")
	}
	if binding == nil {
		return nil, speech.NewError(speech.CodeModelNotReady, "sherpa: the punctuation model is not ready")
	}
	return &nativePunctuationModel{binding: binding}, nil
}

func resolvePunctuationModelFile(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", speech.NewError(speech.CodeInvalidArgument, "sherpa: the punctuation model path is required")
	}
	info, err := os.Stat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", speech.NewError(speech.CodeModelNotFound, "sherpa: the punctuation model was not found")
		}
		return "", speech.NewError(speech.CodeModelNotReady, "sherpa: the punctuation model is not ready")
	}
	modelPath := root
	if info.IsDir() {
		modelPath = filepath.Join(root, PunctuationModelFile)
	} else if filepath.Base(root) != PunctuationModelFile {
		return "", speech.NewError(speech.CodeModelNotFound, "sherpa: the punctuation model file must be %q", PunctuationModelFile)
	}
	fileInfo, err := os.Stat(modelPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", speech.NewError(speech.CodeModelNotFound, "sherpa: the punctuation model file %q is missing", PunctuationModelFile)
		}
		return "", speech.NewError(speech.CodeModelNotReady, "sherpa: the punctuation model file %q is not ready", PunctuationModelFile)
	}
	if !fileInfo.Mode().IsRegular() || fileInfo.Size() == 0 {
		return "", speech.NewError(speech.CodeModelNotReady, "sherpa: the punctuation model file %q must be nonempty and regular", PunctuationModelFile)
	}
	return modelPath, nil
}

func openSherpaPunctuation(ctx context.Context, cfg *native.OfflinePunctuationConfig) (punctNativeBinding, error) {
	if err := ctx.Err(); err != nil {
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: the punctuation load was canceled")
	}
	punc := native.NewOfflinePunctuation(cfg)
	if ctx.Err() != nil {
		if punc != nil {
			native.DeleteOfflinePunc(punc)
		}
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: the punctuation load was canceled")
	}
	if punc == nil {
		return nil, speech.NewError(speech.CodeModelNotReady, "sherpa: the punctuation model is not ready")
	}
	return &sherpaPunctBinding{punc: punc}, nil
}

type nativePunctuationModel struct {
	mu      sync.Mutex
	binding punctNativeBinding
	closed  bool
}

func (m *nativePunctuationModel) AddPunct(ctx context.Context, text string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", speech.NewError(speech.CodeCanceled, "sherpa: the punctuation request was canceled")
	}
	if !utf8.ValidString(text) || strings.ContainsRune(text, '\x00') || strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > speech.MaxPunctuationRunes {
		return "", speech.NewError(speech.CodeInvalidArgument, "sherpa: invalid punctuation input")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.binding == nil {
		return "", speech.NewError(speech.CodeModelNotReady, "sherpa: the punctuation model is closed")
	}
	out := m.binding.addPunct(text)
	if err := ctx.Err(); err != nil {
		return "", speech.NewError(speech.CodeCanceled, "sherpa: the punctuation request was canceled")
	}
	return out, nil
}

func (m *nativePunctuationModel) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	if m.binding != nil {
		m.binding.close()
		m.binding = nil
	}
	return nil
}
