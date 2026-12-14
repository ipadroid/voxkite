package config

import (
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Duration is a time.Duration that carries its unit in configuration files.
//
// In YAML a duration is written as "30s", "10m", "250ms" or "1.5s". A bare
// number without a unit is rejected: it is almost always a mistake, and
// silently reading it as a number of seconds would change the meaning of a
// configuration without any visible trace.
type Duration time.Duration

// UnmarshalYAML decodes a YAML scalar such as "30s" into d.
//
// The value must be a string scalar with an explicit unit. Any other node
// yields a *speech.Error carrying speech.CodeInvalidArgument.
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
		return speech.NewError(speech.CodeInvalidArgument,
			"config: duration: expected a string with a unit such as \"30s\", got %s", describeNode(value))
	}
	parsed, err := ParseDuration(value.Value)
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}

// MarshalYAML encodes d as the canonical Go duration string, e.g. "1m30s".
func (d Duration) MarshalYAML() (any, error) {
	return time.Duration(d).String(), nil
}

// Std returns d as a time.Duration.
func (d Duration) Std() time.Duration {
	return time.Duration(d)
}

// ParseDuration parses a duration string that must carry an explicit unit.
//
// Zero and negative durations are rejected, as are unit-less numbers and
// anything else that is not a Go duration string. Every failure is reported
// as a *speech.Error carrying speech.CodeInvalidArgument.
func ParseDuration(s string) (Duration, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0, speech.NewError(speech.CodeInvalidArgument, "config: duration: empty duration")
	}
	if _, err := strconv.ParseFloat(trimmed, 64); err == nil {
		return 0, speech.NewError(speech.CodeInvalidArgument,
			"config: duration: %q is missing a unit (use e.g. \"30s\")", s)
	}
	parsed, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, speech.NewError(speech.CodeInvalidArgument,
			"config: duration: %q is not a valid duration", s)
	}
	if parsed < 0 {
		return 0, speech.NewError(speech.CodeInvalidArgument,
			"config: duration: %q must not be negative", s)
	}
	return Duration(parsed), nil
}

// describeNode renders a short, human readable description of a YAML node.
func describeNode(node *yaml.Node) string {
	if node == nil {
		return "nothing"
	}
	switch node.Kind {
	case yaml.ScalarNode:
		return node.Tag + " " + strconv.Quote(node.Value)
	case yaml.SequenceNode:
		return "a sequence"
	case yaml.MappingNode:
		return "a mapping"
	case yaml.AliasNode:
		return "an alias"
	case yaml.DocumentNode:
		return "a document"
	default:
		return "an unknown node"
	}
}
