package kerneltest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTemplateCopiesKeepFilesAndRecordsPrivate(t *testing.T) {
	seed := Enrolled(t, WithFake(false))
	image := Capture(seed)
	a, b := image.New(t), image.New(t)
	if Snapshot(t, seed) != Snapshot(t, a) || Snapshot(t, seed) != Snapshot(t, b) {
		t.Fatal("template changed tracker rows, dependencies, refs or repository status")
	}
	if a.Root == b.Root || a.State().Epic != seed.Epic || b.State().Epic != seed.Epic {
		t.Fatal("template copies did not get independent enrolled repositories")
	}
	a.Must(a.Store.WriteMetadata(a.Epic, map[string]any{"changed": true}))
	if b.Record(b.Epic).Metadata["changed"] != nil {
		t.Fatal("tracker change leaked between copies")
	}
	a.Must(os.WriteFile(filepath.Join(a.Root, "private.txt"), []byte("private"), 0600))
	if _, err := os.Stat(filepath.Join(b.Root, "private.txt")); !os.IsNotExist(err) {
		t.Fatal("file change leaked between copies")
	}
	a.Create(a.Items[0]+".impl.a1", a.Items[0])
	b.Create(b.Items[0]+".impl.a1", b.Items[0])
	if a.ID(a.Items[0]+".impl.a1") != b.ID(b.Items[0]+".impl.a1") {
		t.Fatal("template lost the tracker identity counter")
	}
}
