package config_test

import (
	"io"
	"os"
	"os/exec"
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
	for _, dir := range []string{filepath.Join(main, ".git", "objects"), filepath.Join(main, ".git", "refs"), gitdir, filepath.Join(main, ".mindspec"), filepath.Join(tree, ".mindspec")} {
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
		filepath.Join(gitdir, "HEAD"):                   "ref: refs/heads/spec/local\n",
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

func s135Git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/usr/bin/false", "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.test", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.test")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func s135WriteConfig(t *testing.T, root, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, ".mindspec", "config.yaml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestS135WorktreeConfigScope(t *testing.T) {
	main := t.TempDir()
	spec := filepath.Join(main, "spec")
	if err := os.MkdirAll(filepath.Join(main, ".mindspec"), 0o700); err != nil {
		t.Fatal(err)
	}
	s135WriteConfig(t, main, "worktree_root: main-trees\n")
	s135Git(t, main, "init", "-q", "-b", "main")
	s135Git(t, main, "add", ".mindspec/config.yaml")
	s135Git(t, main, "commit", "-qm", "fixture")
	s135Git(t, main, "worktree", "add", "-qb", "spec/local", spec)
	s135WriteConfig(t, spec, "worktree_root: local-trees\n")
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old); config.ResetCache() })
	nested, loose, slot := filepath.Join(spec, "bead"), filepath.Join(t.TempDir(), "bead"), filepath.Join(t.TempDir(), "worktree-spec-panel")
	for i, tree := range []string{nested, loose, slot} {
		args := []string{"worktree", "add", "--detach", tree}
		if i < 2 {
			args = []string{"worktree", "add", "-b", "bead/" + filepath.Base(filepath.Dir(tree)), tree}
		}
		s135Git(t, main, args...)
		s135WriteConfig(t, tree, "worktree_root: bead-trees\n")
	}
	for _, tc := range []struct{ name, cwd, root, want string }{
		{"nested main", nested, main, "local-trees"},
		{"nested explicit spec", nested, spec, "local-trees"},
		{"loose bead", loose, main, "main-trees"},
		{"explicit bead", spec, nested, "bead-trees"},
		{"detached panel", slot, main, "main-trees"},
		{"missing config", spec, main, "main-trees"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "missing config" {
				file := filepath.Join(spec, ".mindspec", "config.yaml")
				if err := os.Rename(file, file+".quarantine"); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Chdir(tc.cwd); err != nil {
				t.Fatal(err)
			}
			config.ResetCache()
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			old := os.Stderr
			os.Stderr = w
			defer func() { os.Stderr = old; _ = r.Close(); _ = w.Close() }()
			cfg, err := config.Load(tc.root)
			_ = w.Close()
			out, readErr := io.ReadAll(r)
			if err != nil || readErr != nil {
				t.Fatalf("load: %v; warning: %v", err, readErr)
			}
			if cfg.WorktreeRoot != tc.want {
				t.Fatalf("worktree_root = %q, want %q", cfg.WorktreeRoot, tc.want)
			}
			if tc.want == "main-trees" && len(out) != 0 {
				t.Fatalf("unexpected warning: %s", out)
			}
		})
	}
}

func TestS135WorktreeConfigLocalOverride(t *testing.T) {
	main := t.TempDir()
	tree := filepath.Join(main, "spec-tree")
	if err := os.MkdirAll(filepath.Join(main, ".mindspec"), 0o700); err != nil {
		t.Fatal(err)
	}
	s135WriteConfig(t, main, "models: {authoring: tracked-model}\n")
	if err := os.WriteFile(filepath.Join(main, ".gitignore"), []byte(".mindspec/config.local.yaml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s135Git(t, main, "init", "-q", "-b", "main")
	s135Git(t, main, "add", ".mindspec/config.yaml", ".gitignore")
	s135Git(t, main, "commit", "-qm", "fixture")
	s135Git(t, main, "worktree", "add", "-qb", "spec/001-x", tree)
	if err := os.WriteFile(filepath.Join(main, ".mindspec", "config.local.yaml"), []byte("models: {authoring: local-model}\npanel: {runners: [{family: local, kind: harness}]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tree); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
	config.ResetCache()
	t.Cleanup(config.ResetCache)
	config.SetIsolationTrackedChecker(func(root, path string) (bool, error) {
		want, err := filepath.EvalSymlinks(main)
		got, rootErr := filepath.EvalSymlinks(root)
		if err != nil || rootErr != nil || got != want {
			t.Errorf("isolation check root = %q, want main %q: %v", root, want, err)
		}
		return false, nil
	})
	t.Cleanup(func() { config.SetIsolationTrackedChecker(nil) })
	cfg, err := config.Load(main)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Models["authoring"] != "local-model" {
		t.Errorf("local model lost: %v", cfg.Models)
	}
	if _, ok := cfg.RunnerFor("local"); !ok {
		t.Error("local runner lost")
	}
}
