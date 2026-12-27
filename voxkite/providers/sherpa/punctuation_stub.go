//go:build !native

package sherpa

import (
	"context"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// PunctuationProvider 在未启用 native build tag 时始终拒绝加载标点模型。
type PunctuationProvider struct {
	opts PunctuationOptions
}

// NewPunctuationProvider 创建非原生构建下的标点提供方。
func NewPunctuationProvider(opts PunctuationOptions) *PunctuationProvider {
	return &PunctuationProvider{opts: opts}
}

// Name 返回稳定的提供方标识。
func (p *PunctuationProvider) Name() string { return ProviderName }

// Load 在非原生构建下返回 UNSUPPORTED，不访问模型文件也不伪成功。
func (p *PunctuationProvider) Load(_ context.Context, _ speech.ModelSpec) (PunctuationModel, error) {
	return nil, speech.NewError(speech.CodeUnsupported, "sherpa: this build has no native support, rebuild with the native build tag")
}
