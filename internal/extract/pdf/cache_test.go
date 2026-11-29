//go:build !nopdf

package pdf

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestMain keeps the compiled module out of the real user cache folder while the tests run.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "pdf-test-cache")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	userCacheDir = func() (string, error) { return dir, nil }

	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func TestTheCompiledModuleIsKeptInTheUserCacheFolder(t *testing.T) {
	base := t.TempDir()
	t.Cleanup(swapUserCacheDir(func() (string, error) { return base, nil }))

	if cache := openCompilationCache(); cache == nil {
		t.Fatal("no cache")
	}

	dir := filepath.Join(base, "confluence2md-indexer", "wasm")
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("stat %s: %v, want the cache folder created", dir, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("mode = %v, the folder holds machine code and must be private to the user", info.Mode().Perm())
	}
}

func TestTheCacheFallsBackToMemoryWhenTheFolderIsUnusable(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	for name, dir := range map[string]func() (string, error){
		"no folder is defined": func() (string, error) { return "", errors.New("no home") },
		"the folder is a file": func() (string, error) { return file, nil },
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(swapUserCacheDir(dir))

			if cache := openCompilationCache(); cache == nil {
				t.Fatal("a missing cache folder must leave an in-memory cache, not nothing")
			}
		})
	}
}

func swapUserCacheDir(replacement func() (string, error)) func() {
	previous := userCacheDir
	userCacheDir = replacement

	return func() { userCacheDir = previous }
}
