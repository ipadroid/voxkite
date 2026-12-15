package services

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"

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
