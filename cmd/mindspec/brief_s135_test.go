package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/contextpack"
	"github.com/mrmaxsteel/mindspec/internal/guard"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
)

func s135PanelFixture(t *testing.T, text string) (*kerneltest.Fixture, string, string, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	f, gate, _ := kernelPanelFixture(t)
	read := fileAtRefForPanelBriefFn
	resetPanelCreateFlags(t)
	fileAtRefForPanelBriefFn = read
	for id, r := range f.Fake.Records {
		r.Labels = []string{"mindspec", "spec:" + f.SpecID}
		f.Fake.Records[id] = r
	}
	tree := filepath.Join(t.TempDir(), "spec-tree")
	actorCmdGit(t, f, "worktree", "add", tree, "spec/"+f.SpecID)
	relative := ".mindspec/specs/" + f.SpecID + "/spec.md"
	if text == "<absent>" {
		if err := os.Rename(filepath.Join(tree, relative), filepath.Join(t.TempDir(), "saved-spec.md")); err != nil {
			t.Fatal(err)
		}
	} else {
		subjectCLIWrite(t, tree, relative, text)
	}
	subjectCLIGit(t, tree, "add", "-A")
	subjectCLIGit(t, tree, "commit", "-qm", "reviewed spec")
	sha := subjectCLIGit(t, tree, "rev-parse", "HEAD")
	actorCmdGit(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], sha)
	f.SpecDir = filepath.Join(tree, ".mindspec/specs", f.SpecID)
	withTestChdir(t, tree)
	kerneltest.Authorise(f, gate, kernel.GateRound{Round: 1, Subject: sha, SlotCount: 2})
	return f, gate, sha, relative
}
func s135PanelCreate(t *testing.T, f *kerneltest.Fixture) (string, error) {
	t.Helper()
	return runPanelVerbCmd("create", "digest-review", "--spec", f.SpecID, "--gate", "bead", "--bead", f.Items[0])
}
func TestS135PanelCreateAC(t *testing.T) {
	text := "# Spec\n\n## Acceptance Criteria\n\n- [ ] The reviewed value is exact.\n\n```text\n## Other\n```\n\n## Later\nexcluded\n"
	f, _, sha, rel := s135PanelFixture(t, text)
	subjectCLIWrite(t, filepath.Dir(filepath.Dir(filepath.Dir(f.SpecDir))), rel, "## Acceptance Criteria\nDIRTY-SENTINEL\n")
	out, err := s135PanelCreate(t, f)
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(f.SpecDir, "reviews", "digest-review", "BRIEF.md"))
	f.Must(err)
	region := briefRegion(t, string(data), "spec-acs")
	want := panel.AcceptanceCriteriaSection(text)
	if region != "## Quoted acceptance criteria\n\n````text\n"+want+"````\n" {
		t.Fatalf("AC region at %s differs:\n%q\nwant %q", sha, region, want)
	}
}
func TestS135PanelCreateNoSpec(t *testing.T) {
	f, _, sha, path := s135PanelFixture(t, "<absent>")
	out, err := s135PanelCreate(t, f)
	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), sha) {
		t.Fatalf("missing spec accepted: %v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(f.SpecDir, "reviews", "digest-review")); !os.IsNotExist(err) {
		t.Fatal("refusal created panel")
	}
}
func TestS135PanelCreateNoACSection(t *testing.T) {
	f, _, _, path := s135PanelFixture(t, "# Spec\n\n## Goal\nNo criteria.\n")
	out, err := s135PanelCreate(t, f)
	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "Acceptance Criteria") {
		t.Fatalf("missing AC accepted: %v %s", err, out)
	}
}
func TestS135PanelCreateNonKernel(t *testing.T) {
	for _, tc := range []struct{ name, text string }{{"present", "## Acceptance Criteria\n- Correct.\n"}, {"absent", "# Spec\n"}, {"missing-file", "<absent>"}} {
		t.Run(tc.name, func(t *testing.T) {
			root, _ := newBriefFixture(t, tc.text, "")
			subjectCLIWrite(t, root, ".git/info/exclude", ".worktrees/\n")
			tree := filepath.Join(root, ".worktrees", "worktree-spec-901-brief")
			subjectCLIGit(t, root, "worktree", "add", tree, "spec/901-brief")
			withTestChdir(t, tree)
			if tc.name == "missing-file" {
				if err := os.Rename(filepath.Join(tree, ".mindspec/specs/901-brief/spec.md"), filepath.Join(t.TempDir(), "saved.md")); err != nil {
					t.Fatal(err)
				}
				subjectCLIGit(t, tree, "add", "-A")
				subjectCLIGit(t, tree, "commit", "-qm", "remove spec")
			} else {
				subjectCLIWrite(t, tree, ".mindspec/specs/901-brief/spec.md", "## Acceptance Criteria\nDIRTY-SENTINEL\n")
			}
			if out, err := runBriefCreate(t, "spec_approve"); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			body := readCreatedBrief(t, tree, "spec_approve")
			if !strings.Contains(briefRegion(t, body, "spec-acs"), panel.AcceptanceCriteriaSection(tc.text)) {
				t.Fatal(body)
			}
		})
	}
	t.Run("adhoc", func(t *testing.T) {
		root, _ := newBriefFixture(t, "## Acceptance Criteria\n- Correct.\n", "")
		if out, err := runBriefCreate(t, "adhoc"); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		if !strings.Contains(readCreatedBrief(t, root, "adhoc"), "none (adhoc panel)") {
			t.Fatal("adhoc lost none")
		}
	})
}
func TestS135RepairRequirementsDigest(t *testing.T) {
	s135RepairRequirementsDigest(t, false)
}

