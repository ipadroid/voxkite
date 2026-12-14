package config

import (
	"strings"
	"testing"
)

func TestParakeetDisableITNConfigDefaultAndParse(t *testing.T) {
	if Default().Models.ParakeetDisableITN {
		t.Fatal("Default().Models.ParakeetDisableITN = true, want false")
	}
	parsed, err := Parse(strings.NewReader("models:\n  parakeet_disable_itn: true\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.Models.ParakeetDisableITN {
		t.Fatal("parsed parakeet_disable_itn = false, want true")
	}
	parsed, err = Parse(strings.NewReader("models:\n  local_parakeet: true\n"))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Models.ParakeetDisableITN {
		t.Fatal("omitted parakeet_disable_itn = true, want false")
	}
}
