package config

import (
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestParseDurationValid(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"30s", 30 * time.Second},
		{"10m", 10 * time.Minute},
		{"250ms", 250 * time.Millisecond},
		{"1.5s", 1500 * time.Millisecond},
		{"1m30s", 90 * time.Second},
		{"0s", 0},
	}
	for _, tc := range cases {
		got, err := ParseDuration(tc.in)
		if err != nil {
			t.Fatalf("ParseDuration(%q) returned error: %v", tc.in, err)
		}
		if got.Std() != tc.want {
			t.Fatalf("ParseDuration(%q) = %v, want %v", tc.in, got.Std(), tc.want)
		}
	}
}

func TestParseDurationInvalid(t *testing.T) {
	for _, in := range []string{"30", "-1s", "abc", "", "1.5", "0"} {
		got, err := ParseDuration(in)
		if err == nil {
			t.Fatalf("ParseDuration(%q) = %v, want error", in, got)
		}
		if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
			t.Fatalf("ParseDuration(%q) code = %v, want %v", in, code, speech.CodeInvalidArgument)
		}
	}
}

func TestDurationUnmarshalYAML(t *testing.T) {
	var holder struct {
		D Duration `yaml:"d"`
	}
	if err := yaml.Unmarshal([]byte("d: 30s\n"), &holder); err != nil {
		t.Fatalf("unmarshal valid duration: %v", err)
	}
	if holder.D.Std() != 30*time.Second {
		t.Fatalf("unmarshalled duration = %v, want 30s", holder.D.Std())
	}

	// A bare number must be rejected: it is almost always a typo.
	if err := yaml.Unmarshal([]byte("d: 30\n"), &holder); err == nil {
		t.Fatal("unmarshal of a unit-less number succeeded, want error")
	} else if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Fatalf("unmarshal unit-less number code = %v, want %v", code, speech.CodeInvalidArgument)
	}

	if err := yaml.Unmarshal([]byte("d: \"-1s\"\n"), &holder); err == nil {
		t.Fatal("unmarshal of a negative duration succeeded, want error")
	}
}

func TestDurationMarshalYAML(t *testing.T) {
	cases := []struct {
		in   Duration
		want string
	}{
		{Duration(90 * time.Second), "1m30s"},
		{Duration(30 * time.Second), "30s"},
		{Duration(250 * time.Millisecond), "250ms"},
	}
	for _, tc := range cases {
		got, err := tc.in.MarshalYAML()
		if err != nil {
			t.Fatalf("MarshalYAML(%v) returned error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("MarshalYAML(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestDurationRoundTripThroughYAML(t *testing.T) {
	for _, d := range []Duration{
		Duration(30 * time.Second),
		Duration(1500 * time.Millisecond),
		Duration(15 * time.Minute),
	} {
		out, err := yaml.Marshal(d)
		if err != nil {
			t.Fatalf("marshal duration %v: %v", d, err)
		}
		var back Duration
		if err := yaml.Unmarshal(out, &back); err != nil {
			t.Fatalf("unmarshal duration %v: %v", d, err)
		}
		if back != d {
			t.Fatalf("round trip changed duration: %v -> %v", d, back)
		}
	}
}
