package model

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// storeOpenRoot refuses a link as the root itself. Callers own the handle.
func storeOpenRoot(name string) (*os.Root, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("model root is not a directory")
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, errors.New("model root changed while opening")
	}
	return root, nil
}

// storeChildDir opens one directory without accepting links, including a swap
// to a different in-root directory between Lstat and OpenRoot.
func storeChildDir(root *os.Root, name string) (*os.Root, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, errors.New("model path is not a directory")
	}
	child, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	after, err := child.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		child.Close()
		return nil, errors.New("model directory changed while opening")
	}
	return child, nil
}

// storeOpenRegular opens every parent independently, rejecting all links.
func storeOpenRegular(root *os.Root, relative string) (*os.File, error) {
	parts := strings.Split(filepath.ToSlash(relative), "/")
	current := root
	for _, part := range parts[:len(parts)-1] {
		child, err := storeChildDir(current, part)
		if current != root {
			current.Close()
		}
		if err != nil {
			return nil, err
		}
		current = child
	}
	if current != root {
		defer current.Close()
	}
	name := parts[len(parts)-1]
	before, err := current.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New("model path is not a regular file")
	}
	f, err := storeOpenFileNoFollow(current, name)
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		f.Close()
		return nil, errors.New("model file changed while opening")
	}
	return f, nil
}

// storeEnsureIDDir creates and checks the model directory under the private root.
func storeEnsureIDDir(rootPath, id string) error {
	root, err := storeOpenRoot(rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Mkdir(id, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	child, err := storeChildDir(root, id)
	if err != nil {
		return err
	}
	return child.Close()
}

func storeOpenVersion(rootPath string, entry Entry) (*os.Root, error) {
	root, err := storeOpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	id, err := storeChildDir(root, entry.ID)
	if err != nil {
		return nil, err
	}
	defer id.Close()
	return storeChildDir(id, entry.Version)
}

func storeCheckContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return storeContextError(err)
	}
	return nil
}

// storeCopyContext forces chunked reads, including a final cancellation check.
func storeCopyContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	n, err := io.CopyBuffer(dst, storeContextReader(ctx, src), make([]byte, 64<<10))
	if ctxErr := storeCheckContext(ctx); ctxErr != nil {
		return n, ctxErr
	}
	return n, err
}

// storeScanTree walks only checked directory handles and never opens special files.
func storeScanTree(ctx context.Context, root *os.Root, prefix string, visit func(string, *os.Root, string, fs.FileInfo) error) error {
	if err := storeCheckContext(ctx); err != nil {
		return err
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	entries, err := dir.ReadDir(-1)
	closeErr := dir.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		if err := storeCheckContext(ctx); err != nil {
			return err
		}
		name := entry.Name()
		rel := name
		if prefix != "" {
			rel = prefix + "/" + name
		}
		info, err := root.Lstat(name)
		if err != nil {
			return err
		}
		if info.IsDir() {
			child, err := storeChildDir(root, name)
			if err != nil {
				return err
			}
			err = storeScanTree(ctx, child, rel, visit)
			closeErr := child.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
		} else if err := visit(rel, root, name, info); err != nil {
			return err
		}
	}
	return storeCheckContext(ctx)
}
