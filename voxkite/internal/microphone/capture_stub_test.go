//go:build !native || !cgo || (!darwin && !linux && !windows)

package microphone

import (
	"github.com/ipadroid/voxkite/pkg/speech"
	"testing"
)

func TestStubUnsupported(t *testing.T) {
	if _, err := ListDevices(); speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("ListDevices: %v", err)
	}
	if _, err := Open(""); speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("Open: %v", err)
	}
}
