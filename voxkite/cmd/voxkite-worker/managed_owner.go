//go:build !darwin

package main

import (
	"fmt"
	"io"
)

func managedOwnerCommand(args []string, stderr io.Writer) int {
	if len(args) != 0 && (len(args) != 1 || args[0] != "--cleanup-receipt") {
		fmt.Fprintln(stderr, "voxkite-worker: invalid managed owner invocation")
		return exitUsage
	}
	fmt.Fprintln(stderr, "voxkite-worker: managed owner unsupported")
	return exitUnsupported
}

func initializeOwnerTracking([]string) error { return nil }
