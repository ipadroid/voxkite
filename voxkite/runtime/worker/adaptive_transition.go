// This file implements the promotion of the adaptive state transitions of a
// worker.
//
// The worker writes the transitions of its adaptive state machine into its
// own log, and the supervisor filters that log. The
// transitions are the only diagnostic of the state machine of the worker,
// so the supervisor lifts them to the info level: the parent sees the state
// of the worker without turning on the debug level.
//
// The worker writes its log with the text handler of log/slog, so a
// transition looks like this:
//
//	time=2026-12-08T20:28:25.847+08:00 level=INFO msg="adaptive state changed" from=NORMAL to=DEGRADED reason=queue_age
//
// A line that does not hold the message and the three attributes of a
// transition is never promoted. The supervisor neither guesses a value nor
// copies the raw line of the worker into the record that it promotes.

package worker

import (
	"strconv"
	"strings"
)

// adaptiveTransitionMessage is the message of the record of the adaptive
// state machine.
const adaptiveTransitionMessage = "adaptive state changed"

// adaptiveTransition holds the three attributes of one transition of the
// adaptive state machine of a worker.
//
// The attributes hold the state, the next state and the reason of the
// transition. They never hold a transcript of a session.
type adaptiveTransition struct {
	// from is the state before the transition.
	from string
	// to is the state after the transition.
	to string
	// reason names the input that triggered the transition.
	reason string
}

// parseAdaptiveTransition parses one line of the log of a worker.
//
// The line is parsed with the rules of the text handler of log/slog, which
// is the handler that the worker really writes its log with. The line holds
// a transition when it carries the message of the state machine and the
// three attributes of the transition.
//
// A line that holds the message but not every attribute is not a
// transition: the caller counts such a line without logging its contents.
func parseAdaptiveTransition(line string) (adaptiveTransition, bool) {
	fields, ok := parseTextRecord(line)
	if !ok {
		return adaptiveTransition{}, false
	}
	message, count := lookupTextField(fields, "msg")
	if count != 1 || message != adaptiveTransitionMessage {
		return adaptiveTransition{}, false
	}
	from, count := lookupTextField(fields, "from")
	if count != 1 || !validAdaptiveState(from) {
		return adaptiveTransition{}, false
	}
	to, count := lookupTextField(fields, "to")
	if count != 1 || !validAdaptiveState(to) {
		return adaptiveTransition{}, false
	}
	reason, count := lookupTextField(fields, "reason")
	if count != 1 || !validAdaptiveReason(reason) {
		return adaptiveTransition{}, false
	}
	return adaptiveTransition{from: from, to: to, reason: reason}, true
}

func validAdaptiveState(value string) bool {
	switch value {
	case "NORMAL", "DEGRADED", "OVERLOADED":
		return true
	}
	return false
}

func validAdaptiveReason(value string) bool {
	switch value {
	case "rtf_ewma", "pending_audio", "queue_age", "buffer_util", "recovery", "idle_recovery":
		return true
	}
	return false
}

// textField is one field of a record of the text log.
type textField struct {
	// key is the name of the field.
	key string
	// value is the value of the field.
	value string
}

// parseTextRecord parses the fields of one line of the text log.
//
// The text handler of log/slog writes the fields of a record as key=value
// pairs that are separated by a space. A value that holds a space is
// quoted, so the parser reads the quoted values as they are.
//
// A line that is not a record of the text log has no field at all, so the
// caller never mistakes a line of a native library for a record.
func parseTextRecord(line string) ([]textField, bool) {
	var fields []textField
	rest := strings.TrimLeft(line, " ")
	for rest != "" {
		key, tail, ok := cutTextKey(rest)
		if !ok {
			return nil, false
		}
		value, tail, ok := cutTextValue(tail)
		if !ok {
			return nil, false
		}
		fields = append(fields, textField{key: key, value: value})
		rest = strings.TrimLeft(tail, " ")
	}
	if len(fields) == 0 {
		return nil, false
	}
	return fields, true
}

// cutTextKey reads the key of a field, which ends at the equal sign.
func cutTextKey(s string) (string, string, bool) {
	end := strings.IndexByte(s, '=')
	if end <= 0 {
		return "", "", false
	}
	key := s[:end]
	if strings.ContainsAny(key, " \"") {
		return "", "", false
	}
	return key, s[end+1:], true
}

// cutTextValue reads the value of a field.
//
// A quoted value ends at the closing quote, a bare value ends at the next
// space.
func cutTextValue(s string) (string, string, bool) {
	if s == "" {
		return "", "", false
	}
	if s[0] == '"' {
		end := cutQuotedValue(s)
		if end <= 0 {
			return "", "", false
		}
		value, err := strconv.Unquote(s[:end])
		if err != nil {
			return "", "", false
		}
		return value, s[end:], true
	}
	end := strings.IndexAny(s, " ")
	if end < 0 {
		return s, "", true
	}
	return s[:end], s[end:], true
}

// cutQuotedValue returns the end of the quoted value at the start of s.
//
// The end is the index after the closing quote, or zero when the value is
// not closed.
func cutQuotedValue(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return 0
}

// lookupTextField returns the value of the field with the given key and the
// number of fields that carry the key.
func lookupTextField(fields []textField, key string) (string, int) {
	value := ""
	count := 0
	for _, field := range fields {
		if field.key != key {
			continue
		}
		count++
		value = field.value
	}
	return value, count
}
