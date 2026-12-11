package approve

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/bead"
	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/frontmatter"
	"github.com/mrmaxsteel/mindspec/internal/guard"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate/idrender"
	"github.com/mrmaxsteel/mindspec/internal/next"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/recording"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/validate"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
	"github.com/mrmaxsteel/mindspec/internal/workspace/containment"
	"gopkg.in/yaml.v3"
)

// specRunBDFn is a package-level variable for testability.
var specRunBDFn = bead.RunBD

// SetSpecRunBDForTest swaps specRunBDFn for testing and returns a restore function.
func SetSpecRunBDForTest(fn func(args ...string) ([]byte, error)) func() {
	orig := specRunBDFn
	specRunBDFn = fn
	return func() { specRunBDFn = orig }
}

// specMergeMetadataFn wraps bead.MergeMetadata for testability (spec 128
// Bead 7 — matches the established planMergeMetadataFn/implMergeMetadataFn/
// adoptMergeMetadataFn convention).
var specMergeMetadataFn = bead.MergeMetadata

// SetSpecMergeMetadataForTest swaps specMergeMetadataFn for testing and
// returns a restore function.
func SetSpecMergeMetadataForTest(fn func(issueID string, updates map[string]interface{}) error) func() {
	orig := specMergeMetadataFn
	specMergeMetadataFn = fn
	return func() { specMergeMetadataFn = orig }
}

// SpecResult holds the result of spec approval.
type SpecResult struct {
	SpecID   string
	Warnings []string
}

