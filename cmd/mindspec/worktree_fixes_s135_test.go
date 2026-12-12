package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/state"
)

func TestS135ConfigShowWorktree(t *testing.T) {
	for _, equal := range []bool{false, true} {
		t.Run(fmt.Sprint(equal), func(t *testing.T) {
			f := newCheckoutFixture(t, ".mindspec-scratch")
			tree := filepath.Join(t.TempDir(), "spec-tree")
			slotTestGit(t, f.root, "worktree", "add", "-b", "spec/999-local", tree)
			local := "worktree_root: local-trees\n"
			slotWrite(t, filepath.Join(tree, ".mindspec", "config.yaml"), local)
			if equal {
				slotWrite(t, filepath.Join(f.root, ".mindspec", "config.yaml"), local)
			}
			withTestChdir(t, tree)
			config.ResetCache()
			resetConfigShowGateFlags(t)
			var out bytes.Buffer
			oldOut := configShowCmd.OutOrStdout()
			configShowCmd.SetOut(&out)
			defer configShowCmd.SetOut(oldOut)
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			old := os.Stderr
			os.Stderr = w
			defer func() { os.Stderr = old }()
			for i := 0; i < 2; i++ {
				if err := configShowCmd.RunE(configShowCmd, nil); err != nil {
					t.Fatal(err)
				}
			}
			_ = w.Close()
			warning, err := io.ReadAll(r)
			_ = r.Close()
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "worktree_root: local-trees") {
				t.Fatalf("wrong config: %s", out.String())
			}
			if equal {
				if len(warning) != 0 {
					t.Fatalf("equal configs warned: %s", warning)
				}
			} else if strings.Count(string(warning), "warning:") != 1 || !strings.Contains(string(warning), filepath.Join(tree, ".mindspec", "config.yaml")) || !strings.Contains(string(warning), filepath.Join(f.root, ".mindspec", "config.yaml")) {
				t.Fatalf("wrong warning: %s", warning)
			}
		})
	}
}

func TestS135IsolationRootCreate(t *testing.T) {
	t.Run("panel checkout", func(t *testing.T) {
		f := newCheckoutFixture(t, ".mindspec-scratch")
		slotWrite(t, filepath.Join(f.root, ".gitignore"), "/.mindspec-scratch/\n")
		if _, err := os.Stat(filepath.Join(f.root, f.isolation)); !os.IsNotExist(err) {
			t.Fatalf("root must start absent: %v", err)
		}
		checkoutOK(t, "--slot", "R1")
		if info, err := os.Stat(f.layout(t, "R1").Tree); err != nil || !info.IsDir() {
			t.Fatalf("checkout missing: %v", err)
		}
	})
	t.Run("spec worktree main isolation", func(t *testing.T) {
		f := newCheckoutFixture(t, ".mindspec-scratch")
		tree := filepath.Join(t.TempDir(), "spec-tree")
		slotTestGit(t, f.root, "worktree", "add", "-b", "spec/999-local", tree)
		slotWrite(t, filepath.Join(tree, ".mindspec", "config.yaml"), "panel: {isolation_root: local-scratch}\n")
		slotWrite(t, filepath.Join(f.root, ".gitignore"), "/local-scratch/\n")
		withTestChdir(t, tree)
		config.ResetCache()
		checkoutOK(t, "--slot", "R1")
		layout, err := panel.NewSlotLayout(f.root, "local-scratch", "adhoc", "p", 1, "R1")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(layout.Tree); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(tree, "local-scratch")); !os.IsNotExist(err) {
			t.Fatalf("isolation root is in spec worktree: %v", err)
		}
	})
	t.Run("panel create", func(t *testing.T) {
		f, gate, head := kernelPanelFixtureIDs(t, false)
		kernelPanelAuthorise(f, gate, head, 1, 2)
		isolation := ".mindspec-scratch"
		if _, err := os.Stat(filepath.Join(f.Root, isolation)); !os.IsNotExist(err) {
			t.Fatalf("root must start absent: %v", err)
		}
		old := newExecutorFn
		newExecutorFn = func(root string) executor.Executor {
			return s135IsolationExecutor{Executor: old(root), t: t, root: f.Root}
		}
		defer func() { newExecutorFn = old }()
		out, err := kernelPanelCreate(t, f, "review", "--bead", f.Items[0])
		if err != nil {
			t.Fatalf("kernel panel create: %s %v", out, err)
		}
		if info, err := os.Stat(filepath.Join(f.Root, isolation)); err != nil || !info.IsDir() {
			t.Fatalf("root missing: %v", err)
		}
	})
	t.Run("document panel create", func(t *testing.T) {
		f := newCheckoutFixture(t, ".mindspec-scratch")
		slotWrite(t, filepath.Join(f.root, ".gitignore"), "/.mindspec-scratch/\n")
		resetPanelCreateFlags(t)
		out, err := runPanelCmd("create", "p", "--gate", "adhoc", "--target", "main", "--round", "2")
		if err != nil {
			t.Fatalf("panel create: %s %v", out, err)
		}
		if info, err := os.Stat(filepath.Join(f.root, f.isolation)); err != nil || !info.IsDir() {
			t.Fatalf("root missing: %v", err)
		}
	})
}

