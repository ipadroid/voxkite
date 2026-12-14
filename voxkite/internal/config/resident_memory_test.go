package config

import (
	"strings"
	"testing"
)

func TestResidentMemoryYAML(t *testing.T) {
	cases := []struct {
		name, yaml string
		valid      bool
	}{
		{"disabled", "resources: {resident_memory: {}}", true},
		{"valid", "resources: {resident_memory: {limit_bytes: 10, models: [{id: a, version: v1, model_bytes: 5, offline_decode_bytes: 5}]}}", true},
		{"unknown model key", "resources: {resident_memory: {limit_bytes: 10, models: [{id: a, version: v1, model_bytes: 5, typo: 1}]}}", false},
		{"missing version", "resources: {resident_memory: {limit_bytes: 10, models: [{id: a, model_bytes: 5}]}}", false},
		{"negative", "resources: {resident_memory: {limit_bytes: 10, models: [{id: a, version: v1, model_bytes: 5, synthesis_bytes: -1}]}}", false},
		{"duplicate", "resources: {resident_memory: {limit_bytes: 10, models: [{id: a, version: v1, model_bytes: 5}, {id: a, version: v1, model_bytes: 5}]}}", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(tc.yaml))
			if (err == nil) != tc.valid {
				t.Fatalf("Parse error = %v, valid = %v", err, tc.valid)
			}
		})
	}
}
