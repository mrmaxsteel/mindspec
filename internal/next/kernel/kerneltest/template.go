package kerneltest

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
)

type templateFile struct {
	name string
	mode fs.FileMode
	data []byte
}

// Template holds an immutable copy of a fake fixture with no linked worktrees.
// Each New call gets private files, tracker rows and store caches.
type Template struct {
	spec, epic string
	items      []string
	files      []templateFile
	records    []byte
	next       int
	native     bool
	realShapes bool
}

func Capture(f *Fixture) *Template {
	f.t.Helper()
	if f.Fake == nil || f.Store.CompletionChecker != nil {
		f.t.Fatal("fixture template needs a fake tracker and no checker closure")
	}
	image := &Template{spec: f.SpecID, epic: f.Epic, items: append([]string(nil), f.Items...),
		next: f.Fake.next, native: f.Store.NativeIDs, realShapes: f.Fake.RealShapes}
	var err error
	image.records, err = json.Marshal(f.Fake.Records)
	f.Must(err)
	if bytes.Contains(image.records, []byte(f.Root)) {
		f.t.Fatal("fixture template records contain an absolute fixture path")
	}
	f.Must(filepath.WalkDir(f.Root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(f.Root, path)
		if err != nil || name == "." {
			return err
		}
		if name == filepath.Join(".git", "worktrees") || entry.Type()&os.ModeSymlink != 0 {
			f.t.Fatal("fixture template cannot contain linked worktrees or symlinks")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		file := templateFile{name: name, mode: info.Mode()}
		if !entry.IsDir() {
			file.data, err = os.ReadFile(path)
			if err != nil {
				return err
			}
			if bytes.Contains(file.data, []byte(f.Root)) {
				f.t.Fatal("fixture template file contains an absolute fixture path: ", name)
			}
		}
		image.files = append(image.files, file)
		return nil
	}))
	return image
}

func (image *Template) New(t testing.TB) *Fixture {
	t.Helper()
	root := filepath.Join(t.TempDir(), "kernel")
	f := &Fixture{Root: root, SpecID: image.spec, Epic: image.epic,
		Items: append([]string(nil), image.items...), Fake: NewFakeBD(), t: t}
	f.Must(os.Mkdir(root, 0755))
	for _, file := range image.files {
		path := filepath.Join(root, file.name)
		if file.mode.IsDir() {
			f.Must(os.MkdirAll(path, file.mode.Perm()))
		} else {
			f.Must(os.WriteFile(path, file.data, file.mode.Perm()))
		}
	}
	var err error
	f.Root, err = filepath.EvalSymlinks(root)
	f.Must(err)
	f.SpecDir = filepath.Join(f.Root, ".mindspec", "specs", f.SpecID)
	f.Must(json.Unmarshal(image.records, &f.Fake.Records))
	f.Fake.next, f.Fake.RealShapes = image.next, image.realShapes
	f.Store = kernel.NewStore(f.Root, f.Epic, f.Fake.Run)
	f.Store.Spec, f.Store.NativeIDs = f.SpecID, image.native
	CleanupTemp(t, f.Root)
	return f
}
