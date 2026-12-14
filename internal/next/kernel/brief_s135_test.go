package kernel_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/contextpack"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/tokenize"
)

func s135Chdir(t *testing.T, dir string) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(old); err != nil {
			t.Error(err)
		}
	})
}

func s135Git(t *testing.T, f *kerneltest.Fixture, args ...string) string {
	t.Helper()
	out, err := f.Command("git", args...)
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}
func s135Write(t *testing.T, path, value string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}
func s135Commit(t *testing.T, f *kerneltest.Fixture) string {
	t.Helper()
	s135Git(t, f, "add", ".")
	s135Git(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "fixture")
	return s135Git(t, f, "rev-parse", "HEAD")
}
func s135Final(t *testing.T, stale int, content string) (*kerneltest.Fixture, string, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	f := kerneltest.Enrolled(t, kerneltest.WithFake(true))
	for id, r := range f.Fake.Records {
		r.Labels = []string{"mindspec", "spec:" + f.SpecID}
		f.Fake.Records[id] = r
	}
	s135Write(t, filepath.Join(f.Root, ".mindspec", "config.yaml"), "enforcement:\n  panel_gate: false\n")
	s135Write(t, filepath.Join(f.SpecDir, "spec.md"), "# Spec\n\n## Requirements\nSPEC-TEXT-SENTINEL\n\n## Acceptance Criteria\n- [ ] Works.\n")
	for _, id := range f.Items {
		r := f.Fake.Records[id]
		r.Design = contextpack.RequirementsDesign(f.SpecDir, "SPEC-TEXT-SENTINEL")
		f.Fake.Records[id] = r
	}
	s135Commit(t, f)
	s135Git(t, f, "branch", "-M", "main")
	// The remote base has real changes absent from the local main branch.
	parent := s135Git(t, f, "rev-parse", "HEAD")
	tree := s135Git(t, f, "rev-parse", "HEAD^{tree}")
	for i := 0; i < stale; i++ {
		parent = s135Git(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit-tree", tree, "-p", parent, "-m", fmt.Sprintf("upstream %d", i))
	}
	// Include an upstream-only file, so a stale-main diff is detectably wrong.
	s135Git(t, f, "switch", "-c", "upstream", parent)
	s135Write(t, filepath.Join(f.Root, "upstream.txt"), "upstream-only-sentinel\n")
	base := s135Commit(t, f)
	s135Git(t, f, "update-ref", "refs/remotes/origin/main", base)
	s135Git(t, f, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	s135Git(t, f, "switch", "-c", "spec/"+f.SpecID, base)
	s135Write(t, filepath.Join(f.Root, "feature.txt"), content)
	subject := s135Commit(t, f)
	f.Must(f.Store.WriteMetadata(f.Epic, map[string]any{"mindspec_fork_sha": base}))
	gate := f.Epic + ".final"
	f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, kernel.GateRound{Round: 1, Subject: subject, SlotCount: 3})))
	lens := gate + ".r1.lens"
	f.Create(lens, gate)
	f.Must(f.Store.WriteMetadata(lens, kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: subject})))
	return f, base, subject
}
func TestS135FinalBriefBase(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, base, subject := s135Final(t, 99, "only-spec-change\n")
	if got := s135Git(t, f, "rev-list", "--count", "main..origin/main"); got != "100" {
		t.Fatal(got)
	}
	body, err := kernel.Brief(f.State(), f.Epic+".final.r1.lens")
	f.Must(err)
	if !strings.Contains(body, "Base: "+base) || !strings.Contains(body, "+only-spec-change") || strings.Contains(body, "upstream.txt") {
		t.Fatalf("wrong base/diff: %s", body)
	}
	if strings.Contains(body, "fallback") {
		t.Fatal("recorded base used fallback")
	}
	remoteNew := s135Git(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit-tree", subject+"^{tree}", "-p", subject, "-m", "advance remote")
	s135Git(t, f, "update-ref", "refs/remotes/origin/main", remoteNew)
	after, err := kernel.ReviewSlotBody(f.State(), f.Epic+".final")
	f.Must(err)
	if !strings.Contains(after, "Base: "+base) || !strings.Contains(after, "+only-spec-change") {
		t.Fatal(after)
	}
}
func TestS135FinalBriefBaseEqualsSubject(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, base, subject := s135Final(t, 0, "feature\n")
	s135RefuseFork(t, f, strings.ToUpper(subject), "recorded fork commit equals the reviewed subject")
	f.Must(f.Store.WriteMetadata(f.Epic, map[string]any{"mindspec_fork_sha": base}))
	body, err := kernel.ReviewSlotBody(f.State(), f.Epic+".final")
	f.Must(err)
	briefContains(t, body, "Base: "+base, "+feature")
}

func TestS135FinalBriefBaseNotAncestor(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, base, _ := s135Final(t, 0, "feature\n")
	side := s135Git(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit-tree", base+"^{tree}", "-p", base, "-m", "side branch")
	s135RefuseFork(t, f, side, "recorded fork commit is not an ancestor of the reviewed subject")
}

func s135RefuseFork(t *testing.T, f *kerneltest.Fixture, base, reason string) {
	t.Helper()
	f.Must(f.Store.WriteMetadata(f.Epic, map[string]any{"mindspec_fork_sha": base}))
	before := kerneltest.Snapshot(t, f)
	for name, render := range map[string]func() (string, error){
		"Brief":          func() (string, error) { return kernel.Brief(f.State(), f.Epic+".final.r1.lens") },
		"ReviewSlotBody": func() (string, error) { return kernel.ReviewSlotBody(f.State(), f.Epic+".final") },
	} {
		t.Run(name, func(t *testing.T) {
			body, err := render()
			if err == nil {
				t.Fatalf("invalid recorded fork accepted: %s", base)
			}
			if body != "" || !strings.Contains(err.Error(), reason) || !strings.Contains(err.Error(), "recovery: bd update '"+f.Epic+"' --set-metadata mindspec_fork_sha=") {
				t.Fatalf("wrong fork refusal: body=%q error=%v", body, err)
			}
		})
	}
	if before != kerneltest.Snapshot(t, f) {
		t.Fatal("fork refusal wrote state")
	}
}

func TestS135FinalBriefFallback(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, base, _ := s135Final(t, 0, "feature\n")
	r := f.Fake.Records[f.Epic]
	delete(r.Metadata, "mindspec_fork_sha")
	f.Fake.Records[r.ID] = r
	s135Git(t, f, "update-ref", "refs/remotes/origin/develop", base)
	s135Git(t, f, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/develop")
	body, err := kernel.Brief(f.State(), f.Epic+".final.r1.lens")
	f.Must(err)
	if !strings.Contains(body, "Base: "+base) || !strings.Contains(body, "Base fallback: merge-base refs/remotes/origin/develop") || strings.Contains(body, "upstream.txt") {
		t.Fatal(body)
	}
}
func TestS135FinalBriefNoRef(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, branch := range []string{"main", "develop"} {
		t.Run(branch, func(t *testing.T) { s135MissingRef(t, branch) })
	}
}

func s135MissingRef(t *testing.T, branch string) {
	f, base, _ := s135Final(t, 0, "feature\n")
	r := f.Fake.Records[f.Epic]
	delete(r.Metadata, "mindspec_fork_sha")
	f.Fake.Records[r.ID] = r
	s135Git(t, f, "update-ref", "-d", "refs/remotes/origin/main")
	s135Git(t, f, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/"+branch)
	remote := filepath.Join(t.TempDir(), "remote.git")
	s135Git(t, f, "clone", "--bare", "--no-hardlinks", f.Root, remote)
	s135Git(t, f, "--git-dir="+remote, "update-ref", "refs/heads/"+branch, base)
	s135Git(t, f, "--git-dir="+remote, "symbolic-ref", "HEAD", "refs/heads/"+branch)
	s135Git(t, f, "remote", "add", "origin", remote)
	_, err := kernel.Brief(f.State(), f.Epic+".final.r1.lens")
	if err == nil || !strings.Contains(err.Error(), "origin/"+branch) {
		t.Fatalf("missing ref accepted: %v", err)
	}
	_, recovery, _ := strings.Cut(err.Error(), "\nrecovery: ")
	s135ApplyForkRecovery(t, f, recovery, base)
	_, err = kernel.Brief(f.State(), f.Epic+".final.r1.lens")
	f.Must(err)
}

func TestS135FinalBriefShallowRecovery(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, base, _ := s135Final(t, 0, "feature\n")
	clone := filepath.Join(t.TempDir(), "shallow")
	s135Git(t, f, "update-ref", "refs/heads/main", base)
	s135Git(t, f, "clone", "--depth", "1", "--no-single-branch", "file://"+filepath.ToSlash(f.Root), clone)
	f.Root, f.SpecDir = clone, filepath.Join(clone, ".mindspec", "specs", f.SpecID)
	s135Git(t, f, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	s := f.State()
	s.Root, s.SpecDir = f.Root, f.SpecDir
	delete(s.Records[s.Epic].Metadata, "mindspec_fork_sha")
	if got := s135Git(t, f, "rev-parse", "--is-shallow-repository"); got != "true" {
		t.Fatal(got)
	}
	_, err := kernel.ReviewSlotBody(s, f.Epic+".final")
	if err == nil || !strings.Contains(err.Error(), "history is shallow") {
		t.Fatalf("wrong shallow refusal: %v", err)
	}
	_, recovery, _ := strings.Cut(err.Error(), "\nrecovery: ")
	if recovery != "git fetch --unshallow origin" {
		t.Fatal(recovery)
	}
	_, err = f.Command("sh", "-c", recovery)
	f.Must(err)
	body, err := kernel.ReviewSlotBody(s, f.Epic+".final")
	f.Must(err)
	briefContains(t, body, "Base: "+base, "+feature")
}

func TestS135FinalBriefUnrelatedRecovery(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, base, subject := s135Final(t, 0, "feature\n")
	s135Git(t, f, "switch", "--orphan", "unrelated")
	s135Write(t, filepath.Join(f.Root, "unrelated.txt"), "other history\n")
	orphan := s135Commit(t, f)
	s135Git(t, f, "switch", "spec/"+f.SpecID)
	s135Git(t, f, "update-ref", "refs/remotes/origin/main", orphan)
	s := f.State()
	delete(s.Records[s.Epic].Metadata, "mindspec_fork_sha")
	_, err := kernel.ReviewSlotBody(s, f.Epic+".final")
	if err == nil || !strings.Contains(err.Error(), "origin/main and subject "+subject+" share no history") {
		t.Fatalf("wrong unrelated refusal: %v", err)
	}
	_, recovery, _ := strings.Cut(err.Error(), "\nrecovery: ")
	if strings.Contains(recovery, "fetch") || !strings.Contains(recovery, "strict ancestor") {
		t.Fatal(recovery)
	}
	s135ApplyForkRecovery(t, f, recovery, base)
	body, err := kernel.ReviewSlotBody(f.State(), f.Epic+".final")
	f.Must(err)
	briefContains(t, body, "Base: "+base, "+feature")
}

func s135ApplyForkRecovery(t *testing.T, f *kerneltest.Fixture, recovery, base string) {
	t.Helper()
	_, command, _ := strings.Cut(recovery, "; run ")
	want := "bd update '" + f.Epic + "' --set-metadata mindspec_fork_sha='<strict-ancestor-commit>'"
	if command != want {
		t.Fatalf("wrong fork command: %s", recovery)
	}
	command = strings.ReplaceAll(command, "<strict-ancestor-commit>", base)
	_, value, _ := strings.Cut(command, "mindspec_fork_sha='")
	// Apply the printed field and value to the isolated store, without a real CLI.
	f.Must(f.Store.WriteMetadata(f.Epic, map[string]any{"mindspec_fork_sha": strings.TrimSuffix(value, "'")}))
}
func TestS135FinalBriefFallbackContainsSubject(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, _, subject := s135Final(t, 0, "feature\n")
	r := f.Fake.Records[f.Epic]
	delete(r.Metadata, "mindspec_fork_sha")
	f.Fake.Records[r.ID] = r
	child := s135Git(t, f, "-c", "user.name=K", "-c", "user.email=k@example.invalid", "commit-tree", subject+"^{tree}", "-p", subject, "-m", "landed")
	s135Git(t, f, "update-ref", "refs/remotes/origin/main", child)
	for _, render := range []func() (string, error){
		func() (string, error) { return kernel.Brief(f.State(), f.Epic+".final.r1.lens") },
		func() (string, error) { return kernel.ReviewSlotBody(f.State(), f.Epic+".final") },
	} {
		body, err := render()
		if err == nil || body != "" || !strings.Contains(err.Error(), "origin/main") || !strings.Contains(err.Error(), subject) {
			t.Fatalf("fallback must refuse with ref and subject: body=%q error=%v", body, err)
		}
	}
}

func TestS135FinalBriefRecovery(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, base, subject := s135Final(t, 0, "feature\n")
	for _, contains := range []bool{false, true} {
		if contains {
			child := s135Git(t, f, "-c", "user.name=K", "-c", "user.email=k@example.invalid", "commit-tree", subject+"^{tree}", "-p", subject, "-m", "landed")
			s135Git(t, f, "update-ref", "refs/remotes/origin/main", child)
		}
		f.Must(f.Store.WriteMetadata(f.Epic, map[string]any{"mindspec_fork_sha": subject}))
		_, err := kernel.ReviewSlotBody(f.State(), f.Epic+".final")
		if err == nil {
			t.Fatal("equal base accepted")
		}
		_, recovery, ok := strings.Cut(err.Error(), "\nrecovery: ")
		if !ok {
			t.Fatal(err)
		}
		if contains {
			s135ApplyForkRecovery(t, f, recovery, base)
		} else {
			want := "bd update '" + f.Epic + "' --set-metadata mindspec_fork_sha='" + base + "'"
			if recovery != want {
				t.Fatalf("wrong recovery: %s", recovery)
			}
			// Apply the printed metadata update through the isolated store.
			base = strings.TrimSuffix(strings.TrimPrefix(recovery, "bd update '"+f.Epic+"' --set-metadata mindspec_fork_sha='"), "'")
		}
		f.Must(f.Store.WriteMetadata(f.Epic, map[string]any{"mindspec_fork_sha": base}))
		body, err := kernel.ReviewSlotBody(f.State(), f.Epic+".final")
		f.Must(err)
		briefContains(t, body, "Base: "+base, "+feature")
	}
}

func TestS135FinalBriefCap(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, base, subject := s135Final(t, 0, strings.Repeat("LARGE-DIFF-SENTINEL\n", 16000))
	for _, render := range []func() (string, error){func() (string, error) { return kernel.Brief(f.State(), f.Epic+".final.r1.lens") }, func() (string, error) { return kernel.ReviewSlotBody(f.State(), f.Epic+".final") }} {
		body, err := render()
		f.Must(err)
		if len(body) >= 300*1024 || strings.Contains(body, "LARGE-DIFF-SENTINEL") || !strings.Contains(body, "16000\\t0\\tfeature.txt") || !strings.Contains(body, "git diff '"+base+".."+subject+"' -- 'feature.txt'") {
			t.Fatalf("uncapped brief (%d): %.1800s", len(body), body)
		}
	}
}
func TestS135FinalBriefNoInline(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, _, _ := s135Final(t, 0, "feature\n")
	for _, id := range f.Items {
		r := f.Fake.Records[id]
		r.Description = "DESCRIPTION-SENTINEL"
		f.Fake.Records[id] = r
	}
	body, err := kernel.ReviewSlotBody(f.State(), f.Epic+".final")
	f.Must(err)
	if strings.Contains(body, "DESCRIPTION-SENTINEL") || strings.Contains(body, "SPEC-TEXT-SENTINEL") {
		t.Fatal(body)
	}
	for i, id := range f.Items {
		if !strings.Contains(body, "Work item: "+id) || !strings.Contains(body, fmt.Sprintf("plan.md#bead-%d-item-%d", i+1, i+1)) {
			t.Fatal(body)
		}
	}
}
func TestS135DescriptionFence(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, _, _ := s135Final(t, 0, "feature\n")
	id := f.Items[0]
	r := f.Fake.Records[id]
	r.Description = "first line\nsecond line\x1b\n```\nlast line"
	f.Fake.Records[id] = r
	gate := id + ".review"
	subject := s135Git(t, f, "rev-parse", "HEAD")
	f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, kernel.GateRound{Round: 1, Subject: subject, Paths: []string{"feature.txt"}})))
	body, err := kernel.ReviewSlotBody(f.State(), gate)
	f.Must(err)
	if !strings.Contains(body, "Context:\n```` text\nfirst line\n\"second line\\x1b\"\n```\nlast line\n````\n") || strings.ContainsRune(body, '\x1b') {
		t.Fatal(body)
	}
}
func TestS135RequirementsDigest(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, _, _ := s135Final(t, 0, "feature\n")
	requirements := strings.Repeat("requirement at tip\n", 6000)
	s135Write(t, filepath.Join(f.SpecDir, "spec.md"), "## Requirements\n\n"+requirements+"\n## Acceptance Criteria\n- Works.\n")
	s135Commit(t, f)
	design := contextpack.RequirementsDesign(f.SpecDir, strings.TrimSpace(requirements))
	r := f.Fake.Records[f.Items[0]]
	r.Design = design
	f.Fake.Records[r.ID] = r
	s135Chdir(t, f.Root)
	t.Cleanup(contextpack.SetBeadShowForTest(f.Fake.Run))
	// A dirty file must not replace the committed requirements.
	s135Write(t, filepath.Join(f.SpecDir, "spec.md"), "## Requirements\nDIRTY-SENTINEL\n")
	body, err := contextpack.RenderBeadContext(r.ID)
	f.Must(err)
	if !strings.Contains(body, strings.TrimSpace(requirements)) || strings.Contains(body, "DIRTY-SENTINEL") {
		t.Fatal("did not render branch tip")
	}
	if _, err := contextpack.BuildBead(r.ID, 1000000, tokenize.Approx{}); err != nil {
		t.Fatal(err)
	}
	gate := r.ID + ".review"
	f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, kernel.GateRound{Round: 1, Paths: []string{"feature.txt"}})))
	body, err = kernel.ReviewSlotBody(f.State(), gate)
	f.Must(err)
	if !strings.Contains(body, "requirement at tip") {
		t.Fatal("gate omitted requirements")
	}
	s135Commit(t, f)
	for _, render := range []func() error{func() error { _, err := contextpack.RenderBeadContext(r.ID); return err }, func() error { _, err := contextpack.BuildBead(r.ID, 1000000, tokenize.Approx{}); return err }, func() error { _, err := kernel.ReviewSlotBody(f.State(), gate); return err }} {
		err := render()
		if err == nil || !strings.Contains(err.Error(), "recovery: mindspec repair requirements-digest "+f.SpecID) {
			t.Fatalf("changed requirements accepted: %v", err)
		}
	}
	// Check the marker is structured and bounded, without inlined requirements.
	if len(design) > 2048 || !json.Valid([]byte(strings.TrimPrefix(strings.Split(design, "\n")[2], "Requirements reference: "))) {
		t.Fatal(design)
	}
}

