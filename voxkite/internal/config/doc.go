// Package config loads, validates and overrides the Voxkite runtime
// configuration.
//
// The package is the single source of truth for the configuration schema:
// the key names, the nesting and the default values mirror configs/eco.yaml,
// which is the authoritative sample of the schema.
//
// A configuration file is a YAML document that overrides the defaults key by
// key; keys that the document omits keep their default value. Unknown keys
// are rejected so that a typo never turns into a silently ignored setting.
// Durations are written with an explicit unit ("30s", "250ms", "1.5s") and a
// bare number is rejected.
//
// The package is pure Go: it imports the standard library, gopkg.in/yaml.v3
// and the public contract package github.com/ipadroid/voxkite/pkg/speech.
package config
