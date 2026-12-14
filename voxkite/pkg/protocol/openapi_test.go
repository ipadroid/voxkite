package protocol

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
	"gopkg.in/yaml.v3"
)

// openapiPath points at the HTTP contract, relative to this package.
const openapiPath = "../../contracts/openapi.yaml"

// allowedScopes are the only values x-voxkite-scopes may take.
var allowedScopes = []string{"inference", "admin"}

// TestOpenAPIModeAndPurposeEnums checks that every mode and purpose enum of
// the HTTP contract stays inside the shared speech contract.
func TestOpenAPIModeAndPurposeEnums(t *testing.T) {
	doc := loadOpenAPI(t)

	var modeEnums, purposeEnums [][]string
	walkYAML(doc, func(m map[string]any) {
		props, ok := m["properties"].(map[string]any)
		if !ok {
			return
		}
		for _, name := range []string{"mode", "purpose"} {
			prop, ok := props[name].(map[string]any)
			if !ok {
				continue
			}
			values, ok := prop["enum"].([]any)
			if !ok {
				continue
			}
			list := toStrings(values)
			if name == "mode" {
				modeEnums = append(modeEnums, list)
			} else {
				purposeEnums = append(purposeEnums, list)
			}
		}
	})
	if len(modeEnums) == 0 {
		t.Fatal("no mode enum found in the OpenAPI document")
	}
	if len(purposeEnums) == 0 {
		t.Fatal("no purpose enum found in the OpenAPI document")
	}
	for _, enum := range modeEnums {
		for _, v := range enum {
			if !containsMode(speech.Mode(v)) {
				t.Errorf("mode enum contains %q, which is not a speech.Mode", v)
			}
		}
	}
	for _, enum := range purposeEnums {
		for _, v := range enum {
			if !containsPurpose(speech.Purpose(v)) {
				t.Errorf("purpose enum contains %q, which is not a speech.Purpose", v)
			}
		}
	}
}

// TestOpenAPITranscriptEnums checks that the Transcript schema enumerates
// exactly the modes and purposes of the shared speech contract.
func TestOpenAPITranscriptEnums(t *testing.T) {
	doc := loadOpenAPI(t)
	transcript := schema(t, doc, "Transcript")

	modeEnum := enumOf(t, property(t, transcript, "mode"))
	wantModes := make([]string, 0, len(speech.AllModes))
	for _, m := range speech.AllModes {
		wantModes = append(wantModes, string(m))
	}
	if !sameStringSet(modeEnum, wantModes) {
		t.Errorf("Transcript.mode enum = %v, want %v", modeEnum, wantModes)
	}

	purposeEnum := enumOf(t, property(t, transcript, "purpose"))
	wantPurposes := make([]string, 0, len(speech.AllPurposes))
	for _, p := range speech.AllPurposes {
		wantPurposes = append(wantPurposes, string(p))
	}
	if !sameStringSet(purposeEnum, wantPurposes) {
		t.Errorf("Transcript.purpose enum = %v, want %v", purposeEnum, wantPurposes)
	}
}

// TestOpenAPISegmentRequired checks that the Segment schema requires exactly
// the fields that speech.Segment always serialises.
func TestOpenAPISegmentRequired(t *testing.T) {
	doc := loadOpenAPI(t)
	segment := schema(t, doc, "Segment")

	required := requiredOf(t, segment)
	all, always := jsonFieldsOf(reflect.TypeOf(speech.Segment{}))
	assertFieldSets(t, "Segment", required, all, always)
	if !sameStringSet(required, setToSlice(always)) {
		t.Errorf("Segment.required = %v, want %v", required, setToSlice(always))
	}
}

// TestOpenAPITranscriptRequired checks that every required Transcript field
// exists in speech.Transcript and that the optional fields stay optional.
func TestOpenAPITranscriptRequired(t *testing.T) {
	doc := loadOpenAPI(t)
	transcript := schema(t, doc, "Transcript")

	required := requiredOf(t, transcript)
	all, always := jsonFieldsOf(reflect.TypeOf(speech.Transcript{}))
	assertFieldSets(t, "Transcript", required, all, always)
	if !sameStringSet(required, setToSlice(always)) {
		t.Errorf("Transcript.required = %v, want %v", required, setToSlice(always))
	}
}

// TestOpenAPIErrorRequired checks that the error schema requires exactly the
// fields of speech.ErrorBody.
func TestOpenAPIErrorRequired(t *testing.T) {
	doc := loadOpenAPI(t)
	schemas := componentSchemas(t, doc)

	errorSchema, ok := schemas["Error"].(map[string]any)
	if !ok {
		// The contract names the envelope; the body is nested in it.
		envelope, ok := schemas["ErrorEnvelope"].(map[string]any)
		if !ok {
			t.Fatal("the OpenAPI document has neither an Error nor an ErrorEnvelope schema")
		}
		errorSchema = property(t, envelope, "error")
	}
	required := requiredOf(t, errorSchema)
	all, always := jsonFieldsOf(reflect.TypeOf(speech.ErrorBody{}))
	assertFieldSets(t, "Error", required, all, always)
	if !sameStringSet(required, setToSlice(all)) {
		t.Errorf("Error.required = %v, want %v", required, setToSlice(all))
	}
}

