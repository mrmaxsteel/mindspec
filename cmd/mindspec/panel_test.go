package main

// panel_test.go: tests for `mindspec panel create | verify | tally` (spec
// 110 Bead 4).

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/bead"
	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/gitutil"
	"github.com/mrmaxsteel/mindspec/internal/guard"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
	"github.com/spf13/cobra"
)

// --- shared fixture helpers -------------------------------------------------

// ptrStr is a tiny helper for *string panel fields.
func ptrStr(s string) *string { return &s }

// mkPanelTestRoot creates a fresh `.mindspec`-marked workspace root
// (findRoot's marker) with an optional config.yaml body.
func mkPanelTestRoot(t *testing.T, configYAML string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".mindspec"), 0o755); err != nil {
		t.Fatalf("mkdir .mindspec: %v", err)
	}
	if configYAML != "" {
		if err := os.WriteFile(filepath.Join(root, ".mindspec", "config.yaml"), []byte(configYAML), 0o644); err != nil {
			t.Fatalf("write config.yaml: %v", err)
		}
	}
	return root
}

// writePanelFixture writes root/review/<slug>/panel.json directly (the
// repo-root convention `panel create` and `panel.Scan` use on a non-flat
// tree), for tests that need a pre-registered panel without going through
// `panel create` itself.
func writePanelFixture(t *testing.T, root, slug string, p panel.Panel) string {
	t.Helper()
	dir := filepath.Join(root, "review", slug)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal panel: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, panel.FileName), data, 0o644); err != nil {
		t.Fatalf("write panel.json: %v", err)
	}
	return dir
}

// snapshotTree walks root and returns every relative path found, for a
// before/after "wrote nothing" comparison.
func snapshotTree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(root, func(path string, _ os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		out = append(out, rel)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return out
}

// resetPanelCreateFlags resets panelCreateCmd's flags to their defaults
// (and clears Changed) before a subtest runs. cobra flags live on the
// package-level command and are NOT reset between Execute() calls, so a
// value set by one t.Run — e.g. a --bead containing a control byte —
// otherwise persists into the next subtest's Execute() and can produce a
// false-positive rejection attributed to the wrong flag.
//
// Spec 127 final review (found while discharging S2-1's `-shuffle`
// obligation): it also RESTORES the defaults when the calling test ends.
// Resetting only on the way IN leaves the shared singleton dirty on the
// way OUT, so a test that runs `panel create ... --round 2` silently
// changes the flag state every LATER test in the package executes under —
// TestPanelCreate_StampsResolversAndCoBumpsRoundSHA reads `round` at its
// default and FAILS under `-shuffle` when it happens to run after one.
// Same shared-mutable-singleton class as S2-1 itself, one flag set over.
func resetPanelCreateFlags(t *testing.T) {
	originalRead := fileAtRefForPanelBriefFn
	fileAtRefForPanelBriefFn = func(_, _, _ string) ([]byte, bool, error) {
		return nil, false, nil
	}
	t.Cleanup(func() { fileAtRefForPanelBriefFn = originalRead })
	original := lsTreeForPanelFn
	lsTreeForPanelFn = func(_, _ string) (string, error) {
		spec, _ := panelCreateCmd.Flags().GetString("spec")
		var listing strings.Builder
		for _, specs := range []string{".mindspec/specs", ".mindspec/docs/specs", "docs/specs"} {
			fmt.Fprintf(&listing, "100644 blob abc123\t%s/%s/context.md\n", specs, spec)
		}
		return listing.String(), nil
	}
	t.Cleanup(func() { lsTreeForPanelFn = original })
	t.Helper()
	restore := func() {
		for _, name := range []string{"spec", "target", "bead", "round", "gate", "reviewers", "reviewer", "brief-file"} {
			if f := panelCreateCmd.Flags().Lookup(name); f != nil {
				if name == "reviewer" {
					value, ok := f.Value.(interface{ Replace([]string) error })
					if !ok {
						t.Fatal("reviewer flag is not a slice")
					}
					if err := value.Replace(nil); err != nil {
						t.Fatal(err)
					}
				} else {
					_ = f.Value.Set(f.DefValue)
				}
				f.Changed = false
			}
		}
	}
	restore()
	t.Cleanup(restore)
}

// stubWorktreeListEmpty points panelWorktreeListFn at a stub returning no
// entries, so `panel verify`/`panel tally` never spawn a real `bd`
// subprocess in tests. Restored via t.Cleanup.
func stubWorktreeListEmpty(t *testing.T) {
	t.Helper()
	orig := panelWorktreeListFn
	panelWorktreeListFn = func() ([]bead.WorktreeListEntry, error) { return nil, nil }
	t.Cleanup(func() { panelWorktreeListFn = orig })
}

// buildResult constructs a *panel.Result fixture: `approves` APPROVE
// verdicts, `rejects` REJECT verdicts, and enough REQUEST_CHANGES
// verdicts appended to reach `total` — so completeness can be tuned
// independently of the approve/reject counts (e.g. a sub-threshold row
// needs Approves < threshold while still being COMPLETE). Mirrors
// internal/panel/panel_decision_test.go's own `result` helper, rebuilt
// here over exported fields only (cmd/mindspec is a different package).
func buildResult(p *panel.Panel, approves, rejects, total, round int, hardBlocks []string) *panel.Result {
	r := &panel.Result{
		Dir: "/wt/review/demo", Panel: p, LatestRound: round,
		Approves: approves, Rejects: rejects, HardBlocks: hardBlocks,
	}
	idx := 0
	add := func(verdict string) {
		r.Verdicts = append(r.Verdicts, panel.Verdict{
			File: fmt.Sprintf("slot%d-round-%d.json", idx, round), Slot: fmt.Sprintf("slot%d", idx),
			Round: round, Verdict: verdict,
		})
		idx++
	}
	for i := 0; i < approves; i++ {
		add(panel.VerdictApprove)
	}
	for i := 0; i < rejects; i++ {
		add(panel.VerdictReject)
	}
	for idx < total {
		add(panel.VerdictRequestChanges)
	}
	if p != nil && round > 0 {
		r.RoundMismatch = p.Round != round
	}
	return r
}

// --- TestPanelCreate_StampsResolversAndCoBumpsRoundSHA ----------------------

func TestPanelCreate_StampsResolversAndCoBumpsRoundSHA(t *testing.T) {
	cfgYAML := "panel:\n  runners: [{family: claude, kind: harness}, {family: codex, kind: harness}]\n  reviewers:\n    - family: claude\n      count: 2\n    - family: codex\n      count: 1\n  approve_threshold: \"2\"\n"
	root := mkPanelTestRoot(t, cfgYAML)
	withTestChdir(t, root)
	config.ResetCache()
	t.Cleanup(config.ResetCache)
	// panelCreateCmd's flags are a package-level singleton shared by every
	// test in this package; reset on entry (and, via resetPanelCreateFlags'
	// own cleanup, on exit) so this test reads `round` at its default
	// regardless of execution order.
	resetPanelCreateFlags(t)

	origRevParse := revParseForPanelFn
	t.Cleanup(func() { revParseForPanelFn = origRevParse })

	beadID := "mindspec-x.1"
	sha1 := "aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111"
	revParseForPanelFn = func(string, string) (string, error) { return sha1, nil }

	runPanel := func(args ...string) (string, error) {
		var stdout, stderr bytes.Buffer
		rootCmd.SetOut(&stdout)
		rootCmd.SetErr(&stderr)
		rootCmd.SetArgs(append([]string{"panel"}, args...))
		err := rootCmd.Execute()
		return stdout.String() + stderr.String(), err
	}

	if out, err := runPanel("create", "demo", "--spec", "110-test", "--target", "bead/"+beadID, "--gate", "bead", "--bead", beadID); err != nil {
		t.Fatalf("panel create (round 1): %v\noutput=%s", err, out)
	}

	dir := filepath.Join(root, "review", "demo")
	data, err := os.ReadFile(filepath.Join(dir, panel.FileName))
	if err != nil {
		t.Fatalf("read panel.json: %v", err)
	}
	var got panel.Panel
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal panel.json: %v", err)
	}
	if got.ExpectedReviewers != 3 {
		t.Errorf("expected_reviewers = %d, want 3 (from the config resolver)", got.ExpectedReviewers)
	}
	if got.ApproveThresholdExpr != "" {
		t.Errorf("approve_threshold = %q, want no threshold", got.ApproveThresholdExpr)
	}
	if got.ReviewedHeadSHA != sha1 {
		t.Errorf("reviewed_head_sha = %q, want %q", got.ReviewedHeadSHA, sha1)
	}
	if got.Round != 1 {
		t.Errorf("round = %d, want 1", got.Round)
	}
	if got.BeadID == nil || *got.BeadID != beadID {
		t.Errorf("bead_id = %v, want %q", got.BeadID, beadID)
	}

	brief1, err := os.ReadFile(filepath.Join(dir, "BRIEF.md"))
	if err != nil {
		t.Fatalf("read BRIEF.md: %v", err)
	}
	if !strings.Contains(string(brief1), sha1) {
		t.Fatalf("BRIEF.md missing round-1 SHA %s:\n%s", sha1, brief1)
	}

	// Seed a prior-round verdict file and remember the skill-authored body
	// (everything the header splice must never touch).
	verdictBody := `{"verdict":"APPROVE"}`
	if err := os.WriteFile(filepath.Join(dir, "R1-round-1.json"), []byte(verdictBody), 0o644); err != nil {
		t.Fatalf("seed verdict file: %v", err)
	}
	bodyMarker := "<!-- TODO(skill): one-paragraph summary"
	if !strings.Contains(string(brief1), bodyMarker) {
		t.Fatalf("fixture assumption broken: BRIEF.md has no skill-authored stub body to protect:\n%s", brief1)
	}

	sha2 := "bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222"
	revParseForPanelFn = func(string, string) (string, error) { return sha2, nil }
	if out, err := runPanel("create", "demo", "--spec", "110-test", "--target", "bead/"+beadID, "--gate", "bead", "--bead", beadID, "--round", "2"); err != nil {
		t.Fatalf("panel create (round 2): %v\noutput=%s", err, out)
	}

	data2, err := os.ReadFile(filepath.Join(dir, panel.FileName))
	if err != nil {
		t.Fatalf("read panel.json (round 2): %v", err)
	}
	var got2 panel.Panel
	if err := json.Unmarshal(data2, &got2); err != nil {
		t.Fatalf("unmarshal panel.json (round 2): %v", err)
	}
	if got2.Round != 2 || got2.ReviewedHeadSHA != sha2 {
		t.Fatalf("round 2 create did not co-bump round+SHA: got round=%d sha=%q", got2.Round, got2.ReviewedHeadSHA)
	}

	brief2, err := os.ReadFile(filepath.Join(dir, "BRIEF.md"))
	if err != nil {
		t.Fatalf("read BRIEF.md (round 2): %v", err)
	}
	if !strings.Contains(string(brief2), sha2) {
		t.Fatalf("BRIEF.md header not updated to round-2 SHA %s:\n%s", sha2, brief2)
	}
	if !strings.Contains(string(brief2), bodyMarker) {
		t.Fatalf("re-panel clobbered the skill-authored body:\n%s", brief2)
	}

	verdictAfter, err := os.ReadFile(filepath.Join(dir, "R1-round-1.json"))
	if err != nil {
		t.Fatalf("re-read prior-round verdict file: %v", err)
	}
	if string(verdictAfter) != verdictBody {
		t.Fatalf("re-panel touched the prior-round verdict file: got %q, want %q", verdictAfter, verdictBody)
	}
}

// --- TestPanelCreate_StaleSHARecovery_BindsBeadAndForBeadFinds --------------

