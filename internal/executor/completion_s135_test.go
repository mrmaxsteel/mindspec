package executor

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/bead"
)

func TestS135ResolveMergeReuse(t *testing.T) {
	g, fake, root := newRepoExecutor(t)
	specWT, beadWT := setupConflictingSpecAndBead(t, root)
	fake.listEntries = []bead.WorktreeListEntry{{Name: "worktree-mindspec-x.1", Path: beadWT, Branch: "bead/mindspec-x.1"}}
	if err := os.WriteFile(filepath.Join(beadWT, "carry.txt"), []byte("carried from bead\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, beadWT, "add", "carry.txt")
	runGitIn(t, beadWT, "commit", "-qm", "carried change")
	err := g.MergeBead("mindspec-x.1", "spec/077-test", "", false, MergeBeadOptions{})
	if err == nil || !strings.Contains(err.Error(), "--resolve-merge") || strings.Contains(err.Error(), "--merge-only") {
		t.Fatalf("wrong closing recovery: %v", err)
	}
	for path, text := range map[string]string{"c.txt": "resolved\n", "new.txt": "new resolution content\n"} {
		if err := os.WriteFile(filepath.Join(specWT, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	runGitIn(t, specWT, "add", "c.txt", "new.txt")
	if err := g.MergeBead("mindspec-x.1", "spec/077-test", "", true, MergeBeadOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(fake.removeCalls) != 0 || !branchExistsIn(t, root, "bead/mindspec-x.1") {
		t.Fatal("merge removed the open bead's workspace")
	}
	head, err := g.RevParseRef(root, "spec/077-test")
	if err != nil {
		t.Fatal(err)
	}
	paths, err := g.ResolutionPaths(specWT, head)
	if err != nil || !reflect.DeepEqual(paths, []string{"c.txt", "new.txt"}) {
		t.Fatalf("resolution included carried changes: %v %v", paths, err)
	}
	tree, err := g.TreeSHA(root, head)
	if err != nil || tree == "" || tree == head {
		t.Fatalf("missing content tree: %s %v", tree, err)
	}
}

func TestS135PublishAbsentExport(t *testing.T) {
	g, _, root := newRepoExecutor(t)
	if err := g.PublishBeadClose(root, []string{beadsExportPath}); err != nil {
		t.Fatalf("absent export blocked publication: %v", err)
	}
	if err := g.PublishBeadClose(root, []string{beadsExportPath, "missing-ledger"}); err == nil {
		t.Fatal("publication ignored another git error")
	}
	// An invalid repository must still fail even when the export is absent.
	if err := g.PublishBeadClose(t.TempDir(), []string{beadsExportPath}); err == nil {
		t.Fatal("publication ignored the export index read error")
	}
}
