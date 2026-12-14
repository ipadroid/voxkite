package llm

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// getenvFunc builds a lookup function over a fixed environment.
func getenvFunc(env map[string]string) func(string) string {
	return func(key string) string { return env[key] }
}

// testPackageDir returns the directory of the package under test.
func testPackageDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Dir(file)
}

// testRepoRoot returns the root of the repository that holds the package.
func testRepoRoot(t *testing.T) string {
	t.Helper()
	dir := testPackageDir(t)
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no repository root above %q", dir)
		}
		dir = parent
	}
}

// testInsideDir reports whether path is the directory dir or lies below it.
func testInsideDir(t *testing.T, path string, dir string) bool {
	t.Helper()
	absPath, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("abs %q: %v", path, err)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		t.Fatalf("abs %q: %v", dir, err)
	}
	if absPath == absDir {
		return true
	}
	return strings.HasPrefix(absPath, absDir+string(os.PathSeparator))
}

func TestBenchEnabled(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"unset", map[string]string{}, false},
		{"empty", map[string]string{BenchOptInEnv: ""}, false},
		{"zero", map[string]string{BenchOptInEnv: "0"}, false},
		{"true word", map[string]string{BenchOptInEnv: "true"}, false},
		{"other number", map[string]string{BenchOptInEnv: "2"}, false},
		{"padded one", map[string]string{BenchOptInEnv: " 1 "}, true},
		{"one", map[string]string{BenchOptInEnv: "1"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := benchEnabled(getenvFunc(tc.env)); got != tc.want {
				t.Fatalf("benchEnabled(%v) = %v, want %v", tc.env, got, tc.want)
			}
		})
	}
}

func TestResolveResultsDirUsesExplicitDirectory(t *testing.T) {
	want := filepath.Join(t.TempDir(), "explicit-results")
	dir, temporary, err := resolveResultsDir(
		getenvFunc(map[string]string{ResultsDirEnv: want}), t.TempDir())
	if err != nil {
		t.Fatalf("resolveResultsDir: %v", err)
	}
	if dir != want {
		t.Fatalf("dir = %q, want %q", dir, want)
	}
	if temporary {
		t.Fatal("an explicit results directory must not be reported as temporary")
	}
}

func TestResolveResultsDirDefaultStaysOutsideTheRepository(t *testing.T) {
	tempRoot := t.TempDir()
	dir, temporary, err := resolveResultsDir(getenvFunc(map[string]string{}), tempRoot)
	if err != nil {
		t.Fatalf("resolveResultsDir: %v", err)
	}
	if dir == "" {
		t.Fatal("the default results directory is empty")
	}
	if !temporary {
		t.Fatal("the default results directory must be reported as temporary")
	}
	if !testInsideDir(t, dir, tempRoot) {
		t.Fatalf("the default results directory %q is not below %q", dir, tempRoot)
	}
	if testInsideDir(t, dir, testPackageDir(t)) {
		t.Fatalf("the default results directory %q is inside the package directory", dir)
	}
	if testInsideDir(t, dir, testRepoRoot(t)) {
		t.Fatalf("the default results directory %q is inside the repository", dir)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat %q: %v", dir, err)
	}
	if !info.IsDir() {
		t.Fatalf("%q is not a directory", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %q: %v", dir, err)
	}
	if len(entries) != 0 {
		t.Fatalf("the default results directory %q is not empty", dir)
	}
}

func TestRepositoryContains(t *testing.T) {
	cases := []struct {
		name string
		path string
		want bool
	}{
		{"package directory", testPackageDir(t), true},
		{"results of the package", filepath.Join(testPackageDir(t), "results"), true},
		{"repository root", testRepoRoot(t), true},
		{"temporary directory", t.TempDir(), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := repositoryContains(tc.path)
			if err != nil {
				t.Fatalf("repositoryContains(%q): %v", tc.path, err)
			}
			if got != tc.want {
				t.Fatalf("repositoryContains(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}