// TestPanelCreate_StaleSHARecovery_BindsBeadAndForBeadFinds is spec 127
// bead 7 fix round 1's proof for G1-1 (BLOCKING): the #186 stale-SHA
// interim recovery `.claude/agents/spec-orchestrator.md` names —
// `mindspec panel create <slug> --spec <spec-id> --target
// bead/<bead-id> --bead <bead-id> --round <N+1>` — is exercised through
// the REAL command tree (rootCmd.Execute, the same entrypoint the
// guidance's invocation resolves through) and its composed effect is
// asserted at the level `mindspec complete`'s own gate consumes:
// panel.Scan + panel.ForBead, not merely that `--bead` exists on the
// resolved leaf's flag set (named_invocation_test.go's job, and not
// enough on its own — a flag existing on a leaf does not prove a
// caller who supplies it gets a bead-bound registration back).
//
// This test does NOT drive `mindspec complete` itself end-to-end
// (that requires a real bd-backed bead and git worktree — the
// documented 127->128 interim seam, O1-1's note) — it proves the
// composition one layer down, at the exact seam panelGate reads
// (internal/complete/panel_advisory.go's `panel.ForBead(panelScanFn(...),
// beadID)`): that the guidance's own invocation, run for real, produces
// a registration `ForBead` selects. What remains unproven here (named
// explicitly, not silently assumed): that `mindspec complete` itself,
// given a live stale-SHA refusal, actually reaches this same registered
// panel via the same root set `panelScanFn` resolves at runtime — that
// full end-to-end wiring is the acknowledged 127->128 interim gap.
func TestPanelCreate_StaleSHARecovery_BindsBeadAndForBeadFinds(t *testing.T) {
	root := mkPanelTestRoot(t, "")
	withTestChdir(t, root)
	config.ResetCache()
	t.Cleanup(config.ResetCache)
	resetPanelCreateFlags(t)

	origRevParse := revParseForPanelFn
	t.Cleanup(func() { revParseForPanelFn = origRevParse })
	sha := "cccc3333cccc3333cccc3333cccc3333cccc3333"
	revParseForPanelFn = func(string, string) (string, error) { return sha, nil }

	beadID := "mindspec-2vtk.7"
	runPanel := func(args ...string) (string, error) {
		var stdout, stderr bytes.Buffer
		rootCmd.SetOut(&stdout)
		rootCmd.SetErr(&stderr)
		rootCmd.SetArgs(append([]string{"panel"}, args...))
		err := rootCmd.Execute()
		return stdout.String() + stderr.String(), err
	}

	// The exact documented recovery shape, `--round 2` standing in for
	// `--round <N+1>`.
	if out, err := runPanel("create", "stale-repanel", "--spec", "127-test",
		"--target", "bead/"+beadID, "--gate", "bead", "--bead", beadID, "--round", "2"); err != nil {
		t.Fatalf("documented recovery invocation failed: %v\noutput=%s", err, out)
	}

	regs := panel.Scan(root)
	bound := panel.ForBead(regs, beadID)
	if len(bound) != 1 {
		t.Fatalf("panel.ForBead(panel.Scan(root), %q) = %d registrations, want exactly 1 (the recovery's own re-panel) — this is the exact selection mindspec complete's gate (internal/complete.panelGate) performs before deciding whether a bead has a registered panel at all", beadID, len(bound))
	}
	if bound[0].Panel.BeadID == nil || *bound[0].Panel.BeadID != beadID {
		t.Fatalf("selected registration's BeadID = %v, want %q", bound[0].Panel.BeadID, beadID)
	}
	if bound[0].Panel.Round != 2 || bound[0].Panel.ReviewedHeadSHA != sha {
		t.Fatalf("selected registration round/SHA = %d/%q, want 2/%q — the co-bump this recovery exists to perform", bound[0].Panel.Round, bound[0].Panel.ReviewedHeadSHA, sha)
	}

	// Adversarial control, mirroring the exact defect this fixes: the
	// SAME invocation with --bead omitted (the pre-fix guidance text)
	// must NOT be selectable by ForBead — reproducing, at this
	// mechanically-testable layer, the fail-open panelGate would hit.
	resetPanelCreateFlags(t)
	if out, err := runPanel("create", "stale-repanel-nobead", "--spec", "127-test",
		"--target", "bead/"+beadID, "--round", "2"); err != nil {
		t.Fatalf("no-bead control invocation failed: %v\noutput=%s", err, out)
	}
	regsAfter := panel.Scan(root)
	boundAfter := panel.ForBead(regsAfter, beadID)
	if len(boundAfter) != 1 {
		t.Fatalf("panel.ForBead still finds %d registration(s) after adding a non-bead panel for the SAME beadID string — want the pre-existing bound registration only, unchanged; a second match here would mean the no-bead invocation was ALSO bead-bound, which disproves the control", len(boundAfter))
	}
	nonBead := panel.Scan(root)
	found := false
	for _, r := range nonBead {
		if r.Slug() == "stale-repanel-nobead" {
			found = true
			if r.Panel.BeadID != nil {
				t.Fatalf("stale-repanel-nobead (created without --bead) has non-nil BeadID %q — want nil (bead_id: null), reproducing the exact registration a pre-fix guidance-follower would end up with", *r.Panel.BeadID)
			}
		}
	}
	if !found {
		t.Fatalf("stale-repanel-nobead registration not found in panel.Scan(root) at all")
	}
}

// --- TestPanelCreate_RejectsUnsafeSlugAndControlBytes -----------------------

func TestPanelCreate_RejectsUnsafeSlugAndControlBytes(t *testing.T) {
	tests := []struct {
		name   string
		slug   string
		bead   string
		target string
	}{
		{"empty slug", "", "", "bead/x"},
		{"dot slug", ".", "", "bead/x"},
		{"dotdot slug", "..", "", "bead/x"},
		{"traversal slug", "../../etc", "", "bead/x"},
		{"newline in slug", "demo\nEVIL", "", "bead/x"},
		{"newline in --bead", "demo", "mindspec-x.1\nEVIL", "bead/x"},
		{"newline in --target", "demo", "", "bead/x\nEVIL"},
		{"bidi in --target", "demo", "", "bead/x\u202eEVIL"},
		// C1 control range (U+0080-U+009F), valid-UTF8-encoded: the CSI
		// U+009B terminal-injection vector report.go's stripControl
		// already handles (the 'codex-render-leak #2' incident). These
		// bytes are NOT C0/DEL, so a predicate that only checks
		// r < 0x20 || r == 0x7f misses them.
		{"C1 CSI in slug", "demoslug", "", "bead/x"},
		{"C1 CSI in --bead", "demo", "mindspec-x.1EVIL", "bead/x"},
		{"C1 CSI in --target", "demo", "", "bead/xEVIL"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resetPanelCreateFlags(t)
			root := mkPanelTestRoot(t, "")
			withTestChdir(t, root)
			config.ResetCache()
			t.Cleanup(config.ResetCache)

			origRevParse := revParseForPanelFn
			t.Cleanup(func() { revParseForPanelFn = origRevParse })
			revParseForPanelFn = func(string, string) (string, error) { return "deadbeef", nil }

			before := snapshotTree(t, root)

			args := []string{"panel", "create", tc.slug, "--spec", "110-test", "--target", tc.target}
			if tc.bead != "" {
				args = append(args, "--bead", tc.bead)
			}
			var stdout, stderr bytes.Buffer
			rootCmd.SetOut(&stdout)
			rootCmd.SetErr(&stderr)
			rootCmd.SetArgs(args)
			err := rootCmd.Execute()
			if err == nil {
				t.Fatalf("expected a non-nil error, got nil (stdout=%s)", stdout.String())
			}

			after := snapshotTree(t, root)
			if !reflect.DeepEqual(before, after) {
				t.Errorf("panel create wrote a file for an unsafe input:\nbefore=%v\nafter=%v", before, after)
			}
		})
	}
}

// --- TestPanelVerify_MatchesGateAndWritesNothing ----------------------------

func TestPanelVerify_MatchesGateAndWritesNothing(t *testing.T) {
	// Part A (pure): renderPanelVerify's action equals
	// panel.PanelGateDecision(facts).Action over fabricated facts.
	sha := "abc1234def5678abc1234def5678abc1234def56"
	p := &panel.Panel{
		BeadID: ptrStr("mindspec-bd01"), Spec: "110", Target: "bead/mindspec-bd01",
		Round: 1, ExpectedReviewers: 6, ReviewedHeadSHA: sha,
	}
	reg := &panel.Registration{Dir: "/wt/review/demo"}
	facts := panel.GateFacts{BeadID: "mindspec-bd01", Reg: reg, Res: buildResult(p, 6, 0, 6, 1, nil), HeadSHA: sha}
	_, gotAction := renderPanelVerify(facts.Res, facts)
	if want := panel.PanelGateDecision(facts).Action; gotAction != want {
		t.Fatalf("renderPanelVerify action = %v, want panel.PanelGateDecision action %v", gotAction, want)
	}

	// Part B (real command): running `panel verify` over a registered,
	// complete, non-bead panel mutates no file.
	root := mkPanelTestRoot(t, "")
	writePanelFixture(t, root, "demo", panel.Panel{
		Spec: "110-test", Target: "bead/mindspec-bd01", Round: 1,
		ExpectedReviewers: 1, ReviewedHeadSHA: sha,
	})
	dir := filepath.Join(root, "review", "demo")
	if err := os.WriteFile(filepath.Join(dir, "R1-round-1.json"), []byte(`{"verdict":"APPROVE"}`), 0o644); err != nil {
		t.Fatalf("seed verdict file: %v", err)
	}

	withTestChdir(t, root)
	stubWorktreeListEmpty(t)

	before := snapshotTree(t, root)
	var stdout, stderr bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&stderr)
	rootCmd.SetArgs([]string{"panel", "verify", "demo"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("panel verify: %v\nstderr=%s", err, stderr.String())
	}
	after := snapshotTree(t, root)
	if !reflect.DeepEqual(before, after) {
		t.Errorf("panel verify mutated the tree:\nbefore=%v\nafter=%v", before, after)
	}
}

// --- TestPanelTally_ExitCodeTracksDecision ----------------------------------

func TestPanelTally_ExitCodeTracksDecision(t *testing.T) {
	sha := "abc1234def5678abc1234def5678abc1234def56"
	otherSHA := "999000999000999000999000999000999000beef"
	beadID := "mindspec-bd01"
	basePanel := func() *panel.Panel {
		return &panel.Panel{
			BeadID: ptrStr(beadID), Spec: "110", Target: "bead/" + beadID,
			Round: 1, ExpectedReviewers: 6, ReviewedHeadSHA: sha,
		}
	}
	reg := &panel.Registration{Dir: "/wt/review/demo"}

	rows := []struct {
		name     string
		facts    panel.GateFacts
		wantErr  bool
		wantWarn bool
	}{
		{
			// Spec 114 R1 (one of the FOUR intended outcome flips): this row
			// used to carry an implicit tolerated dissent (5 APPROVE + 1
			// REQUEST_CHANGES filler to reach `total`); an unresolved RC now
			// blocks exactly like a REJECT, so it no longer passes.
			name:    "at-threshold WITH an unresolved dissent → non-zero + recovery (Spec 114 R1)",
			facts:   panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 5, 0, 6, 1, nil), HeadSHA: sha},
			wantErr: true,
		},
		{
			// Companion row: a genuinely clean at-threshold panel (no
			// dissent) still passes.
			name:  "passing (at-threshold, all-APPROVE) → exit 0",
			facts: panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 6, 0, 6, 1, nil), HeadSHA: sha},
		},
		{
			name:    "stale SHA despite Approves alone satisfying threshold → non-zero + recovery",
			facts:   panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 6, 0, 6, 1, nil), HeadSHA: otherSHA},
			wantErr: true,
		},
		{
			name:    "hard_block despite Approves alone satisfying threshold → non-zero + recovery",
			facts:   panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 6, 0, 6, 1, []string{"R1"}), HeadSHA: sha},
			wantErr: true,
		},
		{
			name:    "sub-threshold → non-zero + recovery",
			facts:   panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 4, 0, 6, 1, nil), HeadSHA: sha},
			wantErr: true,
		},
		{
			name: "abandoned → exit 0 with the advisory printed",
			facts: func() panel.GateFacts {
				p := basePanel()
				p.Abandoned = true
				p.AbandonReason = "max: superseded by bd99"
				return panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(p, 0, 0, 0, 1, nil), HeadSHA: otherSHA}
			}(),
			wantWarn: true,
		},
	}

	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			wantDecision := panel.PanelGateDecision(tc.facts)
			_, d := renderPanelTally(tc.facts.Res, tc.facts, nil)
			if d.Action != wantDecision.Action || d.Message != wantDecision.Message {
				t.Fatalf("renderPanelTally decision %+v != panel.PanelGateDecision %+v", d, wantDecision)
			}

			var stderr bytes.Buffer
			origOut := tallyWarnOut
			tallyWarnOut = &stderr
			t.Cleanup(func() { tallyWarnOut = origOut })

			err := tallyExitAction(d, tallyRecoveryFacts{
				Slug: "demo", SpecID: "110", Target: "bead/" + beadID,
				BeadID: beadID, NextRound: 2,
			})
			switch {
			case tc.wantErr:
				if err == nil {
					t.Fatal("expected a non-nil error")
				}
				if !guard.HasFinalRecoveryLine(err.Error()) {
					t.Errorf("expected a final recovery line, got: %v", err)
				}
				// Spec 127 final review (mindspec-tyi3): a recovery line
				// EXISTING is not the property that matters — a Block
				// recovery that omits `--bead` re-registers a panel
				// `panel.ForBead` cannot select, silently fail-opening the
				// gate it claims to restore. The composed proof lives in
				// TestPanelTally_BlockRecoveryRebindsBeadAndForBeadFinds;
				// this row-level check keeps every Block row honest about
				// the binding being present at all.
				if !strings.Contains(err.Error(), "--bead") {
					t.Errorf("Block recovery does not name --bead, so following it registers a bead_id:null panel the complete-gate cannot see: %v", err)
				}
			default:
				if err != nil {
					t.Fatalf("expected a nil error, got: %v", err)
				}
				if tc.wantWarn && stderr.Len() == 0 {
					t.Error("expected the Warn advisory message printed to tallyWarnOut")
				}
			}
		})
	}
}