func TestS135RepairRequirementsEmpty(t *testing.T) {
	s135RepairRequirementsSections(t, []string{"", "first", "changed", "", ""}, "## ADR Decisions\nKeep these citations.")
}

func TestS135RepairRequirementsAdded(t *testing.T) {
	s135RepairRequirementsSections(t, []string{"", "added after enrolment"}, "")
}

func s135RepairRequirementsSections(t *testing.T, sections []string, citations string) {
	t.Helper()
	f := kerneltest.Enrolled(t, kerneltest.WithFake(true))
	actorCmdGit(t, f, "add", ".")
	actorCmdGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "no requirements")
	actorCmdGit(t, f, "switch", "-c", "spec/"+f.SpecID)
	for id, r := range f.Fake.Records {
		r.Labels = []string{"mindspec", "spec:" + f.SpecID}
		f.Fake.Records[id] = r
	}
	id := f.Items[0]
	r := f.Fake.Records[id]
	r.Design = citations
	f.Fake.Records[id] = r
	oldRoot, oldRun := repairFindRootFn, repairRequirementsRunBD
	repairFindRootFn = func() (string, error) { return f.Root, nil }
	repairRequirementsRunBD = func(_ string, args ...string) ([]byte, error) { return f.Fake.Run(args...) }
	t.Cleanup(func() { repairFindRootFn = oldRoot; repairRequirementsRunBD = oldRun })
	gate := id + ".review"
	f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, kernel.GateRound{Round: 1, Paths: []string{"feature.txt"}})))
	for _, section := range sections {
		subjectCLIWrite(t, f.Root, ".mindspec/specs/"+f.SpecID+"/spec.md", "# Spec\n"+func() string {
			if section == "" {
				return ""
			}
			return "## Requirements\n" + section + "\n"
		}())
		actorCmdGit(t, f, "add", ".")
		actorCmdGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "--allow-empty", "-qm", "section")
		design := f.Fake.Records[id].Design
		_, err := kernel.ReviewSlotBody(f.State(), gate)
		if strings.Contains(design, "Requirements reference:") || section != "" {
			want := "requirements digest does not match the spec branch\nrecovery: mindspec repair requirements-digest " + f.SpecID
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("changed section did not refuse: %v", err)
			}
			_, recovery, _ := strings.Cut(err.Error(), "\nrecovery: ")
			if recovery != "mindspec repair requirements-digest "+f.SpecID {
				t.Fatal(recovery)
			}
		} else {
			f.Must(err)
		}
		if out, err := runRepairRequirements(t, f.SpecID); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		design = f.Fake.Records[id].Design
		rendered, err := kernel.ReviewSlotBody(f.State(), gate)
		f.Must(err)
		if !strings.Contains(rendered, citations) || (section != "" && !strings.Contains(rendered, section)) {
			t.Fatalf("repair lost section or citations: %q", rendered)
		}
		if section == "" && (design != citations || f.Fake.Records[f.Items[1]].Design != "") {
			t.Fatalf("empty requirements wrote a region: %q", design)
		}
	}
}

func TestS135RepairRequirementsAtSpecTip(t *testing.T) {
	s135RepairRequirementsDigest(t, true)
}

func TestS135RepairRequirementsIDGate(t *testing.T) {
	old := repairFindRootFn
	repairFindRootFn = func() (string, error) { t.Fatal("invalid ID reached root lookup"); return "", nil }
	t.Cleanup(func() { repairFindRootFn = old })
	if _, err := runRepairRequirements(t, "bad;id"); err == nil {
		t.Fatal("invalid spec ID accepted")
	}
}

