package approve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

func TestS135PlanDomain(t *testing.T) {
	for _, tc := range []struct{ name, path, domain string }{
		{"source", "internal/logic/main.go", "workflow"},
		{"test", "internal/logic/main_test.go", "testing"},
		{"unowned", "external/notes.txt", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := enrolFixture(t)
			enrolWrite(t, filepath.Join(f.Root, ".mindspec/domains/workflow/OWNERSHIP.yaml"), "paths: ['internal/logic/**']\nexclude: ['internal/logic/*_test.go']\n")
			enrolWrite(t, filepath.Join(f.Root, ".mindspec/domains/testing/OWNERSHIP.yaml"), "paths: ['internal/logic/*_test.go']\n")
			text := kerneltest.EnrolmentPlan(f.SpecID, 1)
			text = strings.Replace(text, "    depends_on: []", "    depends_on: []\n    key_file_paths: ["+tc.path+"]", 1)
			enrolWrite(t, filepath.Join(f.SpecDir, "plan.md"), text)
			result, err := enrolApprove(f)
			if tc.domain != "" {
				if err == nil {
					t.Fatal("plan approval accepted undeclared domain")
				}
				for _, want := range []string{tc.path, tc.domain, "## Impacted Domains", "recovery: add", "then run mindspec plan approve " + f.SpecID} {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("missing %q: %v", want, err)
					}
				}
				after, readErr := os.ReadFile(filepath.Join(f.SpecDir, "plan.md"))
				if readErr != nil {
					t.Fatal(readErr)
				}
				if string(after) != text {
					t.Fatal("failed approval changed plan")
				}
				for _, record := range f.Fake.Records {
					if record.Type == "step" || record.Type == "gate" {
						t.Fatal("failed approval enrolled")
					}
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, warning := range result.Warnings {
					if strings.Contains(warning, tc.path) && strings.Contains(warning, "no owning domain") {
						found = true
					}
				}
				if !found || !f.State().Enrolled {
					t.Fatalf("unowned path must warn and approve: %+v", result)
				}
			}
		})
	}
}
