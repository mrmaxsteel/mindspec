package executor

import (
	"errors"
	"fmt"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/bead"
	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/gitutil"
	"github.com/mrmaxsteel/mindspec/internal/guard"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate/idrender"
	"github.com/mrmaxsteel/mindspec/internal/mergefollowup"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
	"github.com/mrmaxsteel/mindspec/internal/workspace/containment"
)

// escapeLines applies termsafe.Escape to each line of a (possibly
// multi-line) block of agent-influenced text — porcelain output, git
// error text, conflicted-file lists — while preserving the real newlines
// that separate genuine lines (R4: per-line escaping for line-oriented
// bodies, never per-message, so a hostile line cannot forge additional
// lines while legitimate multi-line structure survives).
func escapeLines(s string) string {
	if s == "" {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = termsafe.Escape(l)
	}
	return strings.Join(lines, "\n")
}

// checkWorktreeContainment is the shared check-at-use gate (ADR-0042 §4,
// AC-11) every composed-worktree-path create/chdir/mkdir site in this
// package calls immediately before the actual filesystem/git operation.
// root is the trusted repo root (g.Root, or the resolved spec-worktree
// anchor once ITS OWN containment was already checked); composed is the
// path about to be used. On failure it returns a guard-formatted refusal
// naming the R5 convergent lever — never the raw composed path, which may
// carry a hostile worktree_root byte-for-byte.
func checkWorktreeContainment(root, composed string) error {
	if err := containment.CheckContainment(root, composed); err != nil {
		return guard.NewFailure(
			fmt.Sprintf("refusing to use worktree path: %v", err),
			containment.RejectionLever,
		)
	}
	return nil
}

// WorktreeOps abstracts the bead worktree CLI surface so tests can run
// orchestration logic without requiring `bd` on PATH. The default
// implementation shells out to `bd worktree` via the bead package.
//
// Git, config, and exec are otherwise called directly (see ARCH-11): they
// are either trivially testable against a real temp git repo, or — in the
// case of `bead.Export` — covered by an integration-style test gated on
// `bd` being on PATH. Bug wu7t's orphaned-spec-branch finalize path
// (finalizeOrphanedSpecBranch, below) is the one exception: it needs a
// REAL, assertable export commit on a throwaway from-main worktree without
// requiring bd/Dolt in the test environment, so commitWithExport's export
// step is routed through the package-level execBeadExportFn var instead —
// the same implXxxFn seam convention internal/approve/impl.go uses.
type WorktreeOps interface {
	Create(name, branch string) error
	Remove(name string) error
	List() ([]bead.WorktreeListEntry, error)
}

// defaultWorktreeOps is the production implementation; it delegates to the
// `bd worktree` CLI via the bead package.
type defaultWorktreeOps struct{}

func (defaultWorktreeOps) Create(name, branch string) error { return bead.WorktreeCreate(name, branch) }
func (defaultWorktreeOps) Remove(name string) error         { return bead.WorktreeRemove(name) }
func (defaultWorktreeOps) List() ([]bead.WorktreeListEntry, error) {
	return bead.WorktreeList()
}

// MindspecExecutor implements Executor using local git operations and beads
// worktree CLI. It preserves all current behavior: worktree-first creation,
// --no-ff merges, .gitignore management.
type MindspecExecutor struct {
	Root string // Main repo root (absolute path)

	// WorktreeOps is the worktree CLI surface. Defaults to the bead package's
	// `bd worktree` wrappers; tests may inject a fake to avoid requiring `bd`
	// on PATH.
	WorktreeOps WorktreeOps

	landedReview *landedReview
	completeMode string
}

// landedReview is supplied only to CompleteBead's binding producer.
type landedReview struct {
	sha, panel string
}

var _ LandedReviewSetter = (*MindspecExecutor)(nil)

// SetLandedReview supplies the reviewed identity for the next CompleteBead call.
func (g *MindspecExecutor) SetLandedReview(sha, panel string) {
	g.landedReview = &landedReview{sha: sha, panel: panel}
}

// NewMindspecExecutor creates a MindspecExecutor wired to the production
// git/bead/config helpers.
func NewMindspecExecutor(root string) *MindspecExecutor {
	return &MindspecExecutor{
		Root:        root,
		WorktreeOps: defaultWorktreeOps{},
	}
}

// RemoveBeadWorktreeAndRestore removes the bead worktree and then chdirs the
// process to the resolved repo root (g.Root), in that order. It is the
// cwd-safety-critical unit `mindspec release` uses (Spec 101 R2): the bead
// worktree is removed FIRST (before any bd/state mutation), and the process is
// moved to the repo root IMMEDIATELY after so no subsequent bd/git subprocess
// runs from a possibly-deleted cwd (the spec-092 Req 3c / mindspec-qxsy
// cwd-deletion bug class — mirrors complete.go's os.Chdir(root) after worktree
// removal). `release` is expected to be invoked from INSIDE the very worktree
// being removed, so coupling the removal and the chdir in one method keeps the
// remove-first / chdir-immediately invariant provable.
//
// Removal routes through the WorktreeOps seam (ADR-0030: never a raw
// `git worktree remove`). The chdir target is g.Root (the resolved main repo
// root), NEVER the bead worktree path, which may now be deleted. A removal
// error is returned to the caller (the caller decides recovery); a chdir error
// surfaces as a warning but is non-fatal — the bd subprocesses that follow
// would otherwise silently degrade from a deleted cwd, so the warning is the
// honest signal rather than a hard failure.
func (g *MindspecExecutor) RemoveBeadWorktreeAndRestore(beadID string) error {
	wtName, err := workspace.BeadWorktreeName(beadID)
	if err != nil {
		return err
	}
	removeErr := g.WorktreeOps.Remove(wtName)
	// Chdir to root IMMEDIATELY after removal, regardless of removeErr: the
	// process may already be sitting in the (now partially/fully) removed
	// worktree, and every later bd subprocess must run from a live cwd.
	if chdirErr := os.Chdir(g.Root); chdirErr != nil {
		fmt.Fprintf(os.Stderr, "warning: could not chdir to repo root %s: %v\n", g.Root, chdirErr)
	}
	return removeErr
}

// InitSpecWorkspace creates a workspace for spec authoring.
// Mirrors the logic in internal/spec/create.go (Phase 1).
func (g *MindspecExecutor) InitSpecWorkspace(specID string) (WorkspaceInfo, error) {
	cfg, err := config.Load(g.Root)
	if err != nil {
		return WorkspaceInfo{}, fmt.Errorf("loading config: %w", err)
	}

	specBranch, err := workspace.SpecBranch(specID)
	if err != nil {
		return WorkspaceInfo{}, err
	}
	wtName, err := workspace.SpecWorktreeName(specID)
	if err != nil {
		return WorkspaceInfo{}, err
	}
	wtPath := cfg.WorktreePath(g.Root, wtName)
	wtRootPath := filepath.Join(g.Root, cfg.WorktreeRoot)

	// R5 check-at-use (ADR-0042 §4, AC-11): re-validate containment of the
	// composed worktree-root directory immediately before creating it.
	if err := checkWorktreeContainment(g.Root, wtRootPath); err != nil {
		return WorkspaceInfo{}, err
	}
	// Ensure .worktrees/ directory exists and is gitignored.
	if err := os.MkdirAll(wtRootPath, 0o755); err != nil {
		return WorkspaceInfo{}, fmt.Errorf("creating %s directory: %w", cfg.WorktreeRoot, err)
	}
	if err := gitutil.EnsureGitignoreEntry(g.Root, cfg.WorktreeRoot); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not update .gitignore: %v\n", err)
	}

	// Create spec branch if it doesn't exist. Prefer branching from
	// origin/<detected-default> after a fetch so specs never start from a
	// stale local base (Spec 101 R4); fall back to local HEAD with a WARN on
	// any offline/auth/no-remote/detect failure — never a hard failure.
	if !gitutil.BranchExists(specBranch) {
		base := specBranchBase()
		if err := gitutil.CreateBranch(specBranch, base); err != nil {
			return WorkspaceInfo{}, fmt.Errorf("creating branch %s: %w", specBranch, err)
		}
	}

	// R5 check-at-use (ADR-0042 §4, AC-11): re-validate containment of the
	// composed spec-worktree path (G3's site — the PRIMARY spec-worktree
	// create) immediately before WorktreeOps.Create.
	if err := checkWorktreeContainment(g.Root, wtPath); err != nil {
		return WorkspaceInfo{}, err
	}
	// Create worktree via beads CLI.
	relWtPath := filepath.Join(cfg.WorktreeRoot, wtName)
	if err := g.WorktreeOps.Create(relWtPath, specBranch); err != nil {
		return WorkspaceInfo{}, fmt.Errorf("creating worktree: %w", err)
	}

	return WorkspaceInfo{Path: wtPath, Branch: specBranch}, nil
}

// specBranchBase resolves the base ref a new spec branch should be created
// from (Spec 101 R4). When a remote exists, it fetches and returns
// `origin/<detected-default-branch>` so the spec starts from the up-to-date
// upstream tip. On ANY failure (no remote, offline, auth failure, or a
// default-branch detection miss) it falls back to local "HEAD" and emits a
// WARN naming the stale-base risk — a fetch/detect error is NEVER a hard
// `spec create` failure. All git I/O routes through the gitutil seam
// (ADR-0030); command code never shells out raw.
func specBranchBase() string {
	const remote = "origin"
	if !gitutil.HasRemote() {
		warnStaleBase("no git remote configured")
		return "HEAD"
	}
	if err := gitutil.FetchRemote(remote); err != nil {
		warnStaleBase(fmt.Sprintf("could not fetch %s (%v)", remote, err))
		return "HEAD"
	}
	def, err := gitutil.DetectDefaultBranch(remote)
	if err != nil {
		warnStaleBase(fmt.Sprintf("could not detect default branch of %s (%v)", remote, err))
		return "HEAD"
	}
	return remote + "/" + def
}

// warnStaleBase emits the stale-base WARN shared by every specBranchBase
// fallback path.
func warnStaleBase(reason string) {
	fmt.Fprintf(os.Stderr,
		"WARN: %s; creating the spec branch from local HEAD, which may be a stale base (push/pull the default branch to avoid branching from out-of-date work)\n",
		reason)
}

// HandoffEpic is a no-op for MindspecExecutor. Beads are already created by the
// enforcement layer (plan approve). Other executor implementations (e.g.
// Gastown) may use this to schedule work distribution.
func (g *MindspecExecutor) HandoffEpic(epicID, specID string, beadIDs []string) error {
	return nil
}

// DispatchBead creates a workspace for a bead implementation.
// Mirrors the logic in internal/next/beads.go EnsureWorktree().
func (g *MindspecExecutor) DispatchBead(beadID, specID string) (WorkspaceInfo, error) {
	cfg, err := config.Load(g.Root)
	if err != nil {
		cfg = config.DefaultConfig()
	}

	branchName, err := workspace.BeadBranch(beadID)
	if err != nil {
		return WorkspaceInfo{}, err
	}
	wtName, err := workspace.BeadWorktreeName(beadID)
	if err != nil {
		return WorkspaceInfo{}, err
	}
	baseBranch := "HEAD"
	if specID != "" {
		baseBranch, err = workspace.SpecBranch(specID)
		if err != nil {
			return WorkspaceInfo{}, err
		}
	}

	// Check for existing worktree.
	entries, listErr := g.WorktreeOps.List()
	if listErr == nil {
		for _, e := range entries {
			if e.Name == wtName || e.Branch == branchName {
				return WorkspaceInfo{Path: e.Path, Branch: branchName}, nil
			}
		}
	}

	// Resolve anchor root: prefer spec worktree if it exists.
	anchorRoot := g.resolveAnchorRoot(specID)

	// R5 check-at-use (ADR-0042 §4, AC-11): anchorRoot may be a composed
	// spec-worktree path (resolveAnchorRoot returns one when it exists on
	// disk) — re-validate its containment before chdir'ing into it below.
	// A bare g.Root anchor is the trusted root and skips this (root-only).
	if anchorRoot != g.Root {
		if err := checkWorktreeContainment(g.Root, anchorRoot); err != nil {
			return WorkspaceInfo{}, err
		}
	}

	// Create bead branch from spec branch (or HEAD).
	if !gitutil.BranchExists(branchName) {
		if err := gitutil.CreateBranch(branchName, baseBranch); err != nil {
			return WorkspaceInfo{}, fmt.Errorf("creating branch %s from %s: %w", branchName, baseBranch, err)
		}
	}

	// R5 check-at-use (ADR-0042 §4, AC-11): re-validate containment of the
	// composed worktree-root directory immediately before creating it.
	anchorWtRootPath := filepath.Join(anchorRoot, cfg.WorktreeRoot)
	if err := checkWorktreeContainment(g.Root, anchorWtRootPath); err != nil {
		return WorkspaceInfo{}, err
	}
	// Ensure .worktrees/ directory and gitignore at the anchor root.
	if err := os.MkdirAll(anchorWtRootPath, 0o755); err != nil {
		return WorkspaceInfo{}, fmt.Errorf("creating %s directory: %w", cfg.WorktreeRoot, err)
	}
	if err := gitutil.EnsureGitignoreEntry(anchorRoot, cfg.WorktreeRoot); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not update .gitignore: %v\n", err)
	}

	// Create worktree under the anchor root (wtName validated above).
	relWtPath := filepath.Join(cfg.WorktreeRoot, wtName)
	// R5 check-at-use (ADR-0042 §4, AC-11): re-validate containment of the
	// composed bead-worktree path immediately before WorktreeOps.Create.
	if err := checkWorktreeContainment(g.Root, filepath.Join(anchorRoot, relWtPath)); err != nil {
		return WorkspaceInfo{}, err
	}
	if err := withWorkingDir(anchorRoot, func() error {
		return g.WorktreeOps.Create(relWtPath, branchName)
	}); err != nil {
		return WorkspaceInfo{}, fmt.Errorf("creating worktree: %w", err)
	}

	wtPath := cfg.WorktreePath(anchorRoot, wtName)

	// Read back from worktree list to confirm actual path.
	if entries, err := g.WorktreeOps.List(); err == nil {
		for _, e := range entries {
			if e.Name == wtName || strings.HasSuffix(e.Path, wtName) {
				wtPath = e.Path
				break
			}
		}
	}

	return WorkspaceInfo{Path: wtPath, Branch: branchName}, nil
}

