package complete

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/adr"
	"github.com/mrmaxsteel/mindspec/internal/bead"
	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/guard"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate/idrender"
	"github.com/mrmaxsteel/mindspec/internal/lifecycle"
	"github.com/mrmaxsteel/mindspec/internal/next"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/recording"
	"github.com/mrmaxsteel/mindspec/internal/resolve"
	"github.com/mrmaxsteel/mindspec/internal/state"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/validate"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
	"github.com/mrmaxsteel/mindspec/internal/workspace/containment"
)

// Package-level function variables for testability.
var (
	closeBeadFn     = bead.Close
	worktreeListFn  = bead.WorktreeList
	runBDFn         = bead.RunBD
	readyJSONFn     = bead.ReadyJSON
	resolveTargetFn = resolve.ResolveTarget
	findLocalRootFn = defaultFindLocalRoot
	fetchBeadByIDFn = next.FetchBeadByID
	// fetchBeadAsOfFn is the committed-state read seam (bead mindspec-uopd):
	// `bd show <id> --as-of HEAD --json` (bd >= 1.0.4). See the
	// defaultVerifyCommitted doc comment for how this is used and how it
	// degrades on an older bd. Tests swap this to simulate an
	// unsupported-flag response or a definitive closed/open committed read.
	fetchBeadAsOfFn   = next.FetchBeadAsOf
	findEpicForBeadFn = phase.FindEpicForBead
	// completeMergeMetadataFn/completeGetMetadataFn default to the
	// ESCAPED wrappers below (final-review round 2, R2 F2): both bead
	// metadata primitives carry wrapBDError'd raw bd stderr (GetMetadata
	// directly, MergeMetadata via its merge-read leg), and this package
	// renders their chains at eight sinks (the reconcile-evidence
	// refusal, four override warnings, the obligation-read refusal, two
	// audit warnings). Wrapping ONCE at the seam default converts every
	// present and future sink in the package; bdRenderedError preserves
	// Unwrap, so bead.IsUnsupportedFlagError and errors.As classification
	// are unaffected.
	completeMergeMetadataFn = mergeMetadataEscaped
	// completeFetchChildrenFn is the AC-4b seam (spec 128 bead 5, the
	// exact house pattern of completeMergeMetadataFn above): advanceState's
	// post-close children read routes through this package-level function
	// variable instead of calling phase.FetchChildren directly, so a test
	// can inject a failing read without a real bd/Dolt failure and assert
	// the indeterminate form renders through complete's REAL result path
	// — never a fabricated `plan` derived from a nil child set.
	completeFetchChildrenFn = phase.FetchChildren
	// completeGetMetadataFn is the read half of the metadata seam pair (Spec
	// 114 R2/Bead 2, carry-forward #1): the durable-obligation marker write
	// (panelGate's persistRefutationPending) and the pre-close
	// reconciliation (reconcilePendingRefutations) both read bead metadata
	// through this seam BEFORE unioning/deciding. A read/parse error is
	// fail-closed by construction (bead.GetMetadata) — never a license to
	// proceed as if the store were empty. Escaped default — see
	// completeMergeMetadataFn's comment above.
	completeGetMetadataFn = getMetadataEscaped
	gitUserEmailFn        = bead.GitUserEmail
	// checkDirtyTreeFn is the ADR-0025 artifact-aware tree classification
	// shared with `mindspec next` (spec 092 Req 6, DQ-2: direct reuse of
	// next's classifier — internal/complete already imports internal/next).
	// Tests swap this to simulate artifact/user dirt without a real repo.
	checkDirtyTreeFn = next.CheckDirtyTreeDetail
	// completeGetwdFn feeds the Req 8 worktree-context line on the
	// user-dirt guard failure (spec 092, mindspec-tjat). Tests swap it
	// to pin the worktree kind regardless of where `go test` runs.
	completeGetwdFn = os.Getwd
	// adrCreateWithIDFn is the package-level seam for the placeholder-
	// ADR creation step in the --supersede-adr flow. Tests swap this
	// to avoid writing real ADR files when only asserting flow
	// behavior, though the default is the real implementation since
	// TestSupersedeUnblocks asserts on-disk presence.
	adrCreateWithIDFn = adr.CreateWithID
	// Spec 098 Req 2 (mindspec-9n2h): after a successful `bd close`, force
	// durability with `bd dolt commit` and then re-verify the bead is
	// closed before accepting case (a) ("re-read affirms closed → proceed").
	// A nil return from closeBeadFn + a session re-read of "closed" does NOT
	// prove the close PERSISTED to committed Dolt state (the 2u0u
	// recurrence: a non-persisting close still reads back "closed" and slips
	// through to merge + worktree removal on exit 0).
	//
	// doltCommitFn forces the strongest available bd durability primitive
	// (idempotent: a clean working set is a no-op success — see
	// bead.DoltCommit). verifyCommittedFn performs the post-commit
	// verification re-read.
	//
	// HONESTY-CLAUSE (spec 098 Req 2, step 6; closed by bead mindspec-uopd):
	// the original verify-first probe found that `bd` runs in EMBEDDED
	// auto-commit mode — every write (including `bd close`) auto-commits,
	// `bd dolt commit` after a close is a clean-working-set no-op ("Nothing
	// to commit"), and at the time `bd` exposed NO committed-state read
	// distinct from `bd show` (`bd dolt status` reports the Dolt ENGINE
	// status, not a working-set diff), so verifyCommittedFn was scoped to
	// detection-via-the-same-read.
	//
	// bd >= 1.0.4 closes that gap: `bd show <id> --as-of HEAD --json`
	// ("Show issue as it existed at a specific commit hash or branch")
	// reads COMMITTED Dolt state, which — because bd auto-commits every
	// write — is a genuine committed-state re-read distinct from the
	// in-session `bd show`. defaultVerifyCommitted now verifies via
	// fetchBeadAsOfFn (the `--as-of HEAD` path) FIRST. Only when that
	// invocation fails with bd's `unknown flag: --as-of` signature (an
	// older, pre-1.0.4 bd that does not recognize the flag —
	// bead.IsUnsupportedFlagError) does it gracefully degrade to the
	// original same-read fallback (fetchBeadByIDFn, the `bd show --json`
	// path), logging a one-line warning that verification was downgraded.
	// A hard read failure or a not-closed status in EITHER path still
	// errors — complete never proceeds on an unverified close, on the
	// FORCED `bd dolt commit` (durability), and on a committed-read that
	// shows not-closed/errors it errors recoverably.
	doltCommitFn      = bead.DoltCommit
	verifyCommittedFn = defaultVerifyCommitted
	// findOrphanedClosedBeadsFn detects sibling lifecycle beads closed via a
	// bare `bd close` (without `mindspec complete`) — their bead/<id> branch
	// exists and is NOT merged into the spec branch (bead mindspec-4gsz). The
	// shared predicate is reused by `mindspec next` and `mindspec doctor`.
	// Tests swap this to drive the chicken-and-egg guard without a real repo.
	findOrphanedClosedBeadsFn = lifecycle.FindOrphanedClosedBeads
	// isBeadSelfOrphanedFn determines whether the INVOKED bead is itself a
	// closed-but-unmerged orphan (ADR-0041 §2(i), spec 121 R6(a),
	// mindspec-tpjn): when it is, the step-1.6 all-orphans refusal below
	// demotes to a WARN, because refusing on siblings while the invoked
	// bead's OWN recovery is what this run performs would otherwise be a
	// deadlock. Tests swap this to drive the WARN-demotion and the
	// infra-error-retains-refusal paths without a real repo.
	isBeadSelfOrphanedFn = lifecycle.IsBeadSelfOrphaned
	// resolveSpecPrefixFn resolves an explicit --spec hint (numeric prefix
	// or full ID) for the Spec 119 R1/AC-2 lineage-mismatch check. Tests
	// swap this to avoid a real `bd list --type=epic` call; production
	// hints are almost always already-full spec IDs, which
	// resolve.ResolveSpecPrefix passes through with no bd call at all.
	resolveSpecPrefixFn = resolve.ResolveSpecPrefix
	// mergedUnclosedFn is the Spec 119 R4 (Bead 1) landed-merge-commit-
	// identity predicate: positively identifies a bead's already-landed
	// bead->spec merge so the merged-unclosed / branch-less forward
	// reconcile (Run's reconcile-mode branch below) can skip the
	// now-pointless (and, for an absent bead/<id> ref, ERRORING)
	// merge-base / merge / branch-cleanup git plumbing while still
	// applying every gate against the landed content. Tests swap this to
	// drive the reconcile matrix without a real repo.
	mergedUnclosedFn = lifecycle.MergedUnclosed
	// completeWorkDestructionPreflightFn is the spec 127 R4(a) §1-phase
	// seam (pointer-pinned default): performs REAL git I/O
	// (lifecycle.EvaluateWorkDestructionPreflight ->
	// gitutil.EvaluateWorkDestruction) over the bead branch and spec
	// branch. Tests that drive Run without a real underlying repo must
	// stub this too, or the real evaluation fails closed
	// (DestructionEvidenceError) against non-existent refs.
	completeWorkDestructionPreflightFn = lifecycle.EvaluateWorkDestructionPreflight
)

// mergeMetadataEscaped/getMetadataEscaped are the production defaults of
// the metadata seam pair (final-review round 2, R2 F2): thin wrappers
// over bead.MergeMetadata/bead.GetMetadata that route any returned error
// through next.RenderBDError, so its wrapBDError-folded raw bd stderr is
// per-line escaped at EVERY sink that renders the chain — the same
// discipline as the round-1 sweep, applied once at the seam instead of
// eight times at the sinks. Unwrap is preserved end to end
// (bdRenderedError), so errors.Is/As classification through the seam is
// byte-identical to the unwrapped defaults. Named functions (not
// closures) so the seam-default anti-drift pin
// (materialize_attestation_test.go) can pointer-pin them.
func mergeMetadataEscaped(issueID string, updates map[string]interface{}) error {
	if err := bead.MergeMetadata(issueID, updates); err != nil {
		return next.RenderBDError(err)
	}
	return nil
}

func getMetadataEscaped(issueID string) (map[string]interface{}, error) {
	meta, err := bead.GetMetadata(issueID)
	if err != nil {
		return meta, next.RenderBDError(err)
	}
	return meta, nil
}

