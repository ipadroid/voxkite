package regression

import (
	"fmt"
	"os"
	"testing"
)

// TestMain removes the temporary store of the models when the binary ends.
func TestMain(m *testing.M) {
	code := m.Run()
	if sharedModels.dir != "" {
		if err := os.RemoveAll(sharedModels.dir); err != nil {
			fmt.Fprintf(os.Stderr, "remove regression store: %v\n", err)
			code = 1
		}
	}
	os.Exit(code)
}