func s135RepairRequirementsDigest(t *testing.T, behind bool) {
	f := kerneltest.Enrolled(t, kerneltest.WithFake(true))
	subjectCLIWrite(t, f.Root, ".mindspec/config.yaml", "enforcement:\n  panel_gate: false\n")
	if behind {
		subjectCLIWrite(t, f.Root, ".mindspec/specs/"+f.SpecID+"/spec.md", "## Requirements\nBEAD-HEAD-REQUIREMENTS\n")
		actorCmdGit(t, f, "add", ".")
		actorCmdGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "bead base")
		actorCmdGit(t, f, "branch", "bead/"+f.Items[0])
		actorCmdGit(t, f, "switch", "-c", "spec/"+f.SpecID)
	}
	subjectCLIWrite(t, f.Root, ".mindspec/specs/"+f.SpecID+"/spec.md", "## Requirements\nNEW-REQUIREMENTS\n")
	actorCmdGit(t, f, "add", ".")
	actorCmdGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "requirements")
	if !behind {
		actorCmdGit(t, f, "branch", "spec/"+f.SpecID)
	} else {
		actorCmdGit(t, f, "switch", "bead/"+f.Items[0])
		if actorCmdGit(t, f, "merge-base", "HEAD", "spec/"+f.SpecID) != actorCmdGit(t, f, "rev-parse", "HEAD") || actorCmdGit(t, f, "rev-parse", "HEAD") == actorCmdGit(t, f, "rev-parse", "spec/"+f.SpecID) {
			t.Fatal("bead HEAD must be behind the spec branch")
		}
	}
	design := contextpack.RequirementsDesign(f.SpecDir, "OLD-REQUIREMENTS") + "\n\n## ADR Decisions\nKeep these citations."
	for id, r := range f.Fake.Records {
		r.Labels = []string{"mindspec", "spec:" + f.SpecID}
		if r.Type == "task" {
			r.Design = design
		}
		f.Fake.Records[id] = r
	}
	legacy := f.Fake.Records[f.Items[2]]
	legacy.Design = "## Requirements\n\n" + strings.Repeat("OLD-REQUIREMENTS\n", 7000) + "\n## ADR Decisions\nKeep legacy citations."
	f.Fake.Records[legacy.ID] = legacy
	closed := f.Fake.Records[f.Items[1]]
	closed.Status = "closed"
	f.Fake.Records[closed.ID] = closed
	foreign := kernel.Record{ID: "foreign-1", Type: "task", Parent: "foreign-epic", Status: "open", Design: design}
	f.Fake.Records[foreign.ID] = foreign
	withTestChdir(t, f.Root)
	t.Cleanup(contextpack.SetBeadShowForTest(f.Fake.Run))
	if _, err := contextpack.RenderBeadContext(f.Items[0]); err == nil || !strings.Contains(err.Error(), "repair requirements-digest") {
		t.Fatal(err)
	}
	oldRoot, oldRun := repairFindRootFn, repairRequirementsRunBD
	repairFindRootFn = func() (string, error) { return f.Root, nil }
	repairRequirementsRunBD = func(_ string, args ...string) ([]byte, error) {
		if args[0] == "list" && !strings.Contains(strings.Join(args, " "), "--label spec:"+f.SpecID) {
			t.Fatal("unscoped repair read")
		}
		return f.Fake.Run(args...)
	}
	t.Cleanup(func() { repairFindRootFn = oldRoot; repairRequirementsRunBD = oldRun })
	if out, err := runRepairRequirements(t, f.SpecID); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	body, err := contextpack.RenderBeadContext(f.Items[0])
	f.Must(err)
	if !strings.Contains(body, "NEW-REQUIREMENTS") || !strings.Contains(body, "Keep these citations.") {
		t.Fatal(body)
	}
	if behind {
		gate := f.Items[0] + ".review"
		f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, kernel.GateRound{Round: 1, Paths: []string{"feature.txt"}})))
		brief, err := kernel.ReviewSlotBody(f.State(), gate)
		f.Must(err)
		if !strings.Contains(brief, "NEW-REQUIREMENTS") || strings.Contains(brief, "BEAD-HEAD-REQUIREMENTS") {
			t.Fatal("repaired brief did not read the spec tip")
		}
	}
	if f.Fake.Records[closed.ID].Design != design || f.Fake.Records[foreign.ID].Design != design {
		t.Fatal("closed or foreign design changed")
	}
	if !strings.Contains(f.Fake.Records[legacy.ID].Design, "Keep legacy citations.") {
		t.Fatal("repair lost legacy citations")
	}
	for _, id := range []string{f.Items[0], f.Items[2]} {
		if len(f.Fake.Records[id].Design) >= 2048 {
			t.Fatal("repair copied requirements")
		}
	}
	repairRequirementsRunBD = func(_ string, args ...string) ([]byte, error) {
		if args[0] == "show" {
			return nil, fmt.Errorf("tracker unavailable")
		}
		return f.Fake.Run(args...)
	}
	_, err = runRepairRequirements(t, f.SpecID)
	if err == nil {
		t.Fatal("tracker failure accepted")
	}
	_, recovery, _ := strings.Cut(err.Error(), "\nrecovery: ")
	if recovery != "restore tracker access and run mindspec repair requirements-digest "+f.SpecID || len(guard.FindFloorMatches(recovery)) != 0 {
		t.Fatalf("unsafe or wrong repair recovery: %q", recovery)
	}
}
func runRepairRequirements(t *testing.T, spec string) (string, error) {
	t.Helper()
	var b strings.Builder
	rootCmd.SetOut(&b)
	rootCmd.SetErr(&b)
	rootCmd.SetArgs([]string{"repair", "requirements-digest", spec})
	err := rootCmd.Execute()
	return b.String(), err
}
func TestS135FinalBriefBinary(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	build := exec.CommandContext(ctx, "make", "build")
	build.Dir = repoRootFromTestDir(t)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("make build: %v %s", err, out)
	}
	bin := filepath.Join(build.Dir, "bin", "mindspec")
	f, _ := actorCmdFixture(t)
	subjectCLIWrite(t, f.Root, ".mindspec/config.yaml", "enforcement:\n  panel_gate: false\n")
	subjectCLIWrite(t, f.Root, ".beads/config.yaml", "types.custom: step,gate\n")
	actorCmdGit(t, f, "add", ".")
	actorCmdGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "docs")
	local := actorCmdGit(t, f, "rev-parse", "HEAD")
	actorCmdGit(t, f, "update-ref", "refs/heads/main", local)
	tree := actorCmdGit(t, f, "rev-parse", "HEAD^{tree}")
	parent := local
	for i := 0; i < 100; i++ {
		parent = actorCmdGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit-tree", tree, "-p", parent, "-m", "upstream")
	}
	base := parent
	actorCmdGit(t, f, "update-ref", "refs/remotes/origin/main", base)
	actorCmdGit(t, f, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	actorCmdGit(t, f, "switch", "spec/"+f.SpecID)
	// Move the fixture branch to the remote base without a working-tree reset.
	actorCmdGit(t, f, "switch", "--detach", base)
	actorCmdGit(t, f, "update-ref", "refs/heads/spec/"+f.SpecID, base)
	actorCmdGit(t, f, "switch", "spec/"+f.SpecID)
	subjectCLIWrite(t, f.Root, "feature.txt", "BINARY-SPEC-CHANGE\n")
	actorCmdGit(t, f, "add", ".")
	actorCmdGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "feature")
	sha := actorCmdGit(t, f, "rev-parse", "HEAD")
	f.Must(f.Store.WriteMetadata(f.Epic, map[string]any{"mindspec_fork_sha": base}))
	gate := f.Epic + ".final"
	step := gate + ".r1.lens"
	f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, kernel.GateRound{Round: 1, Subject: sha, SlotCount: 3})))
	f.Create(step, gate)
	f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: sha})))
	for id, r := range f.Fake.Records {
		r.Labels = []string{"mindspec", "spec:" + f.SpecID}
		f.Fake.Records[id] = r
	}
	store := actorCmdStore(t, f)
	out, code := actorCmdRun(t, f, bin, "brief", step)
	if code != 0 || len(out) >= 300*1024 || !strings.Contains(out, "Base: "+base) || !strings.Contains(out, "+BINARY-SPEC-CHANGE") || strings.Contains(out, "Base: "+local) {
		t.Fatalf("brief %d: %s", code, out)
	}
	// The CLI must fail, with the origin ref, when no fallback ref exists.
	r := f.Fake.Records[f.Epic]
	delete(r.Metadata, "mindspec_fork_sha")
	f.Fake.Records[r.ID] = r
	data, err := json.Marshal(f.Fake.Records)
	f.Must(err)
	f.Must(os.WriteFile(store, data, 0600))
	actorCmdGit(t, f, "update-ref", "-d", "refs/remotes/origin/main")
	out, code = actorCmdRun(t, f, bin, "brief", step)
	if code == 0 || !strings.Contains(out, "origin/main") {
		t.Fatalf("missing ref returned %d: %s", code, out)
	}
	config.ResetCache()
}
