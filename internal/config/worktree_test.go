package config_test

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/config"
	_ "github.com/mrmaxsteel/mindspec/internal/workspace"
)

func s135ConfigTree(t *testing.T, equal bool) (string, string) {
	t.Helper()
	root := t.TempDir()
	main := filepath.Join(root, "main")
	tree := filepath.Join(root, "tree")
	gitdir := filepath.Join(main, ".git", "worktrees", "tree")
	for _, dir := range []string{gitdir, filepath.Join(main, ".mindspec"), filepath.Join(tree, ".mindspec")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	local := "worktree_root: local-trees\n"
	primary := "worktree_root: main-trees\n"
	if equal {
		primary = local
	}
	for path, data := range map[string]string{
		filepath.Join(tree, ".git"):                     "gitdir: " + gitdir + "\n",
		filepath.Join(gitdir, "commondir"):              "../..\n",
		filepath.Join(main, ".mindspec", "config.yaml"): primary,
		filepath.Join(tree, ".mindspec", "config.yaml"): local,
	} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tree); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(old); err != nil {
			t.Error(err)
		}
	})
	config.ResetCache()
	t.Cleanup(config.ResetCache)
	return main, tree
}

func TestS135WorktreeConfig(t *testing.T) {
	main, tree := s135ConfigTree(t, true)
	for _, root := range []string{main, tree} {
		cfg, err := config.Load(root)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.WorktreeRoot != "local-trees" {
			t.Fatalf("worktree_root = %s", cfg.WorktreeRoot)
		}
	}
}

func TestS135ConfigDiffWarning(t *testing.T) {
	for _, equal := range []bool{false, true} {
		name := "different"
		if equal {
			name = "equal"
		}
		t.Run(name, func(t *testing.T) {
			main, tree := s135ConfigTree(t, equal)
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			old := os.Stderr
			os.Stderr = w
			defer func() { os.Stderr = old }()
			for i := 0; i < 3; i++ {
				if _, err := config.Load(main); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			out, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			_ = r.Close()
			if equal {
				if len(out) != 0 {
					t.Fatalf("equal configs warned: %s", out)
				}
			} else if strings.Count(string(out), "warning:") != 1 || strings.Count(string(out), "\n") != 1 || !strings.Contains(string(out), filepath.Join(main, ".mindspec", "config.yaml")) || !strings.Contains(string(out), filepath.Join(tree, ".mindspec", "config.yaml")) {
				t.Fatalf("need one warning naming both files: %s", out)
			}
		})
	}
}