func s135CheckCappedBriefs(t *testing.T, f *kerneltest.Fixture, base, subject string) {
	t.Helper()
	for name, render := range map[string]func() (string, error){
		"Brief":          func() (string, error) { return kernel.Brief(f.State(), f.Epic+".final.r1.lens") },
		"ReviewSlotBody": func() (string, error) { return kernel.ReviewSlotBody(f.State(), f.Epic+".final") },
	} {
		t.Run(name, func(t *testing.T) {
			body, err := render()
			f.Must(err)
			t.Logf("brief bytes=%d", len(body))
			if len(body) >= 300*1024 || strings.Contains(body, "Diff text:") || !strings.Contains(body, "Diff exceeds the inline limit.") {
				t.Fatalf("diff cap failed: brief bytes=%d, inline=%v", len(body), strings.Contains(body, "Diff text:"))
			}
			command := "git diff --name-only '" + base + ".." + subject + "' --"
			if !strings.Contains(body, command) {
				t.Fatalf("missing full path command %q", command)
			}
		})
	}
}

func TestS135FinalBriefCapEscaped(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, base, subject := s135Final(t, 0, strings.Repeat("\t\"\\", 80000)+"\n")
	raw, err := f.Command("git", "diff", "--no-ext-diff", "--no-textconv", "--no-renames", base+".."+subject, "--", "feature.txt")
	f.Must(err)
	if len(raw) >= 256*1024 || len(termsafe.Escape(string(raw))) <= 256*1024 {
		t.Fatalf("fixture does not cross the escaped cap: raw=%d", len(raw))
	}
	s135CheckCappedBriefs(t, f, base, subject)
}

