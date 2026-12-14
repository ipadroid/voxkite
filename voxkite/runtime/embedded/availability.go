package embedded

import (
	"slices"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// InstalledEntry selects the same unambiguous version as Resolve and checks
// its local-use policy and installation marker. Resolve still verifies the
// installation's contents before use.
func (r CatalogResolver) InstalledEntry(modelID string) (model.Entry, error) {
	if r.Catalog == nil || r.Store == nil {
		return model.Entry{}, speech.NewError(speech.CodeInvalidArgument,
			"embedded: the catalog resolver needs a catalog and a store")
	}
	entry, ok := r.Catalog.Find(modelID, "")
	if !ok {
		return model.Entry{}, speech.NewError(speech.CodeModelNotFound,
			"embedded: the catalog holds no model %q", modelID)
	}
	if err := entry.CheckDownload(r.Policy); err != nil && !r.permitsLocalUse(entry) {
		return model.Entry{}, speech.WrapError(speech.CodeOf(err), err,
			"embedded: the model %q version %q may not be used", entry.ID, entry.Version)
	}
	if !r.Store.Exists(entry) {
		return model.Entry{}, speech.NewError(speech.CodeModelNotFound,
			"embedded: the model %q version %q is not installed", entry.ID, entry.Version)
	}
	return entry, nil
}

// ParakeetITNDisabled scopes the ITN override to the exact local offline model.
func (r CatalogResolver) ParakeetITNDisabled(entry model.Entry) bool {
	return (r.AllowLocalUnverified || (r.LocalParakeet && r.ParakeetDisableITN)) && localParakeetEntry(entry)
}

func localParakeetEntry(entry model.Entry) bool {
	return entry.Task == TaskASR && entry.Verification != model.VerificationBlocked &&
		entry.ID == "parakeet-tdt-0.6b-v3-int8" && entry.Provider == "sherpa-onnx" && !entry.IsOnlineASR()
}

func (r CatalogResolver) permitsLocalUse(entry model.Entry) bool {
	if entry.Verification == model.VerificationBlocked {
		return false
	}
	// InstalledEntry still requires a marker and resolveIdentity verifies the full manifest.
	if r.AllowLocalUnverified && len(entry.Files) > 0 && entry.Version != "" {
		return true
	}
	switch entry.Task {
	case TaskASR:
		return r.LocalParakeet && localParakeetEntry(entry)
	case TaskEmbedding:
		return entry.ID == r.LocalEmbeddingID || slices.Contains(r.LocalEmbeddingIDs, entry.ID)
	default:
		return false
	}
}