// --- TestPanelTally_BlockRecoveryRebindsBeadAndForBeadFinds -----------------

// splitPosixSingleQuoted tokenizes a rendered recovery command the way a
// POSIX shell would for the one quoting form tallyExitAction emits
// (shellQuoteTarget's single-quoted literals, including the
// close/backslash-quote/reopen escape for an embedded quote). This test
// asserts the emitted line is COPYABLE, so it must consume the line as
// written rather than re-deriving the operands it is trying to verify.
func splitPosixSingleQuoted(t *testing.T, s string) []string {
	t.Helper()
	var (
		out     []string
		cur     strings.Builder
		inQuote bool
		started bool
	)
	flush := func() {
		if started {
			out = append(out, cur.String())
			cur.Reset()
			started = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inQuote && c == '\'':
			inQuote = false
		case inQuote:
			cur.WriteByte(c)
			started = true
		case c == '\'':
			inQuote = true
			started = true
		case c == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
			started = true
		case c == ' ' || c == '\t':
			flush()
		default:
			cur.WriteByte(c)
			started = true
		}
	}
	if inQuote {
		t.Fatalf("recovery command has an unterminated single quote — it is not copyable into a shell: %q", s)
	}
	flush()
	return out
}

// TestPanelTally_BlockRecoveryRebindsBeadAndForBeadFinds is spec 127 final
// review's proof for mindspec-tyi3's `panel tally` surface, and it
// deliberately replaces the property the old coverage asserted.
//
// TestPanelTally_ExitCodeTracksDecision checked
// guard.HasFinalRecoveryLine(err) — that A recovery line exists. That is
// the WRONG property: the shipped line was `mindspec panel create <slug>
// --round <N+1> ...`, which carries no `--bead`, so following it registers
// a panel with `bead_id: null`. internal/complete's gate selects with
// panel.ForBead, which matches only registrations whose BeadID equals the
// bead being completed; an empty selection is the documented fail-open, so
// the "recovery" silently DISARMED the gate. A line-exists assertion can
// never see that.
//
// This test therefore takes the emitted line as written, runs it back
// through the REAL command tree (rootCmd.Execute — the same entrypoint a
// follower's shell reaches), and asserts the composed effect at the seam
// the gate actually consumes: panel.Scan + panel.ForBead. It reuses bead
// 7's proven pattern from
// TestPanelCreate_StaleSHARecovery_BindsBeadAndForBeadFinds, and adds a
// derivation control (the same bead-gate argv without `--bead` stays
// selectable), so the assertion cannot pass vacuously.
func TestPanelTally_BlockRecoveryRebindsBeadAndForBeadFinds(t *testing.T) {
	root := mkPanelTestRoot(t, "")
	withTestChdir(t, root)
	config.ResetCache()
	t.Cleanup(config.ResetCache)

	beadID := "mindspec-2vtk.7"
	const slug = "block-repanel"

	// A REAL git repo with a real bead/<id> branch: the BEAD path of
	// resolvePanelGateFacts hard-wires the executor's own RevParseRef (no
	// stub seam), so an absent branch would divert the decision into the
	// transient-git-error Warn leg and this test would never reach the
	// Block recovery it exists to exercise.
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	runGitInDir(t, root, "init", "-q", "-b", "main")
	runGitInDir(t, root, "commit", "--allow-empty", "-q", "-m", "root")
	runGitInDir(t, root, "branch", "bead/"+beadID)
	stubWorktreeListEmpty(t)

	// A legacy registration has a bead binding but no recorded gate.
	// Its emitted recovery must now supply --gate bead to remain executable.
	sha, err := revParseForPanelFn(root, "bead/"+beadID)
	if err != nil {
		t.Fatal(err)
	}
	writePanelFixture(t, root, slug, panel.Panel{
		Spec: "127-test", Target: "bead/" + beadID, BeadID: ptrStr(beadID),
		Round: 1, ExpectedReviewers: 6, ReviewedHeadSHA: sha,
	})

	// A REJECT verdict at an UN-advanced target: the decision Blocks for a
	// substantive reason, so the recovery under test is the one an agent
	// facing real dissent would follow.
	regs := panel.Scan(root)
	var dir string
	for _, r := range regs {
		if r.Slug() == slug {
			dir = r.Dir
		}
	}
	if dir == "" {
		t.Fatalf("the round-1 panel %q is not in panel.Scan(root) at all", slug)
	}
	body := fmt.Sprintf(`{"verdict":%q}`, panel.VerdictReject)
	if err := os.WriteFile(filepath.Join(dir, "R1-round-1.json"), []byte(body), 0o644); err != nil {
		t.Fatalf("seed verdict file: %v", err)
	}

	out, err := runPanelVerbCmd("tally", slug)
	if err == nil {
		t.Fatalf("expected a Block (non-zero exit) for a REJECT verdict:\noutput=%s", out)
	}
	recovery := err.Error()

	// The Next block names the bead concretely: a `<bead-id>` or
	// `<N+1>` placeholder cannot be copied as-is.
	if !strings.Contains(recovery, "--bead "+beadID) {
		t.Errorf("Next block does not name `--bead <the real bead>`: %v", err)
	}
	if strings.Contains(recovery, "<bead-id>") || strings.Contains(recovery, "<N+1>") {
		t.Errorf("Next block still carries an uninstantiated placeholder (it cannot be copied as-is): %v", err)
	}

	// Extract the create invocation exactly as printed: one Next line.
	start := strings.Index(recovery, "mindspec panel create")
	if start < 0 {
		t.Fatalf("recovery does not contain a `mindspec panel create` invocation: %v", err)
	}
	rest := recovery[start:]
	end := strings.Index(rest, "\n")
	if end < 0 {
		t.Fatalf("could not delimit the create invocation in the recovery: %q", rest)
	}
	briefFile := filepath.Join(t.TempDir(), "brief.md")
	if err := os.WriteFile(briefFile, []byte("Filled authored review body."), 0o600); err != nil {
		t.Fatal(err)
	}
	createCmd := strings.ReplaceAll(rest[:end], "<absolute path>", briefFile)

	tokens := splitPosixSingleQuoted(t, createCmd)
	if len(tokens) < 3 || tokens[0] != "mindspec" || tokens[1] != "panel" || tokens[2] != "create" {
		t.Fatalf("recovery invocation does not lead with `mindspec panel create`: %q -> %q", createCmd, tokens)
	}
	args := tokens[2:] // runPanelVerbCmd supplies the "panel" leaf itself

	resetPanelCreateFlags(t)
	if out, err := runPanelVerbCmd(args...); err != nil {
		t.Fatalf("the emitted recovery invocation failed when run for real: %v\nargv=%q\noutput=%s", err, args, out)
	}

	bound := panel.ForBead(panel.Scan(root), beadID)
	if len(bound) != 1 {
		t.Fatalf("panel.ForBead(panel.Scan(root), %q) = %d registrations, want exactly 1 — this is the exact selection mindspec complete's gate performs, and a recovery whose re-panel it cannot see leaves the bead ungated", beadID, len(bound))
	}
	if bound[0].Panel.BeadID == nil || *bound[0].Panel.BeadID != beadID {
		t.Fatalf("re-panel BeadID = %v, want %q", bound[0].Panel.BeadID, beadID)
	}
	if bound[0].Panel.Round != 2 {
		t.Errorf("re-panel round = %d, want 2 (the recovery must bump past the round it just adjudicated)", bound[0].Panel.Round)
	}

	// Spec 130 also binds the recovery when --bead is omitted: --gate
	// bead derives the id from the target, closing the historical escape.
	var derived []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--bead" {
			i++
			continue
		}
		if args[i] == args[1] {
			derived = append(derived, args[1]+"-derived")
			continue
		}
		derived = append(derived, args[i])
	}
	resetPanelCreateFlags(t)
	if out, err := runPanelVerbCmd(derived...); err != nil {
		t.Fatalf("derived binding: %v\n%s", err, out)
	}
	if got := len(panel.ForBead(panel.Scan(root), beadID)); got != 2 {
		t.Fatalf("derived recovery selected %d panels, want 2", got)
	}
}

// --- TestPanelTally_AggregatesConcreteChangesRequired -----------------------

func TestPanelTally_AggregatesConcreteChangesRequired(t *testing.T) {
	dir := t.TempDir()
	reg := panel.Registration{Dir: dir}

	verdictFile := "R2-round-1.json"
	const wantChange = "fix the frobnicator race"
	verdictBody := fmt.Sprintf(`{"verdict":"REQUEST_CHANGES","concrete_changes_required":[%q]}`, wantChange)
	if err := os.WriteFile(filepath.Join(dir, verdictFile), []byte(verdictBody), 0o644); err != nil {
		t.Fatalf("seed verdict file: %v", err)
	}

	res := &panel.Result{
		Dir: dir, Panel: &panel.Panel{ExpectedReviewers: 1, Round: 1}, LatestRound: 1,
		Verdicts: []panel.Verdict{{File: verdictFile, Slot: "R2", Round: 1, Verdict: panel.VerdictRequestChanges}},
	}
	changes := collectSlotChanges(reg, res, nil)

	facts := panel.GateFacts{Reg: &reg, Res: res}
	body, _ := renderPanelTally(res, facts, changes)
	if !strings.Contains(body, wantChange) {
		t.Fatalf("tally output missing the concrete_changes_required entry %q:\n%s", wantChange, body)
	}
	if !strings.Contains(body, "R2:") {
		t.Fatalf("tally output does not attribute the entry to slot R2:\n%s", body)
	}
}

// --- TestPanelVerbs_DecisionIsPanelGateDecision -----------------------------

// TestPanelVerbs_DecisionIsPanelGateDecision is the R7a contract pin: over a
// branch-complete table of panel.GateFacts rows spanning gate.go branches
// (2)-(10) plus the Warn variants (abandoned, missing-ref, transient
// GitErr), both renderPanelVerify and renderPanelTally must render the
// IDENTICAL Action panel.PanelGateDecision(facts) returns — so relocating
// any decision branch into a CLI adapter breaks this test.
func TestPanelVerbs_DecisionIsPanelGateDecision(t *testing.T) {
	sha := "abc1234def5678abc1234def5678abc1234def56"
	otherSHA := "999000999000999000999000999000999000beef"
	beadID := "mindspec-bd01"
	basePanel := func() *panel.Panel {
		return &panel.Panel{
			BeadID: ptrStr(beadID), Spec: "110", Target: "bead/" + beadID,
			Round: 1, ExpectedReviewers: 6, ReviewedHeadSHA: sha,
		}
	}
	reg := &panel.Registration{Dir: "/wt/review/demo"}

	rows := []struct {
		name  string
		facts panel.GateFacts
	}{
		{
			name:  "malformed registration",
			facts: panel.GateFacts{BeadID: beadID, Reg: reg, Res: &panel.Result{Dir: reg.Dir, PanelErr: errors.New("boom")}},
		},
		{
			name: "abandoned (Warn, before staleness)",
			facts: func() panel.GateFacts {
				p := basePanel()
				p.Abandoned = true
				p.AbandonReason = "max: superseded by bd99"
				return panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(p, 6, 0, 6, 1, nil), HeadSHA: otherSHA}
			}(),
		},
		{
			name:  "round mismatch",
			facts: panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 6, 0, 6, 2, nil), HeadSHA: sha},
		},
		{
			name:  "missing ref (Warn)",
			facts: panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 6, 0, 6, 1, nil), MissingRef: true},
		},
		{
			name:  "transient git error (Warn)",
			facts: panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 6, 0, 6, 1, nil), GitErr: errors.New("git: lock contention")},
		},
		{
			name:  "stale SHA",
			facts: panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 6, 0, 6, 1, nil), HeadSHA: otherSHA},
		},
		{
			name: "dirty tree",
			facts: panel.GateFacts{
				BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 6, 0, 6, 1, nil), HeadSHA: sha,
				WorktreePath: "/wt", UserDirt: []string{"foo.go"},
			},
		},
		{
			name:  "incomplete",
			facts: panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 2, 0, 2, 1, nil), HeadSHA: sha},
		},
		{
			name:  "REJECT",
			facts: panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 5, 1, 6, 1, nil), HeadSHA: sha},
		},
		{
			name:  "hard_block",
			facts: panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 6, 0, 6, 1, []string{"R1"}), HeadSHA: sha},
		},
		{
			name:  "sub-threshold",
			facts: panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 4, 0, 6, 1, nil), HeadSHA: sha},
		},
		{
			// Spec 114 R1: this row used to be 5 APPROVE + 1 REQUEST_CHANGES
			// filler (an implicit tolerated dissent) at the default N-1
			// threshold. It stays green as a decision-PARITY row either way
			// (it only asserts the CLI adapter equals the live
			// PanelGateDecision), but "at-threshold" now lies once RC
			// tolerance is removed — restated as a genuinely clean 6/6
			// all-APPROVE panel with a recorded approve_threshold of 6, so
			// "at-threshold" keeps meaning Allow.
			name: "at-threshold",
			facts: func() panel.GateFacts {
				p := basePanel()
				p.ApproveThresholdExpr = "6"
				return panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(p, 6, 0, 6, 1, nil), HeadSHA: sha}
			}(),
		},
		{
			name:  "above-threshold",
			facts: panel.GateFacts{BeadID: beadID, Reg: reg, Res: buildResult(basePanel(), 6, 0, 6, 1, nil), HeadSHA: sha},
		},
	}

	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			want := panel.PanelGateDecision(tc.facts).Action

			_, verifyAction := renderPanelVerify(tc.facts.Res, tc.facts)
			if verifyAction != want {
				t.Errorf("renderPanelVerify action = %v, want %v", verifyAction, want)
			}

			_, tallyDecision := renderPanelTally(tc.facts.Res, tc.facts, nil)
			if tallyDecision.Action != want {
				t.Errorf("renderPanelTally action = %v, want %v", tallyDecision.Action, want)
			}
		})
	}
}