// defaultVerifyCommitted is the production committed-state verifier for the
// spec 098 Req 2 post-close durability gate. Per the HONESTY-CLAUSE above,
// it re-reads the bead AFTER the forced `bd dolt commit` via fetchBeadAsOfFn
// (the `bd show --as-of HEAD --json` committed-state path, bd >= 1.0.4,
// bead mindspec-uopd) and returns an error unless the bead reads back
// closed.
//
// Graceful degradation: when the --as-of invocation itself fails with bd's
// `unknown flag: --as-of` signature (bead.IsUnsupportedFlagError) — an
// older, pre-1.0.4 bd binary that does not recognize the flag — this falls
// back to the same-read path (fetchBeadByIDFn, `bd show --json`) and logs a
// one-line warning that the committed-state read is unavailable and
// verification is downgraded. Any OTHER --as-of failure (bead not found,
// Dolt lock contention, ...) is a genuine read error, not an
// unsupported-flag signal, and is never treated as a fallback trigger.
//
// A hard read failure or a not-closed status in EITHER path surfaces as an
// error so the caller keeps the worktree and never proceeds on an
// unverified close.
func defaultVerifyCommitted(beadID string) error {
	info, err := fetchBeadAsOfFn(beadID, "HEAD")
	if err != nil {
		if bead.IsUnsupportedFlagError(err, "as-of") {
			// R4: beadID is an ID-typed position — idrender.Bead.
			fmt.Fprintf(os.Stderr,
				"event=complete.committed_read_downgraded bead=%s reason=%q\n",
				idrender.Bead(beadID), "bd show --as-of unsupported by installed bd (bd < 1.0.4) — falling back to same-read verification (bd show)")
			return verifyCommittedSameRead(beadID)
		}
		return fmt.Errorf("committed-state re-read (--as-of HEAD) failed: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(info.Status), "closed") {
		return fmt.Errorf("committed-state re-read (--as-of HEAD) shows status %q (not closed)", strings.TrimSpace(info.Status))
	}
	return nil
}

// verifyCommittedSameRead is the pre-mindspec-uopd fallback verifier: a
// same-read re-check via fetchBeadByIDFn (`bd show --json`, no committed-
// state distinction). Used only when fetchBeadAsOfFn reports the --as-of
// flag is unsupported by the installed bd.
func verifyCommittedSameRead(beadID string) error {
	info, err := fetchBeadByIDFn(beadID)
	if err != nil {
		return fmt.Errorf("committed-state re-read failed: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(info.Status), "closed") {
		return fmt.Errorf("committed-state re-read shows status %q (not closed)", strings.TrimSpace(info.Status))
	}
	return nil
}

// Spec 096 final-review (mindspec-2u0u, persona-closeverify): the
// post-close status re-read is RETRIED a small bounded number of times
// before any decision. A genuine silent close-loss can correlate with a
// TRANSIENT Dolt read failure (lock contention) — without a retry, that
// correlated case would slip through the old "tolerate + proceed to
// merge" branch and complete an UNVERIFIED close. The retry lets a
// transient lock clear so the re-read converges to a definitive
// closed/open status; only a PERSISTENT read failure across all attempts
// triggers the recoverable soft-block. Both seams are package vars so
// tests can shrink the count and no-op the backoff (no real sleeps).
var (
	// postCloseReadAttempts bounds the post-close re-read. Default 3:
	// one immediate read plus two retries — enough for a transient Dolt
	// lock to clear without materially slowing a healthy complete.
	postCloseReadAttempts = 3
	// postCloseReadBackoff sleeps between failed re-read attempts. The
	// argument is the zero-based attempt index just completed. Injectable
	// so tests run instantly.
	postCloseReadBackoff = func(attempt int) {
		time.Sleep(time.Duration(attempt+1) * 50 * time.Millisecond)
	}
)

// CompleteOpts holds options for bead completion.
//
// Spec 086 Bead 3: `AllowDocSkew` activates the doc-sync override gate.
// Empty string means "no override". A non-empty string is interpreted
// as the human-readable reason; it is recorded as
// `mindspec_doc_skew_reason` (alongside `_by` and `_at`) on the bead's
// metadata AFTER the terminal mutation (`exec.CompleteBead`) returns
// nil — symmetric with ApproveImpl's post-FinalizeEpic write
// discipline. If CompleteBead fails, the metadata is not written —
// the failure itself is the audit trail.
type CompleteOpts struct {
	kernelState *kernel.State
	// Check runs content gates without changing lifecycle or workspace state.
	Check              bool
	workDestructionErr error
	AllowDocSkew       string
	DocOwner           string
	NoDocImpact        []string
	docAudit           *docCompletionAudit

	// MergeOnly merges for verification and keeps the bead open.
	MergeOnly              bool
	deferOwnershipConflict bool

	// OverrideADR bypasses the architecture-divergence gate with a reason.
	// The reason is stored on the bead before its merge attempt, so a
	// resolved merge can reuse it. Audit fields are written after close.
	OverrideADR string

	// SupersedeADR is the user-supplied ADR ID (e.g. "ADR-0099") for
	// the supersede flow. Empty string means "no supersede". When set:
	//   1. A placeholder ADR is pre-created on disk at the supplied
	//      ID via `adr.CreateWithID` with `Status: Proposed` and
	//      Domain(s) seeded from the first uncovered
	//      DivergenceFinding's Domain. This happens BEFORE the
	//      gate-skip decision so the file exists even when downstream
	//      steps fail.
	//   2. The ADR-divergence gate is SKIPPED (same semantics as
	//      OverrideADR).
	//   3. After `exec.CompleteBead` returns nil the four
	//      `mindspec_adr_supersede_*` keys (id / reason / by / at)
	//      are written to bead metadata.
	// OverrideADR and SupersedeADR are mutually exclusive at the CLI
	// layer; the override metadata namespaces are distinct.
	// Spec 087 Bead 3.
	SupersedeADR string

	// AllowNetDeletion is the human-readable reason for the spec 127
	// R4(b) audited override: "" means no override, so the bead→spec
	// merge preflight refuses on a DestructionSuperseded/
	// DestructionStaleDeletion/DestructionEvidenceError outcome exactly
	// as it would with no override configured at all. A non-empty value
	// lets that SAME preflight (both the §1 evaluation below and the
	// executor's own live backstop immediately before its MergeInto)
	// proceed anyway. After `exec.CompleteBead` returns nil the reason is
	// recorded on the BEAD's metadata under the
	// `mindspec_net_deletion_override_*` namespace (reason / by / at) —
	// mirroring AllowDocSkew/OverrideADR's own post-mutation write above
	// — and admitted to the escape-hatch friction registry
	// (cmd/mindspec/selfemit.go).
	AllowNetDeletion string

	// ResolveMerge is the spec 127 R5(d) `--resolve-merge` flag: passed
	// straight through to exec.CompleteBead's own resumption-aware merge
	// dispatch (internal/executor's resumeAwareMerge). See CompleteBead's
	// doc comment (executor.go) for the exact resumption semantics.
	ResolveMerge bool
}

// reconcileState carries the Spec 119 R4 merged-unclosed / branch-less
// forward-reconcile evidence for the remainder of a Run call, once
// positively identified. A non-nil reconcile means: skip the exec.MergeBase
// call and exec.CompleteBead's merge/branch-cleanup legs (both would
// operate on the now-absent bead/<id> ref), anchor every per-bead gate at
// the landed merge commit's own M^1..M diff, and record durable evidence
// naming the identified commit instead of performing a git merge.
type reconcileState struct {
	landed *lifecycle.LandedMerge
}

// Result summarizes what mindspec complete did.
type Result struct {
	Check           bool
	BeadID          string
	BeadClosed      bool
	AlreadyMerged   bool
	WorktreeRemoved bool
	NextMode        string
	NextBead        string
	NextSpec        string
	SpecWorktree    string
	MergeOnly       bool
	MergeSHA        string
	MergeParents    []string
	mergePrinted    bool
	// NextModeIndeterminate is true when advanceState's post-close child
	// read failed (AC-4b, spec 128 bead 5): NextMode/NextBead carry their
	// zero values rather than a mode fabricated from a nil child set.
	// FormatResult renders the indeterminate form and step-6.5 skips its
	// phase-sync write entirely when this is set.
	NextModeIndeterminate bool
	// IndeterminateReason is the human-readable cause when
	// NextModeIndeterminate is true.
	IndeterminateReason string
	// postCloseReadyFailed limits the spec-129 recovery line to the ready
	// lookup; earlier indeterminate paths retain their existing rendering.
	postCloseReadyFailed bool
}

func defaultFindLocalRoot() (string, error) {
	return workspace.FindLocalRoot(".")
}

// termsafeEscapeEach applies termsafe.Escape to every element of vals (R4):
// porcelain-derived filenames (working-tree dirt, artifact-sync paths) are
// agent-writable, and escaping PER ELEMENT before joining — never the
// already-joined whole — is required so a hostile element can never also
// swallow the join separator into its own (unescaped) content.
func termsafeEscapeEach(vals []string) []string {
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = termsafe.Escape(v)
	}
	return out
}

// evaluateOrphanHintFn is the spec 127 R2 hint-derivation seam
// (pointer-pinned default, mirroring findOrphanedClosedBeadsFn's own
// in-package-seam pattern in this file): it performs REAL git I/O
// (lifecycle.EvaluateOrphanHint -> gitutil.EvaluateWorkDestruction), so
// tests that stub findOrphanedClosedBeadsFn with a fabricated
// lifecycle.Orphan value and no real underlying repo must also stub
// this seam, or the real git evaluation fails closed
// (DestructionEvidenceError) against the fixture's non-existent refs.
var evaluateOrphanHintFn = lifecycle.EvaluateOrphanHint

// renderOrphanRecoverySegment folds a spec 127 R2 lifecycle.OrphanHint
// down into ONE string suitable for slotting into this file's existing
// sibling-orphan recovery-sequence joins (`strings.Join(recoveries,
// "; ")` / `", then "`). hint.EvidenceNote is empty only for the
// normal-unmerged outcome (guard.DestructionClean), whose single line —
// "mindspec complete <bead>" — is byte-identical to the pre-existing
// Orphan.RecoveryCommand() text; every other outcome prefixes its
// recovery line(s) with the evidence class that licenses them (R2(b)'s
// "destructive hints carry their proof").
func renderOrphanRecoverySegment(hint lifecycle.OrphanHint) string {
	lines := strings.Join(hint.Lines, "; ")
	if hint.EvidenceNote == "" {
		return lines
	}
	return hint.EvidenceNote + ": " + lines
}

// ReportedError carries a failure already printed by Run. Callers must still
// return a non-zero status, but should not print the diagnostic again.
type ReportedError struct {
	Err error
}

func (e *ReportedError) Error() string { return e.Err.Error() }
func (e *ReportedError) Unwrap() error { return e.Err }

// Run checks and merges a bead, closes it, then removes its worktree.
// root is the main repo root (for spec dirs, lifecycle, merges).
// beadID is required — it must always be provided by the caller.
// exec is the Executor used for all git/workspace operations.
// specIDHint is optional and typically comes from --spec for disambiguation.
// opts carries lifecycle options including the doc-sync skew override.
//
// ADR-0041 (gate-before-mutate): the block below through the panel gate at
// step 2.25 is this verb's PREFLIGHT phase — the immutable facts (lineage,
// the --spec hint agreement, the impl-only guard, the bd_close orphan
// check, the reconcile detection/evidence, the panel decision) are resolved
// and every refusal derivable from them fires here. A refusal raised in
// this phase leaves tracker and git state byte-identical to the pre-call
// state (modulo the exempt migration below).
//
// Steps 2.5–3.5 (below) are the ARTIFACT-MATERIALIZATION subphase (spec
// 128 Bead 6, OQ-1(a); ADR-0041 §1 amendment): the doc-sync and
// ADR-divergence content gates now run over the bead worktree's
// PROSPECTIVE content — a candidate tree captured via
// exec.SnapshotWorktreeTree — BEFORE any complete-authored commit
// exists, and materialization (runMaterialization's commit-tree-built
// M/S-stage commits) runs ONLY on a full gate pass. The never-main
// property is ENFORCED, not assumed: runMaterialization refuses
// (guard.NewFailure, `mindspec next` recovery) when no bead worktree
// matched — it never falls back to committing on the root/main checkout
// (final-review r2 F2). Because no complete-authored commit exists
// before the gates run, a doc/ADR refusal here leaves the worktree and
// the bead branch's tip exactly as they were BEFORE this invocation
// (never the "local commits already landed, refusal follows them" shape
// the pre-bead-6 design carried) — a re-run after repair meets the
// identical gate (see ADR-0041 §1/§3(i) for the full protocol and its
// precise refusal guarantee). The step-3.75 durable-obligation
// reconciliation is the last such pre-terminal refusal point.
// Together, every refusal above fires BEFORE any LIFECYCLE-AFFECTING
// mutation (bd close, the bead→spec merge, branch/worktree deletion, or
// any main-branch commit) — the byte-identical claim, however, is made
// ONLY for the enumerated preflight refusals of steps 1–2.25.
//
// The idempotent ADR-0034 migration (phase.EnsureMigratedWithCache, step
// 1.25) is the ADR's named exemption — it runs ahead of preflight but is
// read-only-or-idempotent, so it can never produce a mutation a preflight
// refusal would need to have prevented. Every mutation from step 4 onward
// (the COMMIT phase proper: close/merge/cleanup) is followed by this
// verb's RECONCILE contract: a killed run converges via bounded re-invocation
// to completion or a clean named refusal (never a rollback) — see the
// merged-unclosed / branch-less reconcile detection immediately below and
// the fault-injection matrix in internal/complete's *_fault_test.go (Spec
// 119 Bead 6, AC-26).
func Run(root, beadID, specIDHint, commitMsg string, exec executor.Executor, opts CompleteOpts) (retResult *Result, retErr error) {
	// R3 explicit-ingress early gate (ADR-0042, AC-6): a malformed beadID
	// refuses EARLY with a clean CLI error and the "bd ready" lever,
	// before any lineage lookup or mutation — rather than failing deep in
	// composition.
	if err := idvalidate.BeadID(beadID); err != nil {
		return nil, guard.NewFailure(
			fmt.Sprintf("%s is not a valid bead ID: %v", termsafe.Escape(beadID), err),
			"bd ready   (pick a listed bead ID and re-run)",
		)
	}

	// R4 (spec 120): every DISPLAY position below routes beadID through
	// idrender.Bead: byte-identical for a genuine bead ID, forced-quoted
	// otherwise, so a hostile value can never forge extra terminal lines.
	// Functional uses (branch names, bd/git operands, the
	// `impl(<bead-id>):` commit-message prefix) keep the raw beadID
	// unchanged — only the display positions are affected.
	safeBeadID := idrender.Bead(beadID)

	// Determine local root for per-worktree context resolution.
	localRoot := root
	if lr, err := findLocalRootFn(); err == nil {
		localRoot = lr
	}

	// 1. Lineage-authoritative spec resolution (Spec 119 R1, AC-1/AC-2).
	// The bead's parent epic is the AUTHORITATIVE source of its owning
	// spec: it is invariant under cwd — a main checkout, this bead's own
	// worktree, or a DIFFERENT spec's worktree all resolve identically.
	// cwd-derived resolution (resolveTargetFn) is DEMOTED to a fallback,
	// used only when the lineage lookup itself cannot answer (e.g. the
	// bead genuinely does not exist, or has no discoverable parent epic)
	// — every pre-119 resolution path is preserved for that degenerate
	// case.
	//
	// An explicit --spec hint is checked AGAINST the lineage spec, never
	// used to override it: a matching hint proceeds; a mismatching hint
	// refuses HERE, in preflight, before any mutation, naming BOTH spec
	// IDs (AC-2).
	//
	// FAIL-CLOSED on lookup errors (spec 119 final-review finding A): the
	// cwd fallback is entered ONLY on a genuine no-lineage result — the
	// lookup SUCCEEDED and answered "this bead has no discoverable epic
	// lineage" (phase.ErrNoEpicLineage, or a nil-error empty spec). A REAL
	// bd/Dolt/JSON/epic-lookup error refuses here, before the migration
	// and before any mutation: silently demoting a transient lookup
	// failure to cwd-derived resolution would reintroduce the zty3/R2
	// wrong-spec bug this preflight exists to close. Classification is by
	// errors.Is on the typed sentinel — never by error text.
	var specID string
	var err error
	lineageEpicID, lineageSpec, lineageErr := findEpicForBeadFn(beadID)
	switch {
	case lineageErr == nil && lineageSpec != "":
		specID = lineageSpec
		if specIDHint != "" {
			hintSpec, hintErr := resolveSpecPrefixFn(specIDHint)
			if hintErr != nil {
				hintSpec = specIDHint
			}
			if hintSpec != lineageSpec {
				// R4: beadID/lineageSpec/hintSpec are ID-typed positions
				// — idrender.Bead/idrender.Spec.
				return nil, guard.NewFailure(
					fmt.Sprintf("bead %s belongs to spec %s, but --spec named %s — these do not match; refusing before any mutation.", safeBeadID, idrender.Spec(lineageSpec), idrender.Spec(hintSpec)),
					fmt.Sprintf("mindspec complete %s --spec %s", safeBeadID, idrender.Spec(lineageSpec)),
				)
			}
		}
	case errors.Is(lineageErr, phase.ErrSpecResolution):
		return nil, fmt.Errorf("resolving the spec binding for bead %s failed before any mutation: %w", safeBeadID, lineageErr)
	case errors.Is(lineageErr, phase.ErrMalformedSpecMetadata):
		// D1 explicit-verb refusal (ADR-0042 §1, spec 120 AC-4): the
		// lineage lookup SUCCEEDED in finding an epic, but that epic's
		// spec_title/title metadata is malformed (fails idvalidate.SpecID)
		// — this is errors.Is-DISTINCT from ErrNoEpicLineage, so it must
		// NEVER fall through to cwd-derived resolution (that would let a
		// hostile epic title silently resolve to whatever spec happens to
		// be checked out). Refuse before any mutation, naming the single
		// convergent lever with a validated epic ID.
		epicRef := lineageEpicID
		if idvalidate.BeadID(epicRef) != nil {
			epicRef = "<epic-id>"
		}
		return nil, guard.NewFailure(
			fmt.Sprintf("bead %s's epic has malformed spec metadata (%s) — refusing before any mutation.", beadID, termsafe.Escape(lineageErr.Error())),
			fmt.Sprintf("mindspec repair spec-title %s \"<corrected-title>\"   (then re-run: mindspec complete %s)", epicRef, beadID),
		)
	case lineageErr == nil || errors.Is(lineageErr, phase.ErrNoEpicLineage):
		// Genuinely epic-less (or, defensively, a nil-error empty spec):
		// fallback to pre-119 cwd/hint-based resolution. Try localRoot
		// first (per-worktree context) then fall back to root.
		specID, err = resolveTargetFn(localRoot, specIDHint)
		if err != nil && localRoot != root {
			specID, err = resolveTargetFn(root, specIDHint)
		}
		if err != nil {
			return nil, fmt.Errorf("resolving active spec: %w", err)
		}
	default:
		// A real lineage-lookup failure: refuse before the migration and
		// before any mutation, naming the retry re-invocation.
		// R4: beadID is an ID-typed position — idrender.Bead.
		// Final-review round 1 (R2/G3): lineageErr chains bd stderr
		// (wrapBDError) — escape like the sibling malformed-metadata
		// branch above already does.
		return nil, guard.NewFailure(
			fmt.Sprintf("resolving bead %s's epic lineage failed: %s — refusing before any mutation rather than falling back to cwd-derived spec resolution.", safeBeadID, termsafe.Escape(lineageErr.Error())),
			fmt.Sprintf("mindspec complete %s   (re-run once bd/Dolt is reachable; lineage resolution will retry)", safeBeadID),
		)
	}

	if !opts.Check {
		defer func() {
			if retErr == nil && retResult != nil && retResult.BeadClosed {
				retErr = finalizeGateRecord(beadID)
			}
		}()
		meta, err := completeGetMetadataFn(beadID)
		if err != nil {
			return nil, completionFailure(beadID, opts, "reading completion metadata", err)
		}
		prior, _ := meta[kernel.KeyADROverride].(string)
		if prior != "" && opts.OverrideADR != "" && opts.OverrideADR != prior {
			return nil, guard.NewFailure("this work item already has an override reason", "use its stored reason when you retry the check")
		}
		if opts.OverrideADR == "" {
			opts.OverrideADR = prior
		}
		gates, has, err := kernel.Decode[CompleteGates](meta, completeGatesKey)
		if err != nil {
			return nil, completionFailure(beadID, opts, "reading stored gates", err)
		}
		if has && gates.Tree != "" && opts.ResolveMerge {
			return resumeStoredCompletion(root, beadID, specID, lineageEpicID, gates, exec, opts)
		}
	}
	opts.docAudit = &docCompletionAudit{}
	if err := validateDocFlags(beadID, opts); err != nil {
		return nil, err
	}
	kernelState, kernelErr := completeKernelStateFn(root, specID, lineageEpicID)
	if kernelErr != nil {
		return nil, kernelErr
	}
	if kernelState != nil {
		checked, err := prepareKernelComplete(*kernelState, beadID, !opts.Check)
		if err != nil {
			return nil, err
		}
		kernelState = &checked
		opts.kernelState = kernelState
		if !opts.Check && checked.Merged[beadID] && checked.Records[beadID].Status == "closed" {
			return &Result{BeadID: beadID, BeadClosed: true, NextSpec: specID, AlreadyMerged: true}, finishKernelComplete(*kernelState, beadID)
		}
		defer func() {
			if retErr == nil && !opts.Check {
				retErr = finishKernelComplete(*kernelState, beadID)
				if retErr == nil {
					retErr = finalizeGateRecord(beadID)
				}
			}
		}()
	}
	if opts.Check {
		return runCheck(root, beadID, specID, exec, opts)
	}

	ledgerWorktree, ledgerPaths, ledgerErr := SpecLedgerPaths(root, specID, beadID)
	if ledgerErr != nil {
		return nil, ledgerErr
	}
	ledgerPaths, ledgerErr = unignoredLedgers(ledgerWorktree, ledgerPaths, exec, completionCommand(beadID, opts))
	if ledgerErr != nil {
		return nil, ledgerErr
	}

	// Spec 107 wave 1 (mindspec-oexu.3): the spec→epic mapping is immutable for
	// the life of this call, so resolve it ONCE through a shared cache and
	// thread that cache through the migration, the impl-only guard, and the
	// post-close state advance. This collapses the four throwaway
	// `phase.NewCache()` + `bd list --type=epic` lookups (migrate, guard,
	// phase-sync, advanceState) down to at most one `bd list --type=epic`. The
	// post-close children read is deliberately NOT memoized here — advanceState
	// re-issues it via the uncached phase.FetchChildren so it observes the
	// child set `bd close` mutated mid-run.
	epicCache := phase.NewCache().WithRoot(root)

	// 1.25. Spec 089 / ADR-0034: one-shot legacy-to-metadata migration on
	// first lifecycle command. Must precede the phase-dependent guard
	// below (and the eventual phase.DerivePhaseFromChildren call in
	// advanceState) so legacy epics get their mindspec_phase metadata
	// before any phase read. No-op when already migrated or no epic.
	if _, err := phase.EnsureMigratedWithCache(root, epicCache, specID); err != nil {
		return nil, err
	}

	// 1.5. Impl-only guard: verify the epic phase is implement or review.
	closedAtEntry := false
	// The lookup also returns an error for a missing epic. Check the list
	// read separately so an absent epic keeps its existing completion path.
	if _, err := epicCache.AllEpics(); err != nil {
		return nil, completionFailure(beadID, opts, "reading spec epic", err)
	}
	epicID, epicErr := phase.FindEpicBySpecIDWithCache(epicCache, specID)
	if epicErr == nil && epicID != "" {
		// Spec 128 Bead 2 (OQ-3 option 1): the v2 phase-semantics one-shot
		// reconciliation runs beside EnsureMigratedWithCache above, under
		// the same ahead-of-preflight exemption — must run before the
		// phase read immediately below.
		if _, err := phase.EnsurePhaseSemanticsV2(root, epicID); err != nil {
			return nil, err
		}
		epicPhase, phaseErr := phase.DerivePhaseWithCache(epicCache, epicID)
		if phaseErr != nil {
			return nil, completionFailure(beadID, opts, "reading implementation phase", phaseErr)
		}
		if epicPhase != state.ModeImplement && epicPhase != state.ModeReview {
			// R4: beadID/specID are ID-typed positions (idrender);
			// epicPhase is bd-metadata-sourced (mindspec_phase) and not
			// re-validated against the enum here on the not-equal path
			// — escape it as free text.
			return nil, fmt.Errorf("bead %s belongs to spec %s which is in '%s' phase.\nmindspec complete is for implementation beads only.", safeBeadID, idrender.Spec(specID), termsafe.Escape(epicPhase))
		}
		// Reuse the phase query's cached child status. A failed read must
		// not route a closed bead through close and cleanup again.
		children, err := epicCache.GetChildren(epicID)
		if err != nil {
			return nil, completionFailure(beadID, opts, "reading bead status", err)
		}
		for _, child := range children {
			if child.ID == beadID {
				closedAtEntry = strings.EqualFold(strings.TrimSpace(child.Status), "closed")
				break
			}
		}
	}

	// Derive spec branch from conventions
	specBranch, err := workspace.SpecBranch(specID)
	if err != nil {
		return nil, fmt.Errorf("resolved spec id %s is invalid: %w", specID, err)
	}

	// 1.6. bd_close lifecycle-bypass guard (bead mindspec-4gsz), converged
	// for ANY set of simultaneously orphaned closed siblings (ADR-0041
	// §2(i), spec 121 R6, mindspec-tpjn). Before ANY mutation, block if
	// some OTHER sibling bead under this epic was closed without `mindspec
	// complete` — its bead/<id> branch exists and is NOT an ancestor of the
	// spec branch, so its work is unmerged and ungated. The shared predicate
	// (also used by `mindspec next` and `mindspec doctor`) applies the
	// IsAncestor confirmation so a benign merged-but-undeleted branch is not
	// flagged. excludeBeadID = beadID avoids the chicken-and-egg of blocking
	// on the very bead being completed (it may itself be an
	// orphaned-yet-being-recovered branch — that is exactly what this run
	// converges).
	if orphans := findOrphanedClosedBeadsFn(specID, root, beadID); len(orphans) > 0 {
		// Spec 127 R2: one evidence-carrying hint per orphaned sibling,
		// computed ONCE (the sole call site of the derivation in this
		// function) rather than re-deriving `mindspec complete <bead>`
		// inline as a bare string — see orphan_hints.go's own doc
		// comment for the outcome-to-hint mapping.
		hints := make([]lifecycle.OrphanHint, len(orphans))
		for i, o := range orphans {
			hints[i] = evaluateOrphanHintFn(root, o.BeadID, o.BeadBranch, specID, specBranch)
		}

		// §2(i) deadlock-free recovery graph (mindspec-tpjn): two (or
		// more) simultaneously orphaned closed siblings, each refusing on
		// the OTHER, previously had no non-manual exit. Determine whether
		// the INVOKED bead is ITSELF the orphan being recovered — when it
		// is, this refusal DEMOTES to a WARN naming every OTHER orphaned
		// sibling, and this run's own recovery proceeds (a genuine
		// forward step, never a re-run of the same refusal). A
		// determination error is treated as NOT self-orphaned — the
		// refusal below is RETAINED (retryable, nothing mutated yet)
		// rather than demoted on unproven evidence.
		selfOrphaned, selfErr := isBeadSelfOrphanedFn(specID, root, beadID)
		if selfErr == nil && selfOrphaned {
			names := make([]string, 0, len(orphans))
			for _, o := range orphans {
				names = append(names, idrender.Bead(o.BeadID))
			}
			recoveries := make([]string, 0, len(orphans))
			for _, h := range hints {
				recoveries = append(recoveries, renderOrphanRecoverySegment(h))
			}
			// R4: safeBeadID/names are ID-typed positions (idrender).
			fmt.Printf("Warning: bead %s was closed without `mindspec complete` and is unmerged (closed-but-unmerged) — recovering it now.\nSibling(s) %s are ALSO closed-but-unmerged; recover each next: %s.\n",
				safeBeadID, strings.Join(names, ", "), strings.Join(recoveries, "; "))
		} else {
			// F1-1 (panel MINOR): a determination ERROR is diagnostic-
			// only here — the refusal below is RETAINED either way (a
			// genuine "not self-orphaned" answer and an undetermined one
			// take the identical path), but silently swallowing the
			// error would leave the operator guessing why a
			// self-recovery run got the all-orphans refusal instead of
			// the WARN-demotion. This does not change the decision.
			if selfErr != nil {
				fmt.Fprintf(os.Stderr, "warning: could not determine self-orphan status for %s: %v; retaining orphan refusal\n", safeBeadID, selfErr)
			}
			// R6(b): name ALL orphaned siblings (not just orphans[0])
			// with the single recovery sequence, so the full non-manual
			// exit is knowable from one refusal.
			// R4: o.BeadID is an ID-typed position (idrender.Bead);
			// o.BeadBranch carries a "bead/" prefix so it doesn't
			// validate against the bare idvalidate grammar — escape as
			// free text instead (mirroring internal/doctor's
			// orphaned_beads.go render of the same lifecycle.Orphan
			// shape).
			var detail strings.Builder
			recoveries := make([]string, 0, len(orphans)+1)
			for i, o := range orphans {
				if i > 0 {
					detail.WriteString(", ")
				}
				fmt.Fprintf(&detail, "%s (branch %s)", idrender.Bead(o.BeadID), termsafe.Escape(o.BeadBranch))
				recoveries = append(recoveries, renderOrphanRecoverySegment(hints[i]))
			}
			recoveries = append(recoveries, "mindspec complete "+safeBeadID)
			return nil, fmt.Errorf("sibling bead(s) %s were closed without `mindspec complete` — unmerged into %s (closed-but-unmerged).\nRecover each in turn, then re-run: %s.",
				detail.String(), termsafe.Escape(specBranch), strings.Join(recoveries, ", then "))
		}
	}

	// 2. Find worktree matching bead (needed for commit/clean-tree paths).
	// The same resolution also pins beadHead — the ref the per-bead
	// gates (step 3.5) measure against: the matched worktree's actual
	// branch when one exists, else the canonical bead branch name
	// (mindspec-aqey / mindspec-perm anchoring).
	var wtPath string
	// beadID already passed idvalidate.BeadID at the top of Run — these
	// waist calls cannot fail.
	beadHead, _ := workspace.BeadBranch(beadID)
	beadBranch := beadHead
	entries, err := worktreeListFn()
	if err != nil {
		// Final-review r2 (F2): a worktree-enumeration failure is a genuine
		// infra error, not "no worktree" — swallowing it used to leave
		// wtPath == "" and let the --commit-msg materialization (the
		// pre-bead-6 CommitAll; now runMaterialization) fall back to the
		// root/main checkout. Propagate as a preflight refusal (nothing
		// has mutated yet) instead of guessing.
		// R4: beadID is an ID-typed position — idrender.Bead.
		return nil, fmt.Errorf("listing bead worktrees for %s: %w", safeBeadID, err)
	}
	expectedName, _ := workspace.BeadWorktreeName(beadID)
	wtPath, beadHead = resolveBeadWorktree(entries, expectedName, beadHead)

	// Select merge-only and closing paths from git state before the stage
	// discriminator. An attested stage marker cannot replace these gates.
	branchPresent := true
	if _, rpErr := exec.RevParseRef(root, beadBranch); rpErr != nil {
		if !exec.IsRefNotFound(rpErr) {
			return nil, completionFailure(beadID, opts, "reading bead branch", rpErr)
		}
		branchPresent = false
	}
	if !branchPresent && opts.MergeOnly {
		return nil, guard.NewFailure("there is no bead branch to merge", "mindspec complete "+safeBeadID)
	}
	var mergeMeta map[string]interface{}
	var mergeMetadataErr error
	if branchPresent {
		mergeMeta, err = completeGetMetadataFn(beadID)
		mergeMetadataErr = err
		pending := mergeMeta[mergeOnlyPendingKey] == "pending"
		rows, readErr := namingMerges(exec, specBranch, beadID)
		if readErr != nil {
			return nil, completionFailure(beadID, opts, "reading naming merges", readErr)
		}
		if opts.MergeOnly || pending || len(rows) > 0 {
			if mergeMetadataErr != nil {
				return nil, completionFailure(beadID, opts, "reading merge-only metadata", mergeMetadataErr)
			}
			if err := checkMergeMarker(beadID, mergeMeta, rows); err != nil {
				return nil, err
			}
			if len(rows) > 1 {
				var detail strings.Builder
				detail.WriteString("a bead can have only one naming merge")
				for _, row := range rows {
					fmt.Fprintf(&detail, "\nmerge %s; parents: %s; subject: %s", termsafe.Escape(row.SHA), strings.Join(termsafeEscapeEach(row.Parents), " "), termsafe.Escape(row.Subject))
				}
				return nil, guard.NewFailure(detail.String(), "mindspec complete "+safeBeadID)
			}
			if len(rows) == 1 {
				return runMergedCompletion(root, beadID, specID, epicID, beadBranch, wtPath, rows[0], exec, opts, pending, nil)
			}
		}
		if pending {
			opts.MergeOnly = true
			fmt.Printf("A merge-only run is pending. The bead stays open.\nRun complete again after recording to close the bead.\nrecovery: mindspec complete %s\nTo abandon pending mode before its merge:\nrecovery: bd update %s --unset-metadata mindspec_merge_only\n", safeBeadID, safeBeadID)
		}
	}
	opts.deferOwnershipConflict = opts.MergeOnly

	// 2.1. Merged-unclosed / branch-less forward reconcile detection
	// (Spec 119 R4, Bead 1 Steps 4-6). A normal in-progress bead ALWAYS
	// has a matching worktree (created by DispatchBead) — wtPath == ""
	// signals its absence. That alone is common in tests that never set
	// up worktreeListFn, so it is NOT itself the trigger: the trigger is
	// wtPath == "" AND the canonical bead/<id> ref genuinely does not
	// exist (exec.RevParseRef + exec.IsRefNotFound — defaulting to "found"
	// on MockExecutor, so this never fires for a test that leaves both
	// unconfigured). That combination means the bead's work already
	// landed via SOME bead->spec merge whose worktree/branch cleanup ran
	// independently of this invocation (a prior `mindspec complete` run
	// that closed-but-did-not-finish, or an operator's out-of-band
	// recovery merge — ADR-0041's named recovery target), or a
	// previously-closed bead being re-invoked with unsettled obligations.
	//
	// mergedUnclosedFn (internal/lifecycle.MergedUnclosed) positively
	// identifies the landed merge commit so this reconcile can proceed
	// WITHOUT ever calling exec.MergeBase against the now-absent
	// bead/<id> ref (the exit-128 bug this fixes, AC-5).
	var reconcile *reconcileState
	if !branchPresent {
		beadHead = beadBranch
		if _, rpErr := exec.RevParseRef(root, beadHead); rpErr != nil && exec.IsRefNotFound(rpErr) {
			landed, ok, mergedErr := mergedUnclosedFn(root, specBranch, beadID)
			if mergedErr != nil {
				// Spec 121 R5(c): a *lifecycle.LandedMergeNoEvidence names a
				// subject-scan candidate that no admissible durable datum
				// confirms — render the attested-restore forward exit
				// (candidate SHAs + the exact restore command + the
				// human-verification marker) instead of the generic infra-
				// failure wrap below, which would otherwise bury the
				// candidate's identity in a free-text %v.
				var noEvidence *lifecycle.LandedMergeNoEvidence
				if errors.As(mergedErr, &noEvidence) {
					return nil, attestedRestoreFailure(beadID, specBranch, beadHead, noEvidence)
				}
				// R4: beadID is an ID-typed position — idrender.Bead.
				return nil, fmt.Errorf("checking landed-merge state for %s: %w", safeBeadID, mergedErr)
			}
			if !ok {
				// No worktree, no bead/<id> ref, and no positively
				// identified landed merge — the bead's state cannot be
				// safely determined (AC-8). Refuse naming the missing
				// evidence instead of falling through to a MergeBase
				// call against the absent ref.
				// R4: beadID is an ID-typed position — idrender.Bead.
				// specBranch is the spine-derived `spec/<id>` operand and
				// stays consistent with the branch-operand convention.
				return nil, guard.NewFailure(
					fmt.Sprintf("bead %s has no active worktree, no bead/%s branch, and no landed merge commit for it was positively identified on %s — cannot safely reconcile its state.", safeBeadID, safeBeadID, specBranch),
					fmt.Sprintf("mindspec complete %s   (re-run once the bead's worktree, its branch, or its landed-merge evidence is available)", safeBeadID),
				)
			}
			reconcile = &reconcileState{landed: landed}
			// Anchor every downstream per-bead gate (OWNERSHIP
			// attribution, doc-sync, ADR-divergence) at the landed
			// merge commit itself, not the absent branch name (AC-5/6).
			beadHead = landed.SHA
		}
	}

	// 2.12. Write-ahead materialization discriminator (Spec 128 Bead 6,
	// OQ-1(a) protocol step 3/round-5 G3.2): runs BEFORE the panel gate,
	// same as the reconcile detection above. A non-empty resumeStage
	// means a PRIOR invocation of THIS BINARY already published a
	// write-ahead marker — corroborated by both the current bead-branch
	// tip AND the binary-written bd attestation
	// (stageMarkerAttestationKey, final-review round 1 G1: the ref and
	// trailer alone are hand-authorable and prove nothing about who
	// published them) — so this run resumes the mechanical remainder
	// (R+S, or the S-exit contract alone) WITHOUT re-running the panel
	// gate or the content gates, which that attested publication proves
	// already passed. In reconcile mode the bead's work already landed
	// via a merge outside this invocation, so any orphaned marker for it
	// is cleared instead (round-4 G1.3) rather than discriminated.
	var resumeStage string
	if reconcile == nil {
		resumeStage, err = resolveMaterializationDiscriminator(exec, root, beadID, beadHead)
		if err != nil {
			return nil, err
		}
	} else if orphanOID, _, present, rerr := exec.ReadStageMarker(beadID); rerr != nil {
		// R4: beadID is an ID-typed position — idrender.Bead.
		return nil, fmt.Errorf("reading orphaned materialization marker for %s: %w", safeBeadID, rerr)
	} else if present {
		if clrErr := exec.ClearStageMarker(beadID, orphanOID); clrErr != nil {
			// R4: beadID is an ID-typed position — idrender.Bead.
			return nil, fmt.Errorf("clearing orphaned materialization marker for %s: %w", safeBeadID, clrErr)
		}
	}

	// 2.25. AUTHORITATIVE panel gate (Spec 099 Bead 2, R1+R2+R5; ADR-0037).
	// This is the in-binary enforcement point — it runs over the DECLARED
	// beadID (no shell parsing; ADR-0036) and BEFORE the artifact-
	// materialization subphase (steps 2.5–3.5, above; spec 128 Bead 6's
	// runMaterialization), bd close (step 4), and the bead→spec merge
	// (step 5). The ordering is load-bearing: materialization advances
	// the bead/<id> tip PAST reviewed_head_sha (false-firing §4
	// staleness) and clears user dirt (false-clearing §5), so the gate
	// measures the PRE-materialization beadHead tip. It calls the SAME
	// panel.PanelGateDecision over panel.GateFacts
	// from the SAME panel.ResolveGateFacts the PreToolUse hook uses — the
	// hook is now a defense-in-depth backstop, and the two cannot disagree.
	//
	// On a Block it returns a guard.NewFailure (fence in the body + a genuine
	// recovery line) exiting non-zero having mutated nothing (HC-4). The
	// presence policy and the §7 hatches
	// (MINDSPEC_SKIP_PANEL never named in a block — HC-7; enforcement.panel_gate)
	// are honored. The matched registration is reused below for the
	// post-completion audit writes (Reqs 13b/13e).
	//
	// Spec 128 Bead 6: SKIPPED entirely on a write-ahead resume
	// (resumeStage != "") — a resume is only ever honored for a marker
	// whose OID the binary's own bd attestation corroborates
	// (final-review round 1 G1), and that attested publication happened
	// strictly AFTER this same gate passed in the publishing invocation;
	// re-running it here would re-panel a bead whose gate outcome is
	// already durable. panelReg stays nil on that path, exactly as it
	// does on every other pre-existing fail-open/no-panel path below.
	var panelReg *panel.Registration
	var panelDecisions []PanelGateResult
	advisoryOut := panelAdvisoryOut
	if advisoryOut == nil {
		advisoryOut = os.Stderr
	}
	// Live deferral checks also run on attested materialization retries.
	gateCfg, gateCfgErr := config.Load(root)
	if gateCfgErr != nil {
		return nil, completionFailure(beadID, opts, "reading configuration", gateCfgErr)
	}
	presence := &beadPanelPresence{policy: gateCfg.Enforcement.PanelPresence, specID: specID, ignore: reconcile != nil, closed: closedAtEntry, records: kernel.PanelRecordSource(kernelState)}
	panelGateEnabled := gateCfg.Enforcement.PanelGate && kernelState == nil
	if resumeStage != "" {
		if err := recheckResumedPanelDeferrals(beadID, specID, panelGateRoots(root, wtPath, specID), panelGateEnabled, presence.records); err != nil {
			return nil, err
		}
		// A closed retry reaches the merged handler after landing. Check
		// absence now so a presence refusal cannot move the spec tip.
		if closedAtEntry && len(panel.ForBead(panelScanFn(panelGateRoots(root, wtPath, specID)...), beadID)) == 0 {
			if err := presence.check(beadID, panelGateEnabled, advisoryOut); err != nil {
				return nil, err
			}
		}
	}
	if resumeStage == "" && kernelState == nil {
		// Spec 106 Bead 4 (AC13): the scan roots are LAYOUT-AWARE — on a
		// canonical/legacy tree the gate honors BOTH the repo-root review/ and the
		// co-located <spec-dir>/reviews/ panels (the transition union); on a flat
		// tree it honors the co-located reviews ONLY (root review/ ignored once
		// flat). panelGateRoots picks the set from workspace.DetectLayout.
		// (Only the GATE scans panels; the step-3.75 obligation reconciliation
		// below settles pending markers from bead metadata alone, Spec 114 R2
		// round-3 redesign — it never reads a panel directory.)
		gateRoots := panelGateRoots(root, wtPath, specID)
		var panelGateErr error
		panelDecisions, panelGateErr = panelGateWithPresence(beadID, gateRoots, wtPath, panelGateEnabled, advisoryOut, presence)
		if panelGateErr != nil {
			return nil, panelGateErr
		}
		if mergeMetadataErr != nil {
			return nil, completionFailure(beadID, opts, "reading merge-only metadata", mergeMetadataErr)
		}
		if err := checkAndRecordPanelDeferrals(beadID, panelDecisions, panelGateEnabled); err != nil {
			return nil, err
		}
		if err := checkPanelCore3(panelDecisions, panelGateEnabled, advisoryOut); err != nil {
			return nil, err
		}
		if len(panelDecisions) > 0 {
			panelReg = &panelDecisions[0].Registration
		}
		// Caller-side panel.ReviewerCountNote advisory (spec 109 R8, gate-aware
		// per spec 112 R7): the Allow/Block decision above is already final;
		// this only surfaces a legitimately smaller/larger substituted reviewer
		// quorum, never altering it. panelReg is nil on panelGate's fail-open
		// paths (empty bead ID, no registered panel — the common panel-less
		// `mindspec complete`); PanelGateAdvisoryDefault's arguments deref
		// panelReg.Panel, so it must be guarded here even though
		// reviewerCountAdvisory itself also nil-checks reg. ok is false for the
		// R7 skip carve-outs (a non-bead panel with no recorded gate, or an
		// unknown recorded gate, while gates: is configured) — no note prints.
		if panelReg != nil {
			if def, ok := gateCfg.PanelGateAdvisoryDefault(panelReg.Panel.Gate, panelReg.Panel.IsBead()); ok {
				reviewerCountAdvisory(panelReg, def, advisoryOut)
			}
		}
	}

	if mergeMetadataErr != nil {
		return nil, completionFailure(beadID, opts, "reading merge-only metadata", mergeMetadataErr)
	}

	// Capture the first Allow before materialization so every write-ahead marker
	// carries the identity needed by a retry that skips the panel gate.
	var landedReview *stageMarkerReview
	if resumeStage != "" {
		landedReview, err = readStageMarkerReview(beadID)
		if err != nil {
			return nil, err
		}
	} else {
		for _, matched := range panelDecisions {
			if matched.Decision.Action == panel.Allow {
				p := matched.Registration.Panel
				landedReview = &stageMarkerReview{sha: p.ReviewedHeadSHA, panel: fmt.Sprintf("%s@r%d", matched.Registration.Slug(), p.Round)}
				break
			}
		}
	}

	// 2.26. Spec 127 R4(a) — the §1-phase work-destruction preflight for
	// this verb's OWN bead→spec merge (CompleteBead's MergeInto), sited
	// immediately after the panel gate and BEFORE the artifact-
	// materialization subphase (steps 2.5–3.5, below) — so a refusal here
	// leaves tracker and git state byte-identical to the pre-call state,
	// same as every other step-1-through-2.25 preflight fact. Skipped
	// entirely in reconcile mode: there the bead's work already landed
	// via a merge OUTSIDE this invocation (2.1 above), so there is no
	// bead→spec MergeInto for this verb to preflight — the merge already
	// happened and this run performs no merge at all. This is a
	// convenience early-refusal; the executor's OWN live consultation
	// immediately before its MergeInto call (mindspec_executor.go) is the
	// backstop that actually gates the mutation regardless of whether
	// this check ran or observed stale state.
	if reconcile == nil {
		opts.workDestructionErr = workDestructionReport(completeWorkDestructionPreflightFn(root, beadHead, specBranch, opts.AllowNetDeletion, fmt.Sprintf("mindspec complete %s", beadID)))
		if resumeStage != "" && opts.workDestructionErr != nil {
			return nil, opts.workDestructionErr
		}
	}

	// 2.5–3.5 REPLACED (Spec 128 Bead 6, OQ-1(a); ADR-0041 §1 amendment):
	// the artifact-materialization commits (the old --commit-msg CommitAll
	// and the pathspec-scoped artifact-sync CommitPaths) and the per-bead
	// content gates (doc-sync, ADR-divergence) are now ONE unified
	// prospective-snapshot protocol — the gates measure the bead
	// worktree's PROSPECTIVE content (a candidate tree, via
	// exec.SnapshotWorktreeTree) BEFORE any complete-authored commit
	// exists, and materialization runs ONLY after a full gate pass, in
	// write-ahead order (build C -> publish marker -> advance ref ->
	// reset index -> build D -> publish marker -> advance ref -> reset
	// index -> the S-exit dirt contract). See materialize.go's
	// runMaterialization and ADR-0041 §1/§3 for the full protocol this
	// transmits; resumeStage (resolved at step 2.12, above) skips the
	// re-snapshot and the content gates entirely on a write-ahead resume.
	//
	// Reconcile mode is UNCHANGED (ADR-0041 §1: "Reconcile mode... keeps
	// its landed M^1..M measurement — no commits are authored on that
	// path"): there is no bead worktree to snapshot, so every per-bead
	// gate measures the LANDED merge commit's own M^1..M diff via the
	// pre-existing committed-range gate functions, exactly as before this
	// bead. The SAME committed-range leg also covers the "no bead
	// worktree matched, but its branch still exists" case (wtPath == "",
	// reconcile == nil): with no worktree there is nothing to snapshot
	// either, so the gates fall back to measuring the branch's own
	// COMMITTED tip — there is no uncommitted content a snapshot could
	// see that a worktree-less bead could possibly hold anyway.
	specDir, sdErr := workspace.SpecDir(root, specID)
	if sdErr != nil {
		return nil, errors.Join(opts.workDestructionErr, fmt.Errorf("resolving spec dir for adr-divergence: %w", sdErr))
	}
	var base string
	if reconcile != nil {
		base = reconcile.landed.FirstParent
	} else {
		var mbErr error
		base, mbErr = exec.MergeBase(specBranch, beadHead)
		if mbErr != nil {
			return nil, errors.Join(opts.workDestructionErr, fmt.Errorf("computing merge-base of %s and %s for the per-bead gates: %w", specBranch, beadHead, mbErr))
		}
	}
	// A resumed materialization still needs the declarations for this run's
	// audit. Rebuild them from the immutable committed candidate before close.
	if resumeStage != "" && (len(opts.NoDocImpact) > 0 || opts.AllowDocSkew != "") {
		if err := runCommittedRangeGate(root, beadID, beadHead, specDir, base, exec, opts, warnWriter); err != nil {
			return nil, err
		}
	}
	if reconcile != nil {
		if err := runRangeGateWithOwner(root, beadID, beadHead, specDir, base, beadHead, exec, opts, warnWriter); err != nil {
			return nil, err
		}
	} else if wtPath == "" {
		if err := runCommittedRangeGate(root, beadID, beadHead, specDir, base, exec, opts, warnWriter); err != nil {
			deferConflict, stateErr := deferOwnershipConflict(beadID, opts, err)
			if stateErr != nil {
				return nil, stateErr
			}
			if !deferConflict {
				return nil, ownershipCompletionFailure(beadID, opts, err)
			}
		}
	}
	if reconcile == nil {
		// runMaterialization handles BOTH cases: wtPath != "" runs the
		// full snapshot-gate-materialize sequence (the gate above did NOT
		// already run in this branch); wtPath == "" is a pure dirt-check
		// refusal-or-noop (the committed-range gate above already ran).
		materialization := materializationInput{
			exec:         exec,
			root:         root,
			beadID:       beadID,
			beadHead:     beadHead,
			wtPath:       wtPath,
			specDir:      specDir,
			commitMsg:    commitMsg,
			base:         base,
			opts:         opts,
			resumeStage:  resumeStage,
			landedReview: landedReview,
			warnWriter:   warnWriter,
		}
		if err := runMaterialization(materialization); err != nil {
			var conflict *OwnershipLandingConflict
			if !errors.As(err, &conflict) {
				return nil, ownershipCompletionFailure(beadID, opts, err)
			}
			deferConflict, stateErr := deferOwnershipConflict(beadID, opts, err)
			if stateErr != nil {
				return nil, stateErr
			}
			if !deferConflict {
				return nil, ownershipCompletionFailure(beadID, opts, err)
			}
			if err := materializeConflictedOwnership(materialization, conflict); err != nil {
				return nil, err
			}
		}
	}

	// 3.75. DURABLE-OBLIGATION reconciliation (Spec 114 R2, Bead 2): every
	// refutation_pending entry recorded on bead metadata — the FULL unioned
	// set across every prior run, not just this run's — is settled BEFORE
	// the close below: flushed to the panel_refuted audit FROM THE
	// SELF-CONTAINED MARKER (round-3 redesign — no panel read, so it works
	// identically with the panel present, removed, or hatched around),
	// already covered of-record, or Refused on a corrupt/unreadable store.
	// Runs on EVERY completion path (panel-present, no-panel, AND hatch):
	// the env-skip and config-disabled hatches bypass the GATE DECISION
	// above, but NOT this pre-existing-obligation reconciliation (round-5
	// item 3 / G3). A bead with no recorded pending reconciles to a no-op
	// (§6 fail-open preserved).
	// A fresh retry replaces the settled audit for the panels it just gated.
	// The resume path already reconciles its durable entries before this point.
	if resumeStage == "" && panelGateEnabled && !panelSkipEnvFn() {
		if err := replaceGatedDeferrals(beadID, panelDecisions, nil, true); err != nil {
			return nil, PanelDeferredAuditFailure(beadID, err)
		}
	}
	if err := reconcilePendingDeferrals(beadID); err != nil {
		return nil, err
	}
	if err := reconcilePendingRefutations(beadID); err != nil {
		return nil, err
	}

	if opts.MergeOnly {
		result, err := runMergeOnly(root, beadID, specID, specBranch, exec, opts)
		if err == nil {
			presence.audit(beadID, advisoryOut)
		}
		return result, err
	}

	// A closed, unmerged bead needs no second close. Keep its workspace until
	// the merge binding, export and ledger are durable, then finish cleanup.
	if branchPresent && reconcile == nil && closedAtEntry {
		if err := exec.MergeBead(beadID, specBranch, opts.AllowNetDeletion, opts.ResolveMerge, executor.MergeBeadOptions{Closed: true}); err != nil {
			retry := opts
			retry.ResolveMerge = true
			if guard.HasFinalRecoveryLine(err.Error()) {
				return nil, err
			}
			return nil, completionFailure(beadID, retry, "merging closed bead", err)
		}
		rows, err := namingMerges(exec, specBranch, beadID)
		if err != nil {
			return nil, completionFailure(beadID, opts, "reading naming merges", err)
		}
		if len(rows) > 1 {
			return nil, guard.NewFailure("the closed bead needs one naming merge before publication", completionCommand(beadID, opts))
		}
		if len(rows) == 1 {
			return runMergedCompletion(root, beadID, specID, epicID, beadHead, wtPath, rows[0], exec, opts, false, presence)
		}
		// An unchanged ancestor branch creates no naming merge. Keep the
		// existing completion path for that case.
	}

	if kernelState != nil {
		if err := recheckKernelComplete(*kernelState, beadID); err != nil {
			return nil, err
		}
	}

	// Gate evidence is durable before the merge. A conflict leaves the bead open.
	if reconcile == nil && !closedAtEntry {
		tip, err := exec.RevParseRef(root, beadHead)
		if err != nil {
			return nil, completionFailure(beadID, opts, "reading gated commit", err)
		}
		tree, err := exec.TreeSHA(root, tip)
		if err != nil {
			return nil, completionFailure(beadID, opts, "reading gated tree", err)
		}
		gates := CompleteGates{Commit: tip, Tree: tree, Content: "PASS", Review: "PASS"}
		if opts.docAudit != nil {
			gates.Declarations, gates.Deferrals = opts.docAudit.declarations, opts.docAudit.deferrals
		}
		updates := map[string]any{completeGatesKey: gates}
		if opts.OverrideADR != "" {
			updates[kernel.KeyADROverride] = opts.OverrideADR
		}
		if err := completeMergeMetadataFn(beadID, updates); err != nil {
			return nil, completionFailure(beadID, opts, "recording passed gates", err)
		}
		if err := exec.MergeBead(beadID, specBranch, opts.AllowNetDeletion, false, executor.MergeBeadOptions{}); err != nil {
			if guard.HasFinalRecoveryLine(err.Error()) {
				return nil, err
			}
			retry := opts
			retry.ResolveMerge = true
			return nil, completionFailure(beadID, retry, "merge did not finish; the bead stays open", err)
		}
		rows, err := namingMerges(exec, specBranch, beadID)
		if err != nil {
			return nil, completionFailure(beadID, opts, "reading merge commit", err)
		}
		if len(rows) == 1 {
			cfg, err := config.Load(root)
			if err != nil {
				return nil, err
			}
			specWT, err := workspace.SpecWorktreePath(root, cfg, specID)
			if err != nil {
				return nil, err
			}
			result, err := closeMergedBead(root, beadID, specID, epicID, specBranch, specWT, wtPath, rows[0], panelDecisions, ledgerPaths, false, exec, opts)
			if err == nil {
				presence.audit(beadID, advisoryOut)
			}
			return result, err
		}

	}

	// 4. Close bead (idempotent: tolerate already-closed beads)
	if err := closeBeadFn(beadID); err != nil {
		// Check if the bead is already closed — if so, warn and continue cleanup.
		info, fetchErr := fetchBeadByIDFn(beadID)
		if fetchErr == nil && strings.EqualFold(strings.TrimSpace(info.Status), "closed") {
			// R4: beadID is an ID-typed position — idrender.Bead.
			fmt.Printf("Warning: bead %s already closed — performing merge and cleanup.\n", safeBeadID)
		} else {
			return nil, fmt.Errorf("closing bead: %w", err)
		}
	} else {
		// Spec 096 Req 2 (mindspec-2u0u): closeBeadFn returned nil, but a
		// nil return does NOT prove the close PERSISTED. A lost/raced
		// Dolt close can return success while `bd show` still reports
		// `in_progress` with `closed_at None` (the spec-092 Bead 7
		// symptom: prints `closed`, exits 0, yet the bead stays open —
		// violating the "exit codes never lie" invariant). Re-read the
		// persisted status and decide across THREE cases, mirroring the
		// already-closed branch above and reusing its exact predicate
		// (strings.EqualFold(strings.TrimSpace(status), "closed")).
		//
		// Final-review (persona-closeverify): the re-read is RETRIED a
		// bounded number of times (postCloseReadAttempts) before any
		// decision. A genuine close-loss can correlate with a TRANSIENT
		// Dolt read error (lock contention); the retry lets that lock
		// clear so the re-read converges to a DEFINITIVE closed/open
		// status instead of slipping through a "tolerate + proceed"
		// branch on an unverified close. Only a PERSISTENT read failure
		// across every attempt reaches case (c).
		var info next.BeadInfo
		var fetchErr error
		for attempt := 0; attempt < postCloseReadAttempts; attempt++ {
			info, fetchErr = fetchBeadByIDFn(beadID)
			if fetchErr == nil {
				break
			}
			if attempt < postCloseReadAttempts-1 {
				postCloseReadBackoff(attempt)
			}
		}
		switch {
		case fetchErr != nil:
			// (c) The re-read STILL errors after every bounded retry — the
			// close could NOT be VERIFIED. The OLD behavior tolerated this
			// (warn + proceed to merge + worktree removal), but a genuine
			// silent close-loss can surface as exactly this persistent read
			// error (closeBeadFn returns nil + the re-read errors), so
			// proceeding would complete an UNVERIFIED close — exit 0 with
			// the bead still in_progress, re-exposing the silent close-loss
			// class spec 096 exists to kill. Mirror case (b)'s PRE-MERGE
			// return instead: a RECOVERABLE soft-block (ADR-0035 recovery
			// line) that KEEPS the worktree and does NOT set BeadClosed.
			// Safe to re-run once bd/Dolt is reachable (the close step is
			// idempotent). A transient error that RESOLVES on retry never
			// reaches here — it converges to case (a)/(b) above — so a
			// legitimately-closed complete whose Dolt was briefly slow is
			// NOT false-blocked.
			// R4: beadID is an ID-typed position — idrender.Bead (safeBeadID).
			msg := fmt.Sprintf(
				"bead %s close returned success but the post-close status re-read could not be VERIFIED after %d attempts (last error: %v) — the close was NOT confirmed to persist.\n"+
					"this state is recoverable: the worktree is kept and the close step is idempotent — re-run `mindspec complete %s` once bd/Dolt is reachable and it converges.",
				safeBeadID, postCloseReadAttempts, fetchErr, safeBeadID)
			return nil, guard.NewFailure(msg, fmt.Sprintf("mindspec complete %s", safeBeadID))
		case strings.EqualFold(strings.TrimSpace(info.Status), "closed"):
			// (a) Re-read AFFIRMS closed — but a SESSION re-read of "closed"
			// does NOT prove the close PERSISTED to committed Dolt state
			// (spec 098 Req 2, mindspec-9n2h: the 2u0u recurrence — a
			// non-persisting close still reads back "closed" via the same
			// bd/Dolt path the close wrote through, and the old case (a)
			// proceeded to merge + worktree removal on exit 0). Before
			// accepting case (a), FORCE durability with `bd dolt commit`
			// (idempotent: a clean working set is a no-op success) and then
			// VERIFY via a committed-state re-read. On a commit FAILURE or a
			// committed read that shows not-closed/errors, return a
			// recoverable ADR-0035 soft-block that KEEPS the worktree, does
			// NOT set BeadClosed, and is safe to re-run (both the close and
			// `bd dolt commit` are idempotent) — mirroring case (b)'s
			// PRE-MERGE return. complete must NEVER print `closed` + exit 0
			// on an unverified/uncommitted close.
			if commitErr := doltCommitFn(); commitErr != nil {
				// R4: beadID is an ID-typed position — idrender.Bead.
				msg := fmt.Sprintf(
					"bead %s close returned success and re-read as closed, but the forced `bd dolt commit` to make the close DURABLE failed (%v) — the close was NOT confirmed to persist.\n"+
						"this state is recoverable: the worktree is kept and both the close and `bd dolt commit` are idempotent — re-run `mindspec complete %s` once bd/Dolt is reachable and it converges.",
					safeBeadID, commitErr, safeBeadID)
				return nil, guard.NewFailure(msg, fmt.Sprintf("mindspec complete %s", safeBeadID))
			}
			if verifyErr := verifyCommittedFn(beadID); verifyErr != nil {
				// R4: beadID is an ID-typed position — idrender.Bead.
				msg := fmt.Sprintf(
					"bead %s close returned success but the post-commit committed-state verification did NOT confirm the close persisted (%v) — the close was NOT confirmed to persist.\n"+
						"this state is recoverable: the worktree is kept and the close step is idempotent — re-run `mindspec complete %s` and it converges once the close persists.",
					safeBeadID, verifyErr, safeBeadID)
				return nil, guard.NewFailure(msg, fmt.Sprintf("mindspec complete %s", safeBeadID))
			}
			// Forced commit + committed-state verify both passed — proceed.
		default:
			// (b) Re-read AFFIRMS open/in_progress: the REAL silent
			// close-loss bug (mindspec-2u0u). closeBeadFn returned nil but
			// the close did NOT persist. Surface a HARD error + non-zero
			// exit so `complete` NEVER prints `closed` + exit 0 on an
			// unpersisted close (ADR-0035 recovery line).
			// R4: beadID is an ID-typed position — idrender.Bead. The
			// tracker status itself is already safely rendered via %q
			// (Go's %q verb quotes/escapes on its own).
			msg := fmt.Sprintf(
				"bead %s close returned success but a re-read shows it is still %q (not closed) — the close did NOT persist (silent close-loss).\n"+
					"this state is recoverable: re-run `mindspec complete %s` — the close step is idempotent and converges once the close persists.",
				safeBeadID, strings.TrimSpace(info.Status), safeBeadID)
			return nil, guard.NewFailure(msg, fmt.Sprintf("mindspec complete %s", safeBeadID))
		}
	}

	// 4.5. Emit recording bead marker (best-effort)
	if specID != "" {
		_ = recording.EmitBeadMarker(root, specID, "complete", beadID)
	}

	cfg, cfgErr := config.Load(root)
	if cfgErr != nil {
		cfg = config.DefaultConfig()
	}
	// specID already validated above (workspace.SpecBranch succeeded).
	specWorktree, _ := workspace.SpecWorktreePath(root, cfg, specID)
	result := &Result{
		BeadID:       beadID,
		BeadClosed:   true,
		SpecWorktree: specWorktree,
	}

	// 5. Merge bead→spec, remove worktree, delete branch (via Executor).
	// Pass empty msg since we already handled commit+clean-tree above.
	//
	// Spec 119 R4 (Bead 1 Step 5): the reconcile path's work already
	// landed via a bead->spec merge that happened OUTSIDE this
	// invocation. exec.CompleteBead's merge would run gitutil.MergeInto
	// against the now-absent bead/<id> ref and fail — skip the merge/
	// branch-cleanup legs entirely and instead record DURABLE evidence
	// naming the identified landed merge commit SHA. A write failure
	// here refuses (recoverable, re-run once reachable) rather than
	// silently completing without the evidence AC-5 requires.
	var completeErr error
	if reconcile != nil {
		if metaErr := completeMergeMetadataFn(beadID, map[string]interface{}{
			"mindspec_reconcile_landed_merge_sha": reconcile.landed.SHA,
			"mindspec_landed_merge_sha":           reconcile.landed.SHA,
			"mindspec_landed_second_parent":       reconcile.landed.SecondParent,
			"mindspec_landed_at":                  time.Now().UTC().Format(time.RFC3339),
			"mindspec_reconcile_at":               time.Now().UTC().Format(time.RFC3339),
		}); metaErr != nil {
			// R4: beadID is an ID-typed position — idrender.Bead.
			// reconcile.landed.SHA is a git-produced hex commit SHA, not
			// agent-writable free text.
			msg := fmt.Sprintf(
				"bead %s's landed merge commit %s was positively identified, but the durable reconcile evidence could not be recorded (%v) — reconciliation is NOT yet complete.\n"+
					"this state is recoverable: re-run `mindspec complete %s` once bd/Dolt is reachable and it converges.",
				safeBeadID, reconcile.landed.SHA, metaErr, safeBeadID)
			return nil, guard.NewFailure(msg, fmt.Sprintf("mindspec complete %s", safeBeadID))
		}
	} else {
		if setter, ok := exec.(executor.LandedReviewSetter); ok && landedReview != nil {
			setter.SetLandedReview(landedReview.sha, landedReview.panel)
		}
		completeErr = exec.CompleteBead(beadID, specBranch, "", opts.AllowNetDeletion, opts.ResolveMerge)
		if completeErr == nil {
			result.WorktreeRemoved = true
		}
	}

	// Spec 092 Req 3c (mindspec-qxsy): CompleteBead may have removed the
	// very directory this process was invoked from — running `complete`
	// from inside the bead worktree is supported. Move to the repo root
	// NOW, before any bd subprocess below: advanceState swallows all bd
	// errors and would silently degrade to ModeIdle when those
	// subprocesses are spawned from a deleted cwd, producing a false
	// `Mode: idle` AND skipping the mindspec_phase sync at step 6.5 —
	// recreating the exact stale-phase condition the Req 1 reconcile
	// exists to heal. The chdir lives INSIDE Run (not at the cmd layer)
	// so the metadata writes and advanceState are protected for every
	// caller.
	if chdirErr := os.Chdir(root); chdirErr != nil {
		fmt.Printf("Warning: could not chdir to repo root %s: %v\n", root, chdirErr)
	}

	// Spec 092 Req 14(a) incident amendment (2026-06-11 merge-driver
	// incident): a CompleteBead failure used to be downgraded to
	// `Warning: bead cleanup: ...` and Run continued to exit 0 —
	// leaving a closed-but-unmerged bead the lifecycle could not see.
	// HC-4: the bead→spec merge is part of complete's terminal
	// mutation, so its failure must surface as a non-zero exit.
	//
	// The bead has landed. Failures below keep cleanup resumable.
	if completeErr != nil {
		// R4: beadID is an ID-typed position — idrender.Bead. specBranch
		// is the spine-derived `spec/<id>` branch operand and stays RAW
		// per the established convention.
		//
		// rerunSuffix: a failed --resolve-merge invocation must re-issue
		// the SAME command — a plain re-run refuses over the staged,
		// resolved merge it left in place.
		rerunSuffix := ""
		if opts.ResolveMerge {
			rerunSuffix = " " + executor.ResolveMergeFlag
		}
		msg := fmt.Sprintf(
			"bead %s is CLOSED in Dolt but completion did NOT finish — its branch may not be merged into %s (closed-but-unmerged).\n"+
				"this state is recoverable: fix the cause below, then re-run `mindspec complete %s%s` — the close step is idempotent and completion converges.\n"+
				"cause: %v",
			safeBeadID, specBranch, safeBeadID, rerunSuffix, completeErr)
		if guard.HasFinalRecoveryLine(msg) {
			// The executor failure already carries Req 12 recovery
			// lines (e.g. the conflict-abort failures) — keep them
			// final instead of stacking a redundant generic one.
			return nil, errors.New(msg)
		}
		return nil, guard.NewFailure(msg, completionCommand(beadID, opts))
	}

	if err := recordDocDeclarations(beadID, opts); err != nil {
		return nil, completionFailure(beadID, opts, "recording doc-sync declarations", err)
	}

	// The bead merge succeeded; persist eligible ledgers in the spec checkout.
	ledgerCommitErr := commitPanelLedgers(ledgerWorktree, ledgerPaths, exec)
	if ledgerCommitErr != nil {
		ledgerCommitErr = fmt.Errorf("bead is closed and merged; only the panel ledger commit remains: %w", ledgerCommitErr)
		fmt.Fprintln(os.Stderr, ledgerCommitErr)
		ledgerCommitErr = &ReportedError{Err: ledgerCommitErr}
	}

	// 5.1. Terminal (T) marker clear (Spec 128 Bead 6): run on BOTH the
	// ordinary completion path (exec.CompleteBead just merged and cleaned
	// up bead/<id> — the write-ahead marker's job is done) and the
	// landed-merge-reconcile completion path immediately above (the
	// evidence write just succeeded). Best-effort: a clear failure here
	// never fails an otherwise-successful completion — the marker is a
	// resumption AID, not part of the terminal mutation itself, and a
	// stray marker left behind after a genuinely successful completion is
	// caught by the discriminator's own FOREIGN branch on any later
	// invocation naming this bead (the tip will no longer match it).
	if finalOID, _, present, rerr := exec.ReadStageMarker(beadID); rerr != nil {
		fmt.Fprintf(os.Stderr, "warning: could not read materialization marker for %s before the terminal clear: %v\n", safeBeadID, rerr)
	} else if present {
		if clrErr := exec.ClearStageMarker(beadID, finalOID); clrErr != nil {
			fmt.Fprintf(os.Stderr, "warning: could not clear materialization marker for %s: %v\n", safeBeadID, clrErr)
		}
	}

	// 5.5. Spec 086 (F2): record doc-sync skew override AFTER the
	// terminal bead→spec merge (`exec.CompleteBead`) returns nil. This
	// mirrors ApproveImpl's post-FinalizeEpic discipline — the override
	// metadata write must be symmetric with the terminal mutation, not
	// just the prior `closeBeadFn` step. If CompleteBead failed we skip
	// the write; the failure itself is the audit trail (panel CONSENSUS
	// revision 4). Best-effort: a metadata write failure surfaces as a
	// warning print but does not fail the lifecycle.
	if opts.AllowDocSkew != "" && completeErr == nil {
		meta := buildSkewMetadata(opts.AllowDocSkew,
			"mindspec_doc_skew_reason",
			"mindspec_doc_skew_at",
			"mindspec_doc_skew_by",
		)
		if err := completeMergeMetadataFn(beadID, meta); err != nil {
			// R4: beadID is an ID-typed position — idrender.Bead.
			fmt.Printf("Warning: could not record doc-skew override metadata on %s: %v\n", safeBeadID, err)
		}
	}

	// Spec 087 Bead 3: record ADR-divergence override metadata on
	// the bead AFTER the terminal mutation succeeds, mirroring the
	// doc-skew discipline above. The keys live under DISTINCT
	// namespaces (`mindspec_adr_override_*` vs
	// `mindspec_adr_supersede_*`) per spec.md Requirement 13.
	if opts.OverrideADR != "" && completeErr == nil {
		meta := buildSkewMetadata(opts.OverrideADR,
			"mindspec_adr_override_reason",
			"mindspec_adr_override_at",
			"mindspec_adr_override_by",
		)
		if err := completeMergeMetadataFn(beadID, meta); err != nil {
			// R4: beadID is an ID-typed position — idrender.Bead.
			fmt.Printf("Warning: could not record adr-override metadata on %s: %v\n", safeBeadID, err)
		}
	}
	if opts.SupersedeADR != "" && completeErr == nil {
		// Auto-fill the reason when no separate --override-adr reason
		// was passed alongside (these flags are mutually exclusive at
		// the CLI, but defending in depth in case a future direct
		// caller passes both).
		reason := opts.OverrideADR
		if reason == "" {
			reason = "superseded by " + opts.SupersedeADR
		}
		meta := map[string]interface{}{
			"mindspec_adr_supersede_id":     opts.SupersedeADR,
			"mindspec_adr_supersede_reason": reason,
			"mindspec_adr_supersede_at":     time.Now().UTC().Format(time.RFC3339),
			"mindspec_adr_supersede_by":     gitUserEmailFn(),
		}
		if err := completeMergeMetadataFn(beadID, meta); err != nil {
			// R4: beadID is an ID-typed position — idrender.Bead.
			fmt.Printf("Warning: could not record adr-supersede metadata on %s: %v\n", safeBeadID, err)
		}
	}

	// Spec 127 R4(b): record the audited net-deletion override AFTER the
	// terminal bead→spec merge (`exec.CompleteBead`) returns nil —
	// mirroring the doc-skew/adr-override discipline above. If
	// CompleteBead failed we skip the write; the failure itself is the
	// audit trail. Best-effort: a metadata write failure surfaces as a
	// warning print but does not fail the lifecycle.
	if opts.AllowNetDeletion != "" && completeErr == nil {
		meta := buildSkewMetadata(opts.AllowNetDeletion,
			"mindspec_net_deletion_override_reason",
			"mindspec_net_deletion_override_at",
			"mindspec_net_deletion_override_by",
		)
		if err := completeMergeMetadataFn(beadID, meta); err != nil {
			// R4: beadID is an ID-typed position — idrender.Bead.
			fmt.Printf("Warning: could not record net-deletion override metadata on %s: %v\n", safeBeadID, err)
		}
	}

	// 5.6. Panel-gate audit writes (Spec 093 Reqs 13b/13e): record
	// panel_gate_skipped (env hatch used against a registered panel) and/or
	// panel_abandoned (matched panel.json marked abandoned) AFTER the
	// terminal mutation succeeds, mirroring the doc-skew discipline above.
	// Best-effort; reuses the panelAdvisory scan (no second fs walk).
	if completeErr == nil {
		writePanelAuditMetadata(beadID, panelReg, advisoryOut)
		presence.audit(beadID, advisoryOut)
	}

	// 6. Advance state. advanceState re-reads the post-close child set fresh
	// (completeFetchChildrenFn/phase.FetchChildren) against the epic
	// resolved once above.
	nextMode, nextBead, advanceErr := advanceState(epicID)
	if advanceErr != nil {
		// AC-4b (spec 128 bead 5): a failed post-close child read renders
		// the indeterminate form in BOTH the result summary and the tail
		// — never a fabricated `plan` derived from a nil child set.
		// NextMode/NextBead stay at their zero values; NextSpec is still
		// the already-resolved (not derived-from-the-failed-read) spec.
		result.NextModeIndeterminate = true
		result.IndeterminateReason = advanceErr.Error()
		var readyErr *postCloseReadyError
		result.postCloseReadyFailed = errors.As(advanceErr, &readyErr)
		result.NextSpec = specID
		if ledgerCommitErr != nil {
			return result, &ReportedError{Err: errors.Join(advanceErr, ledgerCommitErr)}
		}
		return result, ledgerCommitErr
	}
	result.NextMode = nextMode
	result.NextBead = nextBead
	result.NextSpec = specID

	// 6.5. Sync stored phase (Spec 080): keep epic mindspec_phase in sync
	// so that DerivePhase (metadata-first) returns the correct phase for
	// downstream commands like `mindspec impl approve`. Reuses the epicID
	// resolved once at the top (no extra `bd list --type=epic`). Skipped
	// entirely above on the indeterminate return — no value fabricated
	// from a nil child set is ever written (AC-4b).
	if nextMode != "" && epicID != "" {
		if syncErr := completeSyncPhase(root, epicID, nextMode, beadID); syncErr != nil && ledgerCommitErr != nil {
			ledgerCommitErr = &ReportedError{Err: errors.Join(syncErr, ledgerCommitErr)}
		}
	}

	// ADR-0023: no focus write — state is derived from beads.
	if nextMode == state.ModeIdle {
		result.NextSpec = ""
	}

	return result, ledgerCommitErr
}

// completeSyncPhase performs step 6.5's best-effort mindspec_phase cache
// sync, wrapped in the R3.3 phase write lock (value unchanged in this
// bead). A lock/write failure never fails `complete` itself — the sync
// is a cache refresh, not the terminal mutation — but round-1 panel G3
// requires it be SURFACED, not silently discarded: it is printed via
// phase.DescribeLockFailure, which gives a lock TIMEOUT the full
// ADR-0035 treatment (names .mindspec/phase.lock, ends with a copy-
// pastable recovery COMMAND — round-2 panel G3: prose is not enough) and
// any other failure (a genuine merge-write error) as-is. beadID supplies
// that command ("mindspec complete <bead-id>", the exact re-invocation
// that hit the lock). Extracted to its own named function (rather than
// an inline closure inside Run) so it is directly unit-testable without
// exercising Run's full preflight/gate machinery.
//
// Recorded residual (spec 128 Bead 2 round-1 panel G6/R3-G3, NOT
// gate-blocking, accepted): sanctioned_sync_test.go's exactly-one-caller
// fence over phase.SanctionedDerivedSync is LEXICAL — it proves
// release.go's releaseSyncPhase is the only DIRECT call site, not that
// no OTHER writer can land a semantically-equivalent backward-converging
// write. This function writes advanceState's freshly-derived nextMode
// unconditionally under the lock — the same "re-derive fresh, write
// unconditionally" shape SanctionedDerivedSync exists to be the SOLE
// sanctioned surface for. In a marker-present RESIDUE state reachable
// only after a previously-surfaced release-sync failure or a crash
// between claim and next's own advance (stored=implement, all lifecycle
// children open), completing an unrelated non-lifecycle child would
// write `plan` over `implement` here — semantically the identical
// backward derived-sync, just not routed through the fenced surface.
// It is CORRECTIVE in effect (converges stored toward derived) and its
// precondition is always a state some OTHER warning already surfaced,
// so this is accepted as-is rather than gate-blocking. DISCHARGED
// (final-review round 1 G7): the routing to beads 4/5 offered two
// options — a stored-aware no-op-on-backward guard, or extending the
// agreement-table wording to name this fence's honest scope — and bead
// 4 took the second: the disclosure lives in
// project-docs/user/guides/lifecycle-modes.md's "Disclosed residual,
// not silently excepted" bullet (the writer-taxonomy section). The
// residue itself remains as described; it is disclosed, not fixed.
func completeSyncPhase(root, epicID, nextMode, beadID string) error {
	if syncErr := phase.WithPhaseWriteLock(root, epicID, completeMergeMetadataFn, func(string, bool) (map[string]interface{}, error) {
		return map[string]interface{}{"mindspec_phase": nextMode}, nil
	}); syncErr != nil {
		// Final-review round 1 (R5/G3): the non-timeout leg's syncErr can
		// chain a bd merge-write failure's raw stderr — wrap with
		// next.RenderBDError BEFORE DescribeLockFailure renders it.
		// bdRenderedError preserves Unwrap, so the describer's own
		// timeout-vs-other classification (and this function's recorded
		// disposition: no manufactured recovery line on the non-timeout
		// leg) is unchanged; only the rendered text is per-line escaped.
		fmt.Fprintln(os.Stderr, phase.DescribeLockFailure(next.RenderBDError(syncErr), fmt.Sprintf("mindspec complete %s", idrender.Bead(beadID))))
		return syncErr
	}
	return nil
}

// FormatResult returns a human-readable summary of the completion.
func FormatResult(r *Result) string {
	if r != nil && r.AlreadyMerged {
		return fmt.Sprintf("Bead %s is already complete.\n", idrender.Bead(r.BeadID))
	}
	if r != nil && r.Check {
		return "Content gates passed. Panel and kernel gates were not checked.\n"
	}
	if r != nil && r.MergeOnly {
		var out strings.Builder
		fmt.Fprintf(&out, "Bead %s is merged for verification. The bead stays open.\n", idrender.Bead(r.BeadID))
		if !r.mergePrinted {
			fmt.Fprintf(&out, "merge: %s\nparents: %s\n", termsafe.Escape(r.MergeSHA), strings.Join(termsafeEscapeEach(r.MergeParents), " "))
		}
		fmt.Fprintf(&out, "recovery: mindspec complete %s\n", idrender.Bead(r.BeadID))
		return out.String()
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "Bead %s closed.\n", idrender.Bead(r.BeadID))
	if r.WorktreeRemoved {
		sb.WriteString("Worktree removed.\n")
	}
	if r.NextModeIndeterminate {
		// AC-4b (spec 128 bead 5): the result summary renders the SAME
		// indeterminate marker text the instruct tail does — never a
		// fabricated `plan` (or any other mode) derived from the failed
		// post-close child read. IndeterminateReason wraps an error
		// chain that may embed agent-writable content (bd/git output),
		// so it is termsafe.Escape'd here at the render sink — round-1
		// panel G6, matching the identical classification
		// ratchet_template_test.go assigns the tail template's own
		// {{termsafe .IndeterminateReason}} interpolation (ADR-0042).
		if r.postCloseReadyFailed {
			sb.WriteString(guard.FormatFailure("cannot determine mode: "+termsafe.Escape(r.IndeterminateReason), "mindspec doctor"))
			sb.WriteByte('\n')
		} else {
			fmt.Fprintf(&sb, "cannot determine mode: %s\n", termsafe.Escape(r.IndeterminateReason))
		}
		return sb.String()
	}
	switch r.NextMode {
	case state.ModeImplement:
		// advanceState returns implement with an EMPTY next bead when no
		// ready bead was found (peers in progress, blocked, not yet
		// propagated, or an unreadable ready list) — never print an empty
		// "Next bead ready:" line or a claim instruction then.
		if r.NextBead != "" {
			fmt.Fprintf(&sb, "Next bead ready: %s\n", idrender.Bead(r.NextBead))
		} else {
			sb.WriteString("No bead is ready now.\n")
		}
		fmt.Fprintf(&sb, "Mode: implement (spec: %s)\n", idrender.Spec(r.NextSpec))
		// Spec 092 Req 4 (mindspec-qxsy): the implement branch carries
		// the same cd hint as plan/review — the removed bead worktree
		// may have been the shell's cwd.
		if r.WorktreeRemoved && r.SpecWorktree != "" {
			fmt.Fprintf(&sb, "Run: `%s`\n", containment.EmitCd(r.SpecWorktree))
		}
		if r.NextBead != "" {
			// Worded for both a human-driven session and an autonomous
			// run: no "Tell the user" (an orchestrator has none to tell).
			sb.WriteString("\nSTOP HERE. Do NOT run `mindspec next` or claim another bead in this context.\nThe next bead needs a fresh context: run `/clear` (or start a fresh agent), then `mindspec next` to continue.\n")
		} else {
			sb.WriteString("\nSTOP HERE. Do NOT claim a bead now.\nFrom a fresh context, run `mindspec next` once a bead is ready.\n")
		}
	case state.ModePlan:
		// R2.3 (spec 128 bead 5, round-4/round-5 tally): reworded to fit
		// the TWO triggers that actually survive AC-4b's fix — the
		// empty-lifecycle-subset fallback (zero lifecycle children) and
		// the all-open branch (lifecycle children exist but none has
		// ever been claimed or closed). "Remaining beads are blocked"
		// was true for NEITHER: `blocked` is a distinct child status
		// from "still open, unclaimed", and the empty-subset trigger has
		// no lifecycle beads to be blocked at all.
		fmt.Fprintf(&sb, "No lifecycle work has started yet. Mode: plan (spec: %s)\n", idrender.Spec(r.NextSpec))
		if r.WorktreeRemoved && r.SpecWorktree != "" {
			fmt.Fprintf(&sb, "Run: `%s`\n", containment.EmitCd(r.SpecWorktree))
		}
	case state.ModeReview:
		fmt.Fprintf(&sb, "All beads complete. Mode: review (spec: %s)\n", idrender.Spec(r.NextSpec))
		if r.WorktreeRemoved && r.SpecWorktree != "" {
			fmt.Fprintf(&sb, "Run: `%s`\n", containment.EmitCd(r.SpecWorktree))
		}
		sb.WriteString("Run `mindspec instruct` for review guidance and next steps.\n")
	default:
		sb.WriteString("All beads complete. Mode: idle\n")
	}
	return sb.String()
}

// advanceState determines the next mode after completing a bead.
//
// Phase is derived authoritatively via phase.DerivePhaseFromChildren against
// the full child-status mix (open, in_progress, blocked, closed, and every
// custom status declared in the project's .beads/config.yaml). Earlier
// revisions only queried `--status=open`, which silently dropped in_progress
// beads held by a parallel agent and any custom status, causing premature
// flips to review mode.
//
// If phase derives to implement, a `bd ready` call resolves a specific next
// bead; otherwise nextBead stays empty and the caller prints the right
// guidance for plan / review / idle.
//
// epicID is the spec's epic, resolved once by Run and passed in ("" when no
// epic exists → idle). The child set is re-read FRESH via
// completeFetchChildrenFn/phase.FetchChildren (a single all-status
// `bd list --parent` call, uncached) so it reflects the `bd close` this run
// just performed rather than a memoized pre-close view.
//
// AC-4b (spec 128 bead 5): a failed child read propagates as err rather
// than being silently discarded into a nil child set that
// DerivePhaseFromChildren would derive as `plan` — a discovery failure
// serialized as a fabricated mode. Run maps a non-nil err to
// Result.NextModeIndeterminate; mode/nextBead are meaningless ("", "")
// whenever err is non-nil and callers MUST check err first. A failed ready
// read (including a truncation notice) follows the same indeterminate path.
func advanceState(epicID string) (mode, nextBead string, err error) {
	if epicID == "" {
		return state.ModeIdle, "", nil
	}

	children, ferr := completeFetchChildrenFn(epicID)
	if ferr != nil {
		return "", "", fmt.Errorf("reading post-close child set for epic %s: %w", idrender.Bead(epicID), ferr)
	}
	derivedPhase := phase.DerivePhaseFromChildren(children)

	if derivedPhase == state.ModeImplement {
		// Gate-all-ids (ADR-0042 §1, round 9): epicID feeds a
		// `bd ready --parent` argv build directly — validate BEFORE any
		// bd spawn.
		if idvalidate.BeadID(epicID) == nil {
			out, rerr := readyJSONFn("--parent", epicID)
			if rerr != nil {
				return "", "", &postCloseReadyError{epicID: epicID, cause: rerr}
			}
			var ready []bead.BeadInfo
			if json.Unmarshal(out, &ready) == nil && len(ready) > 0 {
				return state.ModeImplement, ready[0].ID, nil
			}
		}
		// Implement phase without a ready bead: we're between beads (next one
		// is blocked on a dep that just closed but hasn't propagated, or the
		// only remaining work is in_progress with a peer). Stay in implement
		// without a concrete next bead rather than flipping to review.
		return state.ModeImplement, "", nil
	}

	return derivedPhase, "", nil
}

// postCloseReadyError identifies the spec-129 failure without classifying
// agent-writable diagnostic text. Unwrap preserves the underlying bd error.
type postCloseReadyError struct {
	epicID string
	cause  error
}

func (e *postCloseReadyError) Error() string {
	return fmt.Sprintf("reading post-close ready set for epic %s: %s", idrender.Bead(e.epicID), e.cause)
}

func (e *postCloseReadyError) Unwrap() error { return e.cause }

// buildSkewMetadata returns a metadata map with the override reason,
// an RFC3339-UTC timestamp, and a best-effort actor identity, keyed by
// the caller-provided field names. Spec 086 Bead 3.
func buildSkewMetadata(reason, reasonKey, atKey, byKey string) map[string]interface{} {
	return map[string]interface{}{
		reasonKey: reason,
		atKey:     time.Now().UTC().Format(time.RFC3339),
		byKey:     gitUserEmailFn(),
	}
}

// adrDivergenceFailure formats the ADR-divergence gate failure with the
// repair-first triage ladder (spec 093 Req 2, replacing the bypass-first
// `--override-adr`/`--supersede-adr` hint and the merge-skill prose that
// was folded into ms-bead-cycle per spec 093). findings is
// joinResultErrorMessages(adrResult) — it carries
// the offending file names, so the ladder is actionable without any
// skill. Ladder order is deliberate: repair (OWNERSHIP.yaml), then
// revert, and only LAST the bypass flags. Per HC-5 the ladder lives in
// the body and the final `recovery:` lines carry the re-run and bypass
// commands (guard.NewFailure, ADR-0035 convention).
func adrDivergenceFailure(beadID, findings string) error {
	// R4: beadID is an ID-typed position — idrender.Bead.
	safeBeadID := idrender.Bead(beadID)
	var b strings.Builder
	fmt.Fprintf(&b, "adr-divergence: %s\n", findings)
	b.WriteString("triage before bypassing (repair-first):\n")
	b.WriteString("  1. the file belongs to this bead's domain → add it to the relevant\n")
	b.WriteString("     .mindspec/domains/<name>/OWNERSHIP.yaml and re-run\n")
	b.WriteString("  2. the file is an accidental stray edit picked up by auto-stage → revert it and re-run\n")
	b.WriteString("  3. only after 1-2 do not apply, bypass with --override-adr \"<reason>\"\n")
	b.WriteString("     (recorded on bead metadata) or --supersede-adr ADR-NNNN")
	return guard.NewFailure(b.String(),
		fmt.Sprintf("mindspec complete %s   (re-run after the OWNERSHIP.yaml fix or the revert)", safeBeadID),
		fmt.Sprintf("mindspec complete %s --override-adr \"<reason>\"", safeBeadID),
		fmt.Sprintf("mindspec complete %s --supersede-adr ADR-NNNN", safeBeadID))
}

// OwnershipLandingConflict carries a preview whose ownership cannot be read.
// The completion path must decide how to preserve and resolve this merge.
type OwnershipLandingConflict struct {
	Tree       string
	BeadTree   string
	Conflicted []string
}

func (e *OwnershipLandingConflict) Error() string {
	return "ownership manifests have merge conflicts; resolve the merge before checking ownership"
}

// landingOwnershipError keeps the preview outcome available to the caller.
type landingOwnershipError struct {
	beadID string
	cause  error
}

func (e *landingOwnershipError) Unwrap() error { return e.cause }

func (e *landingOwnershipError) Error() string {
	if executor.IsPreservedMergeError(e.cause) {
		if branch, err := workspace.BeadBranch(e.beadID); err == nil {
			return executor.PreservedMergeReentryRefusal(e.cause, branch, fmt.Sprintf("mindspec complete %s --resolve-merge", idrender.Bead(e.beadID))).Error()
		}
	}
	return guard.NewFailure(
		"cannot check landing-tree ownership for "+idrender.Bead(e.beadID)+": "+termsafe.Escape(e.cause.Error()),
		fmt.Sprintf("mindspec complete %s", idrender.Bead(e.beadID)),
	).Error()
}

// ownershipLandingTree uses one ref for every ownership reader.
func ownershipLandingTree(root, specDir, beadRef, beadHead string, exec executor.Executor) (string, error) {
	specID := filepath.Base(specDir)
	specBranch, err := workspace.SpecBranch(specID)
	if err != nil {
		return "", err
	}
	base, err := exec.MergeBase(specBranch, beadHead)
	if err != nil {
		return "", err
	}
	workdir := root
	cfg, err := config.Load(root)
	if err != nil {
		return "", err
	}
	specWorktree, err := workspace.SpecWorktreePath(root, cfg, specID)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(specWorktree); err == nil {
		workdir = specWorktree
	} else if !os.IsNotExist(err) {
		return "", err
	}
	tree, conflicted, err := exec.LandingTree(workdir, base, specBranch, beadRef)
	if err != nil {
		return "", err
	}
	for _, path := range conflicted {
		if filepath.Base(path) == "OWNERSHIP.yaml" {
			return "", &OwnershipLandingConflict{Tree: tree, BeadTree: beadRef, Conflicted: conflicted}
		}
	}
	return tree, nil
}

// runCommittedRangeGate measures base..beadHead and reads ownership at
// the prospective landing tree. The measured range stays bead-local.
func runCommittedRangeGate(root, beadID, beadHead, specDir, base string, exec executor.Executor, opts CompleteOpts, warnWriter io.Writer) error {
	ownerRef, err := ownershipLandingTree(root, specDir, beadHead, beadHead, exec)
	if err != nil {
		var conflict *OwnershipLandingConflict
		if errors.As(err, &conflict) && opts.deferOwnershipConflict && opts.workDestructionErr == nil {
			return nil
		}
		return errors.Join(opts.workDestructionErr, &landingOwnershipError{beadID: beadID, cause: err})
	}
	return runRangeGateWithOwner(root, beadID, beadHead, specDir, base, ownerRef, exec, opts, warnWriter)
}

func runRangeGateWithOwner(root, beadID, beadHead, specDir, base, ownerRef string, exec executor.Executor, opts CompleteOpts, warnWriter io.Writer) error {
	docResult := validate.ValidateDocsRange(root, base, beadHead, ownerRef, exec)
	// Spec 091 Req 22(a): surface warning-severity issues BEFORE the
	// failure decision so they print on every run.
	adrResult, adrFindings := validate.CheckADRDivergence(root, base, exec, specDir, beadID, beadHead, ownerRef)
	if !opts.Check {
		beadScopeWarnAdvisory(exec, root, specDir, beadID, beadHead, base, beadHead, warnWriter)
	}
	return reportContentGates(root, beadID, opts, docResult, adrResult, adrFindings, warnWriter)
}

// handleADRGateOutcome is the shared ADR-divergence gate outcome handler
// (spec 128 Bead 6): the --supersede-adr placeholder pre-create (BEFORE
// the pass/fail decision, so the new file exists on disk even if a
// downstream step fails — Bead 3 step-4 ordering rule) and the
// gate-failure decision itself (fatal only when neither
// --override-adr nor --supersede-adr is set). Shared verbatim between
// the reconcile path's committed-range gate call and the normal path's
// prospective-snapshot gate call (materialize.go's runMaterialization)
// so the two modes can never drift in how they interpret the same
// override flags.
func handleADRGateOutcome(root, beadID string, opts CompleteOpts, adrResult *validate.Result, adrFindings []validate.DivergenceFinding) error {
	if opts.SupersedeADR != "" {
		// Seed Domains from the structured findings slice (revision 2 —
		// NO fmt.Sprintf parsing of Issue messages). When no violation
		// exists the seed list is empty and the operator fills it in
		// later when editing the placeholder.
		var seedDomains []string
		for _, f := range adrFindings {
			if f.Kind == "uncovered" && f.Domain != "" {
				seedDomains = []string{f.Domain}
				break
			}
		}
		title := "Placeholder for " + opts.SupersedeADR
		if _, err := adrCreateWithIDFn(root, opts.SupersedeADR, title, adr.CreateOpts{Domains: seedDomains}); err != nil {
			return fmt.Errorf("--supersede-adr: %w", err)
		}
	}
	if opts.OverrideADR == "" && opts.SupersedeADR == "" && adrResult.HasFailures() {
		return adrDivergenceFailure(beadID, joinResultErrorMessages(adrResult))
	}
	return nil
}

// attestedRestoreFailure renders spec 121 R5(c)'s attested-restore forward
// exit (ADR-0041 §2(ii)): a subject-scan merge candidate exists on
// specBranch but no admissible durable datum — a registered panel, a
// surviving bead/<id> branch, or the merge-time landed-binding
// (lifecycle.LandedMergeNoEvidence) — confirms it belongs to beadID.
// Unlike every other recovery line in this file, the named restore command
// is DELIBERATELY NON-MECHANICAL (ADR-0035): recreating bead/<id> at the
// candidate's second parent only converges the state correctly if that
// merge genuinely carried this bead's work, so the message carries an
// explicit human-verification marker rather than inviting a blind re-run —
// the one recovery line in this tree an agent must NOT paste without
// looking first.
func attestedRestoreFailure(beadID, specBranch, beadBranch string, ne *lifecycle.LandedMergeNoEvidence) error {
	// R4: beadID is an ID-typed position — idrender.Bead. specBranch/
	// beadBranch are the spine-derived branch operands (RAW, per this
	// file's convention); ne.MergeSHA/ne.SecondParent are git-produced hex
	// commit SHAs, not agent-writable free text.
	safeBeadID := idrender.Bead(beadID)
	restoreCmd := fmt.Sprintf("git branch %s %s", beadBranch, ne.SecondParent)
	msg := fmt.Sprintf(
		"bead %s has no active worktree and no %s branch; a candidate merge %s was found on %s but no admissible durable datum (a registered panel, a surviving branch, or a merge-time landed-binding) confirms it is this bead's landed merge — refusing to reconcile on the merge's subject text alone.\n"+
			"if — and only if — you have verified (by inspecting its diff) that merge %s actually carried %s's work: running `%s` attests that merge %s carried THIS bead's work — verify before running; do not execute blindly.",
		safeBeadID, beadBranch, ne.MergeSHA, specBranch, ne.MergeSHA, safeBeadID, restoreCmd, ne.MergeSHA)
	return guard.NewFailure(msg,
		restoreCmd,
		fmt.Sprintf("mindspec complete %s", safeBeadID),
	)
}

// warnWriter is the destination for WARN lines rendered from
// validation results (Spec 091 Bead 5, Req 22). Production writes to
// stderr; package-level seam so tests can capture the output.
var warnWriter io.Writer = os.Stderr

// printResultWarnings renders every warning-severity issue carried by
// a *validate.Result as `WARN <name>: <message>` — one line per
// issue. Severity-generic: it prints ANY SevWarning regardless of
// which validator lane produced it (cmd-docs, missing-source-globs,
// adr-divergence-proposed, ...). Stateless by construction (HC-2):
// no marker files, no seen-tracking, no dedup — the same warning
// prints on every invocation for as long as the Result carries it.
// Warnings never affect the pass/fail decision.
func printResultWarnings(w io.Writer, r *validate.Result) {
	for _, i := range r.Issues {
		if i.Severity != validate.SevWarning {
			continue
		}
		fmt.Fprintf(w, "WARN %s: %s\n", i.Name, i.Message)
	}
}

// joinResultErrorMessages flattens SevError-severity Issues from a
// *validate.Result into a single string suitable for fmt.Errorf
// wrapping. Spec 086 Bead 3.
func joinResultErrorMessages(r *validate.Result) string {
	msgs := make([]string, 0, len(r.Issues))
	for _, i := range r.Issues {
		if i.Severity != validate.SevError {
			continue
		}
		msgs = append(msgs, fmt.Sprintf("[%s] %s", i.Name, i.Message))
	}
	return strings.Join(msgs, "; ")
}

// resolveBeadWorktree pins the bead's worktree path and the ref the
// per-bead gates (step 3.5) measure against (beadHead) from the bd
// worktree list: the matched worktree's actual branch when one exists,
// else the canonical bead branch (mindspec-aqey / mindspec-perm
// anchoring).
//
// Final-review G1-1 (spec 120): a row is still matched on Name OR Branch,
// but its Branch field is agent-writable (bd worktree list --json) — so
// it may only REPLACE the validated canonical branch when it is itself a
// well-formed bead branch ("bead/" + idvalidate.BeadID). A NAME-only
// match paired with a Branch that is main, an option-like ref, or an
// otherwise malformed value falls back to the canonical waist-composed
// branch instead of promoting the unvalidated value into git argv
// (rev-parse/merge-base/diff/show). The worktree PATH is still adopted:
// only the ref used for git authority is gated.
func resolveBeadWorktree(entries []bead.WorktreeListEntry, expectedName, canonicalBranch string) (wtPath, beadHead string) {
	beadHead = canonicalBranch
	for _, e := range entries {
		if e.Name != expectedName && e.Branch != canonicalBranch {
			continue
		}
		wtPath = e.Path
		if e.Branch == "" || e.Branch == canonicalBranch {
			return wtPath, beadHead
		}
		listedID := strings.TrimPrefix(e.Branch, workspace.BeadBranchPrefix)
		if strings.HasPrefix(e.Branch, workspace.BeadBranchPrefix) && idvalidate.BeadID(listedID) == nil {
			beadHead = e.Branch
			return wtPath, beadHead
		}
		// ADR-0042 degrade policy: name the rejected (escaped) branch
		// rather than silently dropping it, and anchor at the canonical
		// waist-composed branch so no unvalidated value reaches git argv.
		fmt.Fprintf(os.Stderr, "warning: worktree %s lists branch %s which is not a well-formed bead branch — anchoring per-bead gates at %s instead\n",
			termsafe.Escape(e.Name), termsafe.Escape(e.Branch), canonicalBranch)
		return wtPath, beadHead
	}
	return "", canonicalBranch
}
