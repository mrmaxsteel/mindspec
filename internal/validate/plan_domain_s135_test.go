package validate

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

const s135DomainPlan = "---\nstatus: Draft\nspec_id: 999-domains\nwork_chunks:\n  - id: 1\n    depends_on: []\n    key_file_paths: [%s]\n---\n# Plan\n\n## ADR Fitness\nNo relevant decisions.\n\n## Testing Strategy\nUnit tests.\n\n## Bead 1: Check paths\n\n**Steps**\n1. Read paths\n2. Resolve domains\n3. Check declarations\n\n**Verification**\n- [ ] Unit tests pass\n\n**Acceptance Criteria**\n- Paths have declared owners\n\n**Depends on**\nNone\n"

func TestS135PlanDomain(t *testing.T) {
	for _, tc := range []struct {
		name, path, domain string
		declared           bool
	}{
		{"source", "internal/logic/main.go", "workflow", false},
		{"dot", "./internal/logic/main.go", "workflow", false},
		{"dedup", "./internal/logic/main.go", "workflow", false},
		{"slashes", "internal//logic/main.go", "workflow", false},
		{"parent", "internal/x/../logic/main.go", "workflow", false},
		{"absolute", "internal/logic/main.go", "workflow", false},
		{"escape", "../outside", "", false},
		{"absolute outside", "/outside", "", false},
		{"test", "internal/logic/main_test.go", "testing", false},
		{"unowned", "external/notes.txt", "", false},
		{"declared", "internal/logic/main.go", "workflow", true},
		{"test declared", "internal/logic/main_test.go", "testing", true},
		{"worktree", "internal/logic/main.go", "workflow", false},
		{"worktree declared path", "internal/logic/main.go", "workflow", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			fileRoot := root
			if strings.HasPrefix(tc.name, "worktree") {
				fileRoot = filepath.Join(root, ".worktrees", "worktree-spec-999-domains")
			}
			write := func(rel, text string) {
				p := filepath.Join(fileRoot, rel)
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write(".mindspec/domains/workflow/OWNERSHIP.yaml", "paths: ['internal/logic/**']\nexclude: ['internal/logic/*_test.go']\n")
			write(".mindspec/domains/testing/OWNERSHIP.yaml", "paths: ['internal/logic/*_test.go']\n")
			input := tc.path
			if tc.name == "absolute" {
				input = filepath.Join(root, input)
			}
			if tc.name == "dedup" {
				input += ", internal/logic/main.go"
			}
			text := fmt.Sprintf(s135DomainPlan, input)
			spec := "# Spec\n\n## Impacted Domains\n"
			if tc.declared {
				declared := tc.domain
				if tc.name == "worktree declared path" {
					declared = "./internal/logic/main.go"
				}
				spec += "- " + declared + "\n"
				text = strings.Replace(text, "status: Draft", "status: Draft\nadr_citations: [ADR-0001]", 1)
				write(".mindspec/adr/ADR-0001-workflow.md", "# ADR-0001: Ownership\n\n- **Status**: Accepted\n- **Domain(s)**: "+tc.domain+"\n\n## Decision\nUse ownership.\n")
			}
			write(".mindspec/specs/999-domains/spec.md", spec)
			write(".mindspec/specs/999-domains/plan.md", text)
			r := ValidatePlan(root, "999-domains")
			if tc.name == "escape" || tc.name == "absolute outside" {
				if !r.HasFailures() || !strings.Contains(r.FormatText(), "[ERROR] plan-path-domain:") || !strings.Contains(r.Recovery, "within the repository") {
					t.Fatalf("outside path accepted without recovery: %s", r.FormatText())
				}
				return
			}
			if tc.domain != "" && !tc.declared {
				if !r.HasFailures() || strings.Count(r.FormatText(), "[ERROR] plan-path-domain:") != 1 || strings.Contains(r.FormatText(), "[WARN] plan-path-unowned:") {
					t.Fatalf("missing owner check failed: %s", r.FormatText())
				}
				found := false
				for _, i := range r.Issues {
					if i.Name == "plan-path-domain" && i.Severity == SevError && strings.Contains(i.Message, fmt.Sprintf("%q", path.Clean(tc.path))) && strings.Contains(i.Message, tc.domain) && strings.Contains(r.Recovery, "add") && strings.Contains(r.Recovery, tc.domain) {
						found = true
					}
				}
				if !strings.HasSuffix(r.FormatText(), "recovery: "+r.Recovery+"\n") {
					t.Fatalf("recovery line missing: %s", r.FormatText())
				}
				if !found {
					t.Fatalf("missing path/domain recovery: %s", r.FormatText())
				}
				if tc.name == "test" && strings.Contains(r.FormatText(), "domain \"workflow\"") {
					t.Fatalf("test co-owned by source domain: %s", r.FormatText())
				}
			} else {
				if r.HasFailures() {
					t.Fatal(r.FormatText())
				}
				if tc.domain == "" {
					found := false
					for _, i := range r.Issues {
						if i.Name == "plan-path-unowned" && i.Severity == SevWarning && strings.Contains(i.Message, tc.path) {
							found = true
						}
					}
					if !found {
						t.Fatalf("unowned warning absent: %s", r.FormatText())
					}
				}
			}
		})
	}
}
