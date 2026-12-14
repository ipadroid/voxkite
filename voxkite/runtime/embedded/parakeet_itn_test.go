package embedded

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	parakeetITNModelID   = "parakeet-tdt-0.6b-v3-int8"
	senseVoiceITNModelID = "sensevoice-int8"
)

func parakeetITNFixture(t *testing.T) (CatalogResolver, model.Entry, model.Entry) {
	t.Helper()
	resolver, _, entry := guardFixture(t)
	ctx := context.Background()
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "model.bin"), []byte("synthetic model"), 0600); err != nil {
		t.Fatal(err)
	}
	parakeet := entry
	parakeet.ID = parakeetITNModelID
	parakeet.Provider = "sherpa-onnx"
	parakeet.Task = TaskASR
	parakeet.Verification = model.VerificationUnverified
	resolver.Catalog.Entries[0] = parakeet
	if err := resolver.Store.Import(ctx, parakeet, source); err != nil {
		t.Fatal(err)
	}
	sense := parakeet
	sense.ID = senseVoiceITNModelID
	sense.Verification = model.VerificationVerified
	resolver.Catalog.Entries = append(resolver.Catalog.Entries, sense)
	if err := resolver.Store.Import(ctx, sense, source); err != nil {
		t.Fatal(err)
	}
	return resolver, parakeet, sense
}

func TestParakeetDisableITNResolveMatrix(t *testing.T) {
	for _, tc := range []struct {
		name           string
		local, disable bool
		blocked        bool
		wantErr        speech.Code
		wantITN        string
		wantITNPresent bool
	}{
		{name: "default rejects", wantErr: speech.CodeForbidden},
		{name: "disable alone does not authorize", disable: true, wantErr: speech.CodeForbidden},
		{name: "local alone keeps ITN conflict", local: true},
		{name: "both allow and disable ITN", local: true, disable: true, wantITN: "false", wantITNPresent: true},
		{name: "blocked rejects even when both enabled", local: true, disable: true, blocked: true, wantErr: speech.CodeForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolver, parakeet, _ := parakeetITNFixture(t)
			if tc.blocked {
				parakeet.Verification = model.VerificationBlocked
				parakeet.BlockedReason = "fixture"
				resolver.Catalog.Entries[0] = parakeet
			}
			resolver.LocalParakeet = tc.local
			resolver.ParakeetDisableITN = tc.disable
			spec, err := resolver.Resolve(context.Background(), parakeetITNModelID)
			if tc.wantErr != "" {
				guardCode(t, err, tc.wantErr)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, present := spec.Options["itn"]
			if present != tc.wantITNPresent || got != tc.wantITN {
				t.Fatalf("spec.Options[itn] = %q present=%v, want %q present=%v (all options %v)", got, present, tc.wantITN, tc.wantITNPresent, spec.Options)
			}
		})
	}
}

func TestParakeetDisableITNDoesNotChangeSenseVoice(t *testing.T) {
	resolver, _, _ := parakeetITNFixture(t)
	resolver.LocalParakeet = true
	resolver.ParakeetDisableITN = true
	spec, err := resolver.Resolve(context.Background(), senseVoiceITNModelID)
	if err != nil {
		t.Fatal(err)
	}
	if got, present := spec.Options["itn"]; present {
		t.Fatalf("SenseVoice spec.Options[itn] = %q present, want absent (options %v)", got, spec.Options)
	}
}

func TestParakeetITNExcludesLocalEmbeddings(t *testing.T) {
	r := CatalogResolver{LocalParakeet: true, ParakeetDisableITN: true, LocalEmbeddingIDs: []string{"local-embedding"}}
	if r.ParakeetITNDisabled(model.Entry{ID: "local-embedding", Task: TaskEmbedding}) {
		t.Fatal("embedding permission must not apply Parakeet options")
	}
}