func TestS135FinalBriefCapPaths(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, base, _ := s135Final(t, 0, "feature\n")
	for i := 0; i < 1500; i++ {
		name := fmt.Sprintf("%04d-%s.txt", i, strings.Repeat("p", 210))
		s135Write(t, filepath.Join(f.Root, name), "line\n")
	}
	subject := s135Commit(t, f)
	gate := f.Epic + ".final"
	f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, kernel.GateRound{Round: 1, Subject: subject})))
	f.Must(f.Store.WriteMetadata(gate+".r1.lens", kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: subject})))
	stats := s135Git(t, f, "diff", "--numstat", base+".."+subject)
	if len(stats) <= 300*1024 {
		t.Fatalf("fixture path list is too small: %d", len(stats))
	}
	s135CheckCappedBriefs(t, f, base, subject)
	body, err := kernel.ReviewSlotBody(f.State(), gate)
	f.Must(err)
	lines := strings.Split(stats, "\n")
	shown := 0
	for _, line := range lines {
		if strings.Contains(body, termsafe.Escape(line)+"\n") {
			shown++
		}
	}
	if shown == 0 || shown == len(lines) || !strings.Contains(body, fmt.Sprintf("%d paths omitted.", len(lines)-shown)) {
		t.Fatalf("wrong omitted count: total=%d shown=%d", len(lines), shown)
	}
	if !strings.Contains(body, "Read the diff with:\ngit diff '"+base+".."+subject+"' --\n") {
		t.Fatal("missing bounded full diff command")
	}
}

