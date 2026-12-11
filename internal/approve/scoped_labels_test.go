package approve

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/validate"
)

type s135ForkExecutor struct {
	*executor.MockExecutor
	real *executor.MindspecExecutor
}

func (e *s135ForkExecutor) MergeBase(a, b string) (string, error) { return e.real.MergeBase(a, b) }
func s135ForkGraph(t *testing.T, f *kerneltest.Fixture) (*s135ForkExecutor, string) {
	t.Helper()
	git := func(args ...string) string {
		out, err := f.Command("git", args...)
		f.Must(err)
		return strings.TrimSpace(string(out))
	}
	local := git("rev-parse", "HEAD")
	git("update-ref", "refs/heads/main", local)
	git("-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "--allow-empty", "-qm", "upstream")
	upstream := git("rev-parse", "HEAD")
	git("update-ref", "refs/remotes/origin/main", upstream)
	git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	git("-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "--allow-empty", "-qm", "spec")
	git("branch", "spec/"+f.SpecID)
	e := &s135ForkExecutor{MockExecutor: &executor.MockExecutor{}, real: executor.NewMindspecExecutor(f.Root)}
	want, err := e.MergeBase("spec/"+f.SpecID, "origin/main")
	f.Must(err)
	behind, err := e.MergeBase("spec/"+f.SpecID, "main")
	f.Must(err)
	if want != upstream || want == behind {
		t.Fatalf("fixture has no stale local main: %s %s", want, behind)
	}
	return e, want
}
func s135ApproveSpec(t *testing.T, f *kerneltest.Fixture, e executor.Executor) string {
	t.Helper()
	stubDocumentGateAudit(t)
	for id := range f.Fake.Records {
		delete(f.Fake.Records, id)
	}
	f.Must(os.WriteFile(filepath.Join(f.SpecDir, "spec.md"), []byte(specE2EValidSpecMD(f.SpecID)), 0600))
	t.Cleanup(SetSpecRunBDForTest(func(args ...string) ([]byte, error) {
		if args[0] == "dolt" {
			return nil, nil
		}
		return f.Fake.Run(args...)
	}))
	_, err := ApproveSpec(f.Root, f.SpecID, "operator", e)
	f.Must(err)
	for id, r := range f.Fake.Records {
		if r.Type == "epic" {
			return id
		}
	}
	t.Fatal("spec approval created no epic")
	return ""
}
func TestS135ForkSHA(t *testing.T) {
	for _, kind := range []string{"spec", "plan", "preserve"} {
		t.Run(kind, func(t *testing.T) {
			f := enrolFixture(t)
			e, want := s135ForkGraph(t, f)
			epic := f.Epic
			if kind == "spec" {
				epic = s135ApproveSpec(t, f, e)
			} else {
				if kind == "preserve" {
					want = strings.Repeat("a", 40)
					r := f.Fake.Records[epic]
					r.Metadata["mindspec_fork_sha"] = want
					f.Fake.Records[epic] = r
				}
				_, err := ApprovePlan(f.Root, f.SpecID, "operator", e)
				f.Must(err)
			}
			if got := f.Fake.Records[epic].Metadata["mindspec_fork_sha"]; got != want {
				t.Fatalf("fork SHA=%v, want origin merge-base %s", got, want)
			}
		})
	}
}
func TestS135CreateLabels(t *testing.T) {
	f := enrolFixture(t)
	e, _ := s135ForkGraph(t, f)
	epic := s135ApproveSpec(t, f, e)
	// No fixture adds a label: both approval producers supply their own labels.
	if !slices.Contains(f.Fake.Records[epic].Labels, "spec:"+f.SpecID) {
		t.Fatal("spec approval omitted the spec label")
	}
	enrolWrite(t, filepath.Join(f.Root, ".mindspec", "adr", "ADR-0001-core.md"), "# ADR-0001: Core\n\n- **Status**: Accepted\n- **Domain(s)**: core\n")
	plan := strings.Replace(enrolPlan(3), "version:", "adr_citations: [ADR-0001]\nversion:", 1)
	enrolWrite(t, filepath.Join(f.SpecDir, "plan.md"), plan)
	f.Fake.Calls = nil
	_, err := ApprovePlan(f.Root, f.SpecID, "operator", e)
	f.Must(err)
	creates := 0
	for _, args := range f.Fake.Calls {
		if args[0] == "create" {
			creates++
			var labels []string
			for i, arg := range args {
				if arg == "--labels" && i+1 < len(args) {
					labels = strings.Split(args[i+1], ",")
				}
			}
			if !slices.Contains(labels, "mindspec") || !slices.Contains(labels, "spec:"+f.SpecID) {
				t.Fatal(args)
			}
		}
	}
	if creates < 4 {
		t.Fatalf("plan created no beads and gates: %d", creates)
	}
	for _, r := range f.Fake.Records {
		if !slices.Contains(r.Labels, "mindspec") || !slices.Contains(r.Labels, "spec:"+f.SpecID) {
			t.Fatal(fmt.Sprintf("unlabelled record: %+v", r))
		}
	}
	if _, ok := f.Fake.Records[epic].Metadata[kernel.KeyRun]; !ok {
		t.Fatal("plan did not enroll epic")
	}
}

func TestS135ChildrenQuery(t *testing.T) {
	old := planListJSONFn
	defer func() { planListJSONFn = old }()
	planListJSONFn = func(args ...string) ([]byte, error) {
		want := []string{"--parent", "test-epic", "--all", "-n", "0"}
		if !reflect.DeepEqual(args, want) {
			t.Fatalf("children list argv: %v", args)
		}
		return []byte(`[{"id":"test-child","status":"in_progress"}]`), nil
	}
	children, err := queryExistingChildren("test-epic", "001-x")
	if err != nil {
		t.Fatal(err)
	}
	if len(children) != 1 || checkExistingBeadsSafety(children) == nil {
		t.Fatal("unlabelled active child escaped supersede guard")
	}
}

func TestS135ForkWithoutRemote(t *testing.T) {
	f := enrolFixture(t)
	head, err := f.Command("git", "rev-parse", "HEAD")
	f.Must(err)
	_, err = f.Command("git", "update-ref", "refs/heads/main", strings.TrimSpace(string(head)))
	f.Must(err)
	_, err = f.Command("git", "branch", "spec/"+f.SpecID)
	f.Must(err)
	e := &s135ForkExecutor{MockExecutor: &executor.MockExecutor{}, real: executor.NewMindspecExecutor(f.Root)}
	epic := s135ApproveSpec(t, f, e)
	if f.Fake.Records[epic].Metadata["mindspec_fork_sha"] != strings.TrimSpace(string(head)) {
		t.Fatal("local default fork was not recorded")
	}
}

func TestS135ForkFailureBeforeWrite(t *testing.T) {
	f := enrolFixture(t)
	stubDocumentGateAudit(t)
	for id := range f.Fake.Records {
		delete(f.Fake.Records, id)
	}
	path := filepath.Join(f.SpecDir, "spec.md")
	before := []byte(specE2EValidSpecMD(f.SpecID))
	f.Must(os.WriteFile(path, before, 0600))
	e := &s135ForkExecutor{MockExecutor: &executor.MockExecutor{}, real: executor.NewMindspecExecutor(f.Root)}
	f.Fake.Calls = nil
	_, err := ApproveSpec(f.Root, f.SpecID, "operator", e)
	if err == nil {
		t.Fatal("missing spec branch accepted")
	}
	after, readErr := os.ReadFile(path)
	f.Must(readErr)
	if string(after) != string(before) {
		t.Fatal("fork refusal changed spec approval")
	}
	for _, args := range f.Fake.Calls {
		if kerneltest.IsWrite(args) {
			t.Fatalf("fork refusal wrote: %v", args)
		}
	}
}

func TestS135PlanCreateLabels(t *testing.T) {
	old := planRunBDFn
	t.Cleanup(func() { planRunBDFn = old })
	created := false
	planRunBDFn = func(args ...string) ([]byte, error) {
		if args[0] == "create" {
			created = true
			if !slices.Contains(args, "mindspec,spec:001-x") {
				t.Fatal("plan bead create omitted the spec label")
			}
			return []byte(`{"id":"test-child"}`), nil
		}
		return nil, nil
	}
	content := enrolPlan(1)
	sections := validate.ParseBeadSections(content)
	_, _, err := createBeadsFromParsed(t.TempDir(), "001-x", "test-epic", content, sections, []validate.WorkChunk{{ID: 1}})
	if err != nil || !created {
		t.Fatalf("plan bead create: created=%t err=%v", created, err)
	}
}
