// Package testroot locates the package under test and the repository root
// without runtime.Caller, whose file paths are module-relative under
// -trimpath. go test runs each test binary in its package directory, so
// os.Getwd is stable in both modes.
package testroot

import (
	"os"
	"path/filepath"
	"testing"
)

// Dir returns the directory of the package under test.
func Dir(t testing.TB) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("cannot determine package directory: %v", err)
	}
	return wd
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
			t.Fatalf("no go.mod above %s", Dir(t))
		}
		dir = parent
	}
}
