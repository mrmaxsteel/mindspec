package approve

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/contextpack"
	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/guard"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/recording"
	"github.com/mrmaxsteel/mindspec/internal/validate"
)

// TestBeadCreateFailure_EmitsBdDeleteForceLine is the obligation
// registries.go's beadCreateFailure allowlist entry actually names
// (spec 127 bead-2 rework, RULING 6/O3-r2-4/O1-r2-4): the prior
// citation, "plan_test.go's existing TestBeadCreateFailure-shaped
// coverage", named a test that did not exist — the nearest real test,
// TestCreateImplementationBeads_BDCreateFails, forces the FIRST bead
// create to fail (created is empty), so it never exercises the
// partial-set `bd delete <ids> --force` line at all. This test calls
// beadCreateFailure directly with a non-empty created slice and pins
// the exact rendered recovery line.
func TestBeadCreateFailure_EmitsBdDeleteForceLine(t *testing.T) {
	created := []string{"mindspec-abcd.1", "mindspec-abcd.2"}
	err := beadCreateFailure("042-test", "Bead 3", created, nil, fmt.Errorf("bd not available"))
	if err == nil {
		t.Fatal("expected a non-nil error")
	}
	want := "bd delete mindspec-abcd.1 mindspec-abcd.2 --force"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("expected the recovery to contain %q, got:\n%s", want, err.Error())
	}
	if !guard.IsFloorMatch(want) {
		t.Fatalf("fixture setup error: %q is expected to be a reviewed floor match (FamilyBdDeleteForce)", want)
	}
}

func TestUpdatePlanApproval_UpdatesFrontmatter(t *testing.T) {
	tmp := planFixtureRoot(t)
	planContent := `---
status: Draft
spec_id: test
version: "0.1"
work_chunks:
  - id: 1
    title: "test"
    scope: "test.go"
    verify: []
    depends_on: []
---

# Plan body

Details here.
`
	planPath := filepath.Join(tmp, "plan.md")
	os.WriteFile(planPath, []byte(planContent), 0644)

	err := updatePlanApproval(planPath, "user")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, _ := os.ReadFile(planPath)
	content := string(data)

	// Should have approved status
	if !strings.Contains(content, "status: Approved") {
		t.Error("expected status: Approved in frontmatter")
	}

	// Should have approved_at
	if !strings.Contains(content, "approved_at:") {
		t.Error("expected approved_at in frontmatter")
	}

	// Should have approved_by
	if !strings.Contains(content, "approved_by: user") {
		t.Error("expected approved_by: user in frontmatter")
	}

	// Body preserved
	if !strings.Contains(content, "# Plan body") {
		t.Error("plan body lost")
	}
	if !strings.Contains(content, "Details here.") {
		t.Error("plan details lost")
	}

	// Original fields preserved
	if !strings.Contains(content, "spec_id: test") {
		t.Error("spec_id field lost")
	}
}

func TestUpdatePlanApproval_NoFrontmatter(t *testing.T) {
	tmp := planFixtureRoot(t)
	planPath := filepath.Join(tmp, "plan.md")
	os.WriteFile(planPath, []byte("# No frontmatter\n"), 0644)

	err := updatePlanApproval(planPath, "user")
	if err == nil {
		t.Fatal("expected error for missing frontmatter")
	}
}

func TestUpdatePlanApproval_PreservesGeneratedBlock(t *testing.T) {
	tmp := planFixtureRoot(t)
	planContent := `---
status: Draft
spec_id: test
version: "0.1"
generated:
  mol_parent_id: mol-123
  bead_ids:
    "1": bead-abc
work_chunks:
  - id: 1
    title: "test"
    scope: "test.go"
    verify: []
    depends_on: []
---

# Plan
`
	planPath := filepath.Join(tmp, "plan.md")
	os.WriteFile(planPath, []byte(planContent), 0644)

	err := updatePlanApproval(planPath, "user")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, _ := os.ReadFile(planPath)
	content := string(data)

	// Generated block should be preserved
	if !strings.Contains(content, "mol_parent_id") {
		t.Error("generated.mol_parent_id lost")
	}
	if !strings.Contains(content, "bead-abc") {
		t.Error("generated.bead_ids lost")
	}

	// Approval fields set
	if !strings.Contains(content, "status: Approved") {
		t.Error("expected status: Approved")
	}
}

