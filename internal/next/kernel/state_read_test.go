package kernel_test

import (
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/phase"
)

func TestReadStateChecksEachCommitPairOnce(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f := kerneltest.Enrolled(t, kerneltest.WithFake(false))
	actorCommand(t, f, "branch", "spec/"+f.SpecID)
	for _, item := range f.Items {
		actorCommand(t, f, "branch", "bead/"+item)
	}
	reads := 0
	t.Cleanup(phase.SetOperationHookForTest(func(event string, _ bool) {
		if event == "git" {
			reads++
		}
	}))
	state := f.State()
	if reads != 2 {
		t.Fatalf("shared tips need one ref read and one ancestry check, got %d", reads)
	}
	for _, item := range f.Items {
		if !state.Merged[item] {
			t.Fatalf("shared tip is not merged: %s", item)
		}
	}
	// A later read must check a changed tip and keep the other items merged.
	newCommit(t, f, "bead/"+f.Items[1])
	reads = 0
	state = f.State()
	if reads != 3 || state.Merged[f.Items[1]] || !state.Merged[f.Items[0]] || !state.Merged[f.Items[2]] {
		t.Fatalf("changed tip reused an old result: reads=%d merged=%v", reads, state.Merged)
	}
	tip := state.Refs["refs/heads/bead/"+f.Items[1]]
	actorCommand(t, f, "update-ref", "refs/heads/bead/"+f.Items[2], tip)
	reads = 0
	state = f.State()
	if reads != 3 || len(state.Merged) != 1 || !state.Merged[f.Items[0]] {
		t.Fatalf("shared unmerged tips changed the result: reads=%d merged=%v", reads, state.Merged)
	}
}
