package approve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/contextpack"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/validate"
)

func TestS135DesignFieldNoRequirements(t *testing.T) {
	f := enrolFixture(t)
	design := buildDesignField(f.SpecDir, "", nil)
	if design != "" {
		t.Fatalf("empty requirements wrote a region: %q", design)
	}
	rendered, err := contextpack.ResolveRequirements(f.Root, f.SpecID, design)
	f.Must(err)
	if rendered != "" {
		t.Fatal(rendered)
	}
}

func TestS135DesignFieldDigest(t *testing.T) {
	f := enrolFixture(t)
	requirements := strings.Repeat("The result must match the input.\n", 3300)
	enrolWrite(t, filepath.Join(f.SpecDir, "spec.md"), "---\nstatus: Approved\n---\n# Spec\n\n## Requirements\n\n"+requirements+"\n## Acceptance Criteria\n- [ ] Works.\n")
	for _, args := range [][]string{{"add", "."}, {"-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "spec"}, {"branch", "spec/" + f.SpecID}, {"update-ref", "refs/remotes/origin/main", "HEAD"}} {
		out, err := f.Command("git", args...)
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	result, err := enrolApprove(f)
	f.Must(err)
	if len(result.BeadIDs) != 3 {
		t.Fatal(result.BeadIDs)
	}
	for _, id := range result.BeadIDs {
		r := f.Fake.Records[id]
		if len(r.Design) >= 2048 || strings.Contains(r.Design, "The result must") || !strings.Contains(r.Design, "sha256") || !strings.Contains(r.Design, ".mindspec/specs/001-x/spec.md") {
			t.Fatal(r.Design)
		}
		rendered, err := contextpack.ResolveRequirements(f.Root, f.SpecID, r.Design)
		f.Must(err)
		if !strings.Contains(rendered, strings.TrimSpace(requirements)) {
			t.Fatal("requirements were not read from branch tip")
		}
	}
	// Cover the older bead producer as well as kernel enrolment.
	plain := kerneltest.NewFakeBD()
	t.Cleanup(SetPlanRunBDForTest(plain.Run))
	data, err := os.ReadFile(filepath.Join(f.SpecDir, "plan.md"))
	f.Must(err)
	fm, err := validate.ParsePlanFrontmatter(string(data))
	f.Must(err)
	ids, _, err := createBeadsFromParsed(f.SpecDir, f.SpecID, f.Epic, string(data), validate.ParseBeadSections(string(data)), fm.WorkChunks)
	f.Must(err)
	if len(ids) != 3 {
		t.Fatal(ids)
	}
	for _, id := range ids {
		field := plain.Records[id].Design
		if len(field) >= 2048 || strings.Contains(field, "The result must") {
			t.Fatal("legacy design copied requirements")
		}
		rendered, err := contextpack.ResolveRequirements(f.Root, f.SpecID, field)
		f.Must(err)
		if !strings.Contains(rendered, strings.TrimSpace(requirements)) {
			t.Fatal("legacy requirements reference did not resolve")
		}
	}
}
