package main

import (
	"bytes"
	"testing"
)

func TestWakeRejectsInvalidRequest(t *testing.T) {
	var output bytes.Buffer
	if code := runWake([]string{t.TempDir(), "off"}, bytes.NewReader(nil), &output); code == exitOK || output.Len() != 0 {
		t.Fatal("invalid detector language accepted")
	}
	if code := runWake([]string{t.TempDir(), "zh"}, bytes.NewReader(nil), &output); code == exitOK || output.Len() != 0 {
		t.Fatal("missing detector started")
	}
}
