package sherpa

import (
	"context"
	"io"

	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	// PunctuationModelID 是唯一受支持的本地中英双语标点模型 ID。
	PunctuationModelID = speech.PunctuationModelID
	// PunctuationModelVersion 是受支持的标点模型版本。
	PunctuationModelVersion = "2024-04-12"
	// PunctuationModelFile 是受支持的标点模型权重文件名。
	PunctuationModelFile = "model.int8.onnx"
)

// PunctuationOptions 配置 Sherpa 标点模型加载选项。
type PunctuationOptions struct {
	NumThreads int
}

// PunctuationModel 为已确认的文本添加标点，并支持幂等释放原生资源。
type PunctuationModel interface {
	io.Closer
	AddPunct(ctx context.Context, text string) (string, error)
}