// TestOpenAPIScopes checks that every declared scope is a known scope.
func TestOpenAPIScopes(t *testing.T) {
	doc := loadOpenAPI(t)

	var scopes []string
	walkYAML(doc, func(m map[string]any) {
		values, ok := m["x-voxkite-scopes"].([]any)
		if !ok {
			return
		}
		scopes = append(scopes, toStrings(values)...)
	})
	if len(scopes) == 0 {
		t.Fatal("no x-voxkite-scopes found in the OpenAPI document")
	}
	for _, s := range scopes {
		if !containsString(allowedScopes, s) {
			t.Errorf("scope %q is not one of %v", s, allowedScopes)
		}
	}
}

// loadOpenAPI parses the HTTP contract into a generic structure.
func loadOpenAPI(t *testing.T) map[string]any {
	t.Helper()
	path, err := filepath.Abs(openapiPath)
	if err != nil {
		t.Fatalf("resolve %s: %v", openapiPath, err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return doc
}

// componentSchemas returns components.schemas of the OpenAPI document.
func componentSchemas(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	components, ok := doc["components"].(map[string]any)
	if !ok {
		t.Fatal("the OpenAPI document has no components")
	}
	schemas, ok := components["schemas"].(map[string]any)
	if !ok {
		t.Fatal("the OpenAPI document has no component schemas")
	}
	return schemas
}

// schema returns one component schema by name.
func schema(t *testing.T, doc map[string]any, name string) map[string]any {
	t.Helper()
	s, ok := componentSchemas(t, doc)[name].(map[string]any)
	if !ok {
		t.Fatalf("schema %q is missing", name)
	}
	return s
}

// property returns one property of a schema.
func property(t *testing.T, s map[string]any, name string) map[string]any {
	t.Helper()
	props, ok := s["properties"].(map[string]any)
	if !ok {
		t.Fatalf("schema has no properties")
	}
	p, ok := props[name].(map[string]any)
	if !ok {
		t.Fatalf("property %q is missing", name)
	}
	return p
}

// enumOf returns the enum values of a property.
func enumOf(t *testing.T, p map[string]any) []string {
	t.Helper()
	values, ok := p["enum"].([]any)
	if !ok {
		t.Fatal("property has no enum")
	}
	return toStrings(values)
}

// requiredOf returns the required field names of a schema.
func requiredOf(t *testing.T, s map[string]any) []string {
	t.Helper()
	values, ok := s["required"].([]any)
	if !ok {
		t.Fatal("schema has no required list")
	}
	return toStrings(values)
}

// assertFieldSets checks the invariant shared by all compared schemas: every
// required field exists in the Go type, and every field that is not required
// is optional, that is tagged omitempty.
func assertFieldSets(t *testing.T, name string, required []string, all, always map[string]bool) {
	t.Helper()
	for _, r := range required {
		if !all[r] {
			t.Errorf("%s.required contains %q, which does not exist in the Go type", name, r)
		}
	}
	for f := range all {
		if !containsString(required, f) && always[f] {
			t.Errorf("%s has the field %q, which is always serialised but not required", name, f)
		}
	}
}

// jsonFieldsOf returns the JSON field names of a struct type and the subset of
// them that is always serialised, that is the fields without omitempty.
func jsonFieldsOf(t reflect.Type) (all, always map[string]bool) {
	all = map[string]bool{}
	always = map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts := tag, ""
		if idx := strings.Index(tag, ","); idx >= 0 {
			name, opts = tag[:idx], tag[idx+1:]
		}
		if name == "" {
			name = f.Name
		}
		all[name] = true
		if !strings.Contains(opts, "omitempty") {
			always[name] = true
		}
	}
	return all, always
}

// walkYAML visits every mapping of a parsed YAML document.
func walkYAML(node any, fn func(m map[string]any)) {
	switch n := node.(type) {
	case map[string]any:
		fn(n)
		for _, v := range n {
			walkYAML(v, fn)
		}
	case []any:
		for _, v := range n {
			walkYAML(v, fn)
		}
	}
}

// toStrings converts a YAML sequence into a slice of strings.
func toStrings(values []any) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		s, ok := v.(string)
		if !ok {
			out = append(out, "")
			continue
		}
		out = append(out, s)
	}
	return out
}

// containsMode reports whether m is a defined speech.Mode.
func containsMode(m speech.Mode) bool {
	for _, v := range speech.AllModes {
		if v == m {
			return true
		}
	}
	return false
}

// containsPurpose reports whether p is a defined speech.Purpose.
func containsPurpose(p speech.Purpose) bool {
	for _, v := range speech.AllPurposes {
		if v == p {
			return true
		}
	}
	return false
}

// containsString reports whether list holds v.
func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// setToSlice converts a set into a slice.
func setToSlice(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	return out
}
