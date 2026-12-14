package residentprofile

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
)

func TestBuildValidation(t *testing.T) {
	good := Model{ID: "a", Version: "v1", ModelBytes: 10, OfflineDecodeBytes: 1, OnlineStreamBytes: 2, VADSessionBytes: 3, SynthesisBytes: 4}
	if o, err := Build(Profile{}); o != nil || err != nil {
		t.Fatalf("zero: %v %v", o, err)
	}
	cases := []struct {
		name string
		p    Profile
	}{
		{"missing limit", Profile{Models: []Model{good}}}, {"negative limit", Profile{LimitBytes: -1}}, {"missing models", Profile{LimitBytes: 1}},
		{"empty id", Profile{LimitBytes: 1, Models: []Model{{Version: "v", ModelBytes: 1}}}}, {"whitespace id", Profile{LimitBytes: 1, Models: []Model{{ID: " a", Version: "v", ModelBytes: 1}}}},
		{"empty version", Profile{LimitBytes: 1, Models: []Model{{ID: "a", ModelBytes: 1}}}}, {"whitespace version", Profile{LimitBytes: 1, Models: []Model{{ID: "a", Version: "v ", ModelBytes: 1}}}},
		{"duplicate", Profile{LimitBytes: 1, Models: []Model{good, good}}}, {"zero model", Profile{LimitBytes: 1, Models: []Model{{ID: "a", Version: "v"}}}},
	}
	for _, field := range []string{"offline", "online", "vad", "synthesis"} {
		m := good
		switch field {
		case "offline":
			m.OfflineDecodeBytes = -1
		case "online":
			m.OnlineStreamBytes = -1
		case "vad":
			m.VADSessionBytes = -1
		case "synthesis":
			m.SynthesisBytes = -1
		}
		cases = append(cases, struct {
			name string
			p    Profile
		}{"negative " + field, Profile{LimitBytes: 1, Models: []Model{m}}})
		m = good
		m.ModelBytes = math.MaxInt64
		cases = append(cases, struct {
			name string
			p    Profile
		}{"overflow " + field, Profile{LimitBytes: 1, Models: []Model{func() Model {
			n := Model{ID: m.ID, Version: m.Version, ModelBytes: m.ModelBytes}
			switch field {
			case "offline":
				n.OfflineDecodeBytes = 1
			case "online":
				n.OnlineStreamBytes = 1
			case "vad":
				n.VADSessionBytes = 1
			case "synthesis":
				n.SynthesisBytes = 1
			}
			return n
		}()}}})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o, err := Build(tc.p)
			if o != nil || speech.CodeOf(err) != speech.CodeInvalidArgument {
				t.Fatalf("got %v, %v", o, err)
			}
		})
	}
	if _, err := Build(Profile{LimitBytes: 1, Models: []Model{good}}); err != nil {
		t.Fatalf("estimate over limit: %v", err)
	}
}

func TestCallbacks(t *testing.T) {
	p := Profile{LimitBytes: 1, Models: []Model{{ID: "a", Version: "v1", ModelBytes: 10, OfflineDecodeBytes: 11, OnlineStreamBytes: 12, VADSessionBytes: 13, SynthesisBytes: 14}, {ID: "a", Version: "v2", ModelBytes: 20}}}
	o, err := Build(p)
	if err != nil {
		t.Fatal(err)
	}
	if o.LimitBytes != 1 || o.EstimateEmbedding != nil {
		t.Fatal("unexpected options")
	}
	p.Models[0].ModelBytes = 99
	p.Models[0].OfflineDecodeBytes = 99
	spec := speech.ModelSpec{ID: "a", Version: "v1"}
	callbacks := []struct {
		name string
		want int64
		call func(context.Context, speech.ModelSpec) (int64, error)
	}{
		{"model", 10, func(c context.Context, s speech.ModelSpec) (int64, error) {
			e, err := o.EstimateModel(c, s)
			if e.WorkspaceBytes != 0 || e.KVBytes != 0 {
				t.Errorf("unexpected estimate: %+v", e)
			}
			return e.ModelBytes, err
		}},
		{"offline", 11, func(c context.Context, s speech.ModelSpec) (int64, error) {
			return o.EstimateASRDecode(c, s, speech.AudioFormat{}, 0)
		}},
		{"online", 12, func(c context.Context, s speech.ModelSpec) (int64, error) {
			return o.EstimateOnlineASRStream(c, s, asr.DecodeOptions{})
		}},
		{"vad", 13, func(c context.Context, s speech.ModelSpec) (int64, error) {
			return o.EstimateVADSession(c, s, vad.VADConfig{})
		}},
		{"synthesis", 14, func(c context.Context, s speech.ModelSpec) (int64, error) {
			return o.EstimateSynthesis(c, s, speech.SynthesizeRequest{})
		}},
	}
	for _, cb := range callbacks {
		t.Run(cb.name, func(t *testing.T) {
			got, err := cb.call(context.Background(), spec)
			if err != nil || got != cb.want {
				t.Fatalf("got %d %v", got, err)
			}
			for _, bad := range []speech.ModelSpec{{ID: "a"}, {ID: "a", Version: "v3", Path: "/secret/path"}, {ID: "missing", Version: "v1"}} {
				_, err = cb.call(context.Background(), bad)
				if !errors.Is(err, speech.ErrModelNotReady) || strings.Contains(err.Error(), "/secret/path") {
					t.Fatalf("bad spec: %v", err)
				}
			}
			if cb.name != "model" {
				_, err = cb.call(context.Background(), speech.ModelSpec{ID: "a", Version: "v2"})
				if !errors.Is(err, speech.ErrModelNotReady) {
					t.Fatalf("zero workspace: %v", err)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err = cb.call(ctx, speech.ModelSpec{})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled: %v", err)
			}
		})
	}
	got, err := o.EstimateModel(context.Background(), speech.ModelSpec{ID: "a", Version: "v2"})
	if err != nil || got.ModelBytes != 20 {
		t.Fatalf("v2: %+v %v", got, err)
	}
}
