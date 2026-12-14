package agent

import "github.com/ipadroid/voxkite/pkg/rewrite"

// The adapter of this package implements the SPI of the package rewrite.
var _ rewrite.Rewriter = (*Rewriter)(nil)
