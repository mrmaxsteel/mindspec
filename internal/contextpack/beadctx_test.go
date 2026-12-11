package contextpack

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/tokenize"
)

func TestRenderBeadContext_FullFields(t *testing.T) {
	requirements := "1. Widget must frob\n2. Widget must grob"
	root := buildFixtureRepo(t, []fixtureFile{{rel: ".mindspec/docs/specs/099-test/spec.md", body: "## Requirements\n" + requirements + "\n"}})
	withChdir(t, root)
	design := "## Requirements\n\n" + requirements + "\n\n## ADR Decisions\n\n### ADR-0023\n\nUse beads as single state store."
	restore := SetBeadShowForTest(func(args ...string) ([]byte, error) {
		entry := []beadShowEntry{{
			ID:                 "bead-123",
			Title:              "[074-test] Bead 1: Widget Factory",
			Description:        "**Steps**\n1. Create widget.go\n2. Add tests\n\n**Verification**\n- [ ] `go test ./...` passes",
			AcceptanceCriteria: "- [ ] Widget frobs correctly\n- [ ] Widget grobs correctly",
			Design:             design,
			Metadata: map[string]interface{}{
				"spec_id":    "099-test",
				"file_paths": []interface{}{"internal/widget/frob.go", "internal/widget/grob.go"},
			},
		}}
		return json.Marshal(entry)
	})
	defer restore()

	rendered, err := RenderBeadContext("bead-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Header
	if !strings.Contains(rendered, "# Bead Context: [074-test] Bead 1: Widget Factory") {
		t.Error("missing title header")
	}
	if !strings.Contains(rendered, "**Bead**: bead-123") {
		t.Error("missing bead ID")
	}

	// Design (requirements + ADR)
	if !strings.Contains(rendered, "Widget must frob") {
		t.Error("missing requirements in design")
	}
	if !strings.Contains(rendered, "ADR-0023") {
		t.Error("missing ADR decision in design")
	}

	// Acceptance Criteria
	if !strings.Contains(rendered, "## Acceptance Criteria") {
		t.Error("missing acceptance criteria section")
	}
	if !strings.Contains(rendered, "Widget frobs correctly") {
		t.Error("missing AC content")
	}

	// Work Chunk (description)
	if !strings.Contains(rendered, "## Work Chunk") {
		t.Error("missing work chunk section")
	}
	if !strings.Contains(rendered, "Create widget.go") {
		t.Error("missing work chunk content")
	}

	// File Paths
	if !strings.Contains(rendered, "## Key File Paths") {
		t.Error("missing file paths section")
	}
	if !strings.Contains(rendered, "internal/widget/frob.go") {
		t.Error("missing file path")
	}

	// Token estimate
	if !strings.Contains(rendered, "tokens") {
		t.Error("missing token estimate")
	}
}

func TestRenderBeadContext_EmptyFields(t *testing.T) {
	restore := SetBeadShowForTest(func(args ...string) ([]byte, error) {
		entry := []beadShowEntry{{
			ID:    "bead-empty",
			Title: "Empty Bead",
		}}
		return json.Marshal(entry)
	})
	defer restore()

	rendered, err := RenderBeadContext("bead-empty")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !strings.Contains(rendered, "# Bead Context: Empty Bead") {
		t.Error("missing title")
	}
	// Should not contain sections for empty fields
	if strings.Contains(rendered, "## Work Chunk") {
		t.Error("should not have work chunk for empty description")
	}
	if strings.Contains(rendered, "## Acceptance Criteria") {
		t.Error("should not have AC for empty field")
	}
}

func TestRenderBeadContext_NotFound(t *testing.T) {
	restore := SetBeadShowForTest(func(args ...string) ([]byte, error) {
		return []byte("[]"), nil
	})
	defer restore()

	_, err := RenderBeadContext("mindspec-missing")
	if err == nil {
		t.Fatal("expected error for missing bead")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("error should mention not found: %v", err)
	}
}

func TestS135LegacyRequirementsContext(t *testing.T) {
	for _, branch := range []bool{true, false} {
		t.Run(map[bool]string{true: "inline", false: "no-spec-branch"}[branch], func(t *testing.T) {
			root := buildFixtureRepo(t, []fixtureFile{{rel: ".mindspec/docs/specs/099-test/spec.md", body: "## Requirements\nWidget must frob\n"}})
			if !branch {
				if out, err := exec.Command("git", "-C", root, "update-ref", "-d", "refs/heads/spec/099-test").CombinedOutput(); err != nil {
					t.Fatalf("remove fixture branch: %v %s", err, out)
				}
			}
			withChdir(t, root)
			design := "## Requirements\n\nWidget must frob\n\n## ADR Decisions\nKeep citations."
			t.Cleanup(SetBeadShowForTest(mkBeadShow(beadShowEntry{ID: "bead-123", Design: design, Metadata: map[string]interface{}{"spec_id": "099-test"}})))
			body, err := RenderBeadContext("bead-123")
			if err != nil || !strings.Contains(body, design) {
				t.Fatalf("legacy context: %q %v", body, err)
			}
			pack, err := BuildBead("bead-123", 8000, tokenize.Approx{})
			if err != nil || !strings.Contains(string(pack), design) {
				t.Fatalf("legacy pack: %q %v", pack, err)
			}
		})
	}
}

func TestS135RequirementsForeignPath(t *testing.T) {
	root := buildFixtureRepo(t, []fixtureFile{
		{rel: ".mindspec/docs/specs/099-test/spec.md", body: "## Requirements\nOwn text\n"},
		{rel: ".mindspec/docs/specs/098-other/spec.md", body: "## Requirements\nForeign text\n"},
	})
	design := RequirementsDesign(filepath.Join(root, ".mindspec/docs/specs/098-other"), "Foreign text")
	if _, err := ResolveRequirements(root, "099-test", design); err == nil || !strings.Contains(err.Error(), "recovery: mindspec repair requirements-digest 099-test") {
		t.Fatalf("foreign reference accepted: %v", err)
	}
}

func TestS135RequirementsIDGate(t *testing.T) {
	root := t.TempDir()
	design := RequirementsDesign(filepath.Join(root, ".mindspec/specs/099-test"), "text")
	for _, read := range []func() (string, error){
		func() (string, error) { return RequirementsAtTip(root, "bad;id", ".mindspec/specs/099-test/spec.md") },
		func() (string, error) { return ResolveRequirements(root, "bad;id", design) },
	} {
		if _, err := read(); err == nil || !strings.Contains(err.Error(), "invalid spec ID") {
			t.Fatalf("invalid ID did not fail validation: %v", err)
		}
	}
}

func TestS135RequirementsRepairAllReferences(t *testing.T) {
	const path = ".mindspec/docs/specs/099-test/spec.md"
	root := buildFixtureRepo(t, []fixtureFile{{rel: path, body: "## Requirements\nOwn text\n"}})
	specDir := filepath.Dir(filepath.Join(root, path))
	stale := RequirementsDesign(specDir, "Old text")
	for name, design := range map[string]string{
		"notes":          strings.Replace(stale, "## Requirements", "## Notes", 1),
		"trailing-space": strings.Replace(stale, "## Requirements", "## Requirements ", 1),
		"multiple":       stale + "\n\n## Notes\n" + strings.Split(stale, "\n")[2],
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ResolveRequirements(root, "099-test", design); err == nil {
				t.Fatal("stale reference accepted")
			}
			requirements, err := RequirementsAtTip(root, "099-test", path)
			if err != nil {
				t.Fatal(err)
			}
			design = RefreshRequirementsDesign(specDir, requirements, design+"\n\n## ADR Decisions\nKeep citations.")
			body, err := ResolveRequirements(root, "099-test", design)
			if err != nil || !strings.Contains(body, "Own text") || !strings.Contains(body, "Keep citations.") || strings.Count(design, requirementsMarker) != 1 {
				t.Fatalf("repair did not converge: design=%q body=%q error=%v", design, body, err)
			}
		})
	}
}

