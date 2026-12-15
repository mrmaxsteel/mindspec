package kernel_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

// mainMergeFixture forks a spec branch, records the fork, and moves the
// default branch ahead with a change in a domain the spec does not own.
func mainMergeFixture(t *testing.T) (*kerneltest.Fixture, string, string) {
	t.Helper()
	f, _, _ := actorFixture(t)
	s135Write(t, filepath.Join(f.Root, ".beads/config.yaml"), "types.custom: gate,step\n")
	s135Write(t, filepath.Join(f.SpecDir, "spec.md"), "# Spec\n\n## Impacted Domains\n- core\n")
	s135Write(t, filepath.Join(f.SpecDir, "plan.md"), "---\nstatus: Approved\nadr_citations: []\n---\n# Plan\n")
	s135Write(t, filepath.Join(f.Root, ".mindspec/domains/core/OWNERSHIP.yaml"), "paths:\n  - internal/core/**\n")
	s135Write(t, filepath.Join(f.Root, ".mindspec/domains/core/architecture.md"), "Core.\n")
	s135Write(t, filepath.Join(f.Root, ".mindspec/domains/other/OWNERSHIP.yaml"), "paths:\n  - internal/other/**\n")
	s135Write(t, filepath.Join(f.Root, ".mindspec/domains/other/architecture.md"), "Other.\n")
	fork := s135Commit(t, f)
	actorCommand(t, f, "update-ref", "refs/heads/spec/"+f.SpecID, fork)
	f.Must(f.Store.WriteMetadata(f.Epic, map[string]any{"mindspec_fork_sha": fork}))
	main := actorCommit(t, f, "internal/other/main_only.go", "package other\n", "")
	actorCommand(t, f, "update-ref", "refs/remotes/origin/main", main)
	actorCommand(t, f, "reset", "-q", "--hard", fork)
	return f, fork, main
}

func TestCompletionCheckIgnoresMergedMain(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}
	f, _, main := mainMergeFixture(t)
	actorCommit(t, f, "internal/other/spec_owned.go", "package other\n", "")
	actorCommand(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "merge", "-q", "--no-edit", main)
	head := actorCommand(t, f, "rev-parse", "HEAD")
	actorCommand(t, f, "update-ref", "refs/heads/spec/"+f.SpecID, head)
	base, err := kernel.BriefBaseForTest(f.State(), head)
	f.Must(err)
	if base != main {
		t.Fatalf("base after a main merge: got %s, want merge base %s", base, main)
	}
	output, err := kernel.CheckCompletion(f.State(), "", head)
	f.Must(err)
	if strings.Contains(output, "main_only.go") {
		t.Fatalf("whole-spec check flagged a change merged from the default branch:\n%s", output)
	}
	if !strings.Contains(output, "spec_owned.go") {
		t.Fatalf("whole-spec check lost the spec's own change:\n%s", output)
	}
}

func TestCompletionCheckWithoutMainMergeKeepsFork(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}
	f, fork, _ := mainMergeFixture(t)
	head := actorCommit(t, f, "internal/other/spec_owned.go", "package other\n", "spec/"+f.SpecID)
	base, err := kernel.BriefBaseForTest(f.State(), head)
	f.Must(err)
	if base != fork {
		t.Fatalf("base moved without a main merge: got %s, want fork %s", base, fork)
	}
	output, err := kernel.CheckCompletion(f.State(), "", head)
	f.Must(err)
	if !strings.Contains(output, "spec_owned.go") || strings.Contains(output, "main_only.go") {
		t.Fatalf("unexpected findings:\n%s", output)
	}
}