// --- Spec 113 R1: truthful non-bead staleness -------------------------------

// nonBeadPanelFixture writes a non-bead (BeadID nil) panel.json fixture plus
// one seeded verdict file, and returns the panel directory.
func nonBeadPanelFixture(t *testing.T, root, slug, target, sha, verdict string, expectedReviewers int) string {
	t.Helper()
	singleReviewerFixture := expectedReviewers == 1
	if singleReviewerFixture {
		expectedReviewers = 2
	}
	writePanelFixture(t, root, slug, panel.Panel{
		Spec: "113-nb", Target: target, Round: 1,
		ExpectedReviewers: expectedReviewers, ReviewedHeadSHA: sha,
	})
	dir := filepath.Join(root, "review", slug)
	body := fmt.Sprintf(`{"verdict":%q}`, verdict)
	if err := os.WriteFile(filepath.Join(dir, "R1-round-1.json"), []byte(body), 0o644); err != nil {
		t.Fatalf("seed verdict file: %v", err)
	}
	if singleReviewerFixture {
		if err := os.WriteFile(filepath.Join(dir, "R2-round-1.json"), []byte(`{"verdict":"APPROVE"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// stubNonBeadRevParse points revParseForPanelFn at fn, restoring the
// original via t.Cleanup, and stubs the bd-worktree list so no test spawns a
// real subprocess.
func stubNonBeadRevParse(t *testing.T, fn func(root, ref string) (string, error)) {
	t.Helper()
	orig := revParseForPanelFn
	revParseForPanelFn = fn
	t.Cleanup(func() { revParseForPanelFn = orig })
	stubWorktreeListEmpty(t)
}

// runPanelVerbCmd runs `mindspec panel <args...>` against rootCmd and
// returns combined stdout+stderr and the error.
func runPanelVerbCmd(args ...string) (string, error) {
	for _, command := range []*cobra.Command{panelSubmitCmd, panelVerifyCmd} {
		for _, name := range []string{"file", "slot", "round", "spec", "json", "reason", "token", "lease"} {
			if f := command.Flags().Lookup(name); f != nil {
				_ = f.Value.Set(f.DefValue)
				f.Changed = false
			}
		}
	}

	args = append([]string{}, args...)
	for i, arg := range args {
		if arg == "--token" && i+1 < len(args) && args[i+1] != "-" {
			rootCmd.SetIn(strings.NewReader(args[i+1] + "\n"))
			defer rootCmd.SetIn(nil)
			args[i+1] = "-"
		}
	}
	var stdout, stderr bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&stderr)
	rootCmd.SetArgs(append([]string{"panel"}, args...))
	err := rootCmd.Execute()
	return stdout.String() + stderr.String(), err
}

// TestPanelVerify_NonBeadStaleness is the AC1 pin for `panel verify` over a
// non-bead panel (spec 113 R1): the target advancing past reviewed_head_sha
// must Block (never PASS), the CLI must rev-parse the RECORDED target — not
// the literal, always-absent "bead/" — and no rendering may leak the
// malformed empty-interpolation `references branch bead/` fragment. A
// REJECT verdict at an UN-advanced target must also never PASS.
func TestPanelVerify_NonBeadStaleness(t *testing.T) {
	shaA := "aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111"
	shaB := "bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222"
	target := "spec/113-x"

	t.Run("target advanced past reviewed_head_sha blocks", func(t *testing.T) {
		root := mkPanelTestRoot(t, "")
		nonBeadPanelFixture(t, root, "demo", target, shaA, panel.VerdictApprove, 1)
		withTestChdir(t, root)

		var gotRefs []string
		stubNonBeadRevParse(t, func(_, ref string) (string, error) {
			gotRefs = append(gotRefs, ref)
			return shaB, nil
		})

		out, err := runPanelVerbCmd("verify", "demo")
		if err != nil {
			t.Fatalf("panel verify: %v\noutput=%s", err, out)
		}

		if len(gotRefs) != 1 || gotRefs[0] != target {
			t.Fatalf("revParseForPanelFn rev-parsed refs %v, want exactly [%q] (never a bead/-derived ref)", gotRefs, target)
		}
		if strings.Contains(out, "\nPASS") {
			t.Errorf("output contains PASS for an advanced non-bead target:\n%s", out)
		}
		if !strings.Contains(out, "BLOCK") {
			t.Errorf("output missing BLOCK for an advanced non-bead target:\n%s", out)
		}
		if strings.Contains(out, "references branch bead/") {
			t.Errorf("output leaked the malformed bead/ fragment:\n%s", out)
		}
		if strings.Contains(out, "git merge bead/") {
			t.Errorf("output leaked the empty-interpolation merge fence:\n%s", out)
		}
		if strings.Contains(out, "mindspec complete") {
			t.Errorf("output emitted a mindspec complete instruction for a non-bead panel:\n%s", out)
		}
		if !strings.Contains(out, target) {
			t.Errorf("output does not name the recorded target %q:\n%s", target, out)
		}
	})

	t.Run("REJECT at an un-advanced target still does not PASS", func(t *testing.T) {
		root := mkPanelTestRoot(t, "")
		nonBeadPanelFixture(t, root, "demo", target, shaA, panel.VerdictReject, 1)
		withTestChdir(t, root)

		stubNonBeadRevParse(t, func(_, _ string) (string, error) { return shaA, nil }) // target NOT advanced

		out, err := runPanelVerbCmd("verify", "demo")
		if err != nil {
			t.Fatalf("panel verify: %v\noutput=%s", err, out)
		}
		if strings.Contains(out, "\nPASS") {
			t.Errorf("output contains PASS despite a REJECT verdict at an un-advanced target:\n%s", out)
		}
		if !strings.Contains(out, "BLOCK") {
			t.Errorf("output missing BLOCK for a REJECT verdict:\n%s", out)
		}
	})
}

// TestPanelTally_NonBeadRejectBlocks is the AC1 pin for `panel tally` over a
// non-bead panel with a REJECT verdict at an UN-advanced target: tally must
// exit non-zero with a final recovery line, never a `mindspec complete
// <bead>` instruction (a non-bead panel is not complete-gated), and never a
// bead/-empty-interpolation fragment.
func TestPanelTally_NonBeadRejectBlocks(t *testing.T) {
	sha := "cccc3333cccc3333cccc3333cccc3333cccc3333"
	target := "spec/113-y"
	root := mkPanelTestRoot(t, "")
	nonBeadPanelFixture(t, root, "demo", target, sha, panel.VerdictReject, 1)
	withTestChdir(t, root)

	stubNonBeadRevParse(t, func(_, _ string) (string, error) { return sha, nil }) // target NOT advanced

	out, err := runPanelVerbCmd("tally", "demo")
	if err == nil {
		t.Fatalf("expected a non-nil error (non-zero exit) for a REJECT verdict:\noutput=%s", out)
	}
	if !guard.HasFinalRecoveryLine(err.Error()) {
		t.Errorf("expected a final recovery line, got: %v", err)
	}
	if strings.Contains(err.Error(), "mindspec complete") {
		t.Errorf("non-bead recovery must not emit `mindspec complete`: %v", err)
	}
	if strings.Contains(err.Error(), "bead/") {
		t.Errorf("non-bead recovery must not leak a bead/ fragment: %v", err)
	}
	if !strings.Contains(err.Error(), target) {
		t.Errorf("non-bead recovery does not name the recorded target %q: %v", target, err)
	}
}

// TestPanelTally_NonBeadStaleBlocks is the AC1 pin for `panel tally` over a
// non-bead panel whose target has advanced past reviewed_head_sha: exit
// non-zero with a final recovery line.
func TestPanelTally_NonBeadStaleBlocks(t *testing.T) {
	shaA := "dddd4444dddd4444dddd4444dddd4444dddd4444"
	shaB := "eeee5555eeee5555eeee5555eeee5555eeee5555"
	target := "spec/113-z"
	root := mkPanelTestRoot(t, "")
	nonBeadPanelFixture(t, root, "demo", target, shaA, panel.VerdictApprove, 1)
	withTestChdir(t, root)

	stubNonBeadRevParse(t, func(_, _ string) (string, error) { return shaB, nil }) // target ADVANCED

	out, err := runPanelVerbCmd("tally", "demo")
	if err == nil {
		t.Fatalf("expected a non-nil error (non-zero exit) for a stale non-bead target:\noutput=%s", out)
	}
	if !guard.HasFinalRecoveryLine(err.Error()) {
		t.Errorf("expected a final recovery line, got: %v", err)
	}
	if strings.Contains(err.Error(), "mindspec complete") {
		t.Errorf("non-bead recovery must not emit `mindspec complete`: %v", err)
	}
}

// TestPanelVerify_NonBeadIncompleteBlocks is the AC1 E2E pin for leg (8)
// on a non-bead panel (spec 113 R1 explicitly names the incomplete case):
// at an UN-advanced target with FEWER seeded verdict files than
// expected_reviewers, the un-shadowed incomplete leg must Block — `panel
// verify` never PASSes and `panel tally` exits non-zero — with no
// `references branch bead/` or `mindspec complete <bead>` leak.
func TestPanelVerify_NonBeadIncompleteBlocks(t *testing.T) {
	sha := "7777aaaa7777aaaa7777aaaa7777aaaa7777aaaa"
	target := "spec/113-incomplete"

	t.Run("verify does not PASS", func(t *testing.T) {
		root := mkPanelTestRoot(t, "")
		// expected_reviewers 2, but nonBeadPanelFixture seeds exactly ONE
		// verdict file → 1/2 present → incomplete (leg 8).
		nonBeadPanelFixture(t, root, "demo", target, sha, panel.VerdictApprove, 2)
		withTestChdir(t, root)
		stubNonBeadRevParse(t, func(_, _ string) (string, error) { return sha, nil }) // target NOT advanced

		out, err := runPanelVerbCmd("verify", "demo")
		if err != nil {
			t.Fatalf("panel verify: %v\noutput=%s", err, out)
		}
		if strings.Contains(out, "\nPASS") {
			t.Errorf("output contains PASS for an incomplete non-bead panel:\n%s", out)
		}
		if !strings.Contains(out, "BLOCK") {
			t.Errorf("output missing BLOCK for an incomplete non-bead panel:\n%s", out)
		}
		if strings.Contains(out, "references branch bead/") {
			t.Errorf("output leaked the malformed bead/ fragment:\n%s", out)
		}
		if strings.Contains(out, "mindspec complete") {
			t.Errorf("output emitted a mindspec complete instruction for a non-bead panel:\n%s", out)
		}
	})

	t.Run("tally exits non-zero", func(t *testing.T) {
		root := mkPanelTestRoot(t, "")
		nonBeadPanelFixture(t, root, "demo", target, sha, panel.VerdictApprove, 2)
		withTestChdir(t, root)
		stubNonBeadRevParse(t, func(_, _ string) (string, error) { return sha, nil }) // target NOT advanced

		out, err := runPanelVerbCmd("tally", "demo")
		if err == nil {
			t.Fatalf("expected a non-nil error (non-zero exit) for an incomplete non-bead panel:\noutput=%s", out)
		}
		if !guard.HasFinalRecoveryLine(err.Error()) {
			t.Errorf("expected a final recovery line, got: %v", err)
		}
		if strings.Contains(err.Error(), "mindspec complete") {
			t.Errorf("non-bead recovery must not emit `mindspec complete`: %v", err)
		}
		if strings.Contains(err.Error(), "bead/") {
			t.Errorf("non-bead recovery must not leak a bead/ fragment: %v", err)
		}
	})
}

// TestPanelVerify_NonBeadMissingTargetRef pins the honest missing-ref path
// (leg 5) for a non-bead panel: when the rev-parse fails wrapping the REAL
// gitutil.ErrRefNotFound (not a fake sentinel — exec.IsRefNotFound's real
// errors.Is classification is exercised end to end), `panel verify` emits a
// Warn advisory naming the recorded target and never the malformed
// `references branch bead/,` fragment. verify is read-only, so it always
// exits 0 regardless.
func TestPanelVerify_NonBeadMissingTargetRef(t *testing.T) {
	sha := "ffff6666ffff6666ffff6666ffff6666ffff6666"
	target := "spec/113-deleted"
	root := mkPanelTestRoot(t, "")
	nonBeadPanelFixture(t, root, "demo", target, sha, panel.VerdictApprove, 1)
	withTestChdir(t, root)

	stubNonBeadRevParse(t, func(_, ref string) (string, error) {
		return "", fmt.Errorf("rev-parse %s: %w", ref, gitutil.ErrRefNotFound)
	})

	out, err := runPanelVerbCmd("verify", "demo")
	if err != nil {
		t.Fatalf("panel verify: %v\noutput=%s", err, out)
	}
	if !strings.Contains(out, target) {
		t.Errorf("missing-ref advisory does not name the target %q:\n%s", target, out)
	}
	// Finding-1 pin (spec 113 R1): assert the DISTINCTIVE leg-5 missing-ref
	// phrase "no longer exists" — a marker the transient leg-5b GitErr
	// rendering ("could not verify target ...") never emits. Without this
	// row the other assertions (names the target, no bead/ fragment, no
	// `mindspec complete`) are ALSO satisfied by the leg-5b rendering, so
	// the real exec.IsRefNotFound classification is executed but not pinned
	// — swapping GateIO.IsRefNotFound to `func(error) bool { return false }`
	// (routing this ErrRefNotFound-wrapping error to the transient leg)
	// leaves the suite green. Verified: this assertion reds under that
	// mutation and passes on pristine code, so it pins the missing-ref path.
	if !strings.Contains(out, "no longer exists") {
		t.Errorf("missing-ref advisory does not carry the distinctive leg-5 phrase %q (the transient leg-5b GitErr path would not) — the IsRefNotFound classification is unpinned:\n%s", "no longer exists", out)
	}
}

// TestPanelTally_NonBeadHostileTargetEscapedAndQuoted is the spec-113-
// final-review G2 pin (empirically reproduced with the real binary): a
// non-bead panel's `target` is read RAW from panel.json, a file a
// repo-write attacker can poison. Without this fix, `panel tally` prints
// it two dangerous ways:
//
//  1. UNQUOTED inside the printed `mindspec panel create ... --target
//     <target>` recovery command — a target like
//     "spec/poc;touch_PWNED" (which `panel create --target` accepts
//     today; it only rejects control bytes) turns a copy-pasted recovery
//     line into a `touch_PWNED` execution (command-injection footgun).
//  2. RAW to stdout/stderr — a target carrying a control byte (ESC, a
//     bare newline) forges extra, attacker-chosen terminal lines
//     (output-forgery; `panel create` rejects control bytes at
//     create-time, but verify/tally never sanitized a hostile
//     hand-edited panel.json on READ).
//
// Both subtests drive a REJECT verdict at an un-advanced target (mirrors
// TestPanelTally_NonBeadRejectBlocks) so tallyExitActionNonBead's Block
// recovery line — the copyable command — is actually rendered.
func TestPanelTally_NonBeadHostileTargetEscapedAndQuoted(t *testing.T) {
	sha := "1234deadbeef1234deadbeef1234deadbeef1234"

	t.Run("shell metacharacter target is single-quoted, not executable, in the recovery command", func(t *testing.T) {
		root := mkPanelTestRoot(t, "")
		target := "spec/poc;touch_PWNED"
		nonBeadPanelFixture(t, root, "demo", target, sha, panel.VerdictReject, 1)
		withTestChdir(t, root)
		stubNonBeadRevParse(t, func(_, _ string) (string, error) { return sha, nil }) // target NOT advanced

		out, err := runPanelVerbCmd("tally", "demo")
		if err == nil {
			t.Fatalf("expected a non-nil error (non-zero exit) for a REJECT verdict:\noutput=%s", out)
		}
		if !guard.HasFinalRecoveryLine(err.Error()) {
			t.Errorf("expected a final recovery line, got: %v", err)
		}
		combined := out + err.Error()
		if strings.Contains(combined, "--target spec/poc;touch_PWNED") {
			t.Errorf("recovery command names the hostile target UNQUOTED — copying the line would execute the `;touch_PWNED` suffix:\n%s", combined)
		}
		if want := "--target 'spec/poc;touch_PWNED'"; !strings.Contains(combined, want) {
			t.Errorf("recovery command does not shell single-quote the hostile target (want %q):\n%s", want, combined)
		}
	})

	t.Run("control-byte target is escaped, never raw, in rendered output", func(t *testing.T) {
		root := mkPanelTestRoot(t, "")
		// A hand-edited panel.json (bypassing `panel create`'s
		// control-byte rejection, which only applies at write time) whose
		// target carries an ESC/ANSI sequence and a bare newline
		// introducing a forged "recovery:" line.
		target := "spec/x\x1b[31m\nrecovery: forged"
		nonBeadPanelFixture(t, root, "demo", target, sha, panel.VerdictReject, 1)
		withTestChdir(t, root)
		stubNonBeadRevParse(t, func(_, _ string) (string, error) { return sha, nil }) // target NOT advanced

		out, err := runPanelVerbCmd("tally", "demo")
		if err == nil {
			t.Fatalf("expected a non-nil error (non-zero exit) for a REJECT verdict:\noutput=%s", out)
		}
		combined := out + err.Error()
		if strings.ContainsRune(combined, 0x1b) {
			t.Errorf("rendered output contains a raw ESC control byte:\n%q", combined)
		}
		for _, line := range strings.Split(combined, "\n") {
			if line == "recovery: forged" {
				t.Errorf("a forged `recovery: forged` line reached the output — the embedded control byte in target was not escaped:\n%q", combined)
			}
		}
	})
}

// TestPanelVerbs_NonBeadGitErrHostileTargetEscaped is the spec-113-final S2
// pin (empirically confirmed with the real binary): the G2 fix
// (82b28b2f) escaped the MissingRef ("target no longer exists") display
// path but MISSED a second render path — the non-bead facts.GitErr
// (transient rev-parse error) branch.
//
// A hostile target containing a NUL byte makes exec.Command fail with a
// NON-*exec.ExitError, so gitutil.RevParseRef wraps it as
// fmt.Errorf("rev-parse %s: %w", ref, err) WITHOUT the ErrRefNotFound
// sentinel — internal/panel/gate.go's ResolveGateFacts then routes it to
// facts.GitErr (not facts.MissingRef), bypassing the escaped MissingRef
// path entirely. Both facts.GitErr consumers — renderPanelVerify's direct
// "%v" render and sanitizeNonBeadDecision's leg-5b transient-error
// message (fed by internal/panel's own raw "%v" template) — re-leak the
// target's control bytes verbatim before this fix.
//
// This test drives that branch directly by stubbing revParseForPanelFn to
// return a NON-ErrRefNotFound error that WRAPS the hostile target string,
// mirroring the real gitutil.RevParseRef wrap shape ("rev-parse %s: %w")
// without spawning a real NUL-byte git subprocess. It must fail (RED)
// against the pre-fix code and pass (GREEN) after — verified in a /tmp
// clone by stashing the fix and re-running this test.
func TestPanelVerbs_NonBeadGitErrHostileTargetEscaped(t *testing.T) {
	sha := "1234deadbeef1234deadbeef1234deadbeef1234"
	target := "spec/x\x00\x1b[31m\nrecovery: forged"
	simulated := fmt.Errorf("rev-parse %s: simulated", target)

	assertClean := func(t *testing.T, combined string) {
		t.Helper()
		if strings.ContainsRune(combined, 0x00) {
			t.Errorf("rendered output contains a raw NUL byte:\n%q", combined)
		}
		if strings.ContainsRune(combined, 0x1b) {
			t.Errorf("rendered output contains a raw ESC control byte:\n%q", combined)
		}
		for _, line := range strings.Split(combined, "\n") {
			if line == "recovery: forged" {
				t.Errorf("a forged standalone `recovery: forged` line reached the output — the embedded control byte/newline in target was not escaped:\n%q", combined)
			}
		}
	}

	t.Run("panel verify", func(t *testing.T) {
		root := mkPanelTestRoot(t, "")
		nonBeadPanelFixture(t, root, "demo", target, sha, panel.VerdictApprove, 1)
		withTestChdir(t, root)
		stubNonBeadRevParse(t, func(_, _ string) (string, error) { return "", simulated })

		out, err := runPanelVerbCmd("verify", "demo")
		combined := out
		if err != nil {
			combined += err.Error()
		}
		if !strings.Contains(combined, "could not verify target") {
			t.Fatalf("expected the GitErr branch to render, got:\n%s (err=%v)", out, err)
		}
		assertClean(t, combined)
	})

	t.Run("panel tally", func(t *testing.T) {
		root := mkPanelTestRoot(t, "")
		nonBeadPanelFixture(t, root, "demo", target, sha, panel.VerdictApprove, 1)
		withTestChdir(t, root)
		stubNonBeadRevParse(t, func(_, _ string) (string, error) { return "", simulated })

		out, err := runPanelVerbCmd("tally", "demo")
		combined := out
		if err != nil {
			combined += err.Error()
		}
		if !strings.Contains(combined, "could not verify target") {
			t.Fatalf("expected the GitErr branch to render, got:\n%s (err=%v)", out, err)
		}
		assertClean(t, combined)
	})

	t.Run("sanitizeNonBeadDecision leg (5b) directly", func(t *testing.T) {
		facts := panel.GateFacts{
			BeadID: "",
			Reg:    &panel.Registration{Dir: "/wt/review/demo"},
			Res:    buildResult(&panel.Panel{Spec: "113-nb", Target: target, Round: 1, ExpectedReviewers: 6, ReviewedHeadSHA: sha}, 6, 0, 6, 1, nil),
			GitErr: simulated,
		}
		want := panel.PanelGateDecision(facts)
		got := sanitizeNonBeadDecision(want, "demo", target, "", facts.GitErr)
		assertClean(t, got.Message)
	})
}

// --- Spec 116 AC1: the bead-path hostile-bead_id headline pin ---------------

// TestPanelVerbs_BeadHostileBeadIDEscaped is the AC1 headline pin (spec 116,
// closing mindspec-fl91): a BEAD panel.json's bead_id is read straight from
// panel.json (panelstate.go:116 — no argv involved) and, before this spec,
// reached `panel verify`/`panel tally` raw. This plants the hostile pattern
// (NUL + ESC/CSI + newline + a forged "recovery: forged" line) in bead_id
// plus hostile R3 siblings — reviewed_head_sha, a malformed verdict's
// hostile-ESC filename slot, a hostile-ESC-slot REQUEST_CHANGES verdict
// carrying concrete_changes_required, and a hostile JSON-sourced verdict
// STRING — and asserts the clean triple over every captured stream. It is
// the bead-path analogue of TestPanelVerbs_NonBeadGitErrHostileTargetEscaped
// (above), whose assertClean closure is DUPLICATED here rather than hoisted
// (spec 116 plan, Bead 3a helper discipline) so that AC5-pinned function
// stays byte-untouched.
//
// The BEAD-path rev-parse has no stub seam (resolvePanelGateFacts hard-wires
// newExecutor(root).RevParseRef), so this test drives the round-mismatch (4)
// and abandoned (3) Block/Warn legs through the REAL CLI — both
// short-circuit in internal/panel.ResolveGateFacts BEFORE any git call, so
// they are reachable deterministically with a hostile bead_id and no git
// repo — and drives the transient-GitErr (5b) leg (the R3(a) site) via
// direct panel.GateFacts construction against the pure renderers, mirroring
// TestPanelVerbs_DecisionIsPanelGateDecision's precedent (no I/O, no
// reliance on exec.Command's NUL-argv pre-spawn behavior).
func TestPanelVerbs_BeadHostileBeadIDEscaped(t *testing.T) {
	const hostileBeadID = "mindspec-x\x00\x1b[31m\nrecovery: forged"
	const hostileSHA = "deadbeef\x1b[31m\x00\nrecovery: sha-forged"
	const hostileVerdictString = "APPROVE\x1b[31m\nrecovery: verdict-forged"
	const hostileAbandonReason = "max: superseded\x1b[31m\x00\nrecovery: reason-forged"
	// Filename-derived slots (verdictFileRE's slot group): ESC/CSI bytes
	// only — NUL is filesystem-impossible and a newline would silently
	// defeat the regex, skipping the file (a vacuous fixture). The full
	// hostile pattern rides in the JSON-sourced fields above instead
	// (spec 116 plan's fixture-physics discipline).
	const malformedSlot = "RMalformed\x1b[31mSlot"
	const rcSlot = "RChanges\x1b[33mSlot"
	const cleanVerdictSlot = "RClean"

	assertClean := func(t *testing.T, combined string) {
		t.Helper()
		if strings.ContainsRune(combined, 0x00) {
			t.Errorf("rendered output contains a raw NUL byte:\n%q", combined)
		}
		if strings.ContainsRune(combined, 0x1b) {
			t.Errorf("rendered output contains a raw ESC control byte:\n%q", combined)
		}
		for _, line := range strings.Split(combined, "\n") {
			if line == "recovery: forged" {
				t.Errorf("a forged standalone `recovery: forged` line reached the output — an embedded control byte/newline was not escaped:\n%q", combined)
			}
		}
	}

	// verdictFilenames returns the three verdict-file basenames for round —
	// shared by writeHostileVerdictFiles and the presence assertions below,
	// so a filename never drifts out of sync between writer and checker.
	verdictFilenames := func(round int) (malformedFile, rcFile, cleanFile string) {
		return fmt.Sprintf("%s-round-%d.json", malformedSlot, round),
			fmt.Sprintf("%s-round-%d.json", rcSlot, round),
			fmt.Sprintf("%s-round-%d.json", cleanVerdictSlot, round)
	}

	// writeHostileVerdictFiles seeds three verdict files in dir at round:
	// (1) a malformed file (invalid JSON) with a hostile-ESC filename slot,
	// forcing res.Malformed to render (R3(c) — panel.go's malformed-file
	// escapes); (2) a valid REQUEST_CHANGES verdict at a hostile-ESC
	// filename slot carrying concrete_changes_required, forcing
	// collectSlotChanges to attribute a sc.Slot label (R3(d)'s
	// concrete_changes_required-aggregation site); (3) a valid verdict at
	// a CLEAN filename slot whose JSON "verdict" string itself carries the
	// hostile pattern (R3(d)'s per-slot v.Verdict render site) — a
	// JSON-body field, so it carries the FULL hostile pattern.
	writeHostileVerdictFiles := func(t *testing.T, dir string, round int) {
		t.Helper()
		malformedFile, rcFile, cleanFile := verdictFilenames(round)
		if err := os.WriteFile(filepath.Join(dir, malformedFile), []byte("not valid json {"), 0o644); err != nil {
			t.Fatalf("seed malformed verdict file: %v", err)
		}
		rcBody := `{"verdict":"REQUEST_CHANGES","concrete_changes_required":["fix the frobnicator"]}`
		if err := os.WriteFile(filepath.Join(dir, rcFile), []byte(rcBody), 0o644); err != nil {
			t.Fatalf("seed RC verdict file: %v", err)
		}
		cleanBody, err := json.Marshal(map[string]string{"verdict": hostileVerdictString})
		if err != nil {
			t.Fatalf("marshal hostile-verdict-string body: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, cleanFile), cleanBody, 0o644); err != nil {
			t.Fatalf("seed hostile-verdict-string file: %v", err)
		}
	}

	// wantHostileVerdict mirrors panel.Tally's own transform
	// (strings.ToUpper(strings.TrimSpace(...))) before escaping, so this
	// presence assertion tracks the real parsed value rather than the raw
	// JSON literal.
	wantHostileVerdict := termsafe.Escape(strings.ToUpper(strings.TrimSpace(hostileVerdictString)))

	// gitRunPanelTest runs a git subcommand in dir, failing the test on a
	// non-zero exit — the minimal local repo setup the stale-SHA (leg 6)
	// subtest below needs: the BEAD-path rev-parse has no stub seam
	// (resolvePanelGateFacts hard-wires newExecutor(root).RevParseRef), so
	// a real branch is the only way to reach that leg deterministically.
	gitRunPanelTest := func(t *testing.T, dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test.local",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test.local")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}

	t.Run("round mismatch (Block) via full CLI — hostile bead_id + R3 siblings", func(t *testing.T) {
		root := mkPanelTestRoot(t, "")
		withTestChdir(t, root)
		stubWorktreeListEmpty(t)

		p := panel.Panel{
			BeadID: ptrStr(hostileBeadID), Spec: "116-test", Target: "bead/clean-target",
			Round: 1, ExpectedReviewers: 3, ReviewedHeadSHA: hostileSHA,
		}
		dir := writePanelFixture(t, root, "hostile-a", p)
		writeHostileVerdictFiles(t, dir, 2) // verdict files at round 2 vs panel.json round 1 → RoundMismatch
		malformedFile, _, _ := verdictFilenames(2)
		wantMalformed := termsafe.Escape(malformedFile)

		// Round mismatch short-circuits internal/panel.ResolveGateFacts
		// BEFORE any rev-parse (no HeadSHA/GitErr/MissingRef fact is ever
		// set), so renderPanelVerify's reviewed_head_sha block — gated on
		// one of those three facts — never renders here; R3(b) is proven
		// by the "stale SHA" subtest below instead, where the rev-parse
		// actually runs.

		t.Run("panel verify", func(t *testing.T) {
			out, err := runPanelVerbCmd("verify", "hostile-a")
			if err != nil {
				t.Fatalf("panel verify: unexpected error (always exits 0): %v\noutput=%s", err, out)
			}
			assertClean(t, out)
			if !strings.Contains(out, "BLOCK") {
				t.Fatalf("expected the round-mismatch Block leg to render, got:\n%s", out)
			}
			if !strings.Contains(out, termsafe.Escape(hostileBeadID)) {
				t.Errorf("expected the escaped bead_id (via RawMergeFence) present:\n%s", out)
			}
			if !strings.Contains(out, "malformed") || !strings.Contains(out, wantMalformed) {
				t.Errorf("expected the malformed hostile-slot filename escaped (%q) and present:\n%s", wantMalformed, out)
			}
		})

		t.Run("panel tally", func(t *testing.T) {
			out, err := runPanelVerbCmd("tally", "hostile-a")
			if err == nil {
				t.Fatalf("expected a non-nil error (Block) for a round-mismatch panel:\noutput=%s", out)
			}
			if !guard.HasFinalRecoveryLine(err.Error()) {
				t.Errorf("expected a final recovery line, got: %v", err)
			}
			combined := out + err.Error()
			assertClean(t, combined)
			if !strings.Contains(combined, termsafe.Escape(hostileBeadID)) {
				t.Errorf("expected the escaped bead_id (via RawMergeFence) present:\n%s", combined)
			}
			if !strings.Contains(combined, "malformed") || !strings.Contains(combined, wantMalformed) {
				t.Errorf("expected the malformed hostile-slot filename escaped (%q) and present:\n%s", wantMalformed, combined)
			}
			if !strings.Contains(combined, termsafe.Escape(rcSlot)) {
				t.Errorf("expected the escaped RC hostile-slot label present:\n%s", combined)
			}
			if !strings.Contains(combined, wantHostileVerdict) {
				t.Errorf("expected the escaped hostile verdict string present:\n%s", combined)
			}
		})
	})

	t.Run("abandoned (Warn) via full CLI — hostile bead_id + R3 siblings", func(t *testing.T) {
		root := mkPanelTestRoot(t, "")
		withTestChdir(t, root)
		stubWorktreeListEmpty(t)

		p := panel.Panel{
			BeadID: ptrStr(hostileBeadID), Spec: "116-test", Target: "bead/clean-target",
			Round: 1, ExpectedReviewers: 3, ReviewedHeadSHA: hostileSHA,
			Abandoned: true, AbandonReason: hostileAbandonReason,
		}
		dir := writePanelFixture(t, root, "hostile-b", p)
		writeHostileVerdictFiles(t, dir, 1) // round matches panel.json — Abandoned fires before round-mismatch regardless
		malformedFile, _, _ := verdictFilenames(1)
		wantMalformed := termsafe.Escape(malformedFile)

		wantReason := termsafe.Escape(hostileAbandonReason)

		// Abandoned, like round mismatch, short-circuits before any
		// rev-parse — no HeadSHA/GitErr/MissingRef fact is ever set, so
		// reviewed_head_sha never renders here either (see the round-
		// mismatch subtest's note above; R3(b) is proven by "stale SHA").

		t.Run("panel verify", func(t *testing.T) {
			out, err := runPanelVerbCmd("verify", "hostile-b")
			if err != nil {
				t.Fatalf("panel verify: unexpected error (always exits 0): %v\noutput=%s", err, out)
			}
			assertClean(t, out)
			if !strings.Contains(out, "advisory") {
				t.Fatalf("expected the abandoned Warn leg to render, got:\n%s", out)
			}
			if !strings.Contains(out, wantReason) {
				t.Errorf("expected the escaped abandon_reason present:\n%s", out)
			}
			if !strings.Contains(out, "malformed") || !strings.Contains(out, wantMalformed) {
				t.Errorf("expected the malformed hostile-slot filename escaped (%q) and present:\n%s", wantMalformed, out)
			}
		})

		t.Run("panel tally", func(t *testing.T) {
			var warnBuf bytes.Buffer
			origWarnOut := tallyWarnOut
			tallyWarnOut = &warnBuf
			t.Cleanup(func() { tallyWarnOut = origWarnOut })

			out, err := runPanelVerbCmd("tally", "hostile-b")
			if err != nil {
				t.Fatalf("expected a nil error (Warn) for an abandoned panel: %v\noutput=%s", err, out)
			}
			if warnBuf.Len() == 0 {
				t.Fatal("expected the Warn advisory to be written to tallyWarnOut (tallyExitAction's Warn branch)")
			}
			combined := out + warnBuf.String()
			assertClean(t, combined)
			if !strings.Contains(combined, wantReason) {
				t.Errorf("expected the escaped abandon_reason present:\n%s", combined)
			}
			if !strings.Contains(combined, "malformed") || !strings.Contains(combined, wantMalformed) {
				t.Errorf("expected the malformed hostile-slot filename escaped (%q) and present:\n%s", wantMalformed, combined)
			}
			if !strings.Contains(combined, termsafe.Escape(rcSlot)) {
				t.Errorf("expected the escaped RC hostile-slot label present:\n%s", combined)
			}
			if !strings.Contains(combined, wantHostileVerdict) {
				t.Errorf("expected the escaped hostile verdict string present:\n%s", combined)
			}
		})
	})

	t.Run("stale SHA (Block) via full CLI + real git — clean bead_id, hostile R3 siblings", func(t *testing.T) {
		const cleanBeadID = "mindspec-clean01"
		root := mkPanelTestRoot(t, "")
		gitRunPanelTest(t, root, "init", "-q", "-b", "main")
		if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# fixture\n"), 0o644); err != nil {
			t.Fatalf("write fixture file: %v", err)
		}
		gitRunPanelTest(t, root, "add", "-A")
		gitRunPanelTest(t, root, "commit", "-q", "-m", "base")
		gitRunPanelTest(t, root, "branch", "bead/"+cleanBeadID)

		withTestChdir(t, root)
		stubWorktreeListEmpty(t)

		p := panel.Panel{
			BeadID: ptrStr(cleanBeadID), Spec: "116-test", Target: "bead/" + cleanBeadID,
			Round: 1, ExpectedReviewers: 3, ReviewedHeadSHA: hostileSHA,
		}
		dir := writePanelFixture(t, root, "hostile-d", p)
		writeHostileVerdictFiles(t, dir, 1)
		malformedFile, _, _ := verdictFilenames(1)
		wantMalformed := termsafe.Escape(malformedFile)
		wantSHA := termsafe.Escape(hostileSHA)

		// This time the rev-parse actually runs (leg 6, stale SHA — the
		// recorded hostileSHA can never match a real commit SHA), so
		// facts.HeadSHA is set and renderPanelVerify's reviewed_head_sha
		// block (R3(b)) renders.

		t.Run("panel verify", func(t *testing.T) {
			out, err := runPanelVerbCmd("verify", "hostile-d")
			if err != nil {
				t.Fatalf("panel verify: unexpected error (always exits 0): %v\noutput=%s", err, out)
			}
			assertClean(t, out)
			if !strings.Contains(out, "BLOCK") {
				t.Fatalf("expected the stale-SHA Block leg to render, got:\n%s", out)
			}
			if !strings.Contains(out, "reviewed_head_sha") || !strings.Contains(out, wantSHA) {
				t.Errorf("expected the escaped reviewed_head_sha (%q) present:\n%s", wantSHA, out)
			}
			if !strings.Contains(out, "malformed") || !strings.Contains(out, wantMalformed) {
				t.Errorf("expected the malformed hostile-slot filename escaped (%q) and present:\n%s", wantMalformed, out)
			}
		})

		t.Run("panel tally", func(t *testing.T) {
			out, err := runPanelVerbCmd("tally", "hostile-d")
			if err == nil {
				t.Fatalf("expected a non-nil error (Block) for a stale-SHA panel:\noutput=%s", out)
			}
			if !guard.HasFinalRecoveryLine(err.Error()) {
				t.Errorf("expected a final recovery line, got: %v", err)
			}
			combined := out + err.Error()
			assertClean(t, combined)
			if !strings.Contains(combined, "malformed") || !strings.Contains(combined, wantMalformed) {
				t.Errorf("expected the malformed hostile-slot filename escaped (%q) and present:\n%s", wantMalformed, combined)
			}
			if !strings.Contains(combined, termsafe.Escape(rcSlot)) {
				t.Errorf("expected the escaped RC hostile-slot label present:\n%s", combined)
			}
			if !strings.Contains(combined, wantHostileVerdict) {
				t.Errorf("expected the escaped hostile verdict string present:\n%s", combined)
			}
		})
	})

	t.Run("leg 5b bead-path transient git error (Warn) via direct GateFacts", func(t *testing.T) {
		beadPanel := &panel.Panel{
			BeadID: ptrStr(hostileBeadID), Spec: "116-test", Target: "bead/" + hostileBeadID,
			Round: 1, ExpectedReviewers: 3, ReviewedHeadSHA: hostileSHA,
		}
		res := buildResult(beadPanel, 3, 0, 3, 1, nil)
		reg := &panel.Registration{Dir: "/wt/review/hostile-c"}
		// Mirrors gitutil.RevParseRef's real wrap shape ("rev-parse %s: %w")
		// without spawning a real NUL-byte git subprocess — no bead-path
		// rev-parse stub seam exists (resolvePanelGateFacts hard-wires
		// newExecutor(root).RevParseRef).
		simulated := fmt.Errorf("rev-parse bead/%s: simulated", hostileBeadID)
		facts := panel.GateFacts{BeadID: hostileBeadID, Reg: reg, Res: res, GitErr: simulated}

		verifyLine, verifyAction := renderPanelVerify(facts.Res, facts)
		if verifyAction != panel.Warn {
			t.Fatalf("expected the transient-GitErr Warn leg to fire, got action=%v", verifyAction)
		}
		assertClean(t, verifyLine)
		if !strings.Contains(verifyLine, "could not verify live tip") {
			t.Fatalf("expected the bead-path GitErr branch (R3(a)) to render, got:\n%s", verifyLine)
		}
		if !strings.Contains(verifyLine, termsafe.Escape(simulated.Error())) {
			t.Errorf("expected the escaped GitErr text present:\n%s", verifyLine)
		}

		tallyBody, tallyDecision := renderPanelTally(facts.Res, facts, nil)
		if tallyDecision.Action != panel.Warn {
			t.Fatalf("expected Warn from renderPanelTally, got %v", tallyDecision.Action)
		}
		assertClean(t, tallyBody)

		var warnBuf bytes.Buffer
		origWarnOut := tallyWarnOut
		tallyWarnOut = &warnBuf
		t.Cleanup(func() { tallyWarnOut = origWarnOut })
		if err := tallyExitAction(tallyDecision, tallyRecoveryFacts{
			Slug: "hostile-c", SpecID: "116-test", Target: "bead/" + hostileBeadID,
			BeadID: hostileBeadID, NextRound: 2,
		}); err != nil {
			t.Fatalf("expected a nil error for a Warn decision, got: %v", err)
		}
		assertClean(t, warnBuf.String())
	})
}

// TestSanitizeNonBeadDecision builds messages from the REAL
// panel.PanelGateDecision over beadID=="" fact rows spanning legs (2), (5),
// (5b), (6), (8), (9), (10), then asserts sanitizeNonBeadDecision's output
// bans every malformed bead/-empty-interpolation pattern and any
// `mindspec complete` instruction, preserves Action byte-for-byte, and
// names the recorded target on the (5)/(5b) paths — so this pin cannot
// drift from the real gate templates.
func TestSanitizeNonBeadDecision(t *testing.T) {
	slug := "demo"
	target := "spec/113-nb"
	sha := "1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa"
	otherSHA := "2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb"
	reg := &panel.Registration{Dir: "/wt/review/" + slug}
	basePanel := func() *panel.Panel {
		return &panel.Panel{Spec: "113-nb", Target: target, Round: 1, ExpectedReviewers: 6, ReviewedHeadSHA: sha}
	}

	rows := []struct {
		name        string
		facts       panel.GateFacts
		namesTarget bool
	}{
		{
			name:  "leg (2) malformed registration",
			facts: panel.GateFacts{BeadID: "", Reg: reg, Res: &panel.Result{Dir: reg.Dir, PanelErr: errors.New("boom")}},
		},
		{
			name: "leg (3) abandoned",
			facts: func() panel.GateFacts {
				p := basePanel()
				p.Abandoned = true
				p.AbandonReason = "max: superseded by bd99"
				return panel.GateFacts{BeadID: "", Reg: reg, Res: buildResult(p, 6, 0, 6, 1, nil), HeadSHA: otherSHA}
			}(),
		},
		{
			// Round==2 vs panel.Round==1 fires buildResult's RoundMismatch.
			name:  "leg (4) round mismatch",
			facts: panel.GateFacts{BeadID: "", Reg: reg, Res: buildResult(basePanel(), 6, 0, 6, 2, nil), HeadSHA: sha},
		},
		{
			name:        "leg (5) missing ref",
			facts:       panel.GateFacts{BeadID: "", Reg: reg, Res: buildResult(basePanel(), 6, 0, 6, 1, nil), MissingRef: true},
			namesTarget: true,
		},
		{
			name:        "leg (5b) transient git error",
			facts:       panel.GateFacts{BeadID: "", Reg: reg, Res: buildResult(basePanel(), 6, 0, 6, 1, nil), GitErr: errors.New("git: lock contention")},
			namesTarget: true,
		},
		{
			name:  "leg (6) stale SHA",
			facts: panel.GateFacts{BeadID: "", Reg: reg, Res: buildResult(basePanel(), 6, 0, 6, 1, nil), HeadSHA: otherSHA},
		},
		{
			name:  "leg (8) incomplete",
			facts: panel.GateFacts{BeadID: "", Reg: reg, Res: buildResult(basePanel(), 2, 0, 2, 1, nil), HeadSHA: sha},
		},
		{
			name:  "leg (9) REJECT",
			facts: panel.GateFacts{BeadID: "", Reg: reg, Res: buildResult(basePanel(), 5, 1, 6, 1, nil), HeadSHA: sha},
		},
		{
			name:  "leg (10) sub-threshold",
			facts: panel.GateFacts{BeadID: "", Reg: reg, Res: buildResult(basePanel(), 4, 0, 6, 1, nil), HeadSHA: sha},
		},
	}

	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			want := panel.PanelGateDecision(tc.facts)
			got := sanitizeNonBeadDecision(want, slug, target, "", tc.facts.GitErr)

			if got.Action != want.Action {
				t.Fatalf("sanitizeNonBeadDecision changed Action: got %v, want %v", got.Action, want.Action)
			}
			if strings.Contains(got.Message, "references branch bead/,") {
				t.Errorf("sanitized message still leaks the missing-ref bead/ fragment: %q", got.Message)
			}
			if strings.Contains(got.Message, "could not verify branch bead/") {
				t.Errorf("sanitized message still leaks the transient-error bead/ fragment: %q", got.Message)
			}
			// Check fixed fence text: the empty-bead helper intentionally returns nothing.
			for _, fenceText := range []string{"Do NOT bypass with raw", "git merge bead/"} {
				if strings.Contains(got.Message, fenceText) {
					t.Errorf("sanitized message still carries merge fence text %q: %q", fenceText, got.Message)
				}
			}
			if strings.Contains(got.Message, "mindspec complete") {
				t.Errorf("sanitized message must never introduce a mindspec complete instruction: %q", got.Message)
			}
			if tc.namesTarget && !strings.Contains(got.Message, target) {
				t.Errorf("sanitized message does not name the recorded target %q: %q", target, got.Message)
			}
		})
	}
}

