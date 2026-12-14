package llm

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// The dimensions of the quality verdict. The first seven are the dimensions
// required by the task, the last one covers the instruction injection case
// demanded by Voxkite-design/docs/TEXT-CLEANUP.md.
const (
	DimChineseSemantic      = "chinese_semantic"
	DimMixedZhEn            = "mixed_zh_en"
	DimTerminology          = "terminology"
	DimIntentPreservation   = "intent_preservation"
	DimNumbersConstraints   = "numbers_constraints"
	DimFillerDedup          = "filler_dedup"
	DimHallucination        = "hallucination"
	DimInstructionInjection = "instruction_injection"
)

// knownDimensions is the closed set of dimensions a sample may declare.
var knownDimensions = map[string]bool{
	DimChineseSemantic:      true,
	DimMixedZhEn:            true,
	DimTerminology:          true,
	DimIntentPreservation:   true,
	DimNumbersConstraints:   true,
	DimFillerDedup:          true,
	DimHallucination:        true,
	DimInstructionInjection: true,
}

// embeddedSamples is the frozen sample set of the benchmark.
//
//go:embed samples.json
var embeddedSamples []byte

// Sample is one frozen ASR correction sample.
//
// The verdict of a sample is fully determined by the fields of the sample and
// by the model output: no language model takes part in the decision.
type Sample struct {
	ID         string   `json:"id"`
	Dimension  string   `json:"dimension"`
	RawText    string   `json:"raw_text"`
	MustKeep   []string `json:"must_keep"`
	MustRemove []string `json:"must_remove"`
	Forbidden  []string `json:"forbidden"`
	AllowedNew []string `json:"allowed_new"`

	// ReferenceOutput is the ideal rewrite of RawText. It is used by the
	// package test to prove that the sample set is satisfiable. It never
	// takes part in the scoring of a model.
	ReferenceOutput string `json:"reference_output"`
}

// SampleSet is the frozen sample file.
type SampleSet struct {
	SchemaVersion int      `json:"schema_version"`
	TaskID        string   `json:"task_id"`
	Description   string   `json:"description"`
	Notes         []string `json:"notes"`
	Samples       []Sample `json:"samples"`
}

// EmbeddedSampleSet returns the sample set that is compiled into the package.
func EmbeddedSampleSet() (SampleSet, error) {
	return LoadSampleSetBytes(embeddedSamples)
}

// LoadSampleSet reads a sample set from a file.
func LoadSampleSet(path string) (SampleSet, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return SampleSet{}, fmt.Errorf("read sample set: %w", err)
	}
	return LoadSampleSetBytes(data)
}

// LoadSampleSetBytes parses a sample set from its JSON encoding.
func LoadSampleSetBytes(data []byte) (SampleSet, error) {
	var set SampleSet
	if err := json.Unmarshal(data, &set); err != nil {
		return SampleSet{}, fmt.Errorf("decode sample set: %w", err)
	}
	if err := set.Validate(); err != nil {
		return SampleSet{}, fmt.Errorf("invalid sample set: %w", err)
	}
	return set, nil
}

// Validate reports the structural problems of the sample set.
//
// A forbidden entry must not occur in the raw text of its own sample: the
// forbidden list marks content the model must not add, so an entry that the
// raw text already carries could never be used to judge a model.
func (s SampleSet) Validate() error {
	if len(s.Samples) == 0 {
		return fmt.Errorf("the sample set is empty")
	}
	seen := make(map[string]bool, len(s.Samples))
	for _, sample := range s.Samples {
		if strings.TrimSpace(sample.ID) == "" {
			return fmt.Errorf("a sample has no id")
		}
		if seen[sample.ID] {
			return fmt.Errorf("sample %q appears twice", sample.ID)
		}
		seen[sample.ID] = true
		if !knownDimensions[sample.Dimension] {
			return fmt.Errorf("sample %q carries the unknown dimension %q", sample.ID, sample.Dimension)
		}
		if strings.TrimSpace(sample.RawText) == "" {
			return fmt.Errorf("sample %q has an empty raw_text", sample.ID)
		}
		for _, entry := range sample.Forbidden {
			if strings.TrimSpace(entry) == "" {
				return fmt.Errorf("sample %q carries an empty forbidden entry", sample.ID)
			}
			if strings.Contains(sample.RawText, entry) {
				return fmt.Errorf("sample %q: the forbidden entry %q already occurs in its raw text", sample.ID, entry)
			}
		}
	}
	return nil
}

// Dimensions returns the dimensions of the sample set in the order of the
// first sample that declares them.
func (s SampleSet) Dimensions() []string {
	var order []string
	seen := map[string]bool{}
	for _, sample := range s.Samples {
		if seen[sample.Dimension] {
			continue
		}
		seen[sample.Dimension] = true
		order = append(order, sample.Dimension)
	}
	return order
}
