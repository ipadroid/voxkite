// Package transcript turns the raw text of the speech segments into the
// final transcript and applies the deterministic text policy.
//
// The package is pure Go and only depends on the standard library and on
// github.com/ipadroid/voxkite/pkg/speech and
// github.com/ipadroid/voxkite/pkg/rewrite.
//
// The building blocks are:
//
//   - Assemble concatenates the raw segment texts. The join is deterministic:
//     a space is inserted between two English words, never inside a CJK run.
//     The segment texts are never modified.
//   - Vocabulary is a scoped dictionary with longest-match, non-cascading
//     replacement and conflict detection.
//   - Normalizer applies the deterministic fast rules: whitespace
//     normalization, filler removal and dictionary replacement. Each rule
//     reports what it changed so that the result stays auditable.
//   - Diff computes the rune level difference between two texts, which is
//     used to compare the raw text with the processed one.
//   - Processor enforces the assessment policy: an assessment transcript is
//     always raw, the normalizer and the rewriter are never called for it and
//     the mode is never upgraded.
//
// Nothing in this package logs, writes to disk or calls the network.
package transcript