// Each candidate must resolve to a commit before the brief uses it.
func TestS135FinalBriefDefaultCandidates(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, state := range []string{"dangling-head", "no-head-trunk", "tree-head", "master-only", "tree-main-recovery"} {
		t.Run(state, func(t *testing.T) {
			f, base, _ := s135Final(t, 0, "feature\n")
			s := f.State()
			delete(s.Records[s.Epic].Metadata, "mindspec_fork_sha")
			ref := "refs/remotes/origin/main"
			switch state {
			case "dangling-head":
				s135Git(t, f, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/master")
			case "tree-head":
				tree := s135Git(t, f, "rev-parse", base+"^{tree}")
				s135Git(t, f, "update-ref", "refs/remotes/origin/develop", tree)
				s135Git(t, f, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/develop")
			case "master-only":
				s135Git(t, f, "update-ref", "refs/remotes/origin/master", base)
				s135Git(t, f, "update-ref", "-d", "refs/remotes/origin/main")
				ref = "refs/remotes/origin/master"
			case "no-head-trunk", "tree-main-recovery":
				branch := "trunk"
				if state == "tree-main-recovery" {
					branch = "main"
				}
				remote := filepath.Join(t.TempDir(), "remote.git")
				s135Git(t, f, "clone", "--bare", "--no-hardlinks", f.Root, remote)
				s135Git(t, f, "--git-dir="+remote, "update-ref", "refs/heads/"+branch, base)
				s135Git(t, f, "--git-dir="+remote, "symbolic-ref", "HEAD", "refs/heads/"+branch)
				if branch == "trunk" {
					s135Git(t, f, "--git-dir="+remote, "update-ref", "-d", "refs/heads/main")
				}
				s135Git(t, f, "remote", "add", "origin", remote)
				s135Git(t, f, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
				s135Git(t, f, "update-ref", "-d", "refs/remotes/origin/main")
				if state == "tree-main-recovery" {
					tree := s135Git(t, f, "rev-parse", base+"^{tree}")
					s135Git(t, f, "update-ref", "refs/remotes/origin/main", tree)
				}
				_, before := kernel.ReviewSlotBody(s, f.Epic+".final")
				if before == nil {
					t.Fatal("missing default refs accepted")
				}
				_, recovery, ok := strings.Cut(before.Error(), "\nrecovery: ")
				if !ok {
					t.Fatal(before)
				}
				s135ApplyForkRecovery(t, f, recovery, base)
				s = f.State()
				ref = ""
			}
			body, err := kernel.ReviewSlotBody(s, f.Epic+".final")
			f.Must(err)
			briefContains(t, body, "Base: "+base, "+feature")
			if ref != "" {
				briefContains(t, body, "Base fallback: merge-base "+ref)
			} else if strings.Contains(body, "Base fallback:") {
				t.Fatal("recorded fork used fallback")
			}
		})
	}
}

func TestS135BriefClaimRecovery(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, state := range []string{"invalid-lease", "empty-lease", "no-passed-claim"} {
		t.Run(state, func(t *testing.T) {
			f, base, subject := s135Final(t, 0, "feature\n")
			item := f.Items[0]
			id := item + ".impl.a1"
			f.Create(id, item)
			f.Must(f.Store.WriteReceipt(id, kernel.Receipt{Kind: "passed", Retally: "fixture"}))
			f.Must(f.Store.SetStatusIf(id, "open", "closed"))
			var lease any = kernel.LeaseRecord{}
			if state == "invalid-lease" {
				lease = "invalid"
			}
			f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyLease, lease)))
			if state == "no-passed-claim" {
				f.Must(f.Store.SetStatusIf(id, "closed", "open"))
			}
			gate := item + ".review"
			f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, kernel.GateRound{Round: 1, Subject: subject})))
			_, err := kernel.ReviewSlotBody(f.State(), gate)
			if err == nil || !strings.Contains(err.Error(), "recovery: restore the passed implementation claim and its original lease for work item '"+item+"'; no command can recover the original lease") {
				t.Fatalf("claim refusal has no repair: %v", err)
			}
			// Restore the original claim and lease as the recovery directs.
			f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyLease, kernel.LeaseRecord{ClaimBase: base})))
			if state == "no-passed-claim" {
				f.Must(f.Store.SetStatusIf(id, "open", "closed"))
			}
			body, err := kernel.ReviewSlotBody(f.State(), gate)
			f.Must(err)
			briefContains(t, body, "feature.txt")
		})
	}
}

