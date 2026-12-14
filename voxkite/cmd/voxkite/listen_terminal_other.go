//go:build !darwin && !linux

package main

import "github.com/ipadroid/voxkite/pkg/speech"

func openListenTerminal() (listenTerminal, error) {
	return nil, speech.NewError(speech.CodeUnsupported, "interactive capture unavailable; use --duration")
}