// CompleteBead closes out a bead: commits, merges into spec, removes worktree,
// deletes branch. Mirrors the logic in internal/complete/complete.go.
func (g *MindspecExecutor) CompleteBead(beadID, specBranch, msg, overrideReason string, resolveMerge bool) error {
	review := g.landedReview
	g.landedReview = nil // never reuse a previous invocation's panel identity

	beadBranch, err := workspace.BeadBranch(beadID)
	if err != nil {
		return err
	}
	wtName, err := workspace.BeadWorktreeName(beadID)
	if err != nil {
		return err
	}

	// Find bead worktree.
	var wtPath string
	entries, listErr := g.WorktreeOps.List()
	if listErr != nil {
		return guard.NewFailure("cannot read bead worktrees: "+termsafe.Escape(listErr.Error()),
			fmt.Sprintf("mindspec complete %s", idrender.Bead(beadID)))
	}
	if listErr == nil {
		for _, e := range entries {
			if e.Name == wtName || e.Branch == beadBranch {
				wtName = e.Name
				wtPath = e.Path
				break
			}
		}
	}

	// Auto-commit if message provided, then verify clean tree.
	// When msg is empty the caller is responsible for commit/clean-tree
	// checks (e.g. complete.Run handles recovery-mode skip).
	if msg != "" {
		commitPath := wtPath
		if commitPath == "" {
			commitPath = g.Root
		}
		commitMsg := fmt.Sprintf("impl(%s): %s", beadID, msg)
		if err := g.commitWithExport(commitPath, commitMsg); err != nil {
			return fmt.Errorf("auto-commit failed: %w", err)
		}

		checkPath := wtPath
		if checkPath == "" {
			checkPath = g.Root
		}
		if err := g.IsTreeClean(checkPath); err != nil {
			return fmt.Errorf("%w\nhint: use commit message to auto-commit", err)
		}
	}

	// Merge bead branch into spec branch via spec worktree.
	// Derive spec worktree path from specBranch (spec/<specID>).
	//
	// Reverse-derivation gate (ADR-0042 §1 reverse, AC-23): specBranch is
	// itself an explicit CompleteBead argument — an agent-writable string,
	// not necessarily waist-composed. CompleteBead is an EXPLICIT verb, so
	// a trimmed suffix failing idvalidate.SpecID REFUSES before any
	// merge/worktree operation rather than silently composing a hostile
	// spec-worktree path.
	specID := strings.TrimPrefix(specBranch, workspace.SpecBranchPrefix)
	if err := idvalidate.SpecID(specID); err != nil {
		return fmt.Errorf("refusing to complete bead %s: spec branch %s does not carry a valid spec id: %w", beadID, specBranch, err)
	}
	cfg, cfgErr := config.Load(g.Root)
	if cfgErr != nil {
		cfg = config.DefaultConfig()
	}
	specWtPath, err := workspace.SpecWorktreePath(g.Root, cfg, specID)
	if err != nil {
		return err
	}
	if _, err := os.Stat(specWtPath); err == nil && g.completeMode != "cleanup-only" {
		// Spec 106 Bead 4 (Req 9): DIRECTIONAL layout-fingerprint guard in front
		// of the bead→spec merge. Blocks ONLY the regression direction (a
		// canonical/legacy bead branch onto a flat spec target); mutates nothing.
		if guardErr := guardMergeLayout(beadBranch, specBranch, g.layoutAtRef, workspace.MigrationRecoveryActive(g.Root)); guardErr != nil {
			return guardErr
		}
		// Spec 127 R4(a): the mandatory work-destruction preflight,
		// consulted LIVE at the merge moment (this producer's own
		// backstop, independent of internal/complete's §1-phase
		// evaluation of the same predicate) — immediately before this
		// package's own gitutil.MergeInto call, over the CURRENT operand
		// tips. See preflightMergeDestruction's doc comment (merge_
		// preflight.go) for why an unevaluated outcome cannot reach this
		// point. Re-evaluated fresh here even on a --resolve-merge
		// resumption invocation (R5(d)(i)): the branch/target REFS this
		// predicate reads are unaffected by an in-progress merge.
		if err := g.preflightMergeDestruction(beadBranch, specBranch, overrideReason, fmt.Sprintf("mindspec complete %s", beadID)); err != nil {
			return err
		}
		// Spec 127 R5(d): the resumption-aware merge dispatch — subsumes
		// the preserved-merge precondition (a merge already in progress
		// that this call did not just start is never committed over or
		// aborted) and, on a genuinely fresh conflict, leaves it IN PLACE
		// (Spec 092 Req 14(a)'s original abort-and-refuse behavior is
		// retired by this spec — see resumeAwareMerge's doc comment).
		modeFlag := ""
		if g.completeMode == "merge-only" {
			modeFlag = " --merge-only"
		}
		if err := resumeAwareMerge(specWtPath, resolveMerge, beadBranch, fmt.Sprintf("mindspec complete %s%s %s", idrender.Bead(beadID), modeFlag, ResolveMergeFlag),
			func() error { return gitutil.MergeInto(specWtPath, beadBranch) },
			func(mergeErr error) error {
				return beadToSpecConflictFailure(beadBranch, specBranch, specWtPath, fmt.Sprintf("mindspec complete %s%s", idrender.Bead(beadID), modeFlag), mergeErr)
			},
		); err != nil {
			return err
		}
	}

	// Safety check: verify bead branch is merged into spec branch before cleanup.
	// This prevents data loss if the merge above failed silently.
	//
	// Spec 127 final review (mindspec-6f5p): this presence probe — which
	// gates BOTH the anti-data-loss ancestry check and the fail-closed
	// landed-binding write below — used to be the cwd-scoped
	// gitutil.BranchExists, which resolves refs/heads/<branch> against the
	// CALLING PROCESS's working directory. CompleteBead's production
	// caller (internal/complete.Run) does not os.Chdir(g.Root) until AFTER
	// this method returns, so an invocation whose cwd is not inside this
	// repository silently answered "branch absent" and skipped both
	// guarded legs. BranchExistsIn (R1b) is the workdir-taking variant and
	// g.Root is this executor's explicit root, so the answer no longer
	// depends on where the process happens to be standing.
	//
	// An EVIDENCE ERROR is never folded into absence: indeterminate
	// existence refuses rather than skipping the guards it gates —
	// skipping is precisely the data-loss outcome this check exists to
	// prevent (BranchExistsIn's own doc comment states the same rule).
	beadBranchPresent, beadBranchErr := gitutil.BranchExistsIn(g.Root, beadBranch)
	if beadBranchErr != nil {
		return fmt.Errorf("could not determine whether bead branch %s still exists in %s (%w) — aborting cleanup rather than skipping the is-it-merged-into-%s safety check without evidence", beadBranch, g.Root, beadBranchErr, specBranch)
	}
	if beadBranchPresent {
		isAnc, ancErr := gitutil.IsAncestor(g.Root, beadBranch, specBranch)
		if ancErr != nil || !isAnc {
			return fmt.Errorf("bead branch %s is NOT merged into %s — aborting cleanup to prevent data loss", beadBranch, specBranch)
		}

		// Spec 121 R5(b), ADR-0041 §2(ii): the merge-time landed-binding is
		// recorded FAIL-CLOSED, BEFORE any branch/worktree cleanup below —
		// the third durable datum internal/lifecycle.FindLandedMerge
		// consults once this bead's branch and worktree are gone. Gated on
		// beadBranch
		// actually existing and being confirmed merged (this scope): a
		// beadBranch that never existed at all has nothing to bind (no
		// merge relationship to record). A failure here SUPPRESSES cleanup
		// and refuses recoverably (ADR-0035): the branch survives as the
		// corroborating datum (the surviving-branch leg), a re-attempted
		// MergeInto of an already-ancestor branch is a no-op, and the
		// re-run's ensureLandedBinding locates the SAME merge by identity —
		// never a silent warn-and-continue past an unrecorded binding.
		if g.completeMode == "" {
			if bindErr := g.ensureLandedBinding(beadID, specBranch, beadBranch, review); bindErr != nil {
				return guard.NewFailure(
					fmt.Sprintf("bead %s's branch %s merged into %s, but the merge-time landed-merge binding could not be recorded (%v) — refusing to clean up its branch/worktree before this binding is durable.", beadID, beadBranch, specBranch, bindErr),
					fmt.Sprintf("mindspec complete %s", beadID),
				)
			}
		}
	}
	if g.completeMode == "merge-only" || g.completeMode == "closed-merge" || g.completeMode == "preclose-merge" {
		return nil
	}

	// Remove worktree and delete branch from repo root (not from inside the
	// worktree being removed). Matches the pattern in FinalizeEpic().
	if err := withWorkingDir(g.Root, func() error {
		if wtName != "" && (g.completeMode == "" || wtPath != "") {
			if err := checkBeadCleanupWorktree(wtPath, beadID); err != nil {
				return err
			}
			if err := g.WorktreeOps.Remove(wtName); err != nil {
				if g.completeMode != "" {
					return err
				}
				// Final-review G3-2 (spec 120): wtName may be the
				// agent-writable bd-list e.Name (reassigned on the
				// OR-match above) — escape it so a control-bearing name
				// cannot forge extra terminal lines.
				fmt.Fprintf(os.Stderr, "warning: could not remove worktree %s: %v\n", termsafe.Escape(wtName), err)
			}
		}
		if beadBranchPresent || g.completeMode == "" {
			// A tracker can omit a linked worktree or leave it after removal.
			// Keep its branch and give a cleanup path that Git can verify.
			holder, err := gitutil.WorktreeForBranch(g.Root, beadBranch)
			if err != nil {
				return err
			}
			if holder != "" {
				fmt.Fprintf(os.Stderr, "warning: branch %s is still checked out at %s; cleanup is pending\nrecovery: git -C %s worktree remove -- %s\nrecovery: mindspec complete %s\n", termsafe.Escape(beadBranch), termsafe.Escape(holder), cleanupShellArg(g.Root), cleanupShellArg(holder), idrender.Bead(beadID))
				return nil
			}
			if err := gitutil.DeleteBranch(beadBranch); err != nil {
				if g.completeMode != "" {
					return err
				}
				fmt.Fprintf(os.Stderr, "warning: could not delete branch %s: %v\n", beadBranch, err)
			}
		}
		return nil
	}); err != nil {
		return err
	}

	return nil
}

func cleanupShellArg(value string) string {
	return termsafe.EscapeRecovery("'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'")
}

// finalizeStepHookFn is a Spec 119 Bead 6 (AC-26 i4) TEST-ONLY package-var
// hook: FinalizeEpic invokes it at FIVE significant post-mutation stages
// (labeled below, at each call site) so fault-injection tests can inject a
// terminal error IMMEDIATELY AFTER each stage's real mutations have
// already landed — there is no existing seam that separates these internal
// steps of the mutation chain. nil in production (a pure no-op, verified by
// TestFinalizeStepHookFn_DefaultsToNil); tests set it to a stage-labeled
// closure and MUST restore it to nil (t.Cleanup) so it never leaks into
// another test.
//
// Stages (see finalize_fault_test.go for the kill-test at each):
//
//	"auto_merge"     — after the bead-branch auto-merge leg (unmerged
//	                    closed-bead branches merged into the spec branch)
//	"push"           — after the unconditional spec-branch push (a real
//	                    push failure already terminates finalize; this
//	                    hook's error faithfully models the same kill)
//	"orphan_finalize" — after finalizeOrphanedSpecBranch returns (the wu7t
//	                    path; its error already terminates)
//	"pre_cleanup"    — between the merge/push legs and the cleanup leg
//	"post_cleanup"   — after the cleanup leg's mutations complete (worktree/
//	                    branch removals, the direct spec→main merge, spec-
//	                    branch deletion)
var finalizeStepHookFn func(stage string) error

// Finalize metadata is separate from bead binding writes. Each write preserves
// unrelated tracker keys and fails closed when the tracker cannot be read.
var (
	finalizeMetadataReadFn  = bead.GetMetadata
	finalizeMetadataWriteFn = bead.MergeMetadata
)

// SetFinalizeStepHookForTest sets the stage fault seam. Tests must restore it.
func SetFinalizeStepHookForTest(fn func(stage string) error) (restore func()) {
	old := finalizeStepHookFn
	finalizeStepHookFn = fn
	return func() { finalizeStepHookFn = old }
}

// finalizeStepHook is a no-op when no test hook is installed.
func finalizeStepHook(stage string) error {
	if finalizeStepHookFn == nil {
		return nil
	}
	return finalizeStepHookFn(stage)
}

// finalizeBeadWorktrees scopes both early preflight and finalization to the
// same worktree candidates. An explicit empty allow-set admits no beads.
func (g *MindspecExecutor) finalizeBeadWorktrees(epicID, specID, specBranch string, lifecycleAllowSet []string) ([]bead.WorktreeListEntry, error) {
	entries, err := g.WorktreeOps.List()
	if err != nil {
		return nil, fmt.Errorf("finalize epic %s: enumerating worktrees for bead auto-merge: %s", idrender.Bead(epicID), termsafe.Escape(err.Error()))
	}
	allow := make(map[string]bool, len(lifecycleAllowSet))
	for _, id := range lifecycleAllowSet {
		allow[id] = true
	}
	var candidates []bead.WorktreeListEntry
	for _, e := range entries {
		if !strings.HasPrefix(e.Branch, workspace.BeadBranchPrefix) {
			continue
		}
		beadID := strings.TrimPrefix(e.Branch, workspace.BeadBranchPrefix)
		if idvalidate.BeadID(beadID) != nil {
			fmt.Fprintf(os.Stderr, "warning: skipping worktree branch %s: not a well-formed bead branch (reverse-derivation gate)\n", termsafe.Escape(e.Branch))
			continue
		}
		if lifecycleAllowSet == nil {
			return nil, fmt.Errorf("finalize epic %s: bead branch %s present with no lifecycle allow-set computed — refusing to merge without an explicit scope", idrender.Bead(epicID), termsafe.Escape(e.Branch))
		}
		if allow[beadID] {
			exists, err := gitutil.BranchExistsIn(g.Root, e.Branch)
			if err != nil {
				return nil, guard.NewFailure("cannot check bead branch: "+termsafe.Escape(err.Error()), fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID)))
			}
			if exists {
				candidates = append(candidates, e)
			} else if err := g.verifyRemovedFinalizeBead(epicID, beadID, specBranch); err != nil {
				return nil, guard.NewFailure("cannot use an absent bead branch without published landing evidence: "+termsafe.Escape(err.Error()), "restore the bead branch", fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID)))
			}
		}
	}
	return candidates, nil
}

// verifyRemovedFinalizeBead distinguishes partial cleanup from a stale row
// that has no durable landing evidence. A missing branch alone is not proof.
func (g *MindspecExecutor) verifyRemovedFinalizeBead(epicID, beadID, specBranch string) error {
	meta, err := finalizeMetadataReadFn(epicID)
	if err != nil {
		return err
	}
	tip, _ := meta["mindspec_finalize_tip"].(string)
	if !finalizeFullSHA(tip) {
		return errors.New("no final publication tip")
	}
	if err := g.requireFinalizeAncestor(tip, specBranch); err != nil {
		return err
	}
	binding, err := mergeBindingReadFn(beadID)
	if err != nil {
		return err
	}
	for _, key := range []string{"mindspec_landed_merge_sha", "mindspec_landed_second_parent"} {
		sha, _ := binding[key].(string)
		if !finalizeFullSHA(sha) {
			return errors.New("no landed binding")
		}
		if err := g.requireFinalizeAncestor(sha, specBranch); err != nil {
			return err
		}
	}
	return nil
}

// PreflightFinalizeMerges checks every pending bead merge and, for a local
// finalization, the spec-to-main merge. It writes no lifecycle or git state.
func (g *MindspecExecutor) PreflightFinalizeMerges(epicID, specID, specBranch string, lifecycleAllowSet []string, overrideReason string, hasRemote bool) error {
	if err := idvalidate.SpecID(specID); err != nil {
		return err
	}
	entries, err := g.finalizeBeadWorktrees(epicID, specID, specBranch, lifecycleAllowSet)
	if err != nil {
		return err
	}
	for _, e := range entries {
		merged, err := g.checkFinalizeBeadMerge(epicID, specID, specBranch, e)
		if err != nil {
			return err
		}
		if merged {
			continue
		}
		if err := guardMergeLayout(e.Branch, specBranch, g.layoutAtRef, workspace.MigrationRecoveryActive(g.Root)); err != nil {
			return err
		}
		if err := g.preflightMergeDestruction(e.Branch, specBranch, overrideReason, fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID))); err != nil {
			return err
		}
	}
	if !hasRemote {
		if err := guardMergeLayout(specBranch, "main", g.layoutAtRef, workspace.MigrationRecoveryActive(g.Root)); err != nil {
			return err
		}
		if err := g.preflightMergeDestruction(specBranch, "main", overrideReason, fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID))); err != nil {
			return err
		}
	}
	return nil
}

// checkFinalizeBeadMerge shares the naming-merge query with lifecycle. The
// git query lives below both packages to preserve the execution boundary.
func (g *MindspecExecutor) checkFinalizeBeadMerge(epicID, specID, specBranch string, e bead.WorktreeListEntry) (bool, error) {
	rerun := fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID))
	merged, err := gitutil.IsAncestor(g.Root, e.Branch, specBranch)
	if err != nil {
		return false, guard.NewFailure("cannot check pending merge for "+termsafe.Escape(e.Branch)+": "+termsafe.Escape(err.Error()), rerun)
	}
	if merged {
		return true, nil
	}
	beadID := strings.TrimPrefix(e.Branch, workspace.BeadBranchPrefix)
	if err := idvalidate.BeadID(beadID); err != nil {
		return false, guard.NewFailure("invalid pending bead branch", rerun)
	}
	rows, err := gitutil.FindNamingMerges(g.Root, specBranch, beadID)
	if err != nil {
		return false, guard.NewFailure("cannot read naming merges: "+termsafe.Escape(err.Error()), rerun)
	}
	if len(rows) == 0 {
		return false, nil
	}
	row := rows[0]
	tip, err := gitutil.RevParseRef(g.Root, e.Branch)
	if err != nil {
		return false, guard.NewFailure("cannot read bead tip: "+termsafe.Escape(err.Error()), rerun)
	}
	state, err := g.CompletionState(g.Root, row.Parents[1], e.Branch)
	if err != nil {
		return false, guard.NewFailure("cannot read new bead commits: "+termsafe.Escape(err.Error()), rerun)
	}
	commits := make([]mergefollowup.Commit, 0, len(state.NewCommits))
	for _, commit := range state.NewCommits {
		commits = append(commits, mergefollowup.Commit{SHA: commit.SHA, Subject: commit.Subject})
	}
	return false, mergefollowup.MovedTipFailure(beadID, epicID, e.Path, row.Parents[1], tip, commits)
}