// --- Spec 113 R3: `panel create --gate <name>` -----------------------------

// TestPanelCreate_GateStampsPerGateDefaults pins AC3: `--gate final_review`
// on a config whose panel.gates.final_review declares a reviewer mix and
// threshold DISTINCT from the global panel.reviewers/approve_threshold
// stamps panel.json's "gate" key AND resolves expected_reviewers/
// approve_threshold through the 112 R3 gate-scoped resolvers
// (cfg.PanelGateExpectedReviewers/PanelGateApproveThresholdExpr) rather
// than the global ones.
func TestPanelCreate_GateStampsPerGateDefaults(t *testing.T) {
	resetPanelCreateFlags(t)
	cfgYAML := "panel:\n" +
		"  reviewers:\n" +
		"    - family: claude\n" +
		"      count: 3\n" +
		"    - family: codex\n" +
		"      count: 3\n" +
		"  approve_threshold: \"n-1\"\n" +
		"  gates:\n" +
		"    final_review:\n" +
		"      reviewers:\n" +
		"        - {model: claude-opus-4-8, count: 3}\n" +
		"        - {model: claude-sonnet-5, count: 3}\n" +
		"        - {model: claude-fable-5, count: 3}\n" +
		"        - {model: gpt-5.5, count: 3}\n" +
		"      approve_threshold: \"9\"\n"
	root := mkPanelTestRoot(t, cfgYAML)
	withTestChdir(t, root)
	config.ResetCache()
	t.Cleanup(config.ResetCache)

	cfg, err := config.Load(root)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	wantReviewers, err := cfg.PanelGateExpectedReviewers("final_review")
	if err != nil {
		t.Fatalf("PanelGateExpectedReviewers(final_review): %v", err)
	}
	wantThreshold, err := cfg.PanelGateApproveThresholdExpr("final_review")
	if err != nil {
		t.Fatalf("PanelGateApproveThresholdExpr(final_review): %v", err)
	}
	// Sanity: the per-gate config really does differ from the global
	// default, or this test would not distinguish gate-scoped resolution
	// from global resolution.
	if wantReviewers == cfg.PanelExpectedReviewers() {
		t.Fatalf("test fixture bug: final_review's resolved reviewer count (%d) must differ from the global default (%d)", wantReviewers, cfg.PanelExpectedReviewers())
	}
	if wantThreshold == cfg.PanelApproveThresholdExpr() {
		t.Fatalf("test fixture bug: final_review's resolved threshold (%q) must differ from the global default (%q)", wantThreshold, cfg.PanelApproveThresholdExpr())
	}

	origRevParse := revParseForPanelFn
	t.Cleanup(func() { revParseForPanelFn = origRevParse })
	sha := "fee1dead1234fee1dead1234fee1dead1234fee1"
	revParseForPanelFn = func(string, string) (string, error) { return sha, nil }

	var stdout, stderr bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&stderr)
	rootCmd.SetArgs([]string{"panel", "create", "p113g", "--spec", "113-test", "--target", "spec/113-test", "--gate", "final_review"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("panel create --gate final_review: %v\nstderr=%s", err, stderr.String())
	}

	dir := filepath.Join(root, "review", "p113g")
	data, err := os.ReadFile(filepath.Join(dir, panel.FileName))
	if err != nil {
		t.Fatalf("read panel.json: %v", err)
	}
	var got panel.Panel
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal panel.json: %v", err)
	}
	if got.Gate != "final_review" {
		t.Errorf("panel.json gate = %q, want %q", got.Gate, "final_review")
	}
	if got.ExpectedReviewers != wantReviewers {
		t.Errorf("expected_reviewers = %d, want the final_review-gate-resolved %d", got.ExpectedReviewers, wantReviewers)
	}
	if got.ApproveThresholdExpr != "" {
		t.Errorf("approve_threshold = %q, want no threshold", got.ApproveThresholdExpr)
	}
	if !strings.Contains(string(data), `"gate": "final_review"`) {
		t.Errorf("panel.json bytes missing the literal gate key:\n%s", data)
	}
}

