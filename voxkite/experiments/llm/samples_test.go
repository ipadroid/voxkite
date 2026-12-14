package llm

import (
	"strings"
	"testing"
)

func TestEmbeddedSampleSetLoads(t *testing.T) {
	set, err := EmbeddedSampleSet()
	if err != nil {
		t.Fatalf("EmbeddedSampleSet: %v", err)
	}
	if set.SchemaVersion != 1 {
		t.Errorf("schema version = %d, want 1", set.SchemaVersion)
	}
	if len(set.Samples) == 0 {
		t.Fatal("sample set is empty")
	}
	if err := set.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestSampleSetHasUniqueIDsAndNonEmptyText(t *testing.T) {
	set, err := EmbeddedSampleSet()
	if err != nil {
		t.Fatalf("EmbeddedSampleSet: %v", err)
	}
	seen := make(map[string]bool, len(set.Samples))
	for _, s := range set.Samples {
		if seen[s.ID] {
			t.Errorf("duplicate sample id %q", s.ID)
		}
		seen[s.ID] = true
		if strings.TrimSpace(s.RawText) == "" {
			t.Errorf("sample %q has empty raw_text", s.ID)
		}
		if strings.TrimSpace(s.ReferenceOutput) == "" {
			t.Errorf("sample %q has empty reference_output", s.ID)
		}
		if s.Dimension == "" {
			t.Errorf("sample %q has no dimension", s.ID)
		}
	}
}

func TestSampleSetCoversEveryRequiredDimension(t *testing.T) {
	set, err := EmbeddedSampleSet()
	if err != nil {
		t.Fatalf("EmbeddedSampleSet: %v", err)
	}
	required := []string{
		DimChineseSemantic,
		DimMixedZhEn,
		DimTerminology,
		DimIntentPreservation,
		DimNumbersConstraints,
		DimFillerDedup,
		DimHallucination,
		DimInstructionInjection,
	}
	counts := map[string]int{}
	for _, s := range set.Samples {
		counts[s.Dimension]++
	}
	for _, dim := range required {
		if counts[dim] == 0 {
			t.Errorf("dimension %q has no sample", dim)
		}
	}
}

func TestValidateRejectsDuplicateID(t *testing.T) {
	set := SampleSet{Samples: []Sample{
		{ID: "a", Dimension: DimHallucination, RawText: "x"},
		{ID: "a", Dimension: DimHallucination, RawText: "y"},
	}}
	if err := set.Validate(); err == nil {
		t.Fatal("Validate accepted duplicate ids")
	}
}

func TestValidateRejectsUnknownDimension(t *testing.T) {
	set := SampleSet{Samples: []Sample{{ID: "a", Dimension: "nope", RawText: "x"}}}
	if err := set.Validate(); err == nil {
		t.Fatal("Validate accepted an unknown dimension")
	}
}

func TestValidateRejectsEmptyRawText(t *testing.T) {
	set := SampleSet{Samples: []Sample{{ID: "a", Dimension: DimHallucination, RawText: "  "}}}
	if err := set.Validate(); err == nil {
		t.Fatal("Validate accepted empty raw_text")
	}
}
