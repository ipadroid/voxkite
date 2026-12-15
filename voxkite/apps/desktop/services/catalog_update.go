package services

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ipadroid/voxkite/internal/model"
)

// resolveCatalogOverlay fixes one catalog snapshot for the desktop process and
// its managed daemon. No network access, automatic model switching or mutation
// of the signed application is performed.
func resolveCatalogOverlay(basePath, dataDir string) string {
	bundle := strings.TrimSpace(os.Getenv("VOXKITE_CATALOG_UPDATE_FILE"))
	publisher := strings.TrimSpace(os.Getenv("VOXKITE_CATALOG_UPDATE_PUBLIC_KEY"))
	if bundle == "" && publisher == "" {
		return basePath
	}
	if bundle == "" || publisher == "" {
		slog.Warn("model catalog update requires a file and a pinned publisher public key; keeping bundled catalog")
		return basePath
	}
	if !filepath.IsAbs(bundle) {
		slog.Warn("model catalog update requires an absolute file path; keeping bundled catalog")
		return basePath
	}
	path, err := model.PrepareCatalogOverlay(basePath, bundle, publisher, filepath.Join(dataDir, "catalog-snapshots"))
	if err != nil {
		slog.Warn("model catalog update was not applied; keeping bundled catalog")
		return basePath
	}
	return path
}

type catalogUpdater struct {
	base, dataDir, dir, publisher string
	manual                        bool
	transport                     http.RoundTripper
	active                        *model.CatalogOverlay
	pending                       atomic.Int32
	rejected                      atomic.Bool
	busy                          sync.Mutex
}

// Preserve an explicit, offline developer override as a separate trust domain.
// No remote address can ever supply a replacement publisher key.
func newCatalogUpdater(base, dataDir, publisher string) *catalogUpdater {
	return &catalogUpdater{base: base, dataDir: dataDir, dir: filepath.Join(dataDir, "catalog-updates"), publisher: publisher,
		manual:    strings.TrimSpace(os.Getenv("VOXKITE_CATALOG_UPDATE_FILE")) != "" || strings.TrimSpace(os.Getenv("VOXKITE_CATALOG_UPDATE_PUBLIC_KEY")) != "",
		transport: catalogTransport}
}

func (c *catalogUpdater) launchPath() string {
	if c.manual {
		return resolveCatalogOverlay(c.base, c.dataDir)
	}
	overlay, err := c.cached()
	if err == nil && overlay == nil {
		return c.base
	}
	if err == nil {
		var path string
		path, err = overlay.WriteSnapshot(filepath.Join(c.dataDir, "catalog-snapshots"))
		if err == nil {
			c.active = overlay
			return path
		}
	}
	slog.Warn("cached catalog update not applied; keeping bundled catalog")
	c.rejected.Store(true)
	return c.base
}

// The exact signed bytes and detached signature are committed as a single
// atomic file. A crash between HTTP responses cannot create a mismatched pair.
type signedCatalog struct {
	Data      []byte `json:"data"`
	Signature []byte `json:"signature"`
}

func readCatalogFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("catalog file too large")
	}
	return data, nil
}

func (c *catalogUpdater) cached() (*model.CatalogOverlay, error) {
	data, err := readCatalogFile(filepath.Join(c.dir, "current.json"), 2*model.MaxCatalogUpdateBytes)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var bundle signedCatalog
	if err := json.Unmarshal(data, &bundle); err != nil {
		return nil, err
	}
	return model.VerifyCatalogOverlay(c.base, bundle.Data, bundle.Signature, c.publisher)
}

// stage leaves the running launch path untouched. Serialize only the local
// compare-and-commit step, not the HTTP exchange or any audio/daemon operation.
func (c *catalogUpdater) stage(ctx context.Context, bundle signedCatalog) (int, error) {
	next, err := model.VerifyCatalogOverlay(c.base, bundle.Data, bundle.Signature, c.publisher)
	if err != nil {
		return 0, errCatalogInvalid
	}
	lock, err := acquireDaemonLock(c.dir)
	if err != nil {
		return 0, errCatalogStorage
	}
	defer lock.release()
	previous, err := c.cached()
	if err != nil && !c.rejected.Load() {
		return 0, errCatalogStorage
	}
	if !next.Extends(previous) || !next.Extends(c.active) {
		return 0, errCatalogRollback
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	added := next.Count() - previous.Count()
	if added > 0 || c.rejected.Load() {
		data, err := json.Marshal(bundle)
		if err != nil || writeFileAtomic(filepath.Join(c.dir, "current.json"), data, 0600) != nil {
			return 0, errCatalogStorage
		}
		c.rejected.Store(false)
	}
	c.pending.Store(int32(next.Count() - c.active.Count()))
	return added, nil
}
