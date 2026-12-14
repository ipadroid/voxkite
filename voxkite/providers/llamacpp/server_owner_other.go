//go:build !darwin

package llamacpp

import (
	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func newOwnerServer(Options, llmruntime.SupervisorOptions) (Server, error) {
	return nil, speech.ErrUnsupported
}