// PushProbe checks remote publication before lifecycle writes.
func (g *MindspecExecutor) PushProbe(branch string) error {
	return gitutil.PushProbe(g.Root, branch)
}

// FinalizeEpic merges the spec branch to main, cleans up workspaces and
// branches. Handles bead branch auto-merge into the spec branch before
// cleanup, ensuring all bead work is integrated.
//
// Spec 119 Bead 3 (R6/P6): BOTH bead-branch enumerations below — the
// auto-merge leg and the worktree/branch cleanup leg — are scoped to
// lifecycleAllowSet, the finalizing spec's plan-declared, lifecycle-
// classified bead IDs (computed by the enforcement layer and passed in;
// see the Executor interface doc). A candidate bead/<id> is admitted iff
// its id is a member. lifecycleAllowSet == nil is the "not computed"
// sentinel: encountering ANY bead/<id> candidate while it is nil aborts
// the finalize fail-closed (AC-14) rather than silently skipping the leg
// (a stale re-implementation of today's swallowed-List-error bug) or
// silently admitting the candidate (a scope bypass).
//
// Spec 119 Bead 6 (AC-26 i4): this is a single COMMIT-phase mutation chain
// (ADR-0041 §1) with no existing seam separating its internal steps;
// finalizeStepHook is invoked at five stages so each can be individually
// fault-injected (finalize_fault_test.go).
func (g *MindspecExecutor) FinalizeEpic(epicID, specID, specBranch string, lifecycleAllowSet []string, overrideReason string, resolveMerge, hasRemote bool, policies ...FinalizeArtifactPolicy) (result FinalizeResult, err error) {
	stage := "export"
	defer func() {
		if err != nil {
			err = &FinalizeStageError{Stage: stage, Err: err}
		}
	}()
	result = FinalizeResult{MergeStrategy: "direct"}
	if hasRemote {
		result.MergeStrategy = "pr"
	}

	if !gitutil.BranchExists(specBranch) {
		return result, fmt.Errorf("spec branch %s does not exist", specBranch)
	}

	// Composition-waist gate (ADR-0042 §1): FinalizeEpic is an explicit
	// lifecycle verb — a malformed specID must refuse before any composed
	// worktree path is used, not silently degrade. Every SpecWorktreePath/
	// SpecWorktreeName/FinalizeBranch/FinalizeWorktreePath call below with
	// this same specID is therefore guaranteed to succeed.
	if err := idvalidate.SpecID(specID); err != nil {
		return result, fmt.Errorf("finalize epic %s: invalid spec id %s: %w", epicID, idrender.Spec(specID), err)
	}

	// Refuse a moved bead tip before the first finalize mutation. Repeat the
	// check at the live merge because artifact commits can advance a branch.
	candidates, candidateErr := g.finalizeBeadWorktrees(epicID, specID, specBranch, lifecycleAllowSet)
	if candidateErr != nil {
		return result, candidateErr
	}
	for _, e := range candidates {
		if _, err := g.checkFinalizeBeadMerge(epicID, specID, specBranch, e); err != nil {
			return result, err
		}
	}

	// Read every pending path before checkpoint, export, commit, or merge writes.
	cfg, cfgErr := config.Load(g.Root)
	if cfgErr != nil {
		cfg = config.DefaultConfig()
	}
	specWtPath, _ := workspace.SpecWorktreePath(g.Root, cfg, specID)
	var policy *FinalizeArtifactPolicy
	if len(policies) > 0 {
		policy = &policies[0]
		if err := g.checkFinalizeTree(*policy, specBranch); err != nil {
			return result, err
		}
		for _, dir := range append([]string{specWtPath}, finalizeCandidatePaths(candidates)...) {
			if _, err := os.Stat(dir); os.IsNotExist(err) {
				continue
			} else if err != nil {
				return result, err
			}
			if err := CheckFinalizeArtifacts(g, dir, policy.SpecDir, policy.PanelDirs...); err != nil {
				return result, err
			}
		}
	}

	allow := make(map[string]bool, len(lifecycleAllowSet))
	for _, id := range lifecycleAllowSet {
		allow[id] = true
	}

	// Bug wu7t: capture the spec branch tip BEFORE any finalize-time
	// auto-commits land on it (the "chore: commit remaining spec
	// artifacts" commit right below, and any bead-branch auto-merges
	// further down). This is the checkpoint the remote/pr path re-checks
	// against origin/main (see the "Push to remote" block) to tell a live
	// spec branch — still carrying an unmerged implementation PR — from a
	// dead one whose PR already merged. Best-effort: a resolve failure
	// here just disables the protected-main detection and falls through
	// to today's behavior (push the spec branch, nothing else).
	preFinalizeTip, tipErr := gitutil.RevParseRef(g.Root, specBranch)
	if tipErr != nil {
		fmt.Fprintf(os.Stderr, "warning: could not resolve pre-finalize tip of %s: %v\n", specBranch, tipErr)
		preFinalizeTip = ""
	}

	// Keep the routing checkpoint across failed runs. The publication tip below
	// is separate and is overwritten after all export commits and auto-merges.
	meta, metaErr := finalizeMetadataReadFn(epicID)
	if metaErr != nil {
		return result, metaErr
	}
	if saved, ok := meta["mindspec_pre_finalize_tip"].(string); ok && saved != "" {
		preFinalizeTip = saved
	} else if preFinalizeTip != "" {
		if err := finalizeMetadataWriteFn(epicID, map[string]interface{}{"mindspec_pre_finalize_tip": preFinalizeTip}); err != nil {
			return result, err
		}
	}

	// Auto-commit any remaining spec artifacts.
	savedTip, _ := meta["mindspec_finalize_tip"].(string)
	currentTip, _ := gitutil.RevParseRef(g.Root, specBranch)
	status, statusErr := gitutil.Status(specWtPath)
	if _, statErr := os.Stat(specWtPath); !os.IsNotExist(statErr) && (savedTip == "" || savedTip != currentTip || statusErr != nil || strings.TrimSpace(status) != "") {
		if err := checkArtifactSymlinks(specWtPath); err != nil {
			return result, guard.NewFailure(termsafe.Escape(err.Error()), fmt.Sprintf("commit or move the named symlink, then run mindspec impl approve %s", idrender.Spec(specID)))
		}
		if policy != nil {
			if err := CheckFinalizeArtifacts(g, specWtPath, policy.SpecDir, policy.PanelDirs...); err != nil {
				return result, err
			}
		}
		if err := g.commitWithExport(specWtPath, "chore: commit remaining spec artifacts"); err != nil {
			// A failed export or commit must preserve pending work. A
			// preserved merge keeps its specific resolution recovery.
			if isPreservedMergeError(err) {
				return result, err
			}
			return result, guard.NewFailure("cannot commit remaining spec artifacts: "+termsafe.Escape(err.Error()), fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID)))
		}
	}

	// Auto-merge unmerged bead branches into spec branch before cleanup.
	// This handles beads that were closed via `bd close` without `mindspec complete`.
	//
	// Spec 119 Bead 3: a WorktreeOps.List() error is now FAIL-CLOSED —
	// today's `if listErr == nil` silently skipped the whole leg on any
	// enumeration failure, which could leave real merge candidates
	// entirely unmerged with no signal. Abort with a named error instead
	// (AC-14).
	stage = "auto_merge"
	entries, listErr := g.finalizeBeadWorktrees(epicID, specID, specBranch, lifecycleAllowSet)
	if listErr != nil {
		return result, listErr
	}
	for _, e := range entries {
		beadID := strings.TrimPrefix(e.Branch, workspace.BeadBranchPrefix)
		// Auto-commit any remaining bead artifacts.
		alreadyMerged, ancestorErr := gitutil.IsAncestor(g.Root, e.Branch, specBranch)
		if ancestorErr != nil {
			return result, guard.NewFailure("cannot read bead branch ancestry: "+termsafe.Escape(ancestorErr.Error()), fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID)))
		}
		if alreadyMerged {
			if err := checkMergedFinalizeWorktree(e.Path, specID); err != nil {
				return result, err
			}
		}
		if e.Path != "" && !alreadyMerged {
			if _, statErr := os.Stat(e.Path); !os.IsNotExist(statErr) {
				if policy != nil {
					if err := CheckFinalizeArtifacts(g, e.Path, policy.SpecDir, policy.PanelDirs...); err != nil {
						return result, err
					}
				}
				if err := g.commitWithExport(e.Path, "chore: commit remaining bead artifacts"); err != nil {
					// Stop before merge, publication, or cleanup on every failure.
					if isPreservedMergeError(err) {
						return result, err
					}
					return result, guard.NewFailure("cannot commit remaining bead artifacts: "+termsafe.Escape(err.Error()), fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID)))
				}
			}
		}
		// Merge bead branch into spec branch if not already an ancestor.
		//
		// Spec 121 final-review G1-1: the ancestry check, both R5(b)
		// binding legs, and the F1-1 fail-closed abort below all operate
		// on g.Root — NOT the spec worktree — so they run REGARDLESS of
		// whether specWtPath is stat-able. The prior shape gated this
		// entire block on os.Stat(specWtPath) while the cleanup leg
		// further down deletes allow-set bead branches unconditionally:
		// with the worktree missing (a prior partial run removed it), a
		// merged-but-unbound branch would be destroyed with neither the
		// surviving-branch datum nor a binding ever recorded — the exact
		// no-evidence attested-restore state R5 exists to prevent (same
		// harm as F1-1, different trigger). Only the actual MergeInto (a
		// genuinely unmerged bead) needs the worktree; when it is missing
		// there, refuse recoverably rather than fall through to cleanup.
		isAnc, ancErr := gitutil.IsAncestor(g.Root, e.Branch, specBranch)
		switch {
		case ancErr != nil:
			// Spec 121 R5(b), ADR-0041 §2(ii) fail-closed (panel F1-1):
			// an IsAncestor infra failure here must NOT silently fall
			// through — the downstream cleanup leg further below
			// force-deletes this bead's branch (`git branch -D`, keyed
			// ONLY off allow-set membership, with no re-check of its
			// own). Falling through here would let a possibly-
			// already-merged-but-UNBOUND branch be destroyed with
			// neither the surviving-branch datum nor a binding ever
			// recorded — landing exactly in the no-evidence
			// attested-restore state R5 exists to prevent. Mirror
			// CompleteBead's identical ancestry-check-error handling
			// (its own `ancErr != nil || !isAnc` safety-check abort):
			// refuse recoverably, mutate nothing, preserve the branch.
			return result, guard.NewFailure(
				fmt.Sprintf("bead %s's branch %s: could not determine whether it is already merged into %s (%v) — refusing to merge or clean it up.", beadID, e.Branch, specBranch, ancErr),
				fmt.Sprintf("mindspec impl approve %s", specID),
			)
		case isAnc:
			// Spec 121 R5(b), ADR-0041 §2(ii) re-run convergence (plan Bead 2 panel G2):
			// this bead's branch is ALREADY an ancestor of specBranch —
			// either it was never actually merged here (a trivially-
			// ancestor branch that never diverged; ensureLandedBinding's
			// locate-by-identity finds nothing and no-ops), or it WAS
			// merged (by a prior run of this very loop, or by
			// CompleteBead) but that prior run's binding write failed
			// and suppressed cleanup — in which case the binding is
			// still ABSENT and must be recorded now, BEFORE the cleanup
			// leg further down runs, so the fail-closed refusal
			// converges here too, not just at CompleteBead's leg.
			if bindErr := g.ensureLandedBinding(beadID, specBranch, e.Branch, nil); bindErr != nil {
				return result, guard.NewFailure(
					fmt.Sprintf("bead %s's branch %s is already merged into %s but its landed-merge binding is missing and could not be recorded (%v) — refusing to clean it up before this binding is durable.", beadID, e.Branch, specBranch, bindErr),
					fmt.Sprintf("mindspec impl approve %s", specID),
				)
			}
		default:
			if _, err := g.checkFinalizeBeadMerge(epicID, specID, specBranch, e); err != nil {
				return result, err
			}
			// Genuinely unmerged — the only leg that truly needs the spec
			// worktree (MergeInto runs inside it). G1-1: when it is
			// missing, refuse recoverably — proceeding would skip the
			// merge AND the binding while cleanup destroys the branch.
			if _, statErr := os.Stat(specWtPath); statErr != nil {
				return result, guard.NewFailure(
					fmt.Sprintf("bead %s's branch %s is not yet merged into %s and the spec worktree (%s) is missing (%v) — refusing to merge or clean it up without the worktree.", beadID, e.Branch, specBranch, specWtPath, statErr),
					fmt.Sprintf("mindspec impl approve %s", specID),
				)
			}
			// Spec 106 Bead 4 (Req 9): directional guard in front of
			// the FinalizeEpic bead→spec auto-merge. guardMergeLayout
			// checks ONLY the directional layout-regression invariant
			// (a flat spec branch must not receive a canonical/legacy-
			// layout bead merge) — it is NOT panel-gate enforcement,
			// NOT the Spec 114/115 obligation-reconciliation backstop,
			// and NOT the bd_close orphan check (Spec 115 mindspec-o4fd
			// OQ1/OQ4): none of those three fire on this
			// executor-owned merge path (ADR-0030: enforcement lives in
			// internal/approve and internal/complete, not here).
			// Mutates nothing on a block.
			if guardErr := guardMergeLayout(e.Branch, specBranch, g.layoutAtRef, workspace.MigrationRecoveryActive(g.Root)); guardErr != nil {
				return result, guardErr
			}
			// Spec 127 R4(a): the mandatory work-destruction preflight
			// for FinalizeEpic's own bead→spec auto-merge leg — this
			// producer's live backstop, immediately before its own
			// gitutil.MergeInto call.
			if err := g.preflightMergeDestruction(e.Branch, specBranch, overrideReason, fmt.Sprintf("mindspec impl approve %s", specID)); err != nil {
				return result, err
			}
			// Spec 127 R5(d): the resumption-aware merge dispatch — see
			// CompleteBead's identical leg above for the full rationale
			// (subsumes the preserved-merge precondition; a fresh
			// conflict is left in place, never aborted — Spec 092
			// Req 14(a)'s original abort-and-refuse behavior is retired
			// by this spec).
			if err := resumeAwareMerge(specWtPath, resolveMerge, e.Branch, fmt.Sprintf("mindspec impl approve %s %s", specID, ResolveMergeFlag),
				func() error { return gitutil.MergeInto(specWtPath, e.Branch) },
				func(mergeErr error) error {
					return beadToSpecConflictFailure(e.Branch, specBranch, specWtPath, fmt.Sprintf("mindspec impl approve %s", specID), mergeErr)
				},
			); err != nil {
				return result, err
			}
			fmt.Printf("Merged bead branch %s → %s\n", e.Branch, specBranch)

			// Spec 121 R5(b), ADR-0041 §2(ii): record the merge-time
			// landed-binding FAIL-CLOSED, BEFORE the cleanup leg
			// further down removes this bead's worktree/branch. See
			// CompleteBead's identical discipline above for the full
			// rationale.
			if bindErr := g.ensureLandedBinding(beadID, specBranch, e.Branch, nil); bindErr != nil {
				return result, guard.NewFailure(
					fmt.Sprintf("bead %s's branch %s merged into %s, but the merge-time landed-merge binding could not be recorded (%v) — refusing to clean it up before this binding is durable.", beadID, e.Branch, specBranch, bindErr),
					fmt.Sprintf("mindspec impl approve %s", specID),
				)
			}
		}
	}

	// Spec 119 Bead 6 (AC-26 i4, stage "auto_merge"): every bead-branch
	// auto-merge above has already landed for real by this point.
	if err := finalizeStepHook("auto_merge"); err != nil {
		return result, err
	}

	if policy != nil {
		if err := g.checkFinalizeTree(*policy, specBranch); err != nil {
			return result, err
		}
	}

	// Gather stats (after bead merges so counts are accurate).
	if count, err := gitutil.CommitCount(g.Root, "main", specBranch); err == nil {
		result.CommitCount = count
	}
	if stat, err := gitutil.DiffStat(g.Root, "main", specBranch); err == nil {
		result.DiffStat = stat
	}

	stage = "finalize_tip"
	publicationTip, tipErr := gitutil.RevParseRef(g.Root, specBranch)
	if tipErr != nil {
		return result, tipErr
	}
	if err := finalizeMetadataWriteFn(epicID, map[string]interface{}{"mindspec_finalize_tip": publicationTip}); err != nil {
		return result, err
	}

	// Publish with the caller's one preflight decision.
	if hasRemote {

		// Push the spec branch FIRST, unconditionally — the baseline
		// contract every "pr" finalize has always had. Bug wu7t panel
		// round 1 (Group 3): the wu7t chore-branch flow below runs AFTER
		// this push, so a failure anywhere in the orphan path still
		// surfaces as an error but can never cost the operator the
		// baseline spec-branch push.
		stage = "push"
		if err := g.pushFinalizeBranch(specBranch); err != nil {
			return result, err
		}
		// Spec 119 Bead 6 (AC-26 i4, stage "push"): the spec branch is now
		// genuinely pushed. A real push failure above already terminates
		// finalize; this hook's error faithfully models the same kill
		// immediately after the push landed.
		if err := finalizeStepHook("push"); err != nil {
			return result, err
		}

		// Bug wu7t: on a protected main, the epic-close JSONL export
		// commit above cannot land directly on main — normally it rides
		// the spec branch to a PR. But if the IMPLEMENTATION PR already
		// merged the spec branch's bead work into main (the common case:
		// a spec branch is a one-shot PR carrier, spec 101), the spec
		// branch is now a DEAD carrier — nobody reviews or merges a
		// second PR off an already-merged branch — so this finalize
		// commit never reaches main. main's committed
		// .beads/issues.jsonl then stays stale (epic open / last bead
		// in_progress), and the bd post-merge hook silently reverts the
		// closes in Dolt on every subsequent merge/FF (observed live on
		// spec 106).
		//
		// Detect the already-merged case by checking whether
		// preFinalizeTip (the spec branch's tip captured BEFORE this
		// run's own auto-commits, above) is already an ancestor of
		// origin/main. `git fetch origin main` is best-effort: any
		// failure (offline, auth, no remote reachable) falls back to
		// today's behavior with a warning — mirroring
		// specBranchBase()'s fallback discipline, a fetch/detect error
		// here is never a hard `impl approve` failure.
		//
		// Per-consumer contract (spec 121 R4, ADR-0041 §2(iii)): SHA
		// ancestry remains SUFFICIENT as-is for this probe — it decides
		// carrier ROUTING, and an ancestor spec branch is a spent PR
		// carrier regardless of later history (nothing pushed to it can
		// reach main again; a later revert of its work on main is a
		// main-side state the doctor/stale-tracker surface detects, not a
		// routing input here). When ancestry is FALSE, fall back to the
		// net-effect predicate over the spec branch's full diff — this is
		// what closes the SQUASH blind spot (mindspec-3xqm item 1): a
		// squash-merged impl PR discards the spec branch's SHAs, so
		// ancestry alone would miss it and push the epic-close commit onto
		// the now-dead spec-branch carrier (the pre-121 bug). On a
		// content-fallback INFRA failure, this probe WARNS naming itself
		// undetermined and proceeds on the ancestry answer alone (false) —
		// a DELIBERATE fail-open (spec 121 R4): the stranded outcome stays
		// fully detected by the shipped doctor finalize-orphan finding, the
		// same absorb already covering this probe's own fetch-failure leg.
		orphaned := false
		if preFinalizeTip != "" {
			if fetchErr := withWorkingDir(g.Root, func() error {
				return gitutil.FetchRemoteBranch("origin", "main")
			}); fetchErr != nil {
				fmt.Fprintf(os.Stderr, "warning: could not fetch origin/main to check protected-main finalize state: %v\n", fetchErr)
			} else if isAnc, ancErr := gitutil.IsAncestor(g.Root, preFinalizeTip, "origin/main"); ancErr != nil {
				fmt.Fprintf(os.Stderr, "warning: could not determine whether %s was already merged into origin/main: %v\n", specBranch, ancErr)
			} else if isAnc {
				orphaned = true
			} else if landed, neErr := netEffectLandedFn(g.Root, preFinalizeTip, "origin/main"); neErr != nil {
				fmt.Fprintf(os.Stderr, "warning: could not determine whether %s's content already landed on origin/main (net-effect probe undetermined) — proceeding on ancestry alone: %v\n", specBranch, neErr)
			} else {
				orphaned = landed
			}
		}

		if orphaned {
			stage = "orphan_finalize"
			branchName, finErr := g.finalizeOrphanedSpecBranch(cfg, epicID, specID)
			if finErr != nil {
				return result, finErr
			}
			result.FinalizeBranch = branchName
			// Spec 119 Bead 6 (AC-26 i4, stage "orphan_finalize"): the wu7t
			// chore/finalize-<specID> branch has already landed on the
			// remote by this point. A real finalizeOrphanedSpecBranch error
			// above already terminates; this hook's error faithfully
			// models the same kill immediately after that branch landed.
			if err := finalizeStepHook("orphan_finalize"); err != nil {
				return result, err
			}
		}
	}

	// Spec 106 Bead 4 (Req 9): DIRECTIONAL layout-fingerprint guard for the
	// no-remote DIRECT spec→main merge. Evaluated HERE — before the cleanup
	// block below removes any worktree — so a blocked regression (a
	// canonical/legacy spec branch onto a flat main) mutates NOTHING: no
	// worktree removal, no branch deletion, no merge commit. The remote-PR path
	// above pushed the branch for a PR and does NOT local-merge, so this guard
	// covers only the local direct-merge seam (the PR path relies on the Bead-3
	// precondition + PR review).
	if result.MergeStrategy == "direct" {
		stage = "direct_merge"
		if guardErr := guardMergeLayout(specBranch, "main", g.layoutAtRef, workspace.MigrationRecoveryActive(g.Root)); guardErr != nil {
			return result, guardErr
		}
		// Spec 127 R4(a)/F3-r2-3: the direct spec→main leg's
		// work-destruction preflight is HOISTED above the cleanup block
		// below (the guardMergeLayout precedent immediately above) — a
		// refusal here fires with every bead worktree, bead branch, and
		// the spec worktree STILL PRESENT (AC-7(iii)), before any of the
		// cleanup closure's mutations (worktree removals, branch
		// deletion) run.
		if err := g.preflightMergeDestruction(specBranch, "main", overrideReason, fmt.Sprintf("mindspec impl approve %s", specID)); err != nil {
			return result, err
		}
		// Spec 127 R5(d): the resumption-aware merge dispatch for the
		// direct spec→main leg — ALSO hoisted above the cleanup block
		// (not merely its preflight): the merge itself (fresh attempt or
		// resumed completion) now runs here, before any worktree/branch
		// cleanup, so a refusal — still-conflicted, or a resolved-but-
		// uncompleted resumption without --resolve-merge — mutates
		// NOTHING (AC-7(iii)'s "every worktree/branch still present"
		// property, strengthened from preflight-only to merge-inclusive).
		// This changes WHERE the merge runs relative to the original
		// code (previously inside the cleanup closure, after bead/spec
		// worktree removal) — safe because gitutil.MergeBranch checks out
		// main and merges specBranch at g.Root, touching neither the bead
		// worktrees nor the spec worktree the cleanup below removes.
		if err := resumeAwareMerge(g.Root, resolveMerge, specBranch, fmt.Sprintf("mindspec impl approve %s %s", specID, ResolveMergeFlag),
			func() error {
				landed, err := gitutil.IsAncestor(g.Root, specBranch, "main")
				if err != nil || landed {
					return err
				}
				return gitutil.MergeBranch(g.Root, specBranch, "main")
			},
			func(mergeErr error) error {
				return directMergeConflictFailure(g.Root, specBranch, fmt.Sprintf("mindspec impl approve %s", specID), mergeErr)
			},
		); err != nil {
			return result, err
		}
	}

	// Spec 119 Bead 6 (AC-26 i4, stage "pre_cleanup"): every merge/push leg
	// above (auto-merge, push, the orphan-finalize branch) has already run;
	// the cleanup leg (worktree/branch removals, the no-remote direct
	// merge, spec-branch deletion) has not started yet.
	stage = "pre_cleanup"
	if err := finalizeStepHook("pre_cleanup"); err != nil {
		return result, err
	}

	stage = "cleanup"
	// Run from repo root for cleanup operations.
	if err := withWorkingDir(g.Root, func() error {
		// Clean up lingering bead worktrees/branches. Spec 119 Bead 3:
		// the SAME lifecycleAllowSet scoping and fail-closed enumeration
		// as the auto-merge leg above — a foreign-epic bead or a
		// same-epic non-lifecycle follow-up (open or closed) must
		// survive this leg too (R6), and a WorktreeOps.List() failure
		// here aborts rather than silently skipping the cleanup (AC-14).
		entries, listErr := g.WorktreeOps.List()
		if listErr != nil {
			return fmt.Errorf("finalize epic %s: enumerating worktrees for cleanup: %w", epicID, listErr)
		}
		// Publication can run hooks that create pending work. Check every
		// scoped worktree before the first removal, so a dirty later entry
		// also preserves earlier worktrees and their branches.
		if err := checkFinalizeCleanupWorktrees(entries, specWtPath, specID, allow); err != nil {
			return err
		}
		for _, e := range entries {
			if !strings.HasPrefix(e.Branch, workspace.BeadBranchPrefix) {
				continue
			}
			// Reverse-derivation gate (ADR-0042 §1 reverse, AC-23): as in
			// the auto-merge leg above, a malformed candidate is skipped
			// entirely — never cleaned up or embedded in an ID role.
			beadID := strings.TrimPrefix(e.Branch, workspace.BeadBranchPrefix)
			if idvalidate.BeadID(beadID) != nil {
				// ADR-0042 degrade policy: name the skipped branch (escaped)
				// so a malformed reverse-derivation candidate is not silently
				// dropped from cleanup.
				fmt.Fprintf(os.Stderr, "warning: skipping worktree branch %s: not a well-formed bead branch (reverse-derivation gate)\n", termsafe.Escape(e.Branch))
				continue
			}
			if lifecycleAllowSet == nil {
				return fmt.Errorf("finalize epic %s: bead branch %s present with no lifecycle allow-set computed — refusing to clean up without an explicit scope", epicID, e.Branch)
			}
			if !allow[beadID] {
				continue
			}
			if !gitutil.BranchExists(e.Branch) {
				continue
			}
			landed, err := gitutil.IsAncestor(g.Root, e.Branch, publicationTip)
			if err != nil {
				return fmt.Errorf("cannot check cleanup ancestry for branch %s: %s", termsafe.Escape(e.Branch), termsafe.Escape(err.Error()))
			}
			if !landed {
				return fmt.Errorf("cannot clean up branch %s: tip is not an ancestor of %s", termsafe.Escape(e.Branch), publicationTip)
			}
			if err := g.preflightMergeDestruction(e.Branch, publicationTip, "", fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID))); err != nil {
				return err
			}
			if err := g.WorktreeOps.Remove(e.Name); err != nil && !isAlreadyRemovedErr(err) {
				return err
			}
			if err := gitutil.DeleteBranch(e.Branch); err != nil {
				return err
			}
		}

		// Remove spec worktree (specID already validated in FinalizeEpic above).
		specWtName, _ := workspace.SpecWorktreeName(specID)
		if err := g.WorktreeOps.Remove(specWtName); err != nil {
			if !isAlreadyRemovedErr(err) {
				return fmt.Errorf("removing spec worktree: %w", err)
			}
		}

		// Spec 127 R5(d): the direct spec→main merge (Spec 106 Bead 4's
		// layout-regression guard for this seam already ran ABOVE, before
		// any cleanup) now runs HOISTED above this whole cleanup closure
		// — see the resumeAwareMerge call above — not here. Deleting the
		// spec branch below is therefore reached ONLY once that merge has
		// already landed.

		// Delete spec branch.
		if err := gitutil.DeleteBranch(specBranch); err != nil {
			if !isAlreadyRemovedErr(err) {
				return fmt.Errorf("deleting spec branch: %w", err)
			}
		}

		// Spec 119 Bead 6 (AC-26 i4, stage "post_cleanup"): every cleanup
		// mutation above (bead worktree/branch removals, spec worktree
		// removal, the no-remote direct spec→main merge, spec-branch
		// deletion) has already landed for real by this point.
		stage = "post_cleanup"
		return finalizeStepHook("post_cleanup")
	}); err != nil {
		return result, err
	}

	return result, nil
}