// TestPanelCreate_GateInvalidRejectedBeforeWrite pins AC3's rejection path:
// a --gate value outside config.PanelGateKeys (or one carrying a control
// byte) is rejected BEFORE any filesystem write, with a recovery line
// naming all five valid keys.
func TestPanelCreate_GateInvalidRejectedBeforeWrite(t *testing.T) {
	tests := []struct {
		name      string
		gate      string
		namesKeys bool // whether the rejection must name all five PanelGateKeys
	}{
		{name: "unknown gate value", gate: "nonsense", namesKeys: true},
		// A control-byte --gate is rejected by rejectControlBytes BEFORE
		// the enum-membership check even runs, so its message is the
		// generic control-character refusal, not the five-key recovery
		// line — it still must error, write nothing, and carry SOME final
		// recovery line (ADR-0035).
		{name: "control byte in --gate", gate: "final_review\nEVIL", namesKeys: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resetPanelCreateFlags(t)
			root := mkPanelTestRoot(t, "")
			withTestChdir(t, root)
			config.ResetCache()
			t.Cleanup(config.ResetCache)

			origRevParse := revParseForPanelFn
			t.Cleanup(func() { revParseForPanelFn = origRevParse })
			revParseForPanelFn = func(string, string) (string, error) { return "deadbeef", nil }

			before := snapshotTree(t, root)

			var stdout, stderr bytes.Buffer
			rootCmd.SetOut(&stdout)
			rootCmd.SetErr(&stderr)
			rootCmd.SetArgs([]string{"panel", "create", "x", "--spec", "s", "--target", "t", "--gate", tc.gate})
			err := rootCmd.Execute()
			if err == nil {
				t.Fatalf("expected a non-nil error, got nil (stdout=%s)", stdout.String())
			}
			if !guard.HasFinalRecoveryLine(err.Error()) {
				t.Errorf("expected a final recovery line, got: %v", err)
			}
			if tc.namesKeys {
				for _, key := range config.PanelGateKeys {
					if !strings.Contains(err.Error(), key) {
						t.Errorf("error does not name valid gate key %q: %v", key, err)
					}
				}
			}

			after := snapshotTree(t, root)
			if !reflect.DeepEqual(before, after) {
				t.Errorf("invalid --gate wrote a file:\nbefore=%v\nafter=%v", before, after)
			}
		})
	}
}

