package openai

import "github.com/ipadroid/voxkite/pkg/rewrite"

// The rewriter of this package implements the SPI of the package rewrite.
var _ rewrite.Rewriter = (*Rewriter)(nil)