// pushFinalizeBranch avoids a second push when the remote already has this tip.
func (g *MindspecExecutor) pushFinalizeBranch(branch string) error {
	remote, err := gitutil.RemoteHeadSHA("origin", branch, g.Root)
	if err != nil {
		return fmt.Errorf("pushing branch %s: %w", termsafe.Escape(branch), err)
	}
	local, err := gitutil.RevParseRef(g.Root, branch)
	if err != nil || remote == local {
		return err
	}
	return gitutil.PushBranch(branch, g.Root)
}

// ResumeFinalizedEpic verifies durable landing evidence before any cleanup.
// This path never recreates a deleted remote spec branch.
func (g *MindspecExecutor) ResumeFinalizedEpic(epicID, specID string, children []string, hasRemote bool) (FinalizeResult, error) {
	result := FinalizeResult{MergeStrategy: "direct"}
	if err := idvalidate.SpecID(specID); err != nil {
		return result, err
	}
	if err := idvalidate.BeadID(epicID); err != nil {
		return result, err
	}
	meta, err := finalizeMetadataReadFn(epicID)
	if err != nil {
		return result, err
	}
	tip, _ := meta["mindspec_finalize_tip"].(string)
	if !finalizeFullSHA(tip) {
		return result, errors.New("no final publication tip")
	}
	var release func()
	defer func() {
		if release != nil {
			release()
		}
	}()
	target, err := gitutil.RevParseRef(g.Root, "main")
	if hasRemote {
		result.MergeStrategy = "pr"
		branch, _ := workspace.SpecBranch(specID)
		remote, remoteErr := gitutil.RemoteHeadSHA("origin", branch, g.Root)
		if remoteErr != nil {
			return result, remoteErr
		}
		if remote == "" {
			branch = "main"
		}
		target, release, err = gitutil.FetchFinalizeTarget(g.Root, branch)
	}
	if err != nil {
		return result, err
	}
	if err := g.requireFinalizeAncestor(tip, target); err != nil {
		return result, err
	}
	for _, child := range children {
		if err := idvalidate.BeadID(child); err != nil {
			return result, err
		}
		binding, err := mergeBindingReadFn(child)
		if err != nil {
			return result, err
		}
		for _, key := range []string{"mindspec_landed_merge_sha", "mindspec_landed_second_parent"} {
			sha, _ := binding[key].(string)
			if !finalizeFullSHA(sha) {
				return result, fmt.Errorf("no landed binding for %s", idrender.Bead(child))
			}
			if err := g.requireFinalizeAncestor(sha, target); err != nil {
				return result, err
			}
		}
	}
	// A protected-main carrier can still need its export after local cleanup.
	carrier, _ := meta["mindspec_finalize_branch"].(string)
	if hasRemote && carrier != "" {
		cfg, err := config.Load(g.Root)
		if err != nil {
			return result, err
		}
		result.FinalizeBranch, err = g.finalizeOrphanedSpecBranch(cfg, epicID, specID)
		if err != nil {
			return result, err
		}
	}
	entries, err := g.WorktreeOps.List()
	if err != nil {
		return result, &FinalizeStageError{Stage: "cleanup", Err: err}
	}
	err = func() error {
		cfg, cfgErr := config.Load(g.Root)
		if cfgErr != nil {
			cfg = config.DefaultConfig()
		}
		specWtPath, _ := workspace.SpecWorktreePath(g.Root, cfg, specID)
		allow := make(map[string]bool, len(children))
		for _, child := range children {
			allow[child] = true
		}
		if err := checkFinalizeCleanupWorktrees(entries, specWtPath, specID, allow); err != nil {
			return err
		}
		for _, child := range children {
			branch, err := workspace.BeadBranch(child)
			if err != nil {
				return err
			}
			exists, err := gitutil.BranchExistsIn(g.Root, branch)
			if err != nil {
				return err
			}
			if !exists {
				continue
			}
			if err := g.requireFinalizeAncestor(branch, target); err != nil {
				return err
			}
			if err := g.preflightMergeDestruction(branch, target, "", fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID))); err != nil {
				return err
			}
			for _, entry := range entries {
				if entry.Branch == branch {
					if err := g.WorktreeOps.Remove(entry.Name); err != nil && !isAlreadyRemovedErr(err) {
						return err
					}
				}
			}
			if err := gitutil.DeleteBranch(branch, g.Root); err != nil {
				return err
			}
		}
		name, _ := workspace.SpecWorktreeName(specID)
		if err := g.WorktreeOps.Remove(name); err != nil && !isAlreadyRemovedErr(err) {
			return err
		}
		return nil
	}()
	if err != nil {
		return result, &FinalizeStageError{Stage: "cleanup", Err: err}
	}
	return result, nil
}