// ApproveSpec validates and approves a spec, updating lifecycle and setting state.
func ApproveSpec(root, specID, approvedBy string, exec executor.Executor) (*SpecResult, error) {
	if err := validate.SpecID(specID); err != nil {
		return nil, err
	}
	result := &SpecResult{SpecID: specID}

	// Step 1: Validate (SpecDir is worktree-aware per ADR-0022)
	vr := validate.ValidateSpec(root, specID)
	if vr.HasFailures() {
		return nil, fmt.Errorf("spec validation failed:\n%s", vr.FormatText())
	}

	specDir, err := workspace.SpecDir(root, specID)
	if err != nil {
		return nil, err
	}
	worktree := workspace.TreeRootForSpecDir(specDir)
	var gateWarnings bytes.Buffer
	outcome, err := runLifecycleGate(root, specID, "spec_approve", worktree, &gateWarnings)
	if err != nil {
		return nil, err
	}
	appendDocumentGateWarnings(&result.Warnings, gateWarnings.String())

	specNum, _ := parseSpecID(specID)
	epicCache := phase.NewCache()
	existingEpicID, lookupErr := epicCache.FindEpicBySpecID(specID)
	if lookupErr != nil && !errors.Is(lookupErr, phase.ErrNoEpicForSpec) {
		if errors.Is(lookupErr, phase.ErrSpecResolution) {
			return nil, lookupErr
		}
		return nil, fmt.Errorf("%w\nrecovery: mindspec spec approve %s", next.RenderBDError(lookupErr), idrender.Spec(specID))
	}

	deferralIDs, err := specPlanDeferralIDs(root, worktree, specID, exec)
	if err != nil {
		return nil, err
	}

	if existingEpicID != "" && deferralIDs != nil {
		epics, err := epicCache.AllEpics()
		if err != nil {
			return nil, err
		}
		ids := map[string]bool{}
		for _, id := range deferralIDs {
			ids[id] = true
		}
		for _, epic := range epics {
			if epic.ID != existingEpicID {
				continue
			}
			recorded, err := recordedPlanDeferralIDs(epic.Metadata)
			if err != nil {
				return nil, fmt.Errorf("%w\nrecovery: repair the epic plan_deferral_ids and run the same command again", err)
			}
			for _, id := range recorded {
				ids[id] = true
			}
		}
		deferralIDs = sortedDeferralIDs(ids)
	}

	fork := ""
	if existingEpicID == "" {
		if specNum > 0 {
			if err := phase.CheckSpecNumberCollision(specNum); err != nil {
				return nil, fmt.Errorf("spec number collision: %w", err)
			}
		}
		fork, err = specForkSHA(specID, exec)
		if err != nil {
			return nil, err
		}
	}

	// Step 2: Update spec frontmatter + markdown Approval section.
	specPath := filepath.Join(specDir, "spec.md")
	if err = updateSpecApprovalWithGate(specPath, approvedBy, outcome); err != nil {
		return nil, fmt.Errorf("updating spec approval: %w", err)
	}

	// Step 3: Create lifecycle epic in beads (ADR-0023).
	// Epic creation = spec approval gate. The epic's existence is the durable record.
	// Idempotent: if the epic already exists (e.g., pre-created by test setup or
	// a previous approval attempt), skip creation.
	if existingEpicID != "" {
		// Epic already exists — skip creation (idempotent).
		result.Warnings = append(result.Warnings, fmt.Sprintf("lifecycle epic already exists: %s", existingEpicID))
		// Spec 128 R3.6 (round-4 G2): see backfillExistingEpicPhase's
		// doc comment for the chosen disposition and rationale.
		// Final-review round 1 (R2/G3): the backfill error can chain a
		// bd merge-write failure's raw stderr — wrap before
		// DescribeLockFailure renders it (bdRenderedError preserves
		// Unwrap, so the timeout classification inside is unchanged).
		if msg, err := backfillExistingEpicPhase(root, existingEpicID); err != nil {
			result.Warnings = append(result.Warnings, phase.DescribeLockFailure(next.RenderBDError(err), fmt.Sprintf("mindspec spec approve %s", idrender.Spec(specID))))
		} else if msg != "" {
			result.Warnings = append(result.Warnings, msg)
		}
	} else {
		// Seed the phase and fork in the epic create.
		metadataFields := map[string]interface{}{"spec_id": specID, "spec_title": titleFromSpecID(specID), "mindspec_fork_sha": fork}
		if specNum > 0 {
			metadataFields["spec_num"] = specNum
		}
		metadata, err := json.Marshal(metadataFields)
		if err != nil {
			return nil, err
		}
		// This is a creation seed, not an update to a stored phase. Keep
		// variable fields JSON-escaped and add the constant phase to the object.
		metadataJSON := fmt.Sprintf(`{"mindspec_phase":"plan",%s`, metadata[1:])
		epicTitle := fmt.Sprintf("[SPEC %s] %s", specID, titleFromSpecID(specID))
		out, epicErr := specRunBDFn("create", "--title", epicTitle, "--type=epic", "--labels", "mindspec,spec:"+specID, "--metadata", metadataJSON, "--json")
		if epicErr != nil {
			// Final-review round 1 (R2/G3): epicErr carries
			// wrapBDError'd raw bd stderr and this warning is printed
			// verbatim by cmd/mindspec/spec.go — escape at the append.
			result.Warnings = append(result.Warnings, fmt.Sprintf("could not create lifecycle epic: %v", next.RenderBDError(epicErr)))
		} else {
			var created struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(out, &created) == nil && created.ID != "" {
				existingEpicID = created.ID
				// Push to Dolt so other agents see the epic immediately
				_, _ = specRunBDFn("dolt", "push")
			}
		}
	}
	// Keep the audit failure until after the approval commits. A replay can
	// then create the epic and persist the same due records.
	auditErr := recordLifecycleGateAudit(existingEpicID, outcome, deferralIDs)

	// Step 3b: Scaffold plan.md if it doesn't exist, so the agent has the exact
	// structure that validation requires (frontmatter, sections, bead template).
	planPath := filepath.Join(specDir, "plan.md")
	if _, err := os.Stat(planPath); os.IsNotExist(err) {
		scaffold := scaffoldPlan(specID)
		if err := os.WriteFile(planPath, []byte(scaffold), 0644); err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("could not scaffold plan.md: %v", err))
		}
	}

	// Step 3c: Auto-commit approval changes so downstream branches see them.
	// Hard-fail on commit failure so the spec worktree is guaranteed clean
	// before plan approval and bead merges.
	cfg, cfgErr := config.Load(root)
	if cfgErr != nil {
		cfg = config.DefaultConfig()
	}
	// specID already validated at the top of ApproveSpec (validate.SpecID
	// == idvalidate.SpecID), so this waist call cannot fail.
	specWtPath, _ := workspace.SpecWorktreePath(root, cfg, specID)
	commitMsg := fmt.Sprintf("chore: approve spec %s", specID)
	if err := exec.CommitAll(specWtPath, commitMsg); err != nil {
		// R4: specWtPath is a DISPLAY position here (not the `cd` operand,
		// which containment.EmitCd below already renders spine-safe) —
		// termsafe.Escape it.
		return nil, fmt.Errorf("auto-commit spec approval failed: %w\n\nFix the issue in %s and re-run 'mindspec spec approve %s'", err, termsafe.Escape(specWtPath), specID)
	}

	// Pre-commit hooks (beads, etc.) can modify tracked files as a side
	// effect. A second pass captures any residual changes.
	if err := exec.CommitAll(specWtPath, fmt.Sprintf("chore: sync beads state after spec approval for %s", specID)); err != nil {
		return nil, fmt.Errorf("auto-commit residual state failed: %w\n\nInspect %s and re-run 'mindspec spec approve %s'", err, termsafe.Escape(specWtPath), specID)
	}

	if err := exec.IsTreeClean(specWtPath); err != nil {
		return nil, fmt.Errorf("spec worktree has uncommitted changes after spec approval: %w\n\n%s && git status", err, containment.EmitCd(specWtPath))
	}
	if auditErr != nil {
		return nil, fmt.Errorf("warning: %s\n%w", strings.Join(result.Warnings, "\nwarning: "), documentGateAuditFailure(auditErr))
	}

	// Step 4: Emit recording phase marker (best-effort)
	if err := recording.EmitPhaseMarker(root, specID, "spec", "plan"); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("could not emit recording marker: %v", err))
	}
	if err := recording.UpdatePhase(root, specID, "spec", "plan"); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("could not update recording phase: %v", err))
	}

	return result, nil
}

