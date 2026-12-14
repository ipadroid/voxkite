package llm

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// tempDirPrefix names the temporary directories of the live benchmark.
	tempDirPrefix = "voxkite-llm-bench-"

	// BenchOptInEnv enables the live benchmark when it holds "1".
	//
	// The benchmark starts a llama.cpp server, loads gigabytes of weights and
	// writes raw measurements. It never runs by accident.
	BenchOptInEnv = "VOXKITE_LLM_BENCH"

	// ResultsDirEnv points the live benchmark at an explicit output directory.
	//
	// Without it the benchmark writes into a fresh temporary directory outside
	// the repository, so that a test run can never overwrite the committed
	// baseline of experiments/llm/results.
	ResultsDirEnv = "VOXKITE_LLM_RESULTS_DIR"
)

// benchEnabled reports whether the live benchmark was explicitly enabled.
//
// The benchmark runs only when BenchOptInEnv holds exactly "1". Every other
// value, including an unset variable, keeps the benchmark switched off.
func benchEnabled(getenv func(string) string) bool {
	return strings.TrimSpace(getenv(BenchOptInEnv)) == "1"
}

// resolveResultsDir returns the directory where the live benchmark writes.
//
// The directory comes from ResultsDirEnv when the operator set it, and the
// value is used as it is. Otherwise the benchmark gets a fresh temporary
// directory outside of the repository. The second result tells whether that
// directory is temporary and therefore owned by the caller.
//
// The temporary directory is refused when it would land inside the
// repository: the committed results must never be overwritten by a run.
func resolveResultsDir(getenv func(string) string, tempRoot string) (dir string, temporary bool, err error) {
	if explicit := strings.TrimSpace(getenv(ResultsDirEnv)); explicit != "" {
		return explicit, false, nil
	}
	if tempRoot == "" {
		tempRoot = os.TempDir()
	}
	created, err := os.MkdirTemp(tempRoot, tempDirPrefix)
	if err != nil {
		return "", false, fmt.Errorf("create the temporary results directory below %q: %w", tempRoot, err)
	}
	inside, err := repositoryContains(created)
	if err != nil {
		removeTempResultsDir(created)
		return "", false, err
	}
	if inside {
		removeTempResultsDir(created)
		return "", false, fmt.Errorf("the temporary results directory %q lies inside the repository", created)
	}
	return created, true, nil
}

// removeTempResultsDir deletes a temporary results directory.
//
// Only a directory that carries the temporary prefix is removed, so that a
// mistake never deletes a directory that holds committed data.
func removeTempResultsDir(dir string) {
	if !strings.HasPrefix(filepath.Base(dir), tempDirPrefix) {
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintf(os.Stderr, "remove the temporary results directory %q: %v\n", dir, err)
	}
}

// repositoryContains reports whether the path lies inside the repository that
// holds this package, or inside the package directory itself.
func repositoryContains(path string) (bool, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false, fmt.Errorf("abs %q: %w", path, err)
	}
	roots := []string{}
	pkgDir, err := packageDir()
	if err != nil {
		return false, err
	}
	roots = append(roots, pkgDir)
	root, err := repoRoot()
	if err != nil {
		return false, err
	}
	roots = append(roots, root)
	for _, dir := range roots {
		absDir, err := filepath.Abs(dir)
		if err != nil {
			return false, fmt.Errorf("abs %q: %w", dir, err)
		}
		if abs == absDir || strings.HasPrefix(abs, absDir+string(os.PathSeparator)) {
			return true, nil
		}
	}
	return false, nil
}

// packageDir returns the directory that holds the sources of this package.
func packageDir() (string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("locate the source file of the package")
	}
	return filepath.Dir(file), nil
}

// repoRoot returns the root of the repository that holds this package.
//
// The root is the closest ancestor directory that carries a .git entry. The
// entry is a directory in a normal clone and a file in a worktree, so the
// check accepts both.
func repoRoot() (string, error) {
	dir, err := packageDir()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no repository root above %q", dir)
		}
		dir = parent
	}
}