// checkFinalizeCleanupWorktrees checks the whole removal scope before any
// forced removal. Branch ancestry does not protect uncommitted hook output.
func checkFinalizeCleanupWorktrees(entries []bead.WorktreeListEntry, specWtPath, specID string, allow map[string]bool) error {
	for _, entry := range entries {
		id, ok := strings.CutPrefix(entry.Branch, workspace.BeadBranchPrefix)
		if !ok || idvalidate.BeadID(id) != nil || !allow[id] {
			continue
		}
		if err := checkMergedFinalizeWorktree(entry.Path, specID); err != nil {
			return err
		}
	}
	return checkMergedFinalizeWorktree(specWtPath, specID)
}

// checkMergedFinalizeWorktree protects pending work that branch ancestry
// cannot cover. Both finalization paths call it before forced cleanup.
func checkMergedFinalizeWorktree(path, specID string) error {
	if path == "" {
		return nil
	}
	if _, statErr := os.Stat(path); statErr == nil {
		status, statusErr := gitutil.Status(path)
		if statusErr != nil {
			return guard.NewFailure("cannot read already merged worktree status: "+termsafe.Escape(statusErr.Error()),
				fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID)))
		}
		if strings.TrimSpace(status) != "" {
			return guard.NewFailure("already merged worktree has pending changes at "+termsafe.Escape(path)+":\n"+escapeLines(strings.TrimSpace(status)),
				"preserve the pending changes in a follow-up branch, then leave this worktree clean",
				fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID)))
		}
	} else if !os.IsNotExist(statErr) {
		return guard.NewFailure("cannot inspect already merged worktree: "+termsafe.Escape(statErr.Error()),
			fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID)))
	}
	return nil
}

// checkTemporaryFinalizeWorktree protects hook output in the disposable carrier
// checkout. Only this checkout exempts tool artifacts, which a retry regenerates.
func checkTemporaryFinalizeWorktree(root, wtPath, specID string) error {
	retry := fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID))
	info, err := os.Stat(wtPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return guard.NewFailure("cannot inspect temporary finalization worktree: "+termsafe.Escape(err.Error()), retry)
	}

	// Status on a plain directory can report the enclosing repository's dirt.
	// Check this repository's worktree registrations before reading status.
	out, err := exec.Command("git", "-C", root, "worktree", "list", "--porcelain", "-z").Output()
	if err != nil {
		return guard.NewFailure("cannot read temporary finalization worktree registration: "+termsafe.Escape(err.Error()), retry)
	}
	registered := false
	for _, field := range strings.Split(string(out), "\x00") {
		if path, ok := strings.CutPrefix(field, "worktree "); ok {
			if entry, err := os.Stat(path); err == nil && os.SameFile(info, entry) {
				registered = true
				break
			}
		}
	}
	if !registered {
		return guard.NewFailure("temporary finalization path is not a registered worktree of this repository: "+termsafe.Escape(wtPath),
			"move the directory to a safe path, then retry approval", retry)
	}
	status, err := gitutil.StatusNoRenamesWithStderr(wtPath)
	if err != nil {
		return guard.NewFailure("cannot read temporary finalization worktree status: "+termsafe.Escape(err.Error()), retry)
	}
	for _, line := range strings.Split(status, "\n") {
		p, parseErr := panel.PorcelainPath(line)
		if parseErr != nil {
			return guard.NewFailure("cannot read temporary finalization worktree status: "+termsafe.Escape(parseErr.Error()), retry)
		}
		if p != "" && !panel.IsToolArtifactPath(p, workspace.SpecsDir(wtPath)) {
			return guard.NewFailure("temporary finalization worktree has pending changes at "+termsafe.Escape(wtPath)+":\n"+escapeLines(status),
				"preserve the changes at a safe path, then leave this worktree clean", retry)
		}
	}
	return nil
}

// checkBeadCleanupWorktree is the executor backstop after commits and merge
// hooks. Tool artifacts have the same exemption as the workflow dirt check.
func checkBeadCleanupWorktree(wtPath, beadID string) error {
	if wtPath == "" {
		return nil
	}
	retry := fmt.Sprintf("mindspec complete %s", idrender.Bead(beadID))
	if _, err := os.Stat(wtPath); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return guard.NewFailure("cannot inspect bead worktree: "+termsafe.Escape(err.Error()), retry)
	}
	status, err := gitutil.StatusNoRenamesWithStderr(wtPath)
	if err != nil {
		return guard.NewFailure("cannot read bead worktree status: "+termsafe.Escape(err.Error()), retry)
	}
	for _, line := range strings.Split(status, "\n") {
		p, parseErr := panel.PorcelainPath(line)
		if parseErr != nil {
			return guard.NewFailure("cannot read bead worktree status: "+termsafe.Escape(parseErr.Error()), retry)
		}
		if p != "" && !panel.IsToolArtifactPath(p, workspace.SpecsDir(wtPath)) {
			return guard.NewFailure("bead worktree has uncommitted user changes at "+termsafe.Escape(wtPath)+":\n"+escapeLines(status),
				"preserve the pending changes, then leave this worktree clean", retry)
		}
	}
	return nil
}

func finalizeFullSHA(sha string) bool {
	if len(sha) != 40 && len(sha) != 64 {
		return false
	}
	for _, c := range sha {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (g *MindspecExecutor) requireFinalizeAncestor(ancestor, target string) error {
	landed, err := gitutil.IsAncestor(g.Root, ancestor, target)
	if err != nil {
		return err
	}
	if !landed {
		sha, err := gitutil.RevParseRef(g.Root, ancestor)
		if err != nil {
			return err
		}
		targetSHA, err := gitutil.RevParseRef(g.Root, target)
		if err != nil {
			return err
		}
		return fmt.Errorf("commit %s is not an ancestor of target %s", sha, targetSHA)
	}
	return nil
}

// finalizeOrphanedSpecBranch is bug wu7t's protected-main recovery: when
// FinalizeEpic's caller (the "Push to remote" block above) determines the
// spec branch is a dead PR carrier — its pre-finalize tip is already an
// ancestor of origin/main — the epic-close JSONL export commit needs a
// FRESH from-main carrier instead. It creates workspace.FinalizeBranch(specID)
// (e.g. "chore/finalize-<specID>") from origin/main in a TEMPORARY worktree,
// refreshes .beads/issues.jsonl via the same commitWithExport helper every
// other finalize commit uses, commits it there, and pushes the branch.
//
// A retry removes a leftover temporary checkout, then reuses the local carrier
// branch. An unchanged export makes no commit and no push. A changed export
// appends a commit and uses a lease pinned to the remote head read just before
// the push. A temporary checkout with only tool artifacts is removed after each
// attempt. User changes or an inspection error preserve it for recovery. An
// unregistered directory must be moved aside before retrying. No PR opens.
func (g *MindspecExecutor) finalizeOrphanedSpecBranch(cfg *config.Config, epicID, specID string) (branch string, retErr error) {
	choreBranch, err := workspace.FinalizeBranch(specID)
	if err != nil {
		return "", err
	}
	wtPath, err := workspace.FinalizeWorktreePath(g.Root, cfg, specID)
	if err != nil {
		return "", err
	}

	// Final-review S1 (spec 120): containment gate BEFORE the destructive
	// self-heal below. wtPath is composed from the agent-writable
	// cfg.WorktreeRoot, which is only LEXICALLY validated at config
	// ingress (charset/relative/no-"..", explicitly not symlink-aware) —
	// a symlinked ancestor can resolve the composed path outside the
	// project root. The self-heal force-removes whatever exists at that
	// path, so the symlink-aware check-at-use gate must run first; on
	// failure, refuse outright (never force-remove an uncontained path).
	// The second gate further down (before MkdirAll/WorktreeAdd) still
	// runs at ITS use sites per the ADR-0042 check-at-use discipline.
	if err := checkWorktreeContainment(g.Root, wtPath); err != nil {
		return "", err
	}

	// A leftover can hold hook output from a previous publication.
	// Refuse on user changes, an unreadable checkout, or an unregistered path.
	if err := checkTemporaryFinalizeWorktree(g.Root, wtPath, specID); err != nil {
		return "", err
	}
	if _, statErr := os.Stat(wtPath); statErr == nil {
		if err := gitutil.WorktreeRemoveForce(g.Root, wtPath); err != nil {
			return "", guard.NewFailure("cannot remove temporary finalize worktree: "+termsafe.Escape(err.Error()),
				fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID)))
		}
	}
	_ = gitutil.WorktreePrune(g.Root)

	if err := withWorkingDir(g.Root, func() error {
		if gitutil.BranchExists(choreBranch) {
			return nil
		}
		return gitutil.CreateBranch(choreBranch, "origin/main")
	}); err != nil {
		return "", fmt.Errorf("creating %s from origin/main: %w", termsafe.Escape(choreBranch), err)
	}
	if err := finalizeMetadataWriteFn(epicID, map[string]interface{}{"mindspec_finalize_branch": choreBranch}); err != nil {
		return "", err
	}

	// R5 check-at-use (ADR-0042 §4, AC-11): re-validate containment of the
	// composed finalize-worktree path immediately before creating its
	// parent directory and before the git worktree add below.
	if err := checkWorktreeContainment(g.Root, wtPath); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
		return "", fmt.Errorf("creating worktrees directory for %s: %w", choreBranch, err)
	}
	if err := gitutil.WorktreeAdd(g.Root, wtPath, choreBranch); err != nil {
		return "", fmt.Errorf("creating temporary worktree for %s: %w", choreBranch, err)
	}
	defer func() {
		// This also runs after a failed commit or push. Hooks can write
		// files even when the publication itself fails.
		if err := checkTemporaryFinalizeWorktree(g.Root, wtPath, specID); err != nil {
			retErr = errors.Join(retErr, err)
			return
		}
		if err := gitutil.WorktreeRemoveForce(g.Root, wtPath); err != nil {
			retErr = errors.Join(retErr, guard.NewFailure("cannot remove temporary finalize worktree: "+termsafe.Escape(err.Error()),
				fmt.Sprintf("mindspec impl approve %s", idrender.Spec(specID))))
		}
	}()

	commitMsg := fmt.Sprintf("chore(beads): finalize epic %s for spec %s", epicID, specID)
	if err := g.commitWithExport(wtPath, commitMsg); err != nil {
		return "", fmt.Errorf("committing finalize export on %s: %w", choreBranch, err)
	}

	// Retry-idempotent push: ask the REMOTE (not a possibly-stale local
	// remote-tracking ref) whether the branch already exists there. Absent
	// → plain push (create). Present (a prior run's push) → overwrite it
	// with a lease pinned to the exact tip just observed: the branch is
	// machine-owned and regenerated from live Dolt each run, so replacing
	// the old machine tip is correct, while the lease still fails loudly
	// if some OTHER writer moved the tip in between.
	if err := withWorkingDir(g.Root, func() error {
		remoteSHA, lsErr := gitutil.RemoteHeadSHA("origin", choreBranch)
		if lsErr != nil {
			return fmt.Errorf("checking remote tip of %s: %w", choreBranch, lsErr)
		}
		localSHA, err := gitutil.RevParseRef(g.Root, choreBranch)
		if err != nil {
			return err
		}
		if remoteSHA == localSHA {
			return nil
		}
		if remoteSHA == "" {
			return gitutil.PushBranch(choreBranch)
		}
		return gitutil.PushBranchForceWithLease(choreBranch, remoteSHA)
	}); err != nil {
		return "", fmt.Errorf("pushing %s: %w", choreBranch, err)
	}

	return choreBranch, nil
}

// Cleanup removes stale workspaces and branches for a spec.
// Mirrors the logic in internal/cleanup/cleanup.go.
func (g *MindspecExecutor) Cleanup(specID string, force bool) error {
	specBranch, err := workspace.SpecBranch(specID)
	if err != nil {
		return err
	}
	specWtName, err := workspace.SpecWorktreeName(specID)
	if err != nil {
		return err
	}

	// Remove worktree (best-effort).
	if err := g.WorktreeOps.Remove(specWtName); err != nil {
		if !isAlreadyRemovedErr(err) {
			fmt.Fprintf(os.Stderr, "warning: could not remove worktree: %v\n", err)
		}
	}

	// Delete branch (best-effort).
	if gitutil.BranchExists(specBranch) {
		if err := gitutil.DeleteBranch(specBranch); err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not delete branch: %v\n", err)
		}
	}

	return nil
}

// IsTreeClean returns nil if the workspace at path has no uncommitted changes.
func (g *MindspecExecutor) IsTreeClean(path string) error {
	out, err := gitutil.Status(path)
	if err != nil {
		return fmt.Errorf("checking worktree status: %w", err)
	}
	if strings.TrimSpace(out) != "" {
		// R4: each porcelain line names an agent-writable file path —
		// escape per-line so a hostile filename cannot forge extra lines
		// or control bytes into the terminal-facing message.
		return fmt.Errorf("workspace has uncommitted changes:\n%s", escapeLines(strings.TrimSpace(out)))
	}
	return nil
}

// DiffStat returns a short diffstat summary between two refs.
func (g *MindspecExecutor) DiffStat(base, head string) (string, error) {
	return gitutil.DiffStat(g.Root, base, head)
}

// CommitCount returns the number of commits between base and head.
func (g *MindspecExecutor) CommitCount(base, head string) (int, error) {
	return gitutil.CommitCount(g.Root, base, head)
}

// CommitAll stages all changes and commits with the given message.
// Refreshes .beads/issues.jsonl from Dolt before staging so the committed
// JSONL is byte-identical to Dolt at commit time (ADR-0025, spec 082).
func (g *MindspecExecutor) CommitAll(path, msg string) error {
	return g.commitWithExport(path, msg)
}

