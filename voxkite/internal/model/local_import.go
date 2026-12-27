package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// ImportCandidate identifies one matching source. Only trusted catalog metadata
// is used for publication. Never deserialize a candidate from the frontend.
type ImportCandidate struct {
	Entry     Entry
	Installed bool
	// Archive distinguishes a packed artifact from a manifest tree or loose files.
	Archive                  bool
	directory, name, primary string
	fingerprint              [32]byte
}

func importFingerprint(e Entry) [32]byte {
	// Entry contains only strings, integers, slices and pointers to plain data.
	encoded, _ := json.Marshal(e)
	return sha256.Sum256(encoded)
}

// DiscoverImports reads only the selected source and its immediate children.
// It probes catalog paths instead of walking arbitrary directory trees. No
// extraction, cache creation, network access or runtime loading happens here.
func DiscoverImports(ctx context.Context, catalog *Catalog, cache, source string) ([]ImportCandidate, error) {
	if catalog == nil || cache == "" || source == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument, "missing local import configuration")
	}
	if err := storeCheckContext(ctx); err != nil {
		return nil, err
	}
	info, err := os.Lstat(source)
	if err != nil {
		return nil, err
	}
	var hits []ImportCandidate
	seen := map[[2]string]bool{}
	// Validate each trusted manifest once, not once per inbox child.
	var valid []Entry
	for _, e := range catalog.Entries {
		if e.CheckImport() == nil && storeCheckSegments(e) == nil {
			valid = append(valid, e)
		}
	}
	store := &Store{root: cache}
	probe := func(root *os.Root, dir, name string, size int64) error {
		for _, e := range valid {
			if err := storeCheckContext(ctx); err != nil {
				return err
			}
			key := [2]string{e.ID, e.Version}
			if seen[key] {
				continue
			}
			candidate := ImportCandidate{Entry: e, directory: dir, name: name}
			if name != "" {
				if e.Archive == nil || size <= 0 || size != e.Archive.Size || !catalogValidSHA256(e.Archive.SHA256) {
					continue
				}
				for _, f := range e.Files {
					if f.Size == size && f.SHA256 == e.Archive.SHA256 {
						candidate.primary = f.RelativePath
						break
					}
				}
				candidate.Archive = candidate.primary == ""
				if candidate.Archive && len(e.Archive.Companions) > 0 {
					continue
				}
			}
			if err := candidate.read(ctx, root, ""); err != nil {
				if !info.IsDir() && errors.Is(err, os.ErrPermission) {
					return err
				}
				continue
			}
			candidate.Installed = store.Verify(ctx, e) == nil
			candidate.fingerprint = importFingerprint(e)
			seen[key] = true
			hits = append(hits, candidate)
		}
		return storeCheckContext(ctx)
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return nil, speech.NewError(speech.CodeInvalidArgument, "select a regular file or folder")
		}
		dir := filepath.Dir(source)
		root, err := storeOpenRoot(dir)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		if err := probe(root, dir, filepath.Base(source), info.Size()); err != nil {
			return nil, err
		}
		return hits, nil
	}
	root, err := storeOpenRoot(source)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := probe(root, source, "", 0); err != nil {
		return nil, err
	}
	// A selected folder can itself be a complete unpacked package, or an inbox.
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	const maxChildren = 1024
	children, err := f.ReadDir(maxChildren + 1)
	closeErr := f.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if len(children) > maxChildren {
		return nil, speech.NewError(speech.CodeResourceExhausted, "choose a smaller import folder")
	}
	sort.Slice(children, func(i, j int) bool { return children[i].Name() < children[j].Name() })
	for _, child := range children {
		if err := storeCheckContext(ctx); err != nil {
			return nil, err
		}
		name := child.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		item, err := root.Lstat(name)
		if err != nil {
			continue
		}
		if item.IsDir() {
			sub, err := storeChildDir(root, name)
			if err != nil {
				continue
			}
			probeErr := probe(sub, filepath.Join(source, name), "", 0)
			if err := sub.Close(); err != nil {
				return nil, err
			}
			if probeErr != nil {
				return nil, probeErr
			}
		} else if item.Mode().IsRegular() {
			if err := probe(root, source, name, item.Size()); err != nil {
				return nil, err
			}
		}
	}
	return hits, storeCheckContext(ctx)
}

