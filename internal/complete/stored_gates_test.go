package complete

import (
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/guard"
)

func TestS135StoredCompletionRecovery(t *testing.T) {
	for _, mode := range []string{"incomplete", "tree", "merge-before", "merge-after"} {
		for _, flags := range []struct {
			name, suffix string
			opts         CompleteOpts
		}{
			{name: "plain"},
			{name: "merge-only", suffix: " --merge-only", opts: CompleteOpts{MergeOnly: true}},
			{name: "resolve", suffix: " --resolve-merge", opts: CompleteOpts{ResolveMerge: true}},
			{name: "both", suffix: " --merge-only --resolve-merge", opts: CompleteOpts{MergeOnly: true, ResolveMerge: true}},
		} {
			t.Run(mode+"/"+flags.name, func(t *testing.T) {
				f := newWindowFixture(t)
				gates := CompleteGates{Content: "PASS", Review: "PASS", Commit: f.tip, Tree: "wrong-tree"}
				ex := &executor.MockExecutor{RevParseRefResult: f.tip, TreeSHAFn: func(string, string) (string, error) { return "tree", nil }}
				want := "stored completion gates are incomplete"
				switch mode {
				case "incomplete":
					gates.Content = ""
				case "tree":
					want = "bead tree differs from its stored completion gates"
				case "merge-before":
					want = "expected one merge of the gated bead"
					ex.FirstParentMergesFn = func(string) ([]executor.MergeIdentity, error) {
						return []executor.MergeIdentity{{Subject: "Merge bead/" + closingBead, Parents: []string{"parent", "other"}}}, nil
					}
				case "merge-after":
					want = "expected one merge of the gated bead"
					gates.Tree = "tree"
					ex.MergeBeadFn = func(string, string, string, bool, executor.MergeBeadOptions) error { return nil }
				}
				before := len(f.meta)
				_, err := resumeStoredCompletion(f.root, closingBead, closingSpec, "epic-window", gates, ex, flags.opts)
				recovery := "mindspec complete " + closingBead + flags.suffix
				expected := want + "\nrecovery: " + recovery
				if err == nil || err.Error() != expected {
					t.Fatalf("want %q, got %v", expected, err)
				}
				if matches := guard.FindFloorMatches(recovery); len(matches) > 0 {
					t.Fatalf("destructive recovery: %+v", matches)
				}
				if f.closed || f.closeCalls != 0 || len(f.meta) != before {
					t.Fatal("stored gate refusal changed completion state")
				}
				if strings.Count(err.Error(), "recovery:") != 1 {
					t.Fatalf("duplicate recovery: %v", err)
				}
			})
		}
	}
}
