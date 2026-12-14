package main

import (
	"encoding/json"
	"errors"
	"github.com/mrmaxsteel/mindspec/internal/validate/readiness"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/panel"
)

func TestS135FixHintNoComplete(t *testing.T) {
	lines := renderPanelNextBlock(panel.Decision{Action: panel.Block, Leg: panel.LegUnresolved}, tallyRecoveryFacts{Slug: "review", SpecID: "001-x", BeadID: "item-1", Gate: "bead"})
	text := strings.Join(lines, "\n")
	if !strings.Contains(text, "fix: run the verification commands in the approved plan") || strings.Contains(text, "mindspec complete") {
		t.Fatalf("wrong fix hint: %s", text)
	}
}
func TestS135ReadinessUnverified(t *testing.T) {
	f := newNextHonestyFixture(t)
	data, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	var store map[string]any
	if err := json.Unmarshal(data, &store); err != nil {
		t.Fatal(err)
	}
	store["fail_show"] = "epic-129.1"
	data, err = json.Marshal(store)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.path, data, 0600); err != nil {
		t.Fatal(err)
	}
	out, err := f.run(t, "--emit-only", "epic-129.1")
	if err == nil || !strings.Contains(err.Error(), "UNVERIFIED") || strings.Contains(out+err.Error(), "NOT READY") {
		t.Fatalf("store failure classified as not ready: %s %v", out, err)
	}
	withTestChdir(t, f.root)
	old := readyCheckEvaluateFn
	defer func() { readyCheckEvaluateFn = old }()
	readyCheckEvaluateFn = func(string, string) (*readiness.Report, error) { return nil, errors.New("store call failed") }
	out, err = kernelPanelRun(t, beadReadyCheckCmd, "epic-129.1")
	if err == nil || !strings.Contains(err.Error(), "UNVERIFIED") || strings.Contains(out+err.Error(), "NOT READY") {
		t.Fatalf("readiness store failure: %s %v", out, err)
	}
	brief, err := renderReadinessReview(next.BeadInfo{ID: "item-1", Description: "**Verification**\n- [ ] `go test ./internal/core/ -run TestWorks -v`\n\n**Acceptance Criteria**\nWorks."})
	if err != nil || strings.Contains(brief, "mindspec complete") || !strings.Contains(brief, "UNVERIFIED") || !strings.Contains(brief, "go test ./internal/core/ -run TestWorks -v") {
		t.Fatalf("wrong readiness brief: %s %v", brief, err)
	}
}
func TestS135BeadOverrideADR(t *testing.T) {
	f, _ := actorCmdFixture(t)
	withTestChdir(t, f.Root)
	s135Runner(t, f)
	out, err := kernelPanelRun(t, beadOverrideADRCmd, f.Items[0], "--reason", "intentional divergence")
	if err != nil || !strings.Contains(out, "Override reason recorded") {
		t.Fatalf("override: %s %v", out, err)
	}
	if f.State().Records[f.Items[0]].Metadata[kernel.KeyADROverride] != "intentional divergence" {
		t.Fatal("reason was not stored")
	}
	writes := f.Fake.Writes
	_, err = kernelPanelRun(t, beadOverrideADRCmd, f.Items[0], "--reason", "intentional divergence")
	f.Must(err)
	if writes != f.Fake.Writes {
		t.Fatal("retry wrote the reason again")
	}
	_, err = kernelPanelRun(t, beadOverrideADRCmd, f.Items[0], "--reason", " ")
	if err == nil || writes != f.Fake.Writes {
		t.Fatal("empty reason was accepted")
	}
}
func TestS135CheckOverrideNoWrite(t *testing.T) {
	bin := buildMindspecBinary(t)
	root := s133CLIFixture(t, "enforce", "pass")
	s133CLIWrite(t, root, ".mindspec/specs/999-check/plan.md", "---\nstatus: Approved\nadr_citations: []\n---\n")
	s133CLIGit(t, root, "add", ".mindspec/specs/999-check/plan.md")
	s133CLIGit(t, root, "commit", "-qm", "remove coverage")
	snapshot := func() string {
		tracker, err := os.ReadFile(filepath.Join(root, ".beads/tracker.json"))
		if err != nil {
			t.Fatal(err)
		}
		index, err := os.ReadFile(filepath.Join(root, ".git/index"))
		if err != nil {
			t.Fatal(err)
		}
		return string(tracker) + string(index) + s133CLIGit(t, root, "for-each-ref") + s133CLIGit(t, root, "status", "--porcelain")
	}
	shim, err := exec.LookPath("bd")
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(shim)
	if err != nil {
		t.Fatal(err)
	}
	attempts := filepath.Join(t.TempDir(), "writes")
	t.Setenv("S135_WRITES", attempts)
	script = []byte(strings.Replace(string(script), "*) echo", `*) echo write >> "$S135_WRITES"; echo`, 1))
	if err := os.WriteFile(shim, script, 0755); err != nil {
		t.Fatal(err)
	}
	before := snapshot()
	out, err := runBinary(t, bin, root, "complete", "bead-1", "--spec", "999-check", "--check")
	if err == nil || !strings.Contains(out, "adr-divergence") {
		t.Fatalf("negative control needs the override: %s %v", out, err)
	}
	out, err = runBinary(t, bin, root, "complete", "bead-1", "--spec", "999-check", "--check", "--override-adr", "intentional divergence")
	_, writeErr := os.Stat(attempts)
	if err != nil || !strings.Contains(out, "Content gates passed") || before != snapshot() || !os.IsNotExist(writeErr) {
		t.Fatalf("override check wrote state or failed: %s %v", out, err)
	}
}
