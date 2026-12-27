//go:build !native

package main

import "io"

func runWake(_ []string, _ io.Reader, _ io.Writer) int { return exitUnsupported }