// ChangedFiles returns the list of paths changed between two git refs.
// When base == "", delegates to gitutil.DiffNameOnlyRef("", head) to preserve
// the exact semantics (working tree vs head) the docsync.go call site relies
// on. When both refs are set, shells out to `git diff --name-only base..head`
// directly and parses the newline-separated output inline (the executor must
// not import enforcement packages to reuse a parser). ExactPaths selects
// a NUL-separated range read that lists both rename endpoints.
func (g *MindspecExecutor) ChangedFiles(base, head string, options ...ChangedFilesOptions) ([]string, error) {
	if base == "" {
		return gitutil.DiffNameOnlyRef("", head)
	}
	if len(options) > 0 && options[0].ExactPaths {
		return gitutil.DiffNameOnlyNoRenames(g.Root, base, head)
	}
	// SEC-5 (spec 097 R1, executor gap): guard both range operands before
	// they reach git argv — a `-`-prefixed ref would otherwise be reparsed
	// as an option at this direct exec site that does not route through
	// internal/gitutil.
	if err := gitutil.RejectOptionLike(base); err != nil {
		return nil, err
	}
	if err := gitutil.RejectOptionLike(head); err != nil {
		return nil, err
	}
	args := []string{"-C", g.Root, "diff", "--name-only"}
	if len(options) > 0 && options[0].NoRenames {
		args = append(args, "--no-renames")
	}
	args = append(args, base+".."+head)
	cmd := exec.Command("git", args...)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git diff --name-only %s..%s: %w", base, head, err)
	}
	var files []string
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line != "" {
			files = append(files, line)
		}
	}
	return files, nil
}

// FileAtRef returns the byte contents of path at git ref. Wraps
// `git show <ref>:<path>`.
func (g *MindspecExecutor) FileAtRef(ref, path string) ([]byte, error) {
	// SEC-5: guard the ref operand before it reaches git argv.
	if err := gitutil.RejectOptionLike(ref); err != nil {
		return nil, err
	}
	cmd := exec.Command("git", "-C", g.Root, "show", ref+":"+path)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git show %s:%s: %w", ref, path, err)
	}
	return out, nil
}

// FileAtRefOrAbsent returns the bytes of path at ref, distinguishing a
// path absent from ref's (valid) tree from an operational git failure.
// It first probes existence with `git ls-tree <ref> -- <path>`: that
// command exits 0 with EMPTY output when ref is a valid tree-ish that
// does not contain path (→ present == false, nil error), exits 0 with a
// non-empty line when the path IS present, and FAILS only on an invalid
// ref / git error (→ non-nil error). `git show <ref>:<path>` alone
// cannot make this distinction — it returns a generic error for BOTH
// missing-path and bad-ref — which is exactly why the ref-anchored
// OWNERSHIP loader must not treat all show failures as "absent" (that
// would silently un-gate doc-drift on a git glitch; spec 095 / vvs9 +
// ADR-0036 amend).
func (g *MindspecExecutor) FileAtRefOrAbsent(ref, path string) ([]byte, bool, error) {
	present, err := g.pathExistsAtRef(ref, path)
	if err != nil {
		return nil, false, err
	}
	if !present {
		return nil, false, nil
	}
	data, err := g.FileAtRef(ref, path)
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// pathExistsAtRef reports whether path is a tracked entry in ref's tree.
// `git ls-tree <ref> -- <path>` emits one line when the path exists,
// empty output (exit 0) when ref is valid but the path is absent, and
// fails on an invalid ref — the signal that separates an absent path
// (claims-nothing) from an operational error.
func (g *MindspecExecutor) pathExistsAtRef(ref, path string) (bool, error) {
	// SEC-5: guard the ref operand before it reaches git argv.
	if err := gitutil.RejectOptionLike(ref); err != nil {
		return false, err
	}
	cmd := exec.Command("git", "-C", g.Root, "ls-tree", ref, "--", path)
	out, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("git ls-tree %s -- %s: %w", ref, path, err)
	}
	return len(strings.TrimSpace(string(out))) > 0, nil
}

// BlobExistsAtRef reports whether path is a REGULAR FILE (a git "blob") in
// ref's tree — NOT a directory ("tree"). `git ls-tree <ref> -- <path>` alone
// is NOT a type test: it exits 0 with a matching entry line for a directory
// committed at that exact path just as readily as for a file (verified: a
// tree entry renders `<mode> tree <sha>\t<path>`, a file `<mode> blob
// <sha>\t<path>`), which is exactly why `FileAtRef`/`git show <ref>:<path>`
// (which also succeeds against a tree) cannot be used as a file-type probe
// either. This parses the emitted entry's type field and requires it to be
// exactly "blob". An absent path yields empty output (exit 0) → (false,
// nil); only an invalid ref / git failure returns a non-nil error. Bead 2
// (spec 118 / AC-16, AC-23): the layout git-ref resolver uses this for every
// context-map.md tier so a same-named directory committed at that path is
// never mistaken for the marker file.
func (g *MindspecExecutor) BlobExistsAtRef(ref, path string) (bool, error) {
	// SEC-5: guard the ref operand before it reaches git argv.
	if err := gitutil.RejectOptionLike(ref); err != nil {
		return false, err
	}
	cmd := exec.Command("git", "-C", g.Root, "ls-tree", ref, "--", path)
	out, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("git ls-tree %s -- %s: %w", ref, path, err)
	}
	line := strings.TrimSpace(string(out))
	if line == "" {
		return false, nil
	}
	tab := strings.IndexByte(line, '\t')
	if tab < 0 {
		return false, nil
	}
	meta := strings.Fields(line[:tab])
	if len(meta) < 2 {
		return false, nil
	}
	return meta[1] == "blob", nil
}

// TreeDirsAtRef returns the basenames of sub-directory (tree) entries
// directly under dirPath in ref's tree, via `git ls-tree <ref>
// <dirPath>/`. An absent dirPath at a valid ref yields an empty slice
// (no error — like listDomainDirs over a missing directory); an invalid
// ref / git failure returns a non-nil error. Mirrors listDomainDirs
// over a git ref so a branch-only domain directory is enumerable from
// the diffed ref (spec 095 / vvs9). The output is NOT sorted here; the
// caller (listDomainDirsAtRef) sorts to match listDomainDirs.
func (g *MindspecExecutor) TreeDirsAtRef(ref, dirPath string) ([]string, error) {
	// SEC-5: guard the ref operand before it reaches git argv.
	if err := gitutil.RejectOptionLike(ref); err != nil {
		return nil, err
	}
	cmd := exec.Command("git", "-C", g.Root, "ls-tree", "-z", ref, "--", dirPath+"/")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-tree %s %s/: %w", ref, dirPath, err)
	}
	var dirs []string
	for _, line := range strings.Split(string(out), "\x00") {
		if line == "" {
			continue
		}
		// Format: "<mode> <type> <object>\t<path>"; keep only trees.
		tab := strings.IndexByte(line, '\t')
		if tab < 0 {
			continue
		}
		meta := strings.Fields(line[:tab])
		if len(meta) < 2 || meta[1] != "tree" {
			continue
		}
		dirs = append(dirs, path.Base(line[tab+1:]))
	}
	return dirs, nil
}

// MergeBase returns the merge-base SHA of refs a and b. Wraps
// `git merge-base <a> <b>`.
func (g *MindspecExecutor) MergeBase(a, b string) (string, error) {
	// SEC-5: guard both ref operands before they reach git argv.
	if err := gitutil.RejectOptionLike(a); err != nil {
		return "", err
	}
	if err := gitutil.RejectOptionLike(b); err != nil {
		return "", err
	}
	cmd := exec.Command("git", "-C", g.Root, "merge-base", a, b)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git merge-base %s %s: %w", a, b, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// ExactRefExists exposes exact-ref existence through the Git I/O boundary.
func (g *MindspecExecutor) ExactRefExists(workdir, ref string) (bool, error) {
	return gitutil.ExactRefExists(workdir, ref)
}

// RevParseRef resolves ref to its commit SHA in workdir. Thin pass-through to
// gitutil.RevParseRef so the in-binary panel gate (spec 099) reaches the
// byte-identical bead/<id> staleness rev-parse the hook uses, while keeping
// internal/gitutil imported ONLY here in the executor (ADR-0030 git-I/O
// boundary) and out of the enforcement package internal/complete.
func (g *MindspecExecutor) RevParseRef(workdir, ref string) (string, error) {
	return gitutil.RevParseRef(workdir, ref)
}

// LsTree exposes the subject-tree read through the executor I/O boundary.
func (g *MindspecExecutor) LsTree(workdir, rev string) (string, error) {
	return gitutil.LsTree(workdir, rev)
}

// Status lists each changed path separately for artifact-aware callers.
// Disabling rename/copy detection keeps source changes visible to the panel
// gate and ledger preflight without changing their path decoder.
func (g *MindspecExecutor) Status(workdir string) (string, error) {
	return gitutil.StatusNoRenamesWithStderr(workdir)
}

// slotGitEnv removes inherited GIT_* variables and disables system config.
// readGlobal keeps GIT_CONFIG_GLOBAL, HOME and XDG_CONFIG_HOME for the trust query.
func slotGitEnv(readGlobal bool) []string {
	var env []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") || (readGlobal && strings.HasPrefix(entry, "GIT_CONFIG_GLOBAL=")) {
			env = append(env, entry)
		}
	}
	if !readGlobal {
		env = append(env, "GIT_CONFIG_GLOBAL=/dev/null")
	}
	return append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/usr/bin/false")
}

// slotGit removes inherited GIT_* variables and disables global and system config.
// Command options disable hooks, fsmonitor and global attributes.
func slotGit(workdir string, args ...string) ([]byte, error) {
	flags := []string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "core.attributesFile=/dev/null", "-C", workdir}
	cmd := exec.Command("git", append(flags, args...)...)
	cmd.Env = slotGitEnv(false)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("slot repository operation: %w: %s", err, termsafe.Escape(strings.TrimSpace(stderr.String())))
	}
	return out, nil
}

// slotMainGit reads global safe.directory values and unconditional includes.
// The query runs outside a repository, so conditional includes do not apply.
// The query removes inherited GIT_* variables except GIT_CONFIG_GLOBAL.
// It passes the values in order as protected config to the isolated command.
func slotMainGit(workdir string, args ...string) ([]byte, error) {
	phase.ObserveOperation("git:slot-main")
	queryDir, err := os.MkdirTemp("", "mindspec-slot-trust-")
	if err != nil {
		return nil, fmt.Errorf("create repository trust query directory: %w", err)
	}
	defer os.RemoveAll(queryDir)
	cmd := exec.Command("git", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "config", "--global", "--includes", "--null", "--get-all", "safe.directory")
	cmd.Dir = queryDir
	cmd.Env = append(slotGitEnv(true), "GIT_CEILING_DIRECTORIES="+filepath.Dir(queryDir))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return nil, fmt.Errorf("read repository trust: %w: %s", err, termsafe.Escape(strings.TrimSpace(stderr.String())))
		}
	}
	var flags []string
	if len(out) > 0 {
		for _, value := range strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") {
			flags = append(flags, "-c", "safe.directory="+value)
		}
	}
	return slotGit(workdir, append(flags, args...)...)
}

func (g *MindspecExecutor) slotAlternates() ([]byte, error) {
	out, err := slotMainGit(g.Root, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return nil, err
	}
	objects, err := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
	if err != nil {
		return nil, err
	}
	return []byte(objects + "\n"), nil
}

// CloneSlotTree keeps every writable Git file inside the slot tree. Only the
// source object store is shared. The clone-generated bare=false is removed so
// any later core.bare setting can be detected before reuse.
func (g *MindspecExecutor) CloneSlotTree(tree, reviewedSHA string) error {
	if _, err := slotMainGit(g.Root, "clone", "--shared", "--no-checkout", "--", g.Root, tree); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"config", "--local", "--unset-all", "core.bare"},
		{"checkout", "--detach", reviewedSHA, "--"},
		{"remote", "remove", "origin"},
	} {
		if _, err := slotGit(tree, args...); err != nil {
			return err
		}
	}
	return g.CheckSlotTree(tree, reviewedSHA)
}

// CheckSlotTree checks filesystem redirects before it runs Git in the tree.
func (g *MindspecExecutor) CheckSlotTree(tree, reviewedSHA string) error {
	for _, dir := range []string{tree, filepath.Join(tree, ".git"), filepath.Join(tree, ".git", "objects"), filepath.Join(tree, ".git", "objects", "info")} {
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("slot repository directory is not a real directory: %s", termsafe.Escape(dir))
		}
	}
	if _, err := os.Lstat(filepath.Join(tree, ".git", "commondir")); !os.IsNotExist(err) {
		return fmt.Errorf("slot repository has a commondir redirect")
	}
	for _, rel := range []string{"config", "objects/info/alternates"} {
		info, err := os.Lstat(filepath.Join(tree, ".git", filepath.FromSlash(rel)))
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("slot repository file is not a regular file: %s", rel)
		}
	}
	if _, err := os.Lstat(filepath.Join(tree, ".git", "config.worktree")); !os.IsNotExist(err) {
		return fmt.Errorf("slot repository has a worktree config")
	}
	for _, key := range []string{"core.worktree", "core.bare", "extensions.worktreeConfig"} {
		_, err := slotGit(tree, "config", "--file", filepath.Join(tree, ".git", "config"), "--no-includes", "--get-all", key)
		if err == nil {
			return fmt.Errorf("slot repository sets %s", key)
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return err
		}
	}
	// Includes can hide the same redirects outside the checked config file.
	if _, err := slotGit(tree, "config", "--file", filepath.Join(tree, ".git", "config"), "--no-includes", "--get-regexp", "^(include|includeif)\\."); err == nil {
		return fmt.Errorf("slot repository config has an include redirect")
	} else {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return err
		}
	}
	expected, err := g.slotAlternates()
	if err != nil {
		return err
	}
	alternates, err := os.ReadFile(filepath.Join(tree, ".git", "objects", "info", "alternates"))
	if err != nil {
		return err
	}
	if string(alternates) != string(expected) {
		return fmt.Errorf("slot repository alternates changed")
	}
	head, err := slotGit(tree, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(head)) != reviewedSHA {
		return fmt.Errorf("slot repository HEAD differs from the reviewed commit")
	}
	return nil
}

// CheckIgnore uses the operator configuration for the ledger preflight.
func (g *MindspecExecutor) CheckIgnore(workdir, file string) error {
	return gitutil.CheckIgnore(workdir, file)
}

// ErrSlotNotIgnored means that Git found no ignore rule for the slot path.
var ErrSlotNotIgnored = errors.New("slot path is not ignored")

type slotNotIgnoredError struct{ cause error }

func (e slotNotIgnoredError) Error() string        { return e.cause.Error() }
func (e slotNotIgnoredError) Unwrap() error        { return e.cause }
func (e slotNotIgnoredError) Is(target error) bool { return target == ErrSlotNotIgnored }

// CheckSlotIgnore uses global safe.directory trust and disables global ignore files.
// Exit 1 matches ErrSlotNotIgnored. Other errors stop the check.
func (g *MindspecExecutor) CheckSlotIgnore(workdir, file string) error {
	_, err := slotMainGit(workdir, "-c", "core.excludesFile=/dev/null", "check-ignore", "--quiet", "--", file)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return slotNotIgnoredError{cause: err}
	}
	return err
}

// LsFiles checks the index without interpreting path as a pathspec pattern.
func (g *MindspecExecutor) LsFiles(workdir, path string) (bool, error) {
	out, err := gitutil.LsFiles(workdir, "--literal-pathspecs", "-z", "--", path)
	if err != nil {
		return false, fmt.Errorf("git ls-files: %w", err)
	}
	return len(out) > 0, nil
}

// IsRefNotFound reports whether err is gitutil.ErrRefNotFound (the genuine
// branch-deleted case). Exposing the sentinel test through the executor keeps
// the gitutil.ErrRefNotFound errors.Is check out of internal/complete
// (ADR-0030); behavior is byte-identical to errors.Is(err, ErrRefNotFound).
func (g *MindspecExecutor) IsRefNotFound(err error) bool {
	return errors.Is(err, gitutil.ErrRefNotFound)
}

// GitMv runs a history-preserving `git mv -- <src> <dst>` in workdir. Thin
// pass-through to gitutil — the layout mover's rename primitive routed through
// the executor boundary (ADR-0030, spec 106 Bead 3).
func (g *MindspecExecutor) GitMv(workdir, src, dst string) error {
	return gitutil.GitMv(workdir, src, dst)
}

// ResetHard runs `git reset --hard <ref>` in workdir (the mover's pre-publish
// rollback). Thin pass-through to gitutil.
func (g *MindspecExecutor) ResetHard(workdir, ref string) error {
	return gitutil.ResetHard(workdir, ref)
}