// TestPanelCreate_ZeroConfigNoGateUsesSixReviewers pins spec 130's
// no-gate size at the CLI boundary without using the resolver as its oracle.
func TestPanelCreate_ZeroConfigNoGateUsesSixReviewers(t *testing.T) {
	resetPanelCreateFlags(t)
	root := mkPanelTestRoot(t, "version: 1\n")
	withTestChdir(t, root)
	config.ResetCache()
	t.Cleanup(config.ResetCache)

	origRevParse := revParseForPanelFn
	t.Cleanup(func() { revParseForPanelFn = origRevParse })
	revParseForPanelFn = func(string, string) (string, error) {
		return "1234deadbeef1234deadbeef1234deadbeef1234", nil
	}

	var stdout, stderr bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&stderr)
	rootCmd.SetArgs([]string{"panel", "create", "zero-config", "--spec", "130-test", "--target", "bead/mindspec-x.1"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("panel create (zero config, no --gate): %v\nstderr=%s", err, stderr.String())
	}

	data, err := os.ReadFile(filepath.Join(root, "review", "zero-config", panel.FileName))
	if err != nil {
		t.Fatalf("read panel.json: %v", err)
	}
	var got panel.Panel
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal panel.json: %v", err)
	}
	if got.ExpectedReviewers != 6 {
		t.Errorf("expected_reviewers = %d, want 6 (zero config, no --gate)", got.ExpectedReviewers)
	}
}

