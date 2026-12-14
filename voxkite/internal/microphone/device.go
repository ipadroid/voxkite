package microphone

// Device describes a capture device reported by the current audio backend.
type Device struct {
	ID        string
	Name      string
	IsDefault bool
}
