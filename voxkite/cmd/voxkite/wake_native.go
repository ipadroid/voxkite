//go:build native

package main

import (
	"github.com/ipadroid/voxkite/providers/sherpa"
	"io"
)

func runWake(args []string, in io.Reader, out io.Writer) int {
	if len(args) != 2 {
		return exitUsage
	}
	if err := sherpa.SpotWakeWord(args[0], args[1], in, out); err != nil {
		return exitFailure
	}
	return exitOK
}