func TestS135RequirementsLegacyKernel(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, branch := range []bool{false, true} {
		for _, design := range []string{"", "## Requirements\nLegacy text"} {
			t.Run(fmt.Sprintf("branch=%t/empty=%t", branch, design == ""), func(t *testing.T) {
				f, _, _ := s135Final(t, 0, "feature\n")
				if !branch {
					s135Git(t, f, "update-ref", "-d", "refs/heads/spec/"+f.SpecID)
				}
				r := f.Fake.Records[f.Items[0]]
				r.Design = design
				f.Fake.Records[r.ID] = r
				gate := r.ID + ".review"
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, kernel.GateRound{Round: 1, Paths: []string{"feature.txt"}})))
				body, err := kernel.ReviewSlotBody(f.State(), gate)
				if branch {
					if err == nil || !strings.Contains(err.Error(), "recovery: mindspec repair requirements-digest "+f.SpecID) {
						t.Fatalf("unrecorded requirements accepted: %v", err)
					}
				} else if err != nil || !strings.Contains(body, design) {
					t.Fatalf("legacy kernel brief: %q %v", body, err)
				}
			})
		}
	}
}

func TestS135FinalBriefNoOriginRecovery(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, remote := range []string{"absent", "empty"} {
		t.Run(remote, func(t *testing.T) {
			f, base, _ := s135Final(t, 0, "feature\n")
			if remote == "empty" {
				dir := filepath.Join(t.TempDir(), "remote.git")
				s135Git(t, f, "init", "--bare", "-q", dir)
				s135Git(t, f, "remote", "add", "origin", dir)
			}
			s135Git(t, f, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
			s135Git(t, f, "update-ref", "-d", "refs/remotes/origin/main")
			s := f.State()
			delete(s.Records[s.Epic].Metadata, "mindspec_fork_sha")
			_, err := kernel.ReviewSlotBody(s, f.Epic+".final")
			if err == nil || !strings.Contains(err.Error(), "refs/remotes/origin/main, refs/remotes/origin/master") {
				t.Fatalf("missing origin accepted: %v", err)
			}
			_, recovery, ok := strings.Cut(err.Error(), "\nrecovery: ")
			if !ok {
				t.Fatalf("no fork recovery: %v", err)
			}
			s135ApplyForkRecovery(t, f, recovery, base)
			body, err := kernel.ReviewSlotBody(f.State(), f.Epic+".final")
			f.Must(err)
			briefContains(t, body, "Base: "+base, "+feature")
		})
	}
}

func TestS135RequirementsBranchTagCollision(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, _, _ := s135Final(t, 0, "feature\n")
	s135Git(t, f, "tag", "spec/"+f.SpecID)
	s135Write(t, filepath.Join(f.SpecDir, "spec.md"), "## Requirements\nCHANGED-BRANCH-REQUIREMENT\n")
	s135Commit(t, f)
	r := f.Fake.Records[f.Items[0]]
	gate := r.ID + ".review"
	f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, kernel.GateRound{Round: 1, Paths: []string{"feature.txt"}})))
	for name, render := range map[string]func() (string, error){
		"digest": func() (string, error) { return contextpack.ResolveRequirements(f.Root, f.SpecID, r.Design) },
		"brief":  func() (string, error) { return kernel.ReviewSlotBody(f.State(), gate) },
	} {
		t.Run(name, func(t *testing.T) {
			body, err := render()
			if err == nil || body != "" || !strings.Contains(err.Error(), "recovery: mindspec repair requirements-digest "+f.SpecID) {
				t.Fatalf("stale tagged requirements accepted: body=%q error=%v", body, err)
			}
		})
	}
}

