package main

import (
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/phase"
)

func contractRecoveryRow() refusalRecoveryRow {
	return refusalRecoveryRow{"internal/next/kernel/contract.go:ErrPreKernel:1", "this spec uses the existing lifecycle", func(t *testing.T) refusalRecoveryFixture {
		f := kerneltest.PreKernelSpec(t, kerneltest.WithFake(false))
		withTestChdir(t, f.Root)
		actorCmdGit(t, f, "branch", "spec/"+f.SpecID)
		actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
		actorCmdStore(t, f) // The legacy command's tracker calls also stay in this fixture.
		s135Runner(t, f)
		t.Cleanup(phase.SetListJSONForTest(func(args ...string) ([]byte, error) { return f.Fake.Run(phaseListArgs(args)...) }))
		t.Cleanup(phase.SetRunBDForTest(f.Fake.Run))
		state := f.State()
		oldStates, oldOrphans := nextKernelStatesFn, nextKernelOrphansFn
		nextKernelStatesFn = func(string, string, ...string) ([]kernel.State, error) { return []kernel.State{state}, nil }
		nextKernelOrphansFn = func(string) error { return nil }
		t.Cleanup(func() { nextKernelStatesFn = oldStates; nextKernelOrphansFn = oldOrphans })
		return refusalRecoveryFixture{f, func() error { _, err := kernel.NextAction(state, false); return err }, func(line string) error {
			err := runRefusalRecovery(t, f, line)
			return expectRecoveryExit(t, "This pre-change fixture has no implementation actor. next must report that none is ready.", 1, "no implementation is ready", err)
		}}
	}}
}
