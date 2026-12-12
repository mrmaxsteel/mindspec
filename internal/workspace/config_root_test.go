package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestS135WorktreeConfig(t *testing.T) {
	root := t.TempDir()
	main := filepath.Join(root, "main")
	tree := filepath.Join(root, "spec-tree")
	gitdir := filepath.Join(main, ".git", "worktrees", "spec-tree")
	for _, dir := range []string{gitdir, filepath.Join(main, ".mindspec"), filepath.Join(tree, ".mindspec"), filepath.Join(tree, "nested")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string]string{
		filepath.Join(tree, ".git"):        "gitdir: " + gitdir + "\n",
		filepath.Join(gitdir, "commondir"): "../..\n",
	} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := ConfigRoot(main, filepath.Join(tree, "nested")); got != tree {
		t.Fatalf("config root = %s, want %s", got, tree)
	}
	if got := ConfigRoot(main, main); got != main {
		t.Fatalf("main config root = %s", got)
	}
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, ".mindspec"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := ConfigRoot(other, tree); got != other {
		t.Fatalf("unrelated root = %s", got)
	}
}
