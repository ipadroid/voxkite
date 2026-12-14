package workerhost

import (
	"crypto/rand"
	"encoding/hex"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// newUUID returns a random version 4 UUID and its binary form.
//
// The binary form is the one of the audio frames of the wire format: the
// sixteen bytes of the UUID in their canonical order.
func newUUID() ([16]byte, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return id, speech.WrapError(speech.CodeInternal, err, "cannot generate a session id")
	}
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	return id, nil
}

// formatUUID returns the canonical text form of a UUID.
func formatUUID(id [16]byte) string {
	raw := hex.EncodeToString(id[:])
	return raw[0:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:32]
}

// parseUUID parses the canonical text form of a UUID.
//
// The form is the 8-4-4-4-12 hexadecimal form that the wire contract
// freezes. Upper and lower case hex digits are accepted.
func parseUUID(s string) ([16]byte, bool) {
	var id [16]byte
	if len(s) != 36 {
		return id, false
	}
	if s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return id, false
	}
	clean := s[0:8] + s[9:13] + s[14:18] + s[19:23] + s[24:36]
	raw, err := hex.DecodeString(clean)
	if err != nil {
		return id, false
	}
	copy(id[:], raw)
	return id, true
}