type s135IsolationExecutor struct {
	executor.Executor
	t    *testing.T
	root string
}

func (e s135IsolationExecutor) CheckSlotIgnore(root, path string) error {
	if root != e.root {
		e.t.Fatalf("isolation root moved: %s", root)
	}
	if info, err := os.Stat(filepath.Join(root, path)); err != nil || !info.IsDir() {
		e.t.Fatalf("ignore check ran before mkdir: %v", err)
	}
	return e.Executor.CheckSlotIgnore(root, path)
}

func TestS135IgnoreHint(t *testing.T) {
	f := newCheckoutFixture(t, ".mindspec-scratch")
	slotWrite(t, filepath.Join(f.root, ".gitignore"), "")
	_, err := checkoutRun(t, "--slot", "R1")
	if err == nil {
		t.Fatal("unignored root accepted")
	}
	text := err.Error()
	for _, want := range []string{"recovery:", filepath.Join(f.root, ".gitignore"), "/.mindspec-scratch/"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q: %s", want, text)
		}
	}
	if strings.Contains(text, "mindspec init") {
		t.Fatalf("wrong hint: %s", text)
	}
}

func TestS135PruneKeepsVerdicts(t *testing.T) {
	f := newCheckoutFixture(t, ".mindspec-scratch")
	checkoutOK(t, "--all")
	var paths []string
	for _, slot := range []string{"R1", "R2", "R3", "R4"} {
		layout := f.layout(t, slot)
		for _, rel := range []string{"verdict.json", "attempt-1/verdict.json", "attempt-2/verdict.json", "attempt-2/log.txt"} {
			path := filepath.Join(layout.Dir, rel)
			slotWrite(t, path, "keep "+slot+" "+rel)
			paths = append(paths, path)
		}
	}
	ledger := slotRead(t, filepath.Join(f.dir, "dispositions.jsonl"))
	registration := slotRead(t, filepath.Join(f.dir, "panel.json"))
	before := map[string]string{}
	for _, path := range paths {
		before[path] = string(slotRead(t, path))
	}
	checkoutOK(t, "--prune")
	for _, path := range paths {
		if string(slotRead(t, path)) != before[path] {
			t.Fatalf("prune changed %s", path)
		}
	}
	for _, slot := range []string{"R1", "R2", "R3", "R4"} {
		if _, err := os.Stat(f.layout(t, slot).Tree); !os.IsNotExist(err) {
			t.Fatalf("tree remains: %v", err)
		}
	}
	if !bytes.Equal(ledger, slotRead(t, filepath.Join(f.dir, "dispositions.jsonl"))) || !bytes.Equal(registration, slotRead(t, filepath.Join(f.dir, "panel.json"))) {
		t.Fatal("panel records changed")
	}
	checkoutOK(t, "--slot", "R1")
	for _, path := range paths {
		if string(slotRead(t, path)) != before[path] {
			t.Fatalf("re-checkout changed %s", path)
		}
	}
}

func TestS135SpecCreateRedirect(t *testing.T) {
	f := newCheckoutFixture(t, ".mindspec-scratch")
	oldPath := filepath.Join(f.root, ".worktrees", "worktree-spec-998-old")
	newPath := filepath.Join(f.root, ".worktrees", "worktree-spec-999-new")
	slotWrite(t, filepath.Join(newPath, ".mindspec", "keep"), "")
	stubRedirectSeams(t, oldPath, true)
	old := resolveContextFn
	resolveContextFn = func(string) (*phase.Context, error) {
		return &phase.Context{Phase: state.ModeSpec, SpecID: "998-old", WorktreePath: oldPath}, nil
	}
	defer func() { resolveContextFn = old }()
	withMockNewExecutor(t, &executor.MockExecutor{InitSpecWorkspaceResult: executor.WorkspaceInfo{Path: newPath, Branch: "spec/999-new"}})
	out, err := captureStdout(t, func() error { return specCreateCmd.RunE(specCreateCmd, []string{"999-new"}) })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, oldPath) || strings.Contains(out, "998-old") {
		t.Fatalf("old spec in output: %s", out)
	}
	if !strings.Contains(out, newPath) || !strings.Contains(out, "999-new") {
		t.Fatalf("new spec absent: %s", out)
	}
}