// backfillExistingEpicPhase applies spec 128 R3.6's replay-safety
// disposition for ApproveSpec's existing-epic path (round-4 G2, a
// #248-class defect: the pre-128 write unconditionally set
// mindspec_phase="plan", regressing a replayed `spec approve` against an
// epic already at implement/review/done). Extracted to its own named
// function — matching advancePhaseOnClaim/claimFailureError's
// established pattern (cmd/mindspec/next.go) — so it is directly
// unit-testable without exercising spec.md validation or executor
// commits.
//
// Disposition: ABSENT-ONLY BACKFILL under the bead-1 R3.3 lock
// (WithPhaseWriteLock's fn receives the fresh, under-lock stored value
// AND its presence bit). Round-1 panel G4 (round-2 fix): the presence
// bit is CONSUMED, not discarded — only present == false (a genuinely
// absent mindspec_phase field) is a legitimate backfill target. present
// == true with stored == "" is a DIFFERENT case (phaseReadOutcome's
// contract, phaselock.go): the field exists but failed validation — a
// present-but-invalid value. Writing "plan" over that would silently
// discard whatever the corrupt/forward-incompatible value was, so it is
// left untouched instead, with output distinct from BOTH a real backfill
// and an ordinary same/later-value no-op. Any valid stored value
// (plan/implement/review/done) is a later-or-same-value replay and is
// likewise left untouched. The fail-closed refusal alternative is
// explicitly NOT taken for any of these: a replay is a legitimate
// idempotent re-run of `spec approve` against an epic that already
// exists (the no-error path just above this call site), and refusing it
// would break that existing idempotence contract.
//
// The returned message distinguishes all FOUR outcomes for the caller's
// output (R3.6: "the output honestly distinguishes a mutation from a
// no-op") — a genuine backfill, a present-but-invalid no-op, a
// same-value no-op replay, and a later-phase-untouched no-op replay each
// get their own text, and a replay that changed nothing never claims to
// have set the phase. err is WithPhaseWriteLock's own error (lock
// timeout / merge-write failure); message is "" when err is non-nil.
func backfillExistingEpicPhase(root, epicID string) (message string, err error) {
	err = phase.WithPhaseWriteLock(root, epicID, specMergeMetadataFn, func(stored string, present bool) (map[string]interface{}, error) {
		if !present {
			// Genuinely absent (phaseReadOutcome's contract, phaselock.go)
			// — the ONLY legitimate backfill target. Round-1 panel G4: a
			// present-but-invalid value (below) must NOT take this path,
			// since writing "plan" over it would silently discard
			// whatever the corrupt/forward-incompatible value was.
			message = "phase backfilled: plan (stored phase was empty)"
			return map[string]interface{}{"mindspec_phase": "plan"}, nil
		}
		if stored == "" {
			// Present but INVALID (round-1 panel G4): the field exists
			// but its value failed state.IsValidPhase — a corrupt write,
			// or a phase value this build doesn't recognize yet. Leaving
			// it untouched is the safe choice: we don't know what the
			// intended value was, so overwriting it with "plan" would be
			// a silent, potentially-destructive guess. The message is
			// deliberately distinct from BOTH the backfill wording above
			// and the ordinary no-op wording below, so this case is never
			// conflated with either.
			message = "spec approve replay: stored phase present but invalid — left untouched (no phase value was written; run `mindspec repair phase` to inspect)"
			return nil, nil
		}
		if stored == "plan" {
			message = `spec approve replay: stored phase already "plan" — nothing mutated`
		} else {
			message = fmt.Sprintf("spec approve replay: stored phase %q left untouched (spec approve never regresses lifecycle phase)", stored)
		}
		return nil, nil
	})
	if err != nil {
		return "", err
	}
	return message, nil
}

