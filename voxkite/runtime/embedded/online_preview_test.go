package embedded

import (
	"context"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestTheStreamingSessionAcceptsThePreview proves that the incremental
// session accepts the preview: the provisional texts come from the decoder
// itself, so they need no custom segmentation.
func TestTheStreamingSessionAcceptsThePreview(t *testing.T) {
	rt, _, _ := newOnlineTestRuntime(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := rt.NewSession(ctx, speech.SessionConfig{
		Model:     mockOnlineASRModelID,
		Streaming: speech.StreamingTrue,
		Preview:   true,
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = s.Close() }()
}