// CleanForce runs `git clean -fd` in workdir (paired with ResetHard on
// rollback). Thin pass-through to gitutil.
func (g *MindspecExecutor) CleanForce(workdir string) error {
	return gitutil.CleanForce(workdir)
}

// CleanForcePaths runs `git clean -fd -- <paths...>` in workdir — the SCOPED
// rollback clean (paired with ResetHard) restricted to the mover's touched
// roots. Thin pass-through to gitutil.
func (g *MindspecExecutor) CleanForcePaths(workdir string, paths []string) error {
	return gitutil.CleanForcePaths(workdir, paths)
}

// CommitPaths stages the given paths and commits them in workdir. Thin
// pass-through to gitutil — the mover's bd-export-free commit primitive.
func (g *MindspecExecutor) CommitPaths(workdir, msg string, paths []string) error {
	return gitutil.CommitPaths(workdir, msg, paths)
}

// LocalBranchRefs returns the short names of every local branch in workdir.
// Thin pass-through to gitutil — source (1) of the migrate-layout discovery scan.
func (g *MindspecExecutor) LocalBranchRefs(workdir string) ([]string, error) {
	return gitutil.LocalBranchRefs(workdir)
}

// RemoteTrackingRefs returns the short names of every remote-tracking ref in
// workdir. Thin pass-through to gitutil — source (2) of the discovery scan.
func (g *MindspecExecutor) RemoteTrackingRefs(workdir string) ([]string, error) {
	return gitutil.RemoteTrackingRefs(workdir)
}

// --- prospective-snapshot / write-ahead materialization (spec 128 Bead 6) --

// SnapshotWorktreeTree builds the candidate tree T for wtPath. Thin
// pass-through to gitutil.
func (g *MindspecExecutor) SnapshotWorktreeTree(wtPath string, exclude []string) (string, error) {
	return gitutil.SnapshotWorktreeTree(wtPath, exclude)
}

// ChangedFilesTree diffs base against treeOID, `-C workdir`. Thin
// pass-through to gitutil.
func (g *MindspecExecutor) ChangedFilesTree(workdir, base, treeOID string) ([]string, error) {
	return gitutil.ChangedFilesTree(workdir, base, treeOID)
}

// stageCommitSubject picks the write-ahead stage commit's DEFAULT
// human-readable subject, used only when the caller passes an empty
// subject. Spec 128 Bead 6 fix-round G6: the Executor seam widened by
// one subject parameter so a caller-supplied one (the operator's own
// --commit-msg text, formatted by internal/complete exactly as the
// pre-bead-6 porcelain CommitAll subject was) always wins; this default
// exists only for the no-message case (an artifact-only completion, or
// the artifact-sync stage, which never carries a --commit-msg at all).
// The artifact-sync stage keeps the exact subject the porcelain
// `chore: sync beads artifact` CommitPaths call used, for continuity.
func stageCommitSubject(stage string) string {
	switch stage {
	case gitutil.StageArtifactSync:
		return "chore: sync beads artifact"
	default:
		return "mindspec: materialize bead completion"
	}
}

// MaterializeStageCommit builds a write-ahead stage commit. Thin
// pass-through to gitutil: an empty subject falls back to
// stageCommitSubject's fixed, stage-named default; a non-empty one
// (fix-round G6) is used verbatim, preserving the caller's own text.
func (g *MindspecExecutor) MaterializeStageCommit(wtPath, tree, parent, stage, subject string) (string, error) {
	if subject == "" {
		subject = stageCommitSubject(stage)
	}
	return gitutil.MaterializeStageCommit(wtPath, tree, parent, stage, subject)
}

// PublishStageMarker publishes beadID's write-ahead marker. Thin
// pass-through to gitutil, rooted at g.Root: marker refs live in the
// shared object database and are visible from every worktree of this
// repository, so no wtPath is needed.
func (g *MindspecExecutor) PublishStageMarker(beadID, oid, expectedOld string) error {
	return gitutil.PublishMaterializationMarker(g.Root, beadID, oid, expectedOld)
}

// ReadStageMarker resolves beadID's write-ahead marker and its stage
// trailer. Thin pass-through to gitutil, rooted at g.Root.
func (g *MindspecExecutor) ReadStageMarker(beadID string) (oid, stage string, present bool, err error) {
	return gitutil.ReadMaterializationMarker(g.Root, beadID)
}

// ClearStageMarker deletes beadID's write-ahead marker via
// compare-and-swap against expectedOID. Thin pass-through to gitutil,
// rooted at g.Root.
func (g *MindspecExecutor) ClearStageMarker(beadID, expectedOID string) error {
	return gitutil.ClearMaterializationMarker(g.Root, beadID, expectedOID)
}

// AdvanceBranchExpectedOld moves refs/heads/<branch> via compare-and-swap.
// Thin pass-through to gitutil, rooted at g.Root: branch refs, like marker
// refs, are shared across every worktree of this repository.
func (g *MindspecExecutor) AdvanceBranchExpectedOld(branch, newSHA, expectedOld string) error {
	return gitutil.AdvanceBranchExpectedOld(g.Root, branch, newSHA, expectedOld)
}

// ResetIndexToHead runs the index-only mixed reset in wtPath. Thin
// pass-through to gitutil.
func (g *MindspecExecutor) ResetIndexToHead(wtPath string) error {
	return gitutil.ResetIndexOnlyMixed(wtPath)
}

// commitWithExport runs the pre-stage beads export, then delegates to the
// underlying commit. Used by every executor path that ends in `git commit`
// so every mindspec-driven commit carries current beads state.
//
// bd's pre-commit hook also runs `bd export`; the two exports are
// byte-identical (deterministic on unchanged Dolt state). Do not "optimize"
// either away — this one guards against bypassed hooks (--no-verify, test
// paths) and the hook guards ad-hoc `git commit` outside mindspec.
//
// Path semantics: `exportDir` is the workdir of the pending commit (bead
// worktree, spec worktree, or main). `-o .beads/issues.jsonl` resolves
// relative to cmd.Dir, so bd writes to that worktree's tracked JSONL — the
// exact file `git add -A` will stage on this branch. The spec primer phrase
// "main repo's .beads/" describes the semantic endpoint (main becomes
// authoritative after PR merge), not the literal export target: each
// worktree has its own checked-out copy of the tracked file, so refreshing
// "main's copy" from a bead worktree would leave the staged blob stale.
func (g *MindspecExecutor) commitWithExport(path, msg string) error {
	exportDir := path
	if exportDir == "" {
		exportDir = g.Root
	}
	// Spec 127 R5(d)(v): the preserved-merge precondition. commitWithExport
	// is the ONE low-level committing primitive every enumerated
	// CommitAll/commitWithExport call site in this package (and, via the
	// exported CommitAll wrapper below, internal/approve's spec.go/plan.go
	// call sites too) ultimately funnels through — checking here, once,
	// covers the full enumeration without repeating the check at each call
	// site. `git add -A` + `git commit` run mid-merge would otherwise
	// SUCCEED, silently producing a two-parent merge commit under an
	// unrelated subject with conflict markers included — the exact bug
	// spec 125 shipped to fix, resurrected.
	if err := checkNoPreservedMerge(exportDir, mergeReentryHint(exportDir)); err != nil {
		return err
	}
	// A repo that ignores the export and does not track it keeps the beads
	// database as the store of record. Do not refresh the file there; the
	// commit below is still made.
	published, err := gitutil.BeadsExportPublished(exportDir)
	if err != nil {
		return fmt.Errorf("checking whether .beads/issues.jsonl is published: %w", err)
	}
	if published {
		if err := execBeadExportFn(exportDir); err != nil {
			return fmt.Errorf("refreshing .beads/issues.jsonl: %w", err)
		}
	}
	return gitutil.CommitAll(path, msg)
}

// mergeReentryHint renders the generic re-entry pointer commitWithExport's
// preserved-merge refusal names: commitWithExport is called from many
// contexts (bead worktree, spec worktree, main) with no bead/spec id in
// scope, so this names the mechanism (edit, resolve, re-run the owning
// lifecycle command with --resolve-merge) rather than a specific
// invocation — the producer-level refusals (beadToSpecConflictFailure,
// directMergeConflictFailure, and the preflight sites) name the exact
// invocation where the bead/spec id is available.
func mergeReentryHint(workdir string) string {
	return fmt.Sprintf("the owning lifecycle command with %s once the preserved merge in %s is resolved", ResolveMergeFlag, workdir)
}

// execBeadExportFn is the bead-export step commitWithExport calls before
// every mindspec-driven commit. Defaults to bead.Export (production
// behavior is unchanged). See the WorktreeOps doc comment above for why
// this seam exists: bug wu7t's finalizeOrphanedSpecBranch test needs a
// deterministic, bd-free export stub.
var execBeadExportFn = bead.Export

// netEffectLandedFn is the ONE exported already-merged predicate
// (gitutil.NetEffectLanded) the protected-main FinalizeEpic probe falls
// back to when SHA ancestry is false (spec 121 R4, ADR-0041 §2(iii)) — the
// squash-merge blind-spot fix. AC-17 anti-drift pins this seam's default to
// be the identical symbol internal/lifecycle's doctor merged-carrier
// suppression routes through, so neither consumer can drift into a private
// reimplementation.
var netEffectLandedFn = gitutil.NetEffectLanded

// mergeBindingFn / mergeBindingReadFn are the spec 121 R5(b) merge-time
// landed-binding seams (ADR-0041 §2(ii)): immediately after a bead->spec
// gitutil.MergeInto succeeds, and BEFORE any branch/worktree cleanup for
// that bead, both producer legs (CompleteBead and FinalizeEpic's auto-merge
// loop) locate the landed merge BY IDENTITY and record it durably through
// mergeBindingFn (bead.MergeMetadata) — the third admissible datum
// internal/lifecycle.FindLandedMerge consults. mergeBindingReadFn
// (bead.GetMetadata) lets ensureLandedBinding check whether a binding is
// already recorded before writing again (idempotent re-runs, and the
// FinalizeEpic already-ancestor "skip" leg's convergence check below).
// Seamed so tests can inject a write failure without a real bd process —
// the whole point of AC-22's kill test.
var (
	mergeBindingFn     = bead.MergeMetadata
	mergeBindingReadFn = bead.GetMetadata
)

// errNoLandedMergeIdentified is locateLandedMergeByIdentity's local
// not-found sentinel (test via errors.Is): the exact-second-parent scan
// found no first-parent merge on specBranch whose second parent equals
// beadBranch's tip. Spec 125 R2: this is NOT itself "nothing to bind" —
// it is a locate MISS, and ensureLandedBinding is the one that classifies
// a miss as either the legitimate nothing-to-bind state (a trivially-
// ancestor branch that never diverged, so no merge commit was ever
// created for it) or a genuine bind failure that must go LOUD.
var errNoLandedMergeIdentified = errors.New("no landed merge commit identified by identity")

// locateLandedMergeByIdentity is the executor-local ground-truth locate
// behind the merge-time landed-binding write (ADR-0041 §2(ii), spec 125
// R1/R2/R5). internal/executor must not import internal/lifecycle — it
// transitively pulls internal/phase, an enforcement package this
// package's own contract (see the doc comment atop executor.go) forbids
// importing — so this is the executor-local counterpart of
// internal/lifecycle.FindLandedMerge. This WRITE side consumes
// gitutil.ExactSecondParentMerges; the READ side (FindLandedMerge /
// ReattestLandedMerge) applies the same two-parent + exact-second-parent
// equality INLINE over the same gitutil.FirstParentMerges scan (it needs
// every owned merge, not one tip's) — logically equivalent filters, but
// two code paths, not one shared primitive. Nor does this side share the
// read side's ownership nomination: this function KNOWS the bead's
// identity directly (it is
// completing/finalizing bead beadBranch) and so it never parses a merge
// subject to establish ownership — this is precisely why R1 persists the
// binding REGARDLESS OF THE MERGE'S SUBJECT FORMAT (the default
// conflict-recovery subject, or the exact "Merge bead/<id>" MergeInto
// itself writes): identity here is corroborated ONLY by beadBranch's own
// tip exact-matching a real merge's second parent on specBranch — the one
// ground-truth datum available at merge/bind time, before the branch is
// ever deleted. Subject-name parsing (the ownership NOMINATOR) is a
// read-side concern only (internal/lifecycle.FindLandedMerge, and the R4
// re-attest surface) reading an unattributed HISTORICAL merge with no
// surviving write-time ground truth.
//
// Deliberately NEVER a rev-parse of the current tip/HEAD of specBranch:
// on a no-op re-run (MergeInto sees an already-ancestor branch and
// performs no new merge) HEAD is NOT the merge commit, so scanning by
// beadBranch's OWN tip (unchanged across re-runs) finds the SAME merge
// every time — one code path serves both the first run and every re-run.
func locateLandedMergeByIdentity(root, specBranch, beadBranch string) (mergeSHA, secondParent string, err error) {
	tip, tipErr := gitutil.RevParseRef(root, beadBranch)
	if tipErr != nil {
		if errors.Is(tipErr, gitutil.ErrRefNotFound) {
			return "", "", errNoLandedMergeIdentified
		}
		return "", "", fmt.Errorf("resolving %s: %w", beadBranch, tipErr)
	}
	merges, err := gitutil.ExactSecondParentMerges(root, specBranch, tip)
	if err != nil {
		return "", "", fmt.Errorf("scanning %s for a landed merge of %s: %w", specBranch, beadBranch, err)
	}
	if len(merges) == 0 {
		return "", "", errNoLandedMergeIdentified
	}
	newest := merges[0]
	return newest.SHA, newest.Parents[1], nil
}

// locateLandedMergeFn is the package seam over locateLandedMergeByIdentity
// (spec 125 R2/AC-11(i)): ensureLandedBinding calls through this variable,
// never the function directly, so a test can force a locate MISS on a
// bead that DID actually merge — the exact fixture AC-3/AC-4b need to pin
// that a genuine miss is LOUD, never re-hidden by a count/merge-base
// classifier. The production default is pinned to the real function by an
// anti-drift pointer-equality test so the gate cannot go hollow.
var locateLandedMergeFn = locateLandedMergeByIdentity