func TestCreateImplementationBeads_CreatesAndWiresDeps(t *testing.T) {
	tmp := planFixtureRoot(t)
	// Dependencies are declared in structured `work_chunks` frontmatter (spec
	// 097 R3): chunk id N maps to bead_ids[N-1]; depends_on [M] wires
	// bead_ids[N-1] → bead_ids[M-1]. The prose "Depends on" lines below are
	// human-readable only and MUST NOT drive wiring.
	planContent := `---
status: Approved
spec_id: "042-test"
version: "1.0"
work_chunks:
  - id: 1
    depends_on: []
  - id: 2
    depends_on: [1]
  - id: 3
    depends_on: [1, 2]
---

# Plan

## Bead 1: First thing

**Steps**
1. Step one
2. Step two
3. Step three

**Verification**
- [ ] ` + "`go test ./...`" + ` passes

**Depends on**
None

## Bead 2: Second thing

**Steps**
1. Step one
2. Step two
3. Step three

**Verification**
- [ ] ` + "`go test ./...`" + ` passes

**Depends on**
Bead 1

## Bead 3: Third thing

**Steps**
1. Step one
2. Step two
3. Step three

**Verification**
- [ ] ` + "`go test ./...`" + ` passes

**Depends on**
Bead 1, Bead 2
`
	planPath := filepath.Join(tmp, "plan.md")
	os.WriteFile(planPath, []byte(planContent), 0644)

	// Track bd calls
	var callCount atomic.Int32
	var depCalls []string

	orig := planRunBDFn
	defer func() { planRunBDFn = orig }()
	planRunBDFn = func(args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "create" {
			n := callCount.Add(1)
			id := fmt.Sprintf("test-bead-%d", n)
			return []byte(fmt.Sprintf(`{"id":"%s"}`, id)), nil
		}
		if len(args) > 0 && args[0] == "dep" {
			depCalls = append(depCalls, strings.Join(args, " "))
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected bd call: %v", args)
	}
	// Stub the child-bead lookup so handleExistingBeads (called first inside
	// createImplementationBeads) never reaches the real bd CLI — keeps this
	// test hermetic and non-hanging. No existing children → first approval.
	origList := planListJSONFn
	defer func() { planListJSONFn = origList }()
	planListJSONFn = func(args ...string) ([]byte, error) { return []byte(`[]`), nil }

	beadIDs, _, err := createImplementationBeads(planPath, "042-test", "parent-mol-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should create 3 beads
	if len(beadIDs) != 3 {
		t.Fatalf("expected 3 bead IDs, got %d: %v", len(beadIDs), beadIDs)
	}
	if beadIDs[0] != "test-bead-1" || beadIDs[1] != "test-bead-2" || beadIDs[2] != "test-bead-3" {
		t.Errorf("unexpected bead IDs: %v", beadIDs)
	}

	// Bead 2 depends on Bead 1 → dep add test-bead-2 test-bead-1
	// Bead 3 depends on Bead 1 and Bead 2 → dep add test-bead-3 test-bead-1, dep add test-bead-3 test-bead-2
	if len(depCalls) != 3 {
		t.Fatalf("expected 3 dep calls, got %d: %v", len(depCalls), depCalls)
	}
	if depCalls[0] != "dep add test-bead-2 test-bead-1" {
		t.Errorf("dep call 0: expected 'dep add test-bead-2 test-bead-1', got %q", depCalls[0])
	}
	if depCalls[1] != "dep add test-bead-3 test-bead-1" {
		t.Errorf("dep call 1: expected 'dep add test-bead-3 test-bead-1', got %q", depCalls[1])
	}
	if depCalls[2] != "dep add test-bead-3 test-bead-2" {
		t.Errorf("dep call 2: expected 'dep add test-bead-3 test-bead-2', got %q", depCalls[2])
	}
}

// TestCreateImplementationBeads_ProseDepsWireNothing proves the prose
// `bead\s+(\d+)` scrape is gone (spec 097 R3): a plan with prose "Depends on
// Bead 1" lines but NO `work_chunks` frontmatter wires ZERO dependencies.
// RED on revert: the retired prose path would emit `bd dep add` calls.
func TestCreateImplementationBeads_ProseDepsWireNothing(t *testing.T) {
	tmp := planFixtureRoot(t)
	planContent := `---
status: Approved
spec_id: "042-test"
version: "1.0"
---

# Plan

## Bead 1: First thing

**Steps**
1. Step one
2. Step two
3. Step three

**Verification**
- [ ] ` + "`go test ./...`" + ` passes

**Depends on**
None

## Bead 2: Second thing

**Steps**
1. Step one
2. Step two
3. Step three

**Verification**
- [ ] ` + "`go test ./...`" + ` passes

**Depends on**
Bead 1
`
	planPath := filepath.Join(tmp, "plan.md")
	os.WriteFile(planPath, []byte(planContent), 0644)

	var callCount atomic.Int32
	var depCalls []string
	orig := planRunBDFn
	defer func() { planRunBDFn = orig }()
	planRunBDFn = func(args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "create" {
			n := callCount.Add(1)
			return []byte(fmt.Sprintf(`{"id":"test-bead-%d"}`, n)), nil
		}
		if len(args) > 0 && args[0] == "dep" {
			depCalls = append(depCalls, strings.Join(args, " "))
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected bd call: %v", args)
	}
	// Stub the child-bead lookup so handleExistingBeads (called first inside
	// createImplementationBeads) never reaches the real bd CLI — keeps this
	// test hermetic and non-hanging. No existing children → first approval.
	origList := planListJSONFn
	defer func() { planListJSONFn = origList }()
	planListJSONFn = func(args ...string) ([]byte, error) { return []byte(`[]`), nil }

	beadIDs, _, err := createImplementationBeads(planPath, "042-test", "parent-mol-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(beadIDs) != 2 {
		t.Fatalf("expected 2 bead IDs, got %d: %v", len(beadIDs), beadIDs)
	}
	if len(depCalls) != 0 {
		t.Errorf("expected ZERO dep calls from prose-only deps, got %d: %v", len(depCalls), depCalls)
	}
}

// TestCreateImplementationBeads_MisalignedWorkChunks proves the spec 097 R3
// alignment guard rejects a work_chunks id set that does not map 1:1 onto the
// `## Bead N` sections, returning a clear error instead of mis-wiring or
// panicking. Here 3 chunks are declared against 2 bead sections.
func TestCreateImplementationBeads_MisalignedWorkChunks(t *testing.T) {
	tmp := planFixtureRoot(t)
	planContent := `---
status: Approved
spec_id: "042-test"
version: "1.0"
work_chunks:
  - id: 1
    depends_on: []
  - id: 2
    depends_on: [1]
  - id: 3
    depends_on: [2]
---

# Plan

## Bead 1: First thing

**Steps**
1. Step one
2. Step two
3. Step three

**Verification**
- [ ] ` + "`go test ./...`" + ` passes

**Depends on**
None

## Bead 2: Second thing

**Steps**
1. Step one
2. Step two
3. Step three

**Verification**
- [ ] ` + "`go test ./...`" + ` passes

**Depends on**
Bead 1
`
	planPath := filepath.Join(tmp, "plan.md")
	os.WriteFile(planPath, []byte(planContent), 0644)

	orig := planRunBDFn
	defer func() { planRunBDFn = orig }()
	planRunBDFn = func(args ...string) ([]byte, error) {
		return nil, fmt.Errorf("bd must not be called when work_chunks are misaligned: %v", args)
	}
	// Stub the child-bead lookup so handleExistingBeads (called before the
	// alignment guard inside createImplementationBeads) never reaches the real
	// bd CLI — keeps this test hermetic and non-hanging. No existing children.
	origList := planListJSONFn
	defer func() { planListJSONFn = origList }()
	planListJSONFn = func(args ...string) ([]byte, error) { return []byte(`[]`), nil }

	_, _, err := createImplementationBeads(planPath, "042-test", "parent-mol-123")
	if err == nil {
		t.Fatal("expected an alignment error for 3 work_chunks against 2 bead sections, got nil")
	}
	if !strings.Contains(err.Error(), "misaligned") {
		t.Errorf("expected a 'misaligned' alignment error, got: %v", err)
	}
}

func TestCreateImplementationBeads_NoSections(t *testing.T) {
	tmp := planFixtureRoot(t)
	planContent := `---
status: Approved
spec_id: "042-test"
version: "1.0"
---

# Plan with no bead sections
`
	planPath := filepath.Join(tmp, "plan.md")
	os.WriteFile(planPath, []byte(planContent), 0644)

	beadIDs, _, err := createImplementationBeads(planPath, "042-test", "parent-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(beadIDs) != 0 {
		t.Errorf("expected 0 bead IDs for plan with no bead sections, got %d", len(beadIDs))
	}
}

func TestCreateImplementationBeads_TitleIncludesSpecID(t *testing.T) {
	tmp := planFixtureRoot(t)
	planContent := `---
status: Approved
spec_id: "042-test"
version: "1.0"
---

# Plan

## Bead 1: Widget factory

**Steps**
1. Step one
2. Step two
3. Step three

**Verification**
- [ ] ` + "`go test ./...`" + ` passes

**Depends on**
None
`
	planPath := filepath.Join(tmp, "plan.md")
	os.WriteFile(planPath, []byte(planContent), 0644)

	var capturedTitle string
	orig := planRunBDFn
	defer func() { planRunBDFn = orig }()
	planRunBDFn = func(args ...string) ([]byte, error) {
		for i, a := range args {
			if a == "--title" && i+1 < len(args) {
				capturedTitle = args[i+1]
			}
		}
		return []byte(`{"id":"test-1"}`), nil
	}

	_, _, err := createImplementationBeads(planPath, "042-test", "parent-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if capturedTitle != "[042-test] Bead 1: Widget factory" {
		t.Errorf("expected title '[042-test] Bead 1: Widget factory', got %q", capturedTitle)
	}
}

func TestCreateImplementationBeads_BDCreateFails(t *testing.T) {
	tmp := planFixtureRoot(t)
	planContent := `---
status: Approved
spec_id: "042-test"
version: "1.0"
---

# Plan

## Bead 1: Widget factory

**Steps**
1. Step one

**Verification**
- [ ] Tests pass

**Depends on**
None
`
	planPath := filepath.Join(tmp, "plan.md")
	os.WriteFile(planPath, []byte(planContent), 0644)

	orig := planRunBDFn
	defer func() { planRunBDFn = orig }()
	planRunBDFn = func(args ...string) ([]byte, error) {
		return nil, fmt.Errorf("bd not available")
	}

	beadIDs, _, err := createImplementationBeads(planPath, "042-test", "parent-123")
	if err == nil {
		t.Fatal("expected error when bd create fails")
	}
	if len(beadIDs) != 0 {
		t.Errorf("expected 0 bead IDs on error, got %d", len(beadIDs))
	}
}

func TestCreateImplementationBeads_PopulatesFields(t *testing.T) {
	tmp := planFixtureRoot(t)

	// Create spec.md with Requirements, Acceptance Criteria, and ADR Touchpoints
	specContent := `---
status: Approved
---
# Spec 042-test

## Goal
Test the bead population.

## Impacted Domains
- core

## ADR Touchpoints
None applicable.

## Requirements
1. Widget must frob
2. Widget must grob

## Scope
### In Scope
- internal/widget/

### Out of Scope
- external stuff

## Acceptance Criteria
- [ ] Widget frobs correctly
- [ ] Widget grobs correctly

## Approval
- **Status**: APPROVED
`
	os.WriteFile(filepath.Join(tmp, "spec.md"), []byte(specContent), 0644)

	// `key_file_paths` is declared per-bead in structured frontmatter (spec
	// 097 R4): `internal/widget/declared.go` is the DECLARED path that must
	// reach the bead's `metadata.file_paths`. `internal/widget/frob.go` is
	// mentioned ONLY in the work-chunk PROSE and must NOT be scraped (RED on
	// revert to ExtractFilePathsFromText's prefix scan).
	planContent := `---
status: Approved
spec_id: "042-test"
version: "1.0"
work_chunks:
  - id: 1
    depends_on: []
    key_file_paths:
      - internal/widget/declared.go
---

# Plan

## Bead 1: Implement widget frobbing

**Steps**
1. Create ` + "`internal/widget/frob.go`" + `
2. Add frob logic

**Verification**
- [ ] ` + "`go test ./internal/widget/...`" + ` passes

**Depends on**
None
`
	planPath := filepath.Join(tmp, "plan.md")
	os.WriteFile(planPath, []byte(planContent), 0644)

	var capturedArgs [][]string
	orig := planRunBDFn
	defer func() { planRunBDFn = orig }()
	planRunBDFn = func(args ...string) ([]byte, error) {
		argsCopy := make([]string, len(args))
		copy(argsCopy, args)
		capturedArgs = append(capturedArgs, argsCopy)
		return []byte(`{"id":"test-bead-1"}`), nil
	}

	beadIDs, _, err := createImplementationBeads(planPath, "042-test", "parent-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(beadIDs) != 1 {
		t.Fatalf("expected 1 bead, got %d", len(beadIDs))
	}

	// Find the create call
	if len(capturedArgs) == 0 {
		t.Fatal("no bd calls captured")
	}
	createArgs := capturedArgs[0]

	// Helper to find flag value
	findFlag := func(flag string) string {
		for i, a := range createArgs {
			if a == flag && i+1 < len(createArgs) {
				return createArgs[i+1]
			}
		}
		return ""
	}

	// Verify --description contains the work chunk
	desc := findFlag("--description")
	if desc == "" {
		t.Error("--description flag not passed")
	} else {
		if !strings.Contains(desc, "internal/widget/frob.go") {
			t.Error("description should contain file path from work chunk")
		}
		if !strings.Contains(desc, "frob logic") {
			t.Error("description should contain step content")
		}
	}

	// Verify --acceptance from spec
	ac := findFlag("--acceptance")
	if ac == "" {
		t.Error("--acceptance flag not passed")
	} else {
		if !strings.Contains(ac, "Widget frobs correctly") {
			t.Error("acceptance criteria should contain spec AC")
		}
	}

	// Verify --design stores the section reference without its text.
	design := findFlag("--design")
	_, reference, found := strings.Cut(design, "Requirements reference: ")
	var ref map[string]string
	if !found || json.Unmarshal([]byte(strings.Split(reference, "\n")[0]), &ref) != nil {
		t.Fatalf("design has no valid requirements reference: %q", design)
	}
	specPath, err := filepath.Rel(filepath.Join(tmp, "..", "..", ".."), filepath.Join(tmp, "spec.md"))
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(contextpack.ExtractSection(specContent, "Requirements"))))
	if ref["path"] != filepath.ToSlash(specPath) || ref["section"] != "Requirements" || ref["sha256"] != digest || strings.Contains(design, "Widget must") {
		t.Errorf("design must contain the path, section and digest without requirement text: %q", design)
	}

	// Verify --metadata contains spec_id and the DECLARED key_file_paths only.
	// The declared `internal/widget/declared.go` must be present; the
	// prose-only `internal/widget/frob.go` (mentioned in the work chunk but
	// NOT in key_file_paths) must NOT be scraped in (spec 097 R4 — RED on
	// revert to ExtractFilePathsFromText's prefix scan).
	meta := findFlag("--metadata")
	if meta == "" {
		t.Error("--metadata flag not passed")
	} else {
		if !strings.Contains(meta, `"spec_id":"042-test"`) {
			t.Errorf("metadata should contain spec_id, got: %s", meta)
		}
		if !strings.Contains(meta, "internal/widget/declared.go") {
			t.Errorf("metadata should contain the declared key_file_paths, got: %s", meta)
		}
		if strings.Contains(meta, "internal/widget/frob.go") {
			t.Errorf("metadata must NOT scrape prose-only paths; got: %s", meta)
		}
	}
}

// TestCreateImplementationBeads_KeyFilePathsReachSurface proves the spec 097 R4
// chain END-TO-END through the rendered `## Key File Paths` surface: a
// work-chunk's declared `key_file_paths` flows approve-side into the bead's
// `metadata.file_paths` (captured here) and reaches the rendered surface via
// contextpack.RenderBeadContext, while a path mentioned ONLY in the work-chunk
// prose is NOT scraped. RED on revert to ExtractFilePathsFromText's prefix scan.
func TestCreateImplementationBeads_KeyFilePathsReachSurface(t *testing.T) {
	tmp := planFixtureRoot(t)

	os.WriteFile(filepath.Join(tmp, "spec.md"), []byte(`---
status: Approved
---
# Spec 042-test

## Requirements
1. Widget must frob

## Acceptance Criteria
- [ ] Widget frobs correctly
`), 0644)

	planContent := `---
status: Approved
spec_id: "042-test"
version: "1.0"
work_chunks:
  - id: 1
    depends_on: []
    key_file_paths:
      - internal/widget/declared.go
---

# Plan

## Bead 1: Implement widget frobbing

**Steps**
1. Create ` + "`internal/widget/prose_only.go`" + `

**Depends on**
None
`
	planPath := filepath.Join(tmp, "plan.md")
	os.WriteFile(planPath, []byte(planContent), 0644)

	var capturedMetadata string
	orig := planRunBDFn
	defer func() { planRunBDFn = orig }()
	planRunBDFn = func(args ...string) ([]byte, error) {
		for i, a := range args {
			if a == "--metadata" && i+1 < len(args) {
				capturedMetadata = args[i+1]
			}
		}
		return []byte(`{"id":"test-bead-1"}`), nil
	}
	origList := planListJSONFn
	defer func() { planListJSONFn = origList }()
	planListJSONFn = func(args ...string) ([]byte, error) { return []byte(`[]`), nil }

	if _, _, err := createImplementationBeads(planPath, "042-test", "parent-123"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if capturedMetadata == "" {
		t.Fatal("no --metadata captured")
	}

	// Feed the approve-produced metadata into the rendered surface.
	var meta map[string]interface{}
	if err := json.Unmarshal([]byte(capturedMetadata), &meta); err != nil {
		t.Fatalf("metadata is not valid JSON: %v", err)
	}
	restore := contextpack.SetBeadShowForTest(func(args ...string) ([]byte, error) {
		return json.Marshal([]map[string]interface{}{{
			"id":       "test-bead-1",
			"title":    "[042-test] Bead 1",
			"metadata": meta,
		}})
	})
	defer restore()

	rendered, err := contextpack.RenderBeadContext("test-bead-1")
	if err != nil {
		t.Fatalf("RenderBeadContext: %v", err)
	}
	if !strings.Contains(rendered, "## Key File Paths") {
		t.Fatalf("rendered surface missing `## Key File Paths`:\n%s", rendered)
	}
	if !strings.Contains(rendered, "internal/widget/declared.go") {
		t.Errorf("declared key_file_paths should reach the rendered surface:\n%s", rendered)
	}
	if strings.Contains(rendered, "internal/widget/prose_only.go") {
		t.Errorf("prose-only path must NOT reach the rendered surface:\n%s", rendered)
	}
}

func TestCreateImplementationBeads_PerBeadAcceptanceCriteria(t *testing.T) {
	tmp := planFixtureRoot(t)

	specContent := `---
status: Approved
---
# Spec 042-test

## Requirements
1. Widget must frob
2. Widget must grob

## Acceptance Criteria
- [ ] Widget frobs correctly
- [ ] Widget grobs correctly
`
	os.WriteFile(filepath.Join(tmp, "spec.md"), []byte(specContent), 0644)

	planContent := `---
status: Approved
spec_id: "042-test"
version: "1.0"
---

# Plan

## Bead 1: Implement frobbing

**Steps**
1. Create frob.go
2. Add frob logic
3. Add frob tests

**Verification**
- [ ] ` + "`go test ./...`" + ` passes

**Acceptance Criteria**
- [ ] Widget frobs correctly

**Depends on**
None

## Bead 2: Implement grobbing

**Steps**
1. Create grob.go
2. Add grob logic
3. Add grob tests

**Verification**
- [ ] ` + "`go test ./...`" + ` passes

**Acceptance Criteria**
- [ ] Widget grobs correctly

**Depends on**
Bead 1
`
	planPath := filepath.Join(tmp, "plan.md")
	os.WriteFile(planPath, []byte(planContent), 0644)

	var capturedArgs [][]string
	orig := planRunBDFn
	defer func() { planRunBDFn = orig }()
	planRunBDFn = func(args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "create" {
			argsCopy := make([]string, len(args))
			copy(argsCopy, args)
			capturedArgs = append(capturedArgs, argsCopy)
			id := fmt.Sprintf("test-bead-%d", len(capturedArgs))
			return []byte(fmt.Sprintf(`{"id":"%s"}`, id)), nil
		}
		return nil, nil // dep calls
	}

	beadIDs, _, err := createImplementationBeads(planPath, "042-test", "parent-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(beadIDs) != 2 {
		t.Fatalf("expected 2 beads, got %d", len(beadIDs))
	}

	findFlag := func(args []string, flag string) string {
		for i, a := range args {
			if a == flag && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}

	// Bead 1 should get per-bead AC, not spec-level AC
	ac1 := findFlag(capturedArgs[0], "--acceptance")
	if !strings.Contains(ac1, "Widget frobs correctly") {
		t.Errorf("bead 1 AC should contain 'Widget frobs correctly', got: %q", ac1)
	}
	if strings.Contains(ac1, "Widget grobs correctly") {
		t.Errorf("bead 1 AC should NOT contain 'Widget grobs correctly', got: %q", ac1)
	}

	// Bead 2 should get its own per-bead AC
	ac2 := findFlag(capturedArgs[1], "--acceptance")
	if !strings.Contains(ac2, "Widget grobs correctly") {
		t.Errorf("bead 2 AC should contain 'Widget grobs correctly', got: %q", ac2)
	}
	if strings.Contains(ac2, "Widget frobs correctly") {
		t.Errorf("bead 2 AC should NOT contain 'Widget frobs correctly', got: %q", ac2)
	}
}

func TestCreateImplementationBeads_FallsBackToSpecAC(t *testing.T) {
	tmp := planFixtureRoot(t)

	specContent := `---
status: Approved
---
# Spec 042-test

## Requirements
1. Widget must frob

## Acceptance Criteria
- [ ] Widget frobs correctly
- [ ] Widget grobs correctly
`
	os.WriteFile(filepath.Join(tmp, "spec.md"), []byte(specContent), 0644)

	// Plan without per-bead acceptance criteria
	planContent := `---
status: Approved
spec_id: "042-test"
version: "1.0"
---

# Plan

## Bead 1: Implement widget

**Steps**
1. Create widget
2. Add logic
3. Add tests

**Verification**
- [ ] ` + "`go test ./...`" + ` passes

**Depends on**
None
`
	planPath := filepath.Join(tmp, "plan.md")
	os.WriteFile(planPath, []byte(planContent), 0644)

	var capturedArgs [][]string
	orig := planRunBDFn
	defer func() { planRunBDFn = orig }()
	planRunBDFn = func(args ...string) ([]byte, error) {
		argsCopy := make([]string, len(args))
		copy(argsCopy, args)
		capturedArgs = append(capturedArgs, argsCopy)
		return []byte(`{"id":"test-bead-1"}`), nil
	}

	beadIDs, _, err := createImplementationBeads(planPath, "042-test", "parent-123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(beadIDs) != 1 {
		t.Fatalf("expected 1 bead, got %d", len(beadIDs))
	}

	// Should fall back to spec-level AC
	findFlag := func(args []string, flag string) string {
		for i, a := range args {
			if a == flag && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}

	ac := findFlag(capturedArgs[0], "--acceptance")
	if !strings.Contains(ac, "Widget frobs correctly") {
		t.Errorf("expected fallback to spec AC containing 'Widget frobs correctly', got: %q", ac)
	}
	if !strings.Contains(ac, "Widget grobs correctly") {
		t.Errorf("expected fallback to spec AC containing 'Widget grobs correctly', got: %q", ac)
	}
}

func TestExtractBeadSectionContents(t *testing.T) {
	content := `# Plan

## ADR Fitness
Some text.

## Bead 1: First

**Steps**
1. Do thing one
2. Do thing two

**Verification**
- [ ] Tests pass

**Depends on**
None

## Bead 2: Second

**Steps**
1. Do other thing

**Depends on**
Bead 1

## Provenance

Some provenance table.
`
	result := extractBeadSectionContents(content)

	if len(result) != 2 {
		t.Fatalf("expected 2 sections, got %d", len(result))
	}

	bead1 := result["Bead 1: First"]
	if !strings.Contains(bead1, "Do thing one") {
		t.Error("bead 1 content should include steps")
	}
	if !strings.Contains(bead1, "Tests pass") {
		t.Error("bead 1 content should include verification")
	}

	bead2 := result["Bead 2: Second"]
	if !strings.Contains(bead2, "Do other thing") {
		t.Error("bead 2 content should include steps")
	}
}

func TestBuildBeadMetadata(t *testing.T) {
	meta := buildBeadMetadata("074-test", []string{"internal/foo.go", "cmd/bar.go"})
	if !strings.Contains(meta, `"spec_id":"074-test"`) {
		t.Errorf("metadata missing spec_id: %s", meta)
	}
	if !strings.Contains(meta, "internal/foo.go") {
		t.Errorf("metadata missing file_paths: %s", meta)
	}
}

func TestWriteBeadIDsToFrontmatter(t *testing.T) {
	tmp := planFixtureRoot(t)
	planContent := `---
status: Approved
spec_id: test
version: "1.0"
---

# Plan body
`
	planPath := filepath.Join(tmp, "plan.md")
	os.WriteFile(planPath, []byte(planContent), 0644)

	err := writeBeadIDsToFrontmatter(planPath, []string{"bead-aaa", "bead-bbb", "bead-ccc"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, _ := os.ReadFile(planPath)
	content := string(data)

	if !strings.Contains(content, "bead-aaa") {
		t.Error("expected bead-aaa in frontmatter")
	}
	if !strings.Contains(content, "bead-bbb") {
		t.Error("expected bead-bbb in frontmatter")
	}
	if !strings.Contains(content, "bead-ccc") {
		t.Error("expected bead-ccc in frontmatter")
	}
	if !strings.Contains(content, "bead_ids") {
		t.Error("expected bead_ids key in frontmatter")
	}
	// Body preserved
	if !strings.Contains(content, "# Plan body") {
		t.Error("plan body lost")
	}
}

func TestHandleExistingBeads_NoChildren(t *testing.T) {
	// Stub ListJSON to return empty
	origList := planListJSONFn
	planListJSONFn = func(args ...string) ([]byte, error) {
		return []byte("[]"), nil
	}
	defer func() { planListJSONFn = origList }()

	err := handleExistingBeads("epic-123", "042-test", "version: 2\n")
	if err != nil {
		t.Fatalf("expected nil error for no children, got: %v", err)
	}
}

func TestHandleExistingBeads_AllOpen_ClosesAndProceeds(t *testing.T) {
	children := []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}{
		{ID: "bead-old-1", Status: "open"},
		{ID: "bead-old-2", Status: "open"},
	}
	childJSON, _ := json.Marshal(children)

	origList := planListJSONFn
	planListJSONFn = func(args ...string) ([]byte, error) {
		return childJSON, nil
	}
	defer func() { planListJSONFn = origList }()

	var closedArgs []string
	origCombined := planRunBDCombinedFn
	planRunBDCombinedFn = func(args ...string) ([]byte, error) {
		closedArgs = append(closedArgs, args...)
		return nil, nil
	}
	defer func() { planRunBDCombinedFn = origCombined }()

	err := handleExistingBeads("epic-123", "042-test", "---\nversion: 2\n---\n# Plan\n")
	if err != nil {
		t.Fatalf("expected nil error for all-open children, got: %v", err)
	}

	// Should have closed both beads
	if len(closedArgs) == 0 {
		t.Fatal("expected close call, got none")
	}
	joined := strings.Join(closedArgs, " ")
	if !strings.Contains(joined, "bead-old-1") || !strings.Contains(joined, "bead-old-2") {
		t.Errorf("expected both bead IDs in close call, got: %s", joined)
	}
	if !strings.Contains(joined, "superseded by plan v2") {
		t.Errorf("expected supersede reason, got: %s", joined)
	}
}

func TestHandleExistingBeads_InProgress_ReturnsError(t *testing.T) {
	children := []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}{
		{ID: "bead-ok", Status: "open"},
		{ID: "bead-active", Status: "in_progress"},
	}
	childJSON, _ := json.Marshal(children)

	origList := planListJSONFn
	planListJSONFn = func(args ...string) ([]byte, error) {
		return childJSON, nil
	}
	defer func() { planListJSONFn = origList }()

	err := handleExistingBeads("epic-123", "042-test", "version: 1\n")
	if err == nil {
		t.Fatal("expected error for in-progress bead")
	}
	if !strings.Contains(err.Error(), "bead-active") {
		t.Errorf("error should mention bead ID: %v", err)
	}
	if !strings.Contains(err.Error(), "in_progress") {
		t.Errorf("error should mention status: %v", err)
	}
}

func TestHandleExistingBeads_Closed_ReturnsError(t *testing.T) {
	children := []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}{
		{ID: "bead-done", Status: "closed"},
	}
	childJSON, _ := json.Marshal(children)

	origList := planListJSONFn
	planListJSONFn = func(args ...string) ([]byte, error) {
		return childJSON, nil
	}
	defer func() { planListJSONFn = origList }()

	err := handleExistingBeads("epic-123", "042-test", "version: 1\n")
	if err == nil {
		t.Fatal("expected error for closed bead")
	}
	if !strings.Contains(err.Error(), "bead-done") {
		t.Errorf("error should mention bead ID: %v", err)
	}
}

func TestExtractPlanVersion(t *testing.T) {
	tests := []struct {
		content  string
		expected string
	}{
		{"version: 2\n", "2"},
		{"version: \"1.0\"\n", "1.0"},
		{"---\nstatus: Draft\nversion: 3\n---\n", "3"},
		{"no version here\n", "unknown"},
	}
	for _, tt := range tests {
		got := extractPlanVersion(tt.content)
		if got != tt.expected {
			t.Errorf("extractPlanVersion(%q) = %q, want %q", tt.content, got, tt.expected)
		}
	}
}

// TestApprovePlan_CommitsBeforeWritingImplementPhase is a regression test for
// the ordering bug where ApprovePlan flipped the epic's mindspec_phase
// BEFORE auto-committing plan.md. Because the pre-commit hook
// (internal/hook/dispatch.go) blocks commits on spec/<id> branches once
// mindspec_phase is past `plan`, flipping the phase first caused the plan
// approval commit itself to be blocked. Callers had to retry with
// MINDSPEC_ALLOW_MAIN=1 to unstick the approval.
//
// Spec 128 Bead 2 (OQ-3 option 1): the value step 4b writes changed from
// `implement` to `plan` (plan.go:462) — `mindspec next`'s first LIFECYCLE
// claim now owns the advance to `implement`. The ORDERING invariant this
// test pins is unchanged: every exec.CommitAll invocation must complete
// before the first planMergeMetadataFn call that writes mindspec_phase.
func TestApprovePlan_CommitsEnrolledArtifactsBeforeHandoff(t *testing.T) {
	f := enrolFixture(t)
	mock := &recordingExecutor{MockExecutor: &executor.MockExecutor{}, onCommit: func(string, string) {
		if !f.State().Enrolled || len(f.State().Gates) != 4 {
			t.Fatal("artifact commit preceded enrolment and gate creation")
		}
		if f.Fake.Records[f.Epic].Metadata["mindspec_phase"] != "plan" {
			t.Fatal("approval advanced to implementation before a lease")
		}
	}}
	result, err := ApprovePlan(f.Root, f.SpecID, "operator", mock)
	f.Must(err)
	if len(result.BeadIDs) != 3 || len(mock.Calls) < 3 {
		t.Fatalf("missing commit and handoff: %+v %v", result, mock.Calls)
	}
	if mock.Calls[len(mock.Calls)-1].Method != "HandoffEpic" {
		t.Fatalf("handoff did not follow artifact checks: %v", mock.Calls)
	}

}

func TestApprovePlan_EnrolmentPreservesStoredPhase(t *testing.T) {
	f := enrolFixture(t)
	epic := f.Fake.Records[f.Epic]
	epic.Metadata["mindspec_phase"] = "implement"
	f.Fake.Records[f.Epic] = epic
	result, err := enrolApprove(f)
	f.Must(err)
	if result == nil || len(result.BeadIDs) != 3 || !f.State().Enrolled {
		t.Fatalf("approval did not enroll: %+v", result)
	}
	if f.State().Records[f.Epic].Metadata["mindspec_phase"] != "implement" {
		t.Fatal("approval moved stored phase backward")
	}
}

func TestApprovePlan_EnrolmentLookupFailureRefuses(t *testing.T) {
	f := enrolFixture(t)
	calls := 0
	t.Cleanup(phase.SetListJSONForTest(func(...string) ([]byte, error) { calls++; return nil, errors.New("epic lookup failed") }))
	before := enrolSnap(t, f)
	result, err := enrolApprove(f)
	if calls == 0 || err == nil || !strings.Contains(err.Error(), "epic lookup failed") || result != nil {
		t.Fatalf("lookup failure bypassed: calls=%d result=%+v err=%v", calls, result, err)
	}
	if enrolSnap(t, f) != before {
		t.Fatal("failed lookup wrote enrollment")
	}
}

// recordingExecutor wraps MockExecutor to capture CommitAll call ordering
// across other mocked package-level funcs.
type recordingExecutor struct {
	*executor.MockExecutor
	onCommit func(path, msg string)
}

func (r *recordingExecutor) CommitAll(path, msg string) error {
	if r.onCommit != nil {
		r.onCommit(path, msg)
	}
	return r.MockExecutor.CommitAll(path, msg)
}

func TestPlanApprove_BeadsCarrySpecID(t *testing.T) {
	const specID = "129-linkage"
	orig := planRunBDFn
	t.Cleanup(func() { planRunBDFn = orig })
	creates := 0
	planRunBDFn = func(args ...string) ([]byte, error) {
		if len(args) == 0 || args[0] != "create" {
			t.Fatalf("unexpected call %q", args)
		}
		creates++
		var meta map[string]interface{}
		found := false
		for i, a := range args {
			if a == "--metadata" && i+1 < len(args) {
				found = true
				if err := json.Unmarshal([]byte(args[i+1]), &meta); err != nil {
					t.Fatal(err)
				}
			}
		}
		if !found || meta["spec_id"] != specID {
			t.Fatalf("bead %d lacks spec_id %s: %q", creates, specID, args)
		}
		if err := idvalidate.SpecID(meta["spec_id"].(string)); err != nil {
			t.Fatal(err)
		}
		return []byte(fmt.Sprintf(`{"id":"epic-129.%d"}`, creates)), nil
	}
	content := "## Bead 1: First\n\n**Steps**\n1. First\n\n## Bead 2: Second\n\n**Steps**\n1. Second\n"
	sections := validate.ParseBeadSections(content)
	ids, _, err := createBeadsFromParsed(planFixtureRoot(t), specID, "epic-129", content, sections, []validate.WorkChunk{{ID: 1}, {ID: 2}})
	if err != nil {
		t.Fatal(err)
	}
	if creates != 2 || len(ids) != 2 {
		t.Fatalf("expected two checked bead creates, got %d, %v", creates, ids)
	}
}

func TestApprovePlan_LocalLedger(t *testing.T) {
	for _, state := range []string{"tracked", "fresh-init", "upgraded-init"} {
		t.Run(state, func(t *testing.T) {
			f := enrolFixture(t)
			for _, args := range [][]string{{"config", "user.name", "Test"}, {"config", "user.email", "test@example.invalid"}, {"add", "."}, {"commit", "-qm", "plan fixture"}} {
				_, err := f.Command("git", args...)
				f.Must(err)
			}
			file := prepareApprovalLedger(t, f.Root, f.SpecID, state)
			result, err := ApprovePlan(f.Root, f.SpecID, "operator", &executor.MindspecExecutor{Root: f.Root})
			f.Must(err)
			if len(result.BeadIDs) != 3 || !f.State().Enrolled {
				t.Fatal("plan was not enrolled")
			}
			assertApprovalLedger(t, f.Root, file, state)
		})
	}

}

func TestApprovePlan_EnrolmentRecordsPhase(t *testing.T) {
	f := enrolFixture(t)
	enrolWrite(t, filepath.Join(f.Root, ".mindspec/config.yaml"), "recording:\n  enabled: true\nenforcement:\n  panel_gate: false\n")
	config.ResetCache()
	f.Must(recording.StartRecording(f.Root, f.SpecID))
	_, err := enrolApprove(f)
	f.Must(err)
	manifest, err := recording.ReadManifest(f.Root, f.SpecID)
	f.Must(err)
	if len(manifest.Phases) == 0 || manifest.Phases[len(manifest.Phases)-1].Phase != "plan-approved" {
		t.Fatalf("missing recording phase: %+v", manifest)
	}
	path, err := recording.EventsPath(f.Root, f.SpecID)
	f.Must(err)
	data, err := os.ReadFile(path)
	f.Must(err)
	if !strings.Contains(string(data), `"to":"plan-approved"`) {
		t.Fatalf("missing phase marker: %s", data)
	}
}

func planFixtureRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	kerneltest.CleanupTemp(t, root)
	return root
}

func TestPlanFixture_KernelTempCleanup(t *testing.T) {
	caller := t.TempDir()
	t.Setenv("TMPDIR", caller)
	t.Run("fixture", func(t *testing.T) {
		root := planFixtureRoot(t)
		dir, err := kernel.KernelTempDir(root)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "record.json"), []byte("record"), 0600); err != nil {
			t.Fatal(err)
		}
	})
	entries, err := os.ReadDir(caller)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("plan fixture leaked into caller TMPDIR: %v", entries)
	}
}
