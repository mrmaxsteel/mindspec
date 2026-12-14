package kernel

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/panel"
)

func TestS135RoundReadSetSymlinkPaths(t *testing.T) {
	t.Parallel()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	spec := filepath.Join(".mindspec", "specs", "001-x")
	dir := filepath.Join(root, spec, "reviews", "review")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	name := "R1-round-1.json"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{filepath.ToSlash(filepath.Join(spec, "reviews", "review", name)): recordDigest([]byte("{}"))}
	for _, paths := range [][2]string{{root, root}, {alias, root}, {root, alias}, {alias, alias}} {
		t.Run(paths[0]+"/"+paths[1], func(t *testing.T) {
			s := State{Root: paths[0], SpecDir: filepath.Join(paths[0], spec)}
			res := &panel.Result{Dir: filepath.Join(paths[1], spec, "reviews", "review"), LatestRound: 1}
			_, read, err := roundFindings(s, res)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(read, want) {
				t.Fatalf("frozen read set differs across repository aliases: got %v, want %v", read, want)
			}
		})
	}
}
