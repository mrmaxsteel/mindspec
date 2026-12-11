// Package testroot locates the package under test and the repository root
// without runtime.Caller, whose file paths are module-relative under
// -trimpath. go test starts each test binary in its package directory; the
// directory is recorded at package init, before any test can change it.
package testroot

import (
	"os"
	"path/filepath"
	"testing"
)

var startDir, startErr = os.Getwd()

// Dir returns the directory of the package under test.
func Dir(t testing.TB) string {
	t.Helper()
	if startErr != nil {
		t.Fatalf("cannot determine package directory: %v", startErr)
	}
	return startDir
}

// Root returns the nearest ancestor of the package directory that holds go.mod.
func Root(t testing.TB) string {
	t.Helper()
	dir := Dir(t)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no go.mod above %s", startDir)
		}
		dir = parent
	}
}
