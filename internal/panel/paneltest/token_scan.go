package paneltest

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func tokenFiles(token string, roots ...string) (hits []string, scanned int, err error) {
	for _, root := range roots {
		err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			raw, readErr := os.ReadFile(path) // #nosec G122 -- This test scan reads same-user fixtures, not an access boundary.
			if readErr != nil {
				return readErr
			}
			scanned++
			if bytes.Contains(raw, []byte(token)) {
				hits = append(hits, path)
			}
			return nil
		})
		if err != nil {
			return hits, scanned, err
		}
	}
	return hits, scanned, nil
}

// AssertTokenAbsent proves its file detector on a harmless marker first. It
// never writes the submission credential, including in the control fixture.
func AssertTokenAbsent(t testing.TB, token string, roots ...string) {
	t.Helper()
	if token == "" {
		t.Fatal("token scan requires a credential")
	}
	control := t.TempDir()
	const marker = "token-file-detector-positive-control"
	if err := os.WriteFile(filepath.Join(control, "marker"), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	hits, count, err := tokenFiles(marker, control)
	if err != nil || len(hits) != 1 || count != 1 {
		t.Fatalf("token file detector failed its control: %v", err)
	}
	hits, count, err = tokenFiles(token, roots...)
	if err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Fatal("token scan read no files")
	}
	for _, path := range hits {
		t.Errorf("credential found in %s", path)
	}
}