// updateSpecApproval reads a spec file and updates canonical frontmatter fields
// plus the markdown ## Approval section.
func updateSpecApproval(specPath, approvedBy string) error {
	return updateSpecApprovalWithGate(specPath, approvedBy, Outcome{})
}

// updateSpecApprovalWithGate keeps reviewed subject content intact for a live panel.
func updateSpecApprovalWithGate(specPath, approvedBy string, outcome Outcome) error {
	data, err := os.ReadFile(specPath)
	if err != nil {
		return fmt.Errorf("reading spec: %w", err)
	}

	livePanel := outcome.LivePanelSlug != ""
	if livePanel {
		_, body, _ := splitFrontmatter(string(data))
		if start, _, line, matches := panel.ApprovalSection([]byte(body)); start >= 0 && !matches {
			return guard.NewFailure("gate spec_approve panel "+termsafe.Escape(outcome.LivePanelSlug)+": approval section: ## Approval contains subject content: "+termsafe.Escape(strconv.Quote(line)),
				"move the text out of the ## Approval section, then run a new spec-approve round")
		}
	}

	now := time.Now().UTC()
	content, err := upsertSpecFrontmatterApproval(string(data), approvedBy, now)
	if err != nil {
		return err
	}
	content = upsertSpecApprovalSection(content, approvedBy, now)

	if livePanel {
		// Check the full result with the digest reader before the write. This also
		// protects sections whose heading the Markdown writer cannot see.
		const subjectDir = "approval"
		before, _, err := panel.DocumentSubjectContent(subjectDir+"/spec.md", data, subjectDir, "spec_approve")
		if err != nil {
			return err
		}
		after, _, err := panel.DocumentSubjectContent(subjectDir+"/spec.md", []byte(content), subjectDir, "spec_approve")
		if err != nil {
			return err
		}
		if !bytes.Equal(before, after) {
			return guard.NewFailure("gate spec_approve panel "+termsafe.Escape(outcome.LivePanelSlug)+": approval section: ## Approval rewrite changes subject content",
				"move the text out of the ## Approval section, then run a new spec-approve round")
		}
	}

	return os.WriteFile(specPath, []byte(content), 0644)
}

func upsertSpecFrontmatterApproval(content, approvedBy string, now time.Time) (string, error) {
	fm, body, hasFrontmatter := splitFrontmatter(content)

	fmMap := map[string]interface{}{}
	if hasFrontmatter && strings.TrimSpace(fm) != "" {
		if err := yaml.Unmarshal([]byte(fm), &fmMap); err != nil {
			return "", fmt.Errorf("parsing frontmatter: %w", err)
		}
	}

	fmMap["status"] = "Approved"
	fmMap["approved_at"] = now.Format(time.RFC3339)
	fmMap["approved_by"] = approvedBy

	fmBytes, err := yaml.Marshal(fmMap)
	if err != nil {
		return "", fmt.Errorf("marshaling frontmatter: %w", err)
	}

	trimmed := strings.TrimRight(string(fmBytes), "\n")
	if hasFrontmatter {
		return "---\n" + trimmed + "\n---\n" + body, nil
	}
	return "---\n" + trimmed + "\n---\n" + content, nil
}

