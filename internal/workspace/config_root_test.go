package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestS135WorktreeConfig(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(root, "main")
	tree := filepath.Join(root, "spec-tree")
	gitdir := filepath.Join(main, ".git", "worktrees", "spec-tree")
	for _, dir := range []string{filepath.Join(main, ".git", "objects"), filepath.Join(main, ".git", "refs"), gitdir, filepath.Join(main, ".mindspec"), filepath.Join(tree, ".mindspec"), filepath.Join(tree, "nested")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string]string{
		filepath.Join(tree, ".git"):                     "gitdir: " + gitdir + "\n",
		filepath.Join(gitdir, "commondir"):              "../..\n",
		filepath.Join(gitdir, "HEAD"):                   "ref: refs/heads/spec/local\n",
		filepath.Join(tree, ".mindspec", "config.yaml"): "worktree_root: trees\n",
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
