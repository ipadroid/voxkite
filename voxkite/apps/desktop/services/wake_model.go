package services

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/ipadroid/voxkite/internal/wake"
)

const wakeURL = "https://github.com/k2-fsa/sherpa-onnx/releases/download/kws-models/" + wake.Model + ".tar.bz2"

func downloadWakeModelWithProgress(ctx context.Context, dir string, onProgress func(done, total int64)) error {
	if err := checkWakeInstallDirSafe(dir); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, wakeURL, nil)
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || len(via) > 5 {
			return errors.New("invalid wake model redirect")
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("wake model HTTP %d", resp.StatusCode)
	}
	return installWakeArchiveWithProgress(ctx, resp.Body, dir, onProgress)
}

type wakeArchiveReader struct {
	ctx        context.Context
	r          io.Reader
	done       int64
	total      int64
	onProgress func(done, total int64)
}

func (r *wakeArchiveReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(p)
	if n > 0 {
		r.done += int64(n)
		if r.onProgress != nil {
			r.onProgress(r.done, r.total)
		}
	}
	return n, err
}

// ensureWakeRealDirOrAbsent 拒绝任何符号链接或非目录路径，避免下载、修复或删除时逃逸目录。
func ensureWakeRealDirOrAbsent(path string) error {
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return errors.New("invalid wake directory")
	}
	return nil
}

// checkWakeInstallDirSafe 校验模型缓存根目录叶子、模型父目录及版本目录均非符号链接。
func checkWakeInstallDirSafe(dir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("no model store")
	}
	parent := filepath.Dir(dir)
	root := filepath.Dir(parent)
	if root != parent {
		if err := ensureWakeRealDirOrAbsent(root); err != nil {
			return err
		}
	}
	if parent != dir {
		if err := ensureWakeRealDirOrAbsent(parent); err != nil {
			return err
		}
	}
	return ensureWakeRealDirOrAbsent(dir)
}

// Check the pinned release before decompressing and only install five known
// regular files. The archive, samples and unused weights never enter the library.
func installWakeArchive(ctx context.Context, src io.Reader, dir string) error {
	return installWakeArchiveWithProgress(ctx, src, dir, nil)
}

func installWakeArchiveWithProgress(ctx context.Context, src io.Reader, dir string, onProgress func(done, total int64)) error {
	if err := checkWakeInstallDirSafe(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	// 创建后再次核对父级目录，防止并发替换为符号链接。
	if err := checkWakeInstallDirSafe(dir); err != nil {
		return err
	}
	work, err := os.MkdirTemp(filepath.Dir(dir), ".wake-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	f, err := os.CreateTemp(work, "archive-")
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	reader := &wakeArchiveReader{ctx: ctx, r: src, total: wake.ArchiveSize, onProgress: onProgress}
	size, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(reader, wake.ArchiveSize+1))
	if err != nil {
		return err
	}
	if size != wake.ArchiveSize || hex.EncodeToString(h.Sum(nil)) != wake.ArchiveSHA256 {
		return errors.New("wake archive checksum mismatch")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	stage := filepath.Join(work, "assets")
	if err := os.Mkdir(stage, 0700); err != nil {
		return err
	}
	tr := tar.NewReader(bzip2.NewReader(&wakeArchiveReader{ctx: ctx, r: f}))
	pending := wake.Sizes()
	for len(pending) > 0 {
		hdr, err := tr.Next()
		if err != nil {
			return err
		}
		name := filepath.Base(hdr.Name)
		n, ok := pending[name]
		if !ok || hdr.Name != wake.Model+"/"+name {
			continue
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Size != n {
			return errors.New("invalid wake model file")
		}
		dst, err := os.OpenFile(filepath.Join(stage, name), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = io.CopyN(dst, tr, n)
		closeErr := dst.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		delete(pending, name)
	}
	if !wake.Valid(stage) {
		return errors.New("wake model verification failed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkWakeInstallDirSafe(dir); err != nil {
		return err
	}
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return os.Rename(stage, dir)
	} else if err != nil {
		return err
	}
	// Repair a partial install without deleting unrelated files or following a directory symlink.
	st, err := os.Lstat(dir)
	if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return errors.New("invalid wake directory")
	}
	for name := range wake.Sizes() {
		if err := os.Rename(filepath.Join(stage, name), filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}
