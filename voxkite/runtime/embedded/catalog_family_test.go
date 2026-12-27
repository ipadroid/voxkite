package embedded

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestCatalogFamilyRoutesFromManifest(t *testing.T) {
	for _, mode := range []string{"offline", "true_streaming"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			source := t.TempDir()
			files := []model.FileEntry{}
			for _, name := range []string{"decoder-v9.onnx", "joiner-v9.int8.onnx", "tokens.txt", "encoder-v9.onnx"} {
				b := []byte("synthetic " + name)
				if err := os.WriteFile(filepath.Join(source, name), b, 0600); err != nil {
					t.Fatal(err)
				}
				hash := sha256.Sum256(b)
				files = append(files, model.FileEntry{RelativePath: name, Size: int64(len(b)), SHA256: hex.EncodeToString(hash[:])})
			}
			manifest := map[string]any{"id": "future-bilingual", "version": "2027-01-21", "provider": "sherpa-onnx", "task": "asr", "format": "onnx", "asr_family": "zipformer2-transducer", "capabilities": []string{mode, "languages:zh,en"}, "files": files, "evidence": "synthetic", "verification": "unverified"}
			raw, err := json.Marshal(map[string]any{"schema_version": 1, "entries": []any{manifest}})
			if err != nil {
				t.Fatal(err)
			}
			c, err := model.Parse(strings.NewReader(string(raw)))
			if err != nil {
				t.Fatal(err)
			}
			entry := c.Entries[0]
			store, err := model.NewStore(model.StoreOptions{Root: root})
			if err != nil {
				t.Fatal(err)
			}
			if err = store.Import(ctx, entry, source); err != nil {
				t.Fatal(err)
			}
			resolver := CatalogResolver{Catalog: c, Store: store}
			_, err = resolver.Resolve(ctx, entry.ID)
			guardCode(t, err, speech.CodeForbidden)
			resolver.AllowLocalUnverified = true
			spec, task, _, err := resolver.resolveIdentity(ctx, entry.ID)
			if err != nil {
				t.Fatal(err)
			}
			want := TaskASR
			if mode == "true_streaming" {
				want = TaskASROnline
			}
			if task != want || spec.ID != entry.ID || spec.Version != entry.Version || spec.Options["asr_family"] != "zipformer2-transducer" || spec.Options["encoder"] != "encoder-v9.onnx" || spec.Options["decoder"] != "decoder-v9.onnx" || spec.Options["joiner"] != "joiner-v9.int8.onnx" || spec.Options["tokens"] != "tokens.txt" {
				t.Fatalf("bad resolved spec: %s %+v", task, spec)
			}
			c.Entries[0].Verification = model.VerificationBlocked
			_, err = resolver.Resolve(ctx, entry.ID)
			guardCode(t, err, speech.CodeForbidden)
		})
	}
}