// read verifies only catalog-listed content. In install mode it also copies
// those exact bytes to a private staging tree. Auxiliary files (including any
// upstream scripts) are never copied from an unpacked folder.
func (c ImportCandidate) read(ctx context.Context, root *os.Root, dest string) error {
	if c.Archive {
		a := c.Entry.Archive
		return importFile(ctx, root, c.name, FileEntry{Size: a.Size, SHA256: a.SHA256, RelativePath: "artifact"}, dest)
	}
	for _, file := range c.Entry.Files {
		name := file.RelativePath
		if name == c.primary {
			name = c.name
		}
		if err := importFile(ctx, root, name, file, dest); err != nil {
			return err
		}
	}
	return nil
}

func importFile(ctx context.Context, root *os.Root, name string, want FileEntry, dest string) error {
	mismatch := speech.NewError(speech.CodeInvalidArgument, "local model content does not match the catalog")
	if want.Size < 0 || want.Size > DefaultMaxDownloadBytes {
		return mismatch
	}
	in, err := storeOpenRegular(root, name)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if info.Size() != want.Size {
		return mismatch
	}
	h := sha256.New()
	var w io.Writer = h
	var out *os.File
	if dest != "" {
		target := filepath.Join(dest, filepath.FromSlash(want.RelativePath))
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		out, err = os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		w = io.MultiWriter(out, h)
	}
	n, err := storeCopyContext(ctx, w, io.LimitReader(in, want.Size+1))
	if out != nil {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		return err
	}
	if n != want.Size || hex.EncodeToString(h.Sum(nil)) != want.SHA256 {
		return mismatch
	}
	return nil
}

// InstallImport rechecks approval against the current catalog and serializes
// with Downloader.install before taking the Store's publication lock. An
// already valid installation never restarts a download or gets replaced.
func (s *Store) InstallImport(ctx context.Context, catalog *Catalog, candidate ImportCandidate, allowLocal bool) error {
	if err := storeCheckContext(ctx); err != nil {
		return err
	}
	if catalog == nil {
		return speech.NewError(speech.CodeInvalidArgument, "missing local import catalog")
	}
	e, ok := catalog.Find(candidate.Entry.ID, candidate.Entry.Version)
	if !ok || candidate.directory == "" || candidate.fingerprint != importFingerprint(e) {
		return speech.NewError(speech.CodeInvalidArgument, "catalog changed; scan again")
	}
	if e.Verification != VerificationVerified && !(allowLocal && e.Verification == VerificationUnverified && strings.TrimSpace(e.Evidence) != "") {
		return speech.NewError(speech.CodeForbidden, "local model is not approved")
	}
	if err := storeCheckSegments(e); err != nil {
		return err
	}
	if err := e.CheckImport(); err != nil {
		return err
	}
	candidate.Entry = e
	if err := storeEnsureIDDir(s.root, e.ID); err != nil {
		return err
	}
	timeout := s.lockTimeout
	if timeout <= 0 {
		timeout = DefaultLockTimeout
	}
	parent := filepath.Join(s.root, e.ID)
	release, err := lockFile(ctx, filepath.Join(parent, e.Version+downloadLockSuffix), timeout)
	if err != nil {
		return err
	}
	defer release()
	return s.importStaged(ctx, e, func(ctx context.Context, staging string) error {
		root, err := storeOpenRoot(candidate.directory)
		if err != nil {
			return err
		}
		defer root.Close()
		if !candidate.Archive {
			return candidate.read(ctx, root, staging)
		}
		// 仅解压经过大小与 SHA-256 校验的私有副本，不直接操作外部可变路径。
		scratch, err := os.MkdirTemp(parent, ".import-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(scratch)
		if err := candidate.read(ctx, root, scratch); err != nil {
			return err
		}
		return ExtractArchive(ctx, filepath.Join(scratch, "artifact"), staging, ArchiveLimits{
			StripPrefix: e.Archive.StripPrefix, ExcludePaths: e.Archive.ExcludePaths,
		}, nil)
	})
}
