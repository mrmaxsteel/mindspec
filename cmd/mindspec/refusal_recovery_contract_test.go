package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/phase"
)

func contractRecoveryRow() refusalRecoveryRow {
	return refusalRecoveryRow{"internal/next/kernel/contract.go:ErrPreKernel:1", "this spec uses the existing lifecycle", func(t *testing.T) refusalRecoveryFixture {
		f := kerneltest.PreKernelSpec(t, kerneltest.WithFake(false))
		f.Fake.RealShapes = true
		for _, id := range f.Items {
			r := f.Fake.Records[id]
			r.Parent = ""
			r.Dependencies = append(r.Dependencies, kernel.Dependency{ID: f.Epic, Type: "parent-child"})
			f.Fake.Records[id] = r
		}
		withTestChdir(t, f.Root)
		plan := strings.Replace(kerneltest.EnrolmentPlan(f.SpecID, len(f.Items)), "status: Draft", "status: Approved\nbead_ids: ["+strings.Join(f.Items, ",")+"]", 1)
		plan = strings.ReplaceAll(plan, "    depends_on:", "    key_file_paths: [proof.txt]\n    depends_on:")
		f.Must(os.WriteFile(filepath.Join(f.Root, "proof.txt"), []byte("fixture work\n"), 0600))
		f.Must(os.WriteFile(filepath.Join(f.SpecDir, "plan.md"), []byte(plan), 0600))

		actorCmdGit(t, f, "branch", "spec/"+f.SpecID)
		actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
		actorCmdGit(t, f, "add", ".")
		actorCmdGit(t, f, "-c", "user.name=Recovery Test", "-c", "user.email=recovery@example.invalid", "commit", "-qm", "legacy plan")
		oldExecutor := newExecutorFn
		newExecutorFn = func(string) executor.Executor {
			return &executor.MockExecutor{DispatchBeadResult: executor.WorkspaceInfo{Path: f.Root}}
		}
		t.Cleanup(func() { newExecutorFn = oldExecutor })
		storePath := actorCmdStore(t, f) // Legacy tracker calls also stay in this fixture.
		s135Runner(t, f)
		t.Cleanup(phase.SetListJSONForTest(func(args ...string) ([]byte, error) { return f.Fake.Run(phaseListArgs(args)...) }))
		t.Cleanup(phase.SetRunBDForTest(f.Fake.Run))
		state := f.State()
		oldStates, oldOrphans := nextKernelStatesFn, nextKernelOrphansFn
		nextKernelStatesFn = readNextKernelStates
		nextKernelOrphansFn = func(string) error { return nil }
		t.Cleanup(func() { nextKernelStatesFn = oldStates; nextKernelOrphansFn = oldOrphans })
		retrying := false
		return refusalRecoveryFixture{fixture: f,
			// A pre-kernel spec must use its original lifecycle. Retrying the kernel API is always invalid.
			repeatReason: "The kernel API cannot run on a pre-kernel spec. The legacy next command selects its work instead.",
			refuse: func() error {
				if retrying {
					state = refreshRefusalState(f, state)
				}
				retrying = true
				_, err := kernel.NextAction(state, false)
				return err
			}, recover: func(line string) error {
				if line != "mindspec next" {
					return fmt.Errorf("wrong legacy selection command: %s", line)
				}
				if err := runRefusalRecovery(t, f, line); err != nil {
					return err
				}
				if actorCmdRead(t, storePath, f.Items[0]).Status != "in_progress" {
					return fmt.Errorf("legacy next did not claim the ready work item")
				}
				// Import the recovery command's actual backing-store writes before
				// the kernel API replays its request through the in-memory adapter.
				data, err := os.ReadFile(storePath)
				if err != nil {
					return err
				}
				if err := json.Unmarshal(data, &f.Fake.Records); err != nil {
					return err
				}
				f.Store.ResetIndex()
				return nil
			}}
	}}
}