func TestS135RequirementsSubdirectoryFlat(t *testing.T) {
	const path = ".mindspec/specs/099-test/spec.md"
	root := buildFixtureRepo(t, []fixtureFile{
		{rel: path, body: "## Requirements\nOwn text\n"},
		{rel: "cmd/fixture.txt", body: "fixture"},
	})
	specDir := filepath.Dir(filepath.Join(root, path))
	design := RequirementsDesign(specDir, "Own text")
	withChdir(t, filepath.Join(root, "cmd"))
	t.Cleanup(SetBeadShowForTest(func(args ...string) ([]byte, error) {
		return mkBeadShow(beadShowEntry{ID: "bead-123", Design: design, Metadata: map[string]interface{}{"spec_id": "099-test"}})(args...)
	}))
	check := func() {
		t.Helper()
		body, err := ResolveRequirements(".", "099-test", design)
		if err != nil || !strings.Contains(body, "Own text") {
			t.Errorf("subdirectory reference: body=%q error=%v", body, err)
		}
		body, err = RenderBeadContext("bead-123")
		if err != nil || !strings.Contains(body, "Own text") {
			t.Errorf("subdirectory context: body=%q error=%v", body, err)
		}
		pack, err := BuildBead("bead-123", 8000, tokenize.Approx{})
		if err != nil || !strings.Contains(string(pack), "Own text") {
			t.Errorf("subdirectory pack: body=%q error=%v", pack, err)
		}
	}
	check()
	design = RequirementsDesign(specDir, "Old text")
	if _, err := ResolveRequirements(".", "099-test", design); err == nil {
		t.Fatal("stale reference accepted")
	}
	requirements, err := RequirementsAtTip(".", "099-test", path)
	if err != nil {
		t.Fatal(err)
	}
	design = RefreshRequirementsDesign(specDir, requirements, design)
	check()
	if again := RefreshRequirementsDesign(specDir, requirements, design); again != design {
		t.Fatal("repair changed the design on the second run")
	}
}