// beadTipLandedOnSpec answers the R2 first-parent-MEMBERSHIP question
// DIRECTLY via gitutil — never through locateLandedMergeFn above — so a
// test that forces the seam to lie cannot also mask this structural
// check: is beadBranch's tip the second parent of ANY first-parent merge
// on specBranch? A true bd_close orphan (zero own commits, still an
// ancestor of specBranch) is not; a bead that DID merge — regardless of
// whether the seam-mediated locate above found it — is. This is the ONE
// discriminator ensureLandedBinding uses to classify a locate miss
// (Background/R2: an own-commit-count or merge-base classifier is
// PROVEN INSUFFICIENT — after the merge, a merged-then-ancestor bead is
// byte-identical to a true orphan under both metrics, because
// ensureLandedBinding runs AFTER the merge).
func beadTipLandedOnSpec(root, specBranch, beadBranch string) (bool, error) {
	tip, tipErr := gitutil.RevParseRef(root, beadBranch)
	if tipErr != nil {
		if errors.Is(tipErr, gitutil.ErrRefNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("resolving %s: %w", beadBranch, tipErr)
	}
	merges, err := gitutil.ExactSecondParentMerges(root, specBranch, tip)
	if err != nil {
		return false, fmt.Errorf("scanning %s for %s's landed merge: %w", specBranch, beadBranch, err)
	}
	return len(merges) > 0, nil
}

// ensureLandedBinding locates beadBranch's landed merge on specBranch by
// identity and, when the merge-time binding is not yet recorded (or not
// yet CONSISTENT, see the G2-1 tightening below) for beadID, writes it via
// mergeBindingFn — fail-closed and BEFORE any cleanup at either producer
// leg (ADR-0041 §2(ii)).
//
// Spec 125 R2: a locate MISS is no longer silently treated as "nothing to
// bind" (the pre-125 design assumed the only miss was a legitimate
// zero-own-commits ancestor branch; in real practice the locate missed
// for beads that DID merge with real commits — the common case, not the
// exception). A miss is now classified STRUCTURALLY, by first-parent
// MEMBERSHIP computed directly via gitutil (beadTipLandedOnSpec, never
// through the seam): the bead's tip is the second parent of NO
// first-parent merge on specBranch ⟹ true nothing-to-bind, quiet, no
// binding, no warning. The tip IS such a second parent (it did merge) but
// the locate missed, or the write below fails ⟹ this is a genuine bind
// failure and MUST go LOUD — returned as an error the caller (CompleteBead
// / FinalizeEpic) translates into a guard.NewFailure that suppresses
// cleanup and names the recovery (re-run the lifecycle command): the
// branch survives as the corroborating datum and the re-invocation
// converges.
func (g *MindspecExecutor) ensureLandedBinding(beadID, specBranch, beadBranch string, review *landedReview) error {
	mergeSHA, secondParent, locErr := locateLandedMergeFn(g.Root, specBranch, beadBranch)
	if locErr != nil {
		if !errors.Is(locErr, errNoLandedMergeIdentified) {
			return fmt.Errorf("locating landed merge of %s on %s: %w", beadBranch, specBranch, locErr)
		}
		landed, memErr := beadTipLandedOnSpec(g.Root, specBranch, beadBranch)
		if memErr != nil {
			return fmt.Errorf("checking whether %s has landed on %s: %w", beadBranch, specBranch, memErr)
		}
		if !landed {
			return nil // true nothing-to-bind: a trivially-ancestor branch that never diverged
		}
		return fmt.Errorf("bead branch %s has landed on %s (its tip is the second parent of a first-parent merge there) but the landed-merge commit could not be located by identity — refusing to record the binding rather than silently leaving it unrecorded", beadBranch, specBranch)
	}

	// Spec 121 final-review G3-1, tightened by spec 125's G2-1: "already
	// bound" means bound to BOTH the located merge's SHA AND its second
	// parent — the prior skip keyed ONLY on the stored merge SHA matching,
	// so a binding with the correct merge SHA but an EMPTY or WRONG stored
	// second parent survived as a latent bad binding forever. A mismatch
	// on EITHER key now falls through to the write below, which OVERWRITES
	// with the located merge's SHAs — and a failed overwrite fails closed
	// via the write error, suppressing cleanup and preserving the branch.
	if existing, readErr := mergeBindingReadFn(beadID); readErr == nil {
		sha, _ := existing["mindspec_landed_merge_sha"].(string)
		sp, _ := existing["mindspec_landed_second_parent"].(string)
		reviewMatches := review == nil || (existing["mindspec_landed_reviewed_sha"] == review.sha &&
			existing["mindspec_landed_review_panel"] == review.panel)
		if strings.TrimSpace(sha) == mergeSHA && strings.TrimSpace(sp) == secondParent && reviewMatches {
			return nil // already bound to this located merge — convergent no-op
		}
	}
	// A read failure is NOT treated as "already bound" — fall through and
	// attempt the write; a persistent failure surfaces via the write below.

	updates := map[string]interface{}{
		"mindspec_landed_merge_sha":     mergeSHA,
		"mindspec_landed_second_parent": secondParent,
		"mindspec_landed_at":            time.Now().UTC().Format(time.RFC3339),
	}
	if review != nil {
		updates["mindspec_landed_reviewed_sha"] = review.sha
		updates["mindspec_landed_review_panel"] = review.panel
	}
	if bindErr := mergeBindingFn(beadID, updates); bindErr != nil {
		return fmt.Errorf("recording the landed-merge binding for %s (merge %s): %w", beadID, mergeSHA, bindErr)
	}
	return nil
}

// resolveAnchorRoot returns the spec worktree path if it exists, otherwise
// the main repo root. Bead worktrees are anchored under the spec worktree.
func (g *MindspecExecutor) resolveAnchorRoot(specID string) string {
	if specID == "" {
		return g.Root
	}
	cfg, cfgErr := config.Load(g.Root)
	if cfgErr != nil {
		cfg = config.DefaultConfig()
	}
	// Ambient helper: an invalid specID simply falls back to g.Root
	// (ADR-0042 degrade-vs-error policy for never-block consumers).
	specWt, err := workspace.SpecWorktreePath(g.Root, cfg, specID)
	if err != nil {
		return g.Root
	}
	if fi, err := os.Stat(specWt); err == nil && fi.IsDir() {
		return specWt
	}
	return g.Root
}

// beadToSpecConflictFailure is the Req 14(a) guard failure for a failed
// bead→spec merge (CompleteBead's MergeInto and FinalizeEpic's
// auto-merge — the spec worktree still exists on both paths, so the
// recovery resolves there). rerun is the lifecycle command to re-run
// once the conflict is resolved (`mindspec complete <bead-id>` /
// `mindspec impl approve <spec-id>`); both converge after a manual
// merge because the re-attempted merge sees the bead branch as an
// ancestor.
//
// Spec 127 R5(d)/C2-r2-1 (replaces the Spec 125 R5/AC-1b OID-pinned
// raw-merge recovery this comment used to describe, and the Spec 092
// Reqs 14/18 abort-on-conflict behavior this function's own callers
// used to invoke via the now-deleted abortMergeState): the printed
// recovery no longer prints ANY raw `git merge` line at all — the
// preflight evaluated merge attempt A (this one); a printed raw merge
// command would start a NEW merge B by hand, which no preflight ever
// evaluates, and a branch tip can move between this refusal and the
// paste (C2-r2-1's overturned rationale). The conflict is left IN PLACE
// (never aborted) — MERGE_HEAD and the conflicted index entries survive
// this call — so the recovery names a `--resolve-merge` re-entry
// invocation of the owning lifecycle verb: it re-runs the R4 preflight
// fresh over the CURRENT operand tips on a bare re-invocation, but when
// invoked with the resolved index staged, --resolve-merge completes
// THIS SAME preserved merge instead of starting a new one
// (R5(d)(iii)).
func beadToSpecConflictFailure(beadBranch, specBranch, specWtPath, rerun string, mergeErr error) error {
	conflicted := gitutil.ConflictedFiles(specWtPath)
	var b strings.Builder
	// R4: beadBranch/specBranch are the waist-validated branch operands —
	// stay RAW. mergeErr is git-produced error text and conflicted
	// entries are agent-writable filenames — each escaped per-line.
	fmt.Fprintf(&b, "merge conflict: could not merge %s into %s: %s", beadBranch, specBranch, escapeLines(fmt.Sprint(mergeErr)))
	if len(conflicted) > 0 {
		escaped := make([]string, len(conflicted))
		for i, f := range conflicted {
			escaped[i] = termsafe.Escape(f)
		}
		fmt.Fprintf(&b, "\nconflicted files:\n  %s", strings.Join(escaped, "\n  "))
	}
	fmt.Fprintf(&b, "\nnothing was removed: the %s branch, its worktree, and the spec worktree are preserved; the conflict is left in place (not aborted) for --resolve-merge to complete.", beadBranch)
	return guard.NewFailure(b.String(), rerun+" "+ResolveMergeFlag)
}

// directMergeConflictFailure is the Req 14(b)/Req 18 guard failure for
// a failed direct spec→main merge. It runs at root on main, so the
// message is root-anchored. Branch deletion is skipped by the caller's
// early return — the spec branch is the only copy of the work and
// survives.
//
// Spec 127 R5(d): same conversion as beadToSpecConflictFailure above —
// no raw `git merge` line, no abort; the recovery names the
// `--resolve-merge` re-entry invocation, which resolves its own target
// (main) with no scrollback-pinned operand.
func directMergeConflictFailure(root, specBranch, rerun string, mergeErr error) error {
	conflicted := gitutil.ConflictedFiles(root)
	var b strings.Builder
	// R4: specBranch is the waist-validated branch operand — stays RAW.
	// mergeErr, conflicted entries, and note are escaped per-line (see
	// beadToSpecConflictFailure above for the same discipline).
	fmt.Fprintf(&b, "merge conflict: could not merge %s into main: %s", specBranch, escapeLines(fmt.Sprint(mergeErr)))
	if len(conflicted) > 0 {
		escaped := make([]string, len(conflicted))
		for i, f := range conflicted {
			escaped[i] = termsafe.Escape(f)
		}
		fmt.Fprintf(&b, "\nconflicted files:\n  %s", strings.Join(escaped, "\n  "))
	}
	fmt.Fprintf(&b, "\nthe %s branch is preserved (branch deletion was skipped); the conflict is left in place at the repo root (not aborted) for --resolve-merge to complete.", specBranch)
	return guard.NewFailure(b.String(), rerun+" "+ResolveMergeFlag)
}

func isAlreadyRemovedErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") ||
		strings.Contains(msg, "does not exist") ||
		strings.Contains(msg, "no such") ||
		strings.Contains(msg, "not a valid") ||
		strings.Contains(msg, "is not a worktree")
}

func withWorkingDir(dir string, fn func() error) error {
	wd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getting cwd: %w", err)
	}
	if filepath.Clean(wd) == filepath.Clean(dir) {
		return fn()
	}
	if err := os.Chdir(dir); err != nil {
		return fmt.Errorf("chdir %s: %w", dir, err)
	}
	defer func() {
		if restoreErr := os.Chdir(wd); restoreErr != nil {
			// Spec 092 Req 3a (mindspec-qxsy): the restore target is
			// unreachable. chdir is atomic, so the process is still at
			// dir — the path that was just valid. Re-assert it
			// defensively; never return with the process in an
			// undefined cwd.
			_ = os.Chdir(dir)
			// Panel R2-2: when wd no longer exists the failed restore
			// is EXPECTED — the operation itself removed the directory
			// (e.g. FinalizeEpic removing the spec worktree the process
			// was invoked from) — so stay silent. Only a genuine
			// failure (wd still exists but cannot be re-entered)
			// warrants the structured warning.
			if _, statErr := os.Stat(wd); statErr == nil {
				fmt.Fprintf(os.Stderr, "event=executor.cwd_restore_failed dir=%s\n", dir)
			}
		}
	}()
	return fn()
}

// IsPreservedMergeError reports whether err wraps a preserved-merge refusal.
func IsPreservedMergeError(err error) bool {
	return isPreservedMergeError(err)
}

// PreservedMergeReentryRefusal renders the unresolved resumeAwareMerge refusal.
// It checks the source binding before it gives conflict resolution steps.
// It changes no merge, ref, index entry, or worktree file.
// A cause that is not a preserved-merge refusal is returned unchanged.
func PreservedMergeReentryRefusal(cause error, expectedSource, reentryHint string) error {
	var preserved *preservedMergeError
	if !errors.As(cause, &preserved) {
		return cause
	}
	workdir := preserved.workdir
	class, preservedTip, sourceTip, err := classifyPreservedMergeBinding(workdir, expectedSource)
	if err != nil {
		return bindingIndeterminateRefusal(workdir, expectedSource, err, reentryHint)
	}
	if class == bindingForeign {
		return foreignMergeRefusal(workdir, expectedSource, preservedTip, sourceTip, reentryHint)
	}
	return stillConflictedRefusal(workdir, reentryHint)
}

// LandingTree reads ownership from the prospective merge result.
func (g *MindspecExecutor) LandingTree(workdir, base, specTip, beadRef string) (string, []string, error) {
	if gitutil.MergeInProgress(workdir) {
		if paths := gitutil.ConflictedFiles(workdir); len(paths) > 0 {
			return "", paths, preservedMergeRefusal(workdir, paths, mergeReentryHint(workdir))
		}
		tree, err := gitutil.LandingIndexTree(workdir)
		return tree, nil, err
	}
	tree, err := gitutil.TreeSHA(workdir, beadRef)
	if err != nil {
		return "", nil, err
	}
	if tree == beadRef {
		beadRef, err = gitutil.MaterializeStageCommit(workdir, tree, base, "", "ownership landing preview")
		if err != nil {
			return "", nil, err
		}
	}
	return gitutil.MergeTreeLanding(workdir, base, specTip, beadRef)
}

// FirstParentMerges returns full identities. The caller selects naming merges.
func (g *MindspecExecutor) FirstParentMerges(ref string) ([]MergeIdentity, error) {
	rows, err := gitutil.FirstParentMerges(g.Root, ref)
	if err != nil {
		return nil, err
	}
	var out []MergeIdentity
	for _, row := range rows {
		out = append(out, MergeIdentity{SHA: row.SHA, Parents: row.Parents, Subject: row.Subject})
	}
	return out, nil
}

// CompletionState does not change the index or refs.
func (g *MindspecExecutor) CompletionState(workdir, base, head string) (CompletionState, error) {
	var state CompletionState
	status, err := gitutil.StatusZWithStderr(workdir)
	if err != nil {
		return state, err
	}
	state.MergeHead, err = gitutil.RevParseRef(workdir, "MERGE_HEAD")
	if err != nil && !errors.Is(err, gitutil.ErrRefNotFound) {
		return state, err
	}
	fields := strings.Split(status, "\x00")
	for i := 0; i < len(fields); i++ {
		line := fields[i]
		if line == "" {
			continue
		}
		if len(line) < 4 {
			return state, fmt.Errorf("invalid worktree status record")
		}
		if line[0] != ' ' && line[0] != '?' {
			state.StagedPaths = append(state.StagedPaths, line[3:])
		}
		if strings.ContainsAny(line[:2], "RC") {
			i++
			if i >= len(fields) || fields[i] == "" {
				return state, fmt.Errorf("invalid rename status record")
			}
			if line[0] != ' ' && line[0] != '?' {
				state.StagedPaths = append(state.StagedPaths, fields[i])
			}
		}
	}
	if base != "" && head != "" {
		rows, err := gitutil.FirstParentCommitsAfter(g.Root, base, head)
		if err != nil {
			return state, err
		}
		for _, row := range rows {
			state.NewCommits = append(state.NewCommits, MergeIdentity{SHA: row.SHA, Parents: row.Parents, Subject: row.Subject})
		}
	}
	return state, nil
}

// MergeBead retains every existing merge guard and leaves cleanup to the caller.
func (g *MindspecExecutor) MergeBead(beadID, specBranch, overrideReason string, resolveMerge bool, opts MergeBeadOptions) error {
	g.completeMode = "preclose-merge"
	if opts.MergeOnly {
		g.completeMode = "merge-only"
	}
	if opts.Closed {
		g.completeMode = "closed-merge"
	}
	defer func() { g.completeMode = "" }()
	return g.CompleteBead(beadID, specBranch, "", overrideReason, resolveMerge)
}

// CleanupBead uses the existing cleanup site without another merge or binding.
func (g *MindspecExecutor) CleanupBead(beadID, specBranch string) error {
	g.completeMode = "cleanup-only"
	defer func() { g.completeMode = "" }()
	return g.CompleteBead(beadID, specBranch, "", "", false)
}

// PublishBeadClose publishes the close before any evidence is removed.
// It refreshes the tracker export only when the caller includes the export
// path: a repo that ignores the export does not publish it. Empty paths are
// a no-op, because CommitPaths with no paths would commit the whole index.
func (g *MindspecExecutor) PublishBeadClose(workdir string, paths []string) error {
	var publish []string
	for _, p := range paths {
		if p == beadsExportPath {
			if err := execBeadExportFn(workdir); err != nil {
				return err
			}
			if _, err := os.Stat(filepath.Join(workdir, p)); os.IsNotExist(err) {
				tracked, err := g.LsFiles(workdir, p)
				if err != nil {
					return err
				}
				if !tracked {
					continue
				}
			} else if err != nil {
				return err
			}
		}
		publish = append(publish, p)
	}
	if len(publish) == 0 {
		return nil
	}
	return gitutil.CommitPaths(workdir, "chore: publish bead close", publish)
}

func finalizeCandidatePaths(entries []bead.WorktreeListEntry) []string {
	paths := []string{}
	for _, e := range entries {
		if e.Path != "" {
			paths = append(paths, e.Path)
		}
	}
	return paths
}

// BeadsExportPublished is a thin pass-through to gitutil.
func (g *MindspecExecutor) BeadsExportPublished(workdir string) (bool, error) {
	return gitutil.BeadsExportPublished(workdir)
}

// beadsExportPath is the repo-relative tracker export.
const beadsExportPath = ".beads/issues.jsonl"
