//go:build !windows

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/panel"
)

func TestS135PanelGuardSnapshotRead(t *testing.T) {
	for _, verb := range []string{"refute", "abandon"} {
		t.Run(verb, func(t *testing.T) {
			_, dir := setupDischarge(t)
			before := slotRead(t, filepath.Join(dir, "dispositions.jsonl"))
			old := panelKernelStateFn
			t.Cleanup(func() { panelKernelStateFn = old })
			fired := false
			panelKernelStateFn = func(_, _ string) (*kernel.State, error) {
				held, err := panel.ProbeSlotLock(filepath.Join(dir, "dispositions.lock"))
				if err != nil {
					t.Fatal(err)
				}
				if held && !fired {
					fired = true
					// The pre-lock read worked. The locked read now loses its snapshot.
					path := filepath.Join(dir, panel.FileName)
					if err := os.Rename(path, path+".saved"); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() {
						if err := os.Rename(path+".saved", path); err != nil {
							t.Error(err)
						}
					})
				}
				return nil, nil
			}
			args := refuteArgs()
			if verb == "abandon" {
				args = []string{"abandon", "p", "--reason", "repeat review", "--by", "operator"}
			}
			_, err := runPanelVerbCmd(args...)
			if !fired || err == nil || !strings.Contains(err.Error(), "registration") {
				t.Errorf("locked snapshot read must refuse: fired=%v err=%v", fired, err)
			}
			if !bytes.Equal(before, slotRead(t, filepath.Join(dir, "dispositions.jsonl"))) {
				t.Error("failed snapshot read wrote ledger records")
			}
		})
	}
}

func TestS135PanelGuardPlanGate(t *testing.T) {
	root, dir := setupPlanDeferral(t, "enforce", "bead")
	before := slotRead(t, filepath.Join(dir, "dispositions.jsonl"))
	reg := panel.ReadRegistration(dir)
	if reg.Err != nil {
		t.Fatal(reg.Err)
	}
	err := runPanelDeferToPlan(panelDeferCmd, root, reg, "R1", 1, "", "operator")
	if err == nil || !strings.Contains(err.Error(), "finding changed") {
		t.Errorf("locked gate check must refuse: %v", err)
	}
	if !bytes.Equal(before, slotRead(t, filepath.Join(dir, "dispositions.jsonl"))) {
		t.Error("wrong gate wrote plan deferrals")
	}
}

type guardRebindExecutor struct {
	executor.Executor
	beforeTree func()
}

func (e guardRebindExecutor) LsTree(root, ref string) (string, error) {
	e.beforeTree()
	return e.Executor.LsTree(root, ref)
}

func TestS135PanelGuardRebindSnapshot(t *testing.T) {
	root, dir, _ := setupRebind(t)
	rebindWrite(t, root, "source.go", "package changed\n")
	rebindGit(t, root, "add", "source.go")
	rebindGit(t, root, "commit", "-qm", "change source")
	before := slotRead(t, filepath.Join(dir, "dispositions.jsonl"))
	old := newExecutorFn
	t.Cleanup(func() { newExecutorFn = old })
	fired := false
	newExecutorFn = func(root string) executor.Executor {
		return guardRebindExecutor{old(root), func() {
			if !fired {
				fired = true
				p := rebindRegistration(t, dir).Panel
				p.ExpectedReviewers++
				if err := panel.WriteSnapshot(dir, p); err != nil {
					t.Fatal(err)
				}
			}
		}}
	}
	_, err := runPanelVerbCmd("rebind", "demo", "--reason", "operator: checked")
	if !fired || err == nil || !strings.Contains(err.Error(), "registration changed during rebind") {
		t.Errorf("changed snapshot must refuse: fired=%v err=%v", fired, err)
	}
	if !bytes.Equal(before, slotRead(t, filepath.Join(dir, "dispositions.jsonl"))) {
		t.Error("changed snapshot wrote a rebind record")
	}
}
