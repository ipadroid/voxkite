package config

import (
	"reflect"
	"strconv"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// durationType is the reflection type of Duration.
var durationType = reflect.TypeOf(Duration(0))

// Set overrides a single value addressed by a dotted key.
//
// Supported values are integers, booleans, durations, floating point
// numbers, strings and lists of strings. A list is a comma separated string;
// an empty string selects the empty list. Unknown keys and values that do
// not fit the key yield a *speech.Error carrying speech.CodeInvalidArgument.
//
// Set does not run the validator: the caller decides when the resulting
// configuration is checked.
func (c *Config) Set(key, value string) error {
	parts := strings.Split(key, ".")
	if len(parts) == 0 || parts[0] == "" {
		return speech.NewError(speech.CodeInvalidArgument, "config: %s: empty configuration key", key)
	}
	current := reflect.ValueOf(c).Elem()
	for i, part := range parts {
		field, ok := fieldByYAMLName(current.Type(), part)
		if !ok {
			return speech.NewError(speech.CodeInvalidArgument,
				"config: %s: unknown configuration key %q", key, part)
		}
		fieldValue := current.FieldByIndex(field.Index)
		if i == len(parts)-1 {
			return setFieldValue(fieldValue, key, value)
		}
		if field.Type == durationType || field.Type.Kind() != reflect.Struct {
			return speech.NewError(speech.CodeInvalidArgument,
				"config: %s: %q is not a configuration section", key, part)
		}
		current = fieldValue
	}
	return nil
}

// setFieldValue writes value into field according to the type of the field.
func setFieldValue(field reflect.Value, key, value string) error {
	if field.Type() == durationType {
		parsed, err := ParseDuration(value)
		if err != nil {
			return speech.NewError(speech.CodeInvalidArgument,
				"config: %s: invalid duration %q", key, value)
		}
		field.Set(reflect.ValueOf(parsed))
		return nil
	}
	switch field.Kind() {
	case reflect.String:
		field.SetString(value)
	case reflect.Bool:
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return speech.NewError(speech.CodeInvalidArgument,
				"config: %s: %q is not a boolean", key, value)
		}
		field.SetBool(parsed)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return speech.NewError(speech.CodeInvalidArgument,
				"config: %s: %q is not an integer", key, value)
		}
		field.SetInt(parsed)
	case reflect.Float32, reflect.Float64:
		parsed, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return speech.NewError(speech.CodeInvalidArgument,
				"config: %s: %q is not a number", key, value)
		}
		field.SetFloat(parsed)
	case reflect.Slice:
		if field.Type().Elem().Kind() != reflect.String {
			return speech.NewError(speech.CodeInvalidArgument,
				"config: %s: this key does not hold a list of strings", key)
		}
		items := []string{}
		if value != "" {
			for _, item := range strings.Split(value, ",") {
				items = append(items, strings.TrimSpace(item))
			}
		}
		field.Set(reflect.ValueOf(items))
	default:
		return speech.NewError(speech.CodeInvalidArgument,
			"config: %s: this key cannot be overridden", key)
	}
	return nil
}
