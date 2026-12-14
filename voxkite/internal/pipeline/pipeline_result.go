package pipeline

import "github.com/ipadroid/voxkite/internal/session"

const maxRewriteResultBytes = 8 << 20

func reserveResult(sink session.Sink, bytes int) (session.ResultSlot, error) {
	if r, ok := sink.(interface {
		ReserveResultBytes(int) (session.ResultSlot, error)
	}); ok {
		return r.ReserveResultBytes(bytes)
	}
	if r, ok := sink.(interface {
		ReserveResult() (session.ResultSlot, error)
	}); ok {
		return r.ReserveResult()
	}
	return nil, nil
}