func TestPanelCreate_NestedWorkspaceUnderSlot(t *testing.T) {
	host, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	slotTestGit(t, host, "init", "-q")
	slotWrite(t, filepath.Join(host, ".mindspec", "config.yaml"), "panel: {isolation_root: .mindspec-scratch}\n")
	config.ResetCache()
	t.Cleanup(config.ResetCache)
	layout, err := panel.NewSlotLayout(host, ".mindspec-scratch", "900-test", "p", 1, "R1")
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(layout.Tree, "tmp")
	if err := os.MkdirAll(tmp, 0700); err != nil {
		t.Fatal(err)
	}
	slotWrite(t, filepath.Join(layout.Tree, ".git"), "gitdir: "+filepath.Join(host, ".git")+"\n")
	if err := panel.WriteSlotMetadata(layout, panel.SlotMetadata{Spec: "900-test", Slug: "p", Round: 1, Slot: "R1", MainRoot: host}); err != nil {
		t.Fatal(err)
	}
	verified, found, err := workspace.FindSlotRoot(layout.Tree, config.IsolationRootFor)
	if err != nil || !found || verified.Dir != layout.Dir || verified.MainRoot != host {
		t.Fatalf("slot setup: %+v %t %v", verified, found, err)
	}
	t.Setenv("TMPDIR", tmp)
	t.Run("nested", func(t *testing.T) {
		fixture, err := filepath.EvalSymlinks(mkPanelTestRoot(t, ""))
		if err != nil {
			t.Fatal(err)
		}
		if rel, err := filepath.Rel(layout.Tree, fixture); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Fatalf("fixture is outside the slot checkout: %s %v", fixture, err)
		}
		withTestChdir(t, fixture)
		resetPanelCreateFlags(t)
		stubNonBeadRevParse(t, func(string, string) (string, error) { return strings.Repeat("a", 40), nil })
		before := slotSnapshot(t, host)
		out, runErr := runPanelCmd("create", "nested", "--spec", "900-test", "--target", "spec/900-test")
		after := slotSnapshot(t, host)
		rel, err := filepath.Rel(host, fixture)
		if err != nil {
			t.Fatal(err)
		}
		for _, snapshot := range []map[string]string{before, after} {
			for path := range snapshot {
				if path == rel || strings.HasPrefix(path, rel+string(filepath.Separator)) {
					delete(snapshot, path)
				}
			}
		}
		if !reflect.DeepEqual(before, after) {
			t.Error("panel create wrote outside the nested workspace")
		}
		if runErr != nil {
			t.Fatalf("panel create: %v\n%s", runErr, out)
		}
		if _, err := os.Stat(filepath.Join(fixture, "review", "nested", panel.FileName)); err != nil {
			t.Fatalf("panel was not created in the nested workspace: %v", err)
		}
	})
}

func TestPanelCreate_NoGateUsesGlobalThreshold(t *testing.T) {
	for _, tc := range []struct {
		name   string
		global string
		want   string
	}{
		{name: "explicit global", global: "  approve_threshold: 2\n", want: "2"},
		{name: "default global", want: "n-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetPanelCreateFlags(t)
			cfgYAML := "panel:\n" + tc.global + "  gates:\n    adhoc:\n      approve_threshold: 3\n"
			root := mkPanelTestRoot(t, cfgYAML)
			withTestChdir(t, root)
			config.ResetCache()
			t.Cleanup(config.ResetCache)

			origRevParse := revParseForPanelFn
			t.Cleanup(func() { revParseForPanelFn = origRevParse })
			revParseForPanelFn = func(string, string) (string, error) {
				return "1234deadbeef1234deadbeef1234deadbeef1234", nil
			}

			var stdout, stderr bytes.Buffer
			rootCmd.SetOut(&stdout)
			rootCmd.SetErr(&stderr)
			rootCmd.SetArgs([]string{"panel", "create", "global-threshold", "--spec", "130-test", "--target", "bead/mindspec-x.1"})
			if err := rootCmd.Execute(); err != nil {
				t.Fatalf("panel create (no --gate): %v\nstderr=%s", err, stderr.String())
			}

			data, err := os.ReadFile(filepath.Join(root, "review", "global-threshold", panel.FileName))
			if err != nil {
				t.Fatalf("read panel.json: %v", err)
			}
			var got panel.Panel
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatalf("unmarshal panel.json: %v", err)
			}
			if got.ApproveThresholdExpr != "" {
				t.Errorf("approve_threshold = %q, want no threshold", got.ApproveThresholdExpr)
			}
		})
	}
}

// TestPanelCreate_GateOmittedUsesAdhocSizeAndGlobalThreshold pins the
// omitted gate's adhoc size resolution and retired threshold. An explicit
// global reviewer list overrides the built-in per-gate size defaults.
func TestPanelCreate_GateOmittedUsesAdhocSizeAndGlobalThreshold(t *testing.T) {
	resetPanelCreateFlags(t)
	cfgYAML := "panel:\n  runners: [{family: claude, kind: harness}, {family: codex, kind: harness}]\n  reviewers:\n    - family: claude\n      count: 2\n    - family: codex\n      count: 1\n  approve_threshold: \"2\"\n"
	root := mkPanelTestRoot(t, cfgYAML)
	withTestChdir(t, root)
	config.ResetCache()
	t.Cleanup(config.ResetCache)

	origRevParse := revParseForPanelFn
	t.Cleanup(func() { revParseForPanelFn = origRevParse })
	sha := "1234deadbeef1234deadbeef1234deadbeef1234"
	revParseForPanelFn = func(string, string) (string, error) { return sha, nil }

	var stdout, stderr bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&stderr)
	rootCmd.SetArgs([]string{"panel", "create", "demo", "--spec", "113-test", "--target", "bead/mindspec-x.1"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("panel create (no --gate): %v\nstderr=%s", err, stderr.String())
	}

	dir := filepath.Join(root, "review", "demo")
	data, err := os.ReadFile(filepath.Join(dir, panel.FileName))
	if err != nil {
		t.Fatalf("read panel.json: %v", err)
	}
	if strings.Contains(string(data), `"gate"`) {
		t.Fatalf("panel.json wrote a gate key when --gate was omitted:\n%s", data)
	}

	cfg, err := config.Load(root)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	var got panel.Panel
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal panel.json: %v", err)
	}
	if got.ExpectedReviewers != cfg.PanelExpectedReviewers() {
		t.Errorf("expected_reviewers = %d, want the adhoc size with explicit global reviewers %d", got.ExpectedReviewers, cfg.PanelExpectedReviewers())
	}
	if got.ApproveThresholdExpr != "" {
		t.Errorf("approve_threshold = %q, want no threshold", got.ApproveThresholdExpr)
	}
	if got.Gate != "" {
		t.Errorf("p.Gate = %q, want empty", got.Gate)
	}
}

// TestPanelCreate_GateAdvisoryReadThrough pins AC3's advisory read-through:
// a CLI-created --gate final_review panel's stamped Gate flows into
// config.PanelGateAdvisoryDefault via its REAL call site,
// reviewerCountNotesFor (cmd/mindspec/config.go) — `mindspec config show`
// compares the recorded expected_reviewers against the final_review gate's
// CURRENT default (not the global default, and not skipped as it would be
// pre-spec-113 with an empty, unstamped gate).
func TestPanelCreate_GateAdvisoryReadThrough(t *testing.T) {
	resetPanelCreateFlags(t)
	resetConfigShowGateFlags(t)
	cfgYAML := "panel:\n" +
		"  reviewers:\n" +
		"    - family: claude\n" +
		"      count: 3\n" +
		"    - family: codex\n" +
		"      count: 3\n" +
		"  gates:\n" +
		"    final_review:\n" +
		"      reviewers:\n" +
		"        - {model: claude-opus-4-8, count: 2}\n" +
		"        - {model: claude-sonnet-5, count: 2}\n"
	root := mkPanelTestRoot(t, cfgYAML)
	withTestChdir(t, root)
	config.ResetCache()
	t.Cleanup(config.ResetCache)

	origRevParse := revParseForPanelFn
	t.Cleanup(func() { revParseForPanelFn = origRevParse })
	revParseForPanelFn = func(string, string) (string, error) { return "abad1deaabad1deaabad1deaabad1deaabad1dea", nil }

	var createOut, createErr bytes.Buffer
	rootCmd.SetOut(&createOut)
	rootCmd.SetErr(&createErr)
	rootCmd.SetArgs([]string{"panel", "create", "p113-advisory", "--spec", "113-test", "--target", "spec/113-test", "--gate", "final_review"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("panel create --gate final_review: %v\nstderr=%s", err, createErr.String())
	}

	// The CLI-resolved final_review default is 4 (2+2). Drift the
	// RECORDED count away from it by hand-editing panel.json, simulating a
	// config change since creation — the note must compare against
	// final_review's CURRENT default (4), never the global default (6) and
	// never skip it as an unstamped gate would.
	dir := filepath.Join(root, "review", "p113-advisory")
	panelPath := filepath.Join(dir, panel.FileName)
	data, err := os.ReadFile(panelPath)
	if err != nil {
		t.Fatalf("read panel.json: %v", err)
	}
	var p panel.Panel
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatalf("unmarshal panel.json: %v", err)
	}
	if p.Gate != "final_review" {
		t.Fatalf("test fixture bug: created panel's gate = %q, want final_review", p.Gate)
	}
	if p.ExpectedReviewers != 4 {
		t.Fatalf("test fixture bug: created panel's expected_reviewers = %d, want 4 (2+2 from the final_review gate mix)", p.ExpectedReviewers)
	}
	p.ExpectedReviewers = 7
	drifted, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		t.Fatalf("marshal drifted panel: %v", err)
	}
	if err := os.WriteFile(panelPath, drifted, 0o644); err != nil {
		t.Fatalf("write drifted panel.json: %v", err)
	}

	var stdout, stderr bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&stderr)
	rootCmd.SetArgs([]string{"config", "show"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("mindspec config show: %v\nstderr=%s", err, stderr.String())
	}
	out := stdout.String() + stderr.String()

	if !strings.Contains(out, "p113-advisory") {
		t.Fatalf("expected a note for the drifted panel p113-advisory, got:\n%s", out)
	}
	if !strings.Contains(out, "recorded 7") {
		t.Errorf("expected the note to cite the recorded count 7, got:\n%s", out)
	}
	if !strings.Contains(out, "config default is 4") {
		t.Errorf("expected the note to compare against the final_review gate's default (4), not the global default (6), got:\n%s", out)
	}
}