func upsertSpecApprovalSection(content, approvedBy string, now time.Time) string {
	approvalStart, approvalEnd := -1, len(content)
	for _, line := range panel.MarkdownLines(content) {
		if line.Level != 2 || line.Heading == "" {
			continue
		}
		if approvalStart >= 0 {
			approvalEnd = line.Offset
			break
		}
		if line.Level == 2 && line.Heading == "Approval" && strings.TrimRight(content[line.Offset:line.End], "\r\n") == "## Approval" {
			approvalStart = line.Offset
		}
	}

	newApproval := []string{
		"## Approval",
		"",
		"- **Status**: APPROVED",
		fmt.Sprintf("- **Approved By**: %s", approvedBy),
		fmt.Sprintf("- **Approval Date**: %s", now.Format("2006-01-02")),
		"- **Notes**: Approved via mindspec approve spec",
	}

	if approvalStart == -1 {
		base := strings.TrimRight(content, "\n")
		if base == "" {
			return strings.Join(newApproval, "\n") + "\n"
		}
		return base + "\n\n" + strings.Join(newApproval, "\n") + "\n"
	}

	separator := ""
	if approvalEnd < len(content) {
		separator = "\n"
	}
	return content[:approvalStart] + strings.Join(newApproval, "\n") + separator + content[approvalEnd:]
}

// scaffoldPlan generates a plan.md skeleton with the exact structure that
// validation expects, so the agent only needs to fill in content.
//
// Spec 119 R9/R10 (Bead 4): the `work_chunks` frontmatter block below is the
// scaffold's load-bearing addition. A filled-as-given scaffold's
// `work_chunks[].depends_on` is the ONLY thing `createImplementationBeads`
// wires bd dependency edges from (spec 097 R3 — no prose dependency parser
// exists or will be added; parsing prose here would reverse that decision).
// The per-bead prose `**Depends on**` section is retained for human
// readability and because the validator's `bead-depends` check expects it
// (internal/validate/plan.go, `checkBeadSection`'s `bead-depends` warning),
// but it is explicitly labeled non-authoritative so an author does not
// mistake editing the prose for wiring an edge. The per-bead
// `**Acceptance Criteria**` section is likewise structurally REQUIRED — the
// validator hard-errors (`bead-acceptance-criteria`) when a bead section
// lacks one.
func scaffoldPlan(specID string) string { return panel.PlanScaffold(specID) }

// splitFrontmatter locates the leading YAML frontmatter block via the
// canonical internal/frontmatter.Parse (ARCH-6). It returns the raw block, the
// exact post-fence body bytes, and whether a well-formed block was found. A
// space-padded fence reads as no-frontmatter, matching every other migrated
// reader. The returned block is only ever yaml.Unmarshal-ed by callers, so the
// trailing newline Parse preserves on it is immaterial.
func splitFrontmatter(content string) (fm string, body string, hasFrontmatter bool) {
	block, bodyOffset, ok := frontmatter.Parse([]byte(content))
	if !ok {
		return "", content, false
	}
	return string(block), content[bodyOffset:], true
}

// parseSpecID extracts spec_num and spec_title from a spec ID like "060-eliminate-focus-lifecycle".
func parseSpecID(specID string) (int, string) {
	dashIdx := strings.Index(specID, "-")
	if dashIdx < 0 {
		return 0, ""
	}
	numStr := specID[:dashIdx]
	num, err := strconv.Atoi(numStr)
	if err != nil {
		return 0, ""
	}
	return num, specID[dashIdx+1:]
}

// titleFromSpecID derives a human-readable title from a spec ID slug.
func titleFromSpecID(specID string) string {
	dashIdx := strings.Index(specID, "-")
	if dashIdx < 0 {
		return specID
	}
	slug := specID[dashIdx+1:]
	parts := strings.Split(slug, "-")
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ")
}