func TestS135FinalBriefRemoteTagCollision(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, branch := range []string{"main", "master", "develop"} {
		t.Run(branch, func(t *testing.T) {
			f, base, subject := s135Final(t, 0, "feature\n")
			ref := "refs/remotes/origin/" + branch
			s135Git(t, f, "update-ref", ref, base)
			s135Git(t, f, "symbolic-ref", "--delete", "refs/remotes/origin/HEAD")
			if branch == "develop" {
				s135Git(t, f, "symbolic-ref", "refs/remotes/origin/HEAD", ref)
			} else if branch == "master" {
				s135Git(t, f, "update-ref", "-d", "refs/remotes/origin/main")
			}
			s135Git(t, f, "tag", "origin/"+branch, "main")
			s := f.State()
			delete(s.Records[s.Epic].Metadata, "mindspec_fork_sha")
			body, err := kernel.ReviewSlotBody(s, f.Epic+".final")
			f.Must(err)
			if !strings.Contains(body, "Base: "+base) || strings.Contains(body, "upstream.txt") {
				t.Fatalf("brief used the tag: %s", body)
			}
			f.Must(f.Store.WriteMetadata(f.Epic, map[string]any{"mindspec_fork_sha": subject}))
			_, err = kernel.ReviewSlotBody(f.State(), f.Epic+".final")
			if err == nil || !strings.Contains(err.Error(), "recovery: bd update '"+f.Epic+"' --set-metadata mindspec_fork_sha='"+base+"'") {
				t.Fatalf("recovery used the tag: %v", err)
			}
		})
	}
}
