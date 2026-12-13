# Execution Domain — Interfaces

## Provided Interfaces

### Executor Interface (`internal/executor/executor.go`)

```go
type Executor interface {
    // Workspace lifecycle
    InitSpecWorkspace(specID string) (WorkspaceInfo, error)
    DispatchBead(beadID, specID string) (WorkspaceInfo, error)
    CompleteBead(beadID, specBranch, msg, overrideReason string, resolveMerge bool) error
    PreflightFinalizeMerges(epicID, specID, specBranch string, lifecycleAllowSet []string, overrideReason string, hasRemote bool) error
    PushProbe(branch string) error
    FinalizeEpic(epicID, specID, specBranch string, lifecycleAllowSet []string, overrideReason string, resolveMerge, hasRemote bool) (FinalizeResult, error)
    Cleanup(specID string, force bool) error

    // Epic handoff (notification hook — no-op for MindspecExecutor)
    HandoffEpic(epicID, specID string, beadIDs []string) error

    // Query methods
    CheckIgnore(workdir, file string) error
    CheckSlotIgnore(workdir, file string) error
    LsFiles(workdir, path string) (bool, error)
    CloneSlotTree(tree, reviewedSHA string) error
    CheckSlotTree(tree, reviewedSHA string) error
    IsTreeClean(path string) error
    LsTree(workdir, rev string) (string, error)
    DiffStat(base, head string) (string, error)
    CommitCount(base, head string) (int, error)
    CommitAll(path, msg string) error
}
```

The optional `LandedReviewSetter` interface exposes
`SetLandedReview(sha, panel string)` without changing `CompleteBead`.
`MindspecExecutor` and `MockExecutor` implement it. `complete` supplies the
first Allow panel's `reviewed_head_sha` and `<slug>@r<N>` before
`CompleteBead`. That call consumes the identity and writes
`mindspec_landed_reviewed_sha` and `mindspec_landed_review_panel` in the same
metadata merge as the landed binding. The already-bound check compares these
two keys only when supplied. Without a setter call, neither key is written or
removed. `FinalizeEpic` leaves both keys unchanged (Spec 130 R12).

`LsTree` returns a recursive, repository-relative listing at a ref, including
when the workdir is a spec subdirectory. It rejects option-like refs. Panel
consumers select roots and exclusions in Go and hash the retained listing.

`CheckIgnore` delegates to `gitutil.CheckIgnore`: nil means ignored, exit 1
means not ignored; all other errors fail the ledger preflight closed.

The two merge-producing methods gained paired parameters in spec 127
(R4(b)/R5(d)): `overrideReason` is the operator's audited
`--allow-net-deletion "<reason>"` text ("" = no override), consulted by
the R4 work-destruction preflight immediately before each
`MergeInto`/`MergeBranch`; `resolveMerge` is the `--resolve-merge`
re-entry flag, consulted only when a merge is ALREADY in progress with a
fully resolved, staged index — see § Merge safety layer below.
(`lifecycleAllowSet` is spec 119's finalize scoping — see the
architecture doc.)

### Slot Git Operations (`internal/executor/mindspec_executor.go`)

`slotGit` runs Git with an explicit working directory.
It removes all inherited `GIT_*` variables.
It sets `GIT_CONFIG_NOSYSTEM=1` and `GIT_CONFIG_SYSTEM=/dev/null`.
It sets `GIT_CONFIG_GLOBAL=/dev/null` for every call.
`slotGitEnv` builds the environment for both Git paths.
For the `slotMainGit` trust query, it keeps `HOME`, `XDG_CONFIG_HOME` and an explicit `GIT_CONFIG_GLOBAL`.
It removes all other inherited `GIT_*` variables and disables system configuration and prompts.
`slotMainGit` reads only global `safe.directory` values and unconditional includes.
The query runs in a new temporary directory with its parent as `GIT_CEILING_DIRECTORIES`.
Git finds no repository, so conditional includes do not apply.
It passes each value as a `-c safe.directory=<value>` command option, in order.
These calls check the isolation root, clone the source, and read the source object-store path.
Calls inside the slot tree do not read global configuration.
It sets `GIT_TERMINAL_PROMPT=0` and `GIT_ASKPASS=/usr/bin/false`.
Command options set `core.fsmonitor=false`, `core.hooksPath=/dev/null` and `core.attributesFile=/dev/null`.
Errors include escaped Git stderr.

`CloneSlotTree` creates a shared clone without an initial checkout.
It removes the local `core.bare` setting, checks out the reviewed SHA in detached mode, and removes `origin`.
It shares the source object store and keeps writable Git files in the slot tree.
It calls `CheckSlotTree` before it returns success.
`CheckSlotTree` requires real directories for the tree, `.git`, `objects` and `objects/info`.
It requires regular `.git/config` and `objects/info/alternates` files.
It refuses `commondir`, `config.worktree`, config includes, and settings for `core.worktree`, `core.bare` or `extensions.worktreeConfig`.
It requires exact alternates bytes for the resolved source object store and a HEAD equal to the reviewed SHA.
Missing paths, invalid file types and Git errors refuse reuse.

`CheckSlotIgnore` uses `slotMainGit` for `check-ignore --quiet -- <path>`.
It sets `core.excludesFile=/dev/null` to disable explicit and default global ignore files.
Exit 1 returns an error that matches `executor.ErrSlotNotIgnored` with `errors.Is`.
The error keeps the Git refusal text and exit code.
If the ignore check returns an error, cleanup uses only existing lock files. It creates no lock file.
`CheckIgnore` retains the operator configuration for ledger checks.
`LsFiles` calls `gitutil.LsFiles` with the operator's Git configuration.
`gitutil.LsFiles` moves a leading `--literal-pathspecs` before `ls-files`.
It reports whether the index tracks the literal path or a file under it.
Git errors propagate. The command layer uses this query to refuse a tracked isolation root.
`MockExecutor` records these calls and provides function and error hooks.

### GitUtil Helpers (`internal/gitutil/gitutil.go`)

Low-level git operations used by `MindspecExecutor`; `internal/next` also consumes `FileAtRefTyped` for committed plan mapping:

| Function | Purpose |
|:---------|:--------|
| `FileAtRefTyped(workdir, ref, path)` | Probes a local branch then its tree path before reading the blob; returns `ErrRefAbsent` or `ErrPathNotAtRef` only for proven absence. Other git failures propagate. Also consumed by `internal/next` for committed-plan selection. |
| `BranchExists(name)` | Check if a branch exists |
| `CreateBranch(name, from)` | Create a branch from a ref |
| `DeleteBranch(name)` | Delete a local branch |
| `MergeBranch(source, target)` | Merge source into target |
| `DiffStat(base, head)` | Short diffstat summary |
| `CommitCount(base, head)` | Count commits between refs |
| `PRStatus(branch)` | Check PR merge status via gh |
| `PRChecksWatch(branch)` | Watch CI checks via gh |
| `MergePR(branch)` | Merge PR via gh |

### Landed-merge identity primitives (spec 125, ADR-0041 §2(ii))

Unlike the executor-only helpers above, these two are ALSO consumed by
the workflow domain's landed-merge read side
(`internal/lifecycle.FindLandedMerge` / `ReattestLandedMerge`) — they
are the shared root-of-trust primitives, so the write and read sides
cannot drift:

| Function | Purpose |
|:---------|:--------|
| `ExactSecondParentMerges(workdir, branch, tip)` | `branch`'s two-parent first-parent merges whose second parent EQUALS `tip` exactly, newest-first. The ONE exact-match landed-ness primitive: octopus merges and ancestor-consistent-but-not-equal candidates are excluded, never guessed at. `tip` is option-reject gated before reaching any git argv. |
| `ReachableMerges(workdir, ref)` | Every merge reachable from `ref`, newest-first in topological order (`git log --merges --topo-order`), with SHA, full parents and subject. Includes merges off the first-parent chain. Rejects option-like refs. Lifecycle uses it only after zero owned primary candidates; the primitive itself grants no landing or close decision (spec 129). |
| `RangeRevertedAt(workdir, base, head, target)` | Checks every commit in `base..head` at `target`. It uses reverse previews with rename detection off. A path that has its parent value, or stays unchanged in a clean reverse preview, is reverted. A conflict on another path cannot hide it. The base excludes earlier commits. Read errors return `(false, err)`. Refs, the index and worktree stay unchanged. |
| `RevertShape(workdir, mergeSHA, target)` | Reverse un-apply no-op test — `merge-tree(base=M, ours=target tip, theirs=M^1)` with rename/copy detection DISABLED (`-c merge.renames=false`). True iff the un-apply is a clean no-op whose tree equals the tip's (the tip carries none of M's content at its original paths — a true `git revert M`, or its content-indistinguishable clean-full-removal residual). Requires a >=2-parent merge; any infra failure propagates as `(false, err)` — undetermined is never a classification. Consulted only under `ContentSubsumedOutcome`'s `SubsumptionCleanDivergence` arm; the forward (rename-detecting) legs are untouched. |

### Merge-state read helpers

The merge-state reader also uses these read-only helpers in
`internal/gitutil/gitops.go`:

| Function | Contract |
|:---------|:---------|
| `DiffNameOnlyNoRenames(workdir, base, head)` | Runs `git diff --no-renames --name-only -z`. Returns both sides of a rename. Splits on NUL to preserve path bytes. |
| `FirstParentCommitsAfter(workdir, base, head)` | Returns later commits on the first-parent chain, newest first, with full IDs, parents and subjects. |
| `TreePathEntry(workdir, ref, path)` | Reads the path's mode, type and object ID. An empty result means absence. A read failure returns an error. |
| `WorktreeForBranch(workdir, branch)` | Finds the branch checkout from NUL-separated worktree records. Returns an empty path when no checkout exists. |

### Gitignore Ensure (`internal/gitutil/gitignore.go`, spec 123 R4)

Unlike the executor-only helpers above, this surface is consumed by the
workflow domain's scaffolding verbs (`internal/bootstrap`,
`internal/setup`) and by `internal/doctor`'s not-gitignored `--fix`:

| Symbol | Purpose |
|:-------|:--------|
| `RuntimeIgnoreEntries` | The single canonical list of MindSpec local runtime files that must never be tracked (`.mindspec/session.json`, `.mindspec/focus` — ADR-0015). Bootstrap, setup, and doctor all consume THIS var, so the writer sides and the doctor detection side cannot drift. |
| `ReviewIgnoreEntries` | Optional local panel artifacts: `.mindspec/specs/*/reviews/**` and `.mindspec/reviews/**`, including disposition ledgers. Separate from runtime entries so already-tracked reviews do not become doctor runtime-file findings. Init removes exactly the two formerly shipped ledger negations, preserving all other bytes and remaining idempotent. Ignored ledgers stay local. Completion and implementation approval no longer refuse ignored, untracked or dirty ledgers. Implementation approval still refuses dirty tracked or unignored untracked ledgers in unfinished bead worktrees listed in the plan. Run `mindspec complete <bead>` to recover. Gate decisions still read the working ledger. Git decides what lifecycle commits include: already-tracked ledgers and unignored legacy-layout ledgers are committed as before. Clean-tree and cleanup checks retain their existing behavior. |
| `EnsureGitignoreEntriesWithHeader(root, header, entries...)` | The same append and ignore-check semantics as `EnsureGitignoreEntries`, with a caller-supplied header. Runtime callers use this ignore-check helper; bootstrap removes the two former ledger negations by exact-line presence, then uses this helper to ensure only the positive review patterns. `EnsureGitignoreEntries` delegates with the runtime header. |
| `EnsureGitignoreEntries(root, entries...)` | Entry-granular, negation-aware `.gitignore` ensure (final review G1): guarantees each entry is ACTUALLY ignored by git, not merely present as a line. Existing bytes are never reordered or rewritten; entries needing a fresh line are appended under a shared header comment; creates the file if absent. An entry needs a fresh line when its exact line is absent (delimiter-stripped comparison only — a leading-whitespace line is a DIFFERENT pattern git does not honor, so it never satisfies presence), OR when the line IS present but `git check-ignore` reports the path un-ignored anyway — a LATER negation rule (`!entry`) defeats it under git's last-match-wins ordering, so the plain entry is RE-APPENDED (a harmless duplicate line) to make the last match the ignore rule again. So the same entry can legitimately appear more than once, and a converged call still shells out to `git check-ignore` per line-present entry before concluding nothing needs writing (no write happens in that case). On an indeterminate git verdict (no repository / exit status outside {0,1}, e.g. 128) it falls back to line-presence alone rather than force a spurious re-append. Deliberately separate from the pre-existing directory-specialized `EnsureGitignoreEntry` (singular), which appends a trailing `/`. |

`EnsureGitignoreLiteralEntriesWithHeader(root, header, paths...)` writes literal path patterns.
It escapes backslashes, `*`, `?`, `[`, leading `#` or `!`, and trailing spaces.
It checks every path for bytes below `0x20` before it writes any entry.
It returns an error on these bytes and leaves `.gitignore` unchanged.
It uses the shared append rules, but checks ignore status with the original paths.
Bootstrap uses it for `.mindspec/config.local.yaml` and the effective isolation root.

### Merge-safety primitives (spec 127, `internal/gitutil`)

Added by spec 127's work-destruction preflight (R4) and never-abort
merge resumption (R5(d)). NOTE: the spec's Impacted Domains originally
declared `internal/gitutil` read-only; that declaration was violated and
amended at final review (O3-1) — the five mutating primitives below are
the record of why.

**Read-only evidence/preview helpers:**

| Symbol | Purpose |
|:-------|:--------|
| `EvaluateWorkDestruction(workdir, branch, target)` (`workdestruction.go`) | The shared work-destruction predicate: returns the closed `guard.DestructionOutcome` enum (ancestor / superseded / stale-deletion / clean / evidence-error, count-sentinel `DestructionOutcomeCount`) plus `WorkDestructionEvidence`. Evidence-unavailable is its own outcome, never folded into safety. CAUTION: `DestructionAncestor` is the zero value — possession of a value is not proof the predicate ran (see `outcome.go`'s doc comment and `merge_preflight.go`'s zero-value trap note). |
| `PreviewDeletedPaths(workdir, target, branch)` (`neteffect.go`) | Read-only merge preview of target paths the merge would net-delete — the R4(b) refusal's named-paths evidence. |
| `BranchExistsIn(workdir, name)` / `RemoteExistsIn(workdir, name)` | Explicit-root variants of the cwd-scoped probes; `BranchExistsIn` is the CompleteBead guard probe as of the final-review code round (mindspec-6f5p — the cwd-scoped `BranchExists` silently skipped both guarded legs when the process cwd was outside the repo). Both return `(bool, error)`: indeterminate refuses, never folds into "absent". |
| `FetchRemoteBranchIn(workdir, remote, branch)` | Explicit-root fetch; returns the fetched tip's SHA resolved from `FETCH_HEAD` immediately after the fetch (poisoned-tracking-ref hygiene). |
| `MergeMsgSubject(workdir)` / `TreeSHA` / `CommitParents` / `CommitMessageBody` / `CommitSigningEnabled` | Small read probes the resumption classifier and signing-aware drift-collapse consult. |
| `DanglingCollapsedMergeExists(workdir, tree, p1, p2, msg)` | `git fsck --unreachable` probe distinguishing a genuinely stranded drift-collapse from a topology that merely looks like one (necessary-but-not-sufficient; stated limits in its doc comment). |

**Mutating primitives (all consumed only by `internal/executor`'s
resumption/drift-collapse mechanics behind fault-injectable seams):**

| Symbol | Purpose |
|:-------|:--------|
| `CommitNoEdit(workdir)` | Completes an in-progress, fully staged merge (`git commit --no-edit`) — the `--resolve-merge` exact-binding completion. |
| `CommitTreeMerge(workdir, tree, p1, p2, msg)` | Creates an unreferenced merge commit object for drift-collapse. Signing-aware (final-review S1-1): `git commit-tree` does not honor `commit.gpgsign`, so this consults the effective signing config, passes `-S`, and fails CLOSED when signing is configured but unavailable. |
| `UpdateRef(workdir, ref, sha)` / `ResetSoft(workdir, target)` | Move a ref / branch tip onto the collapse result. |
| `recordMergeSourceMarker` (unexported; `MergeSourceMarkerRef(source)` names the ref) | Writes the merge-start marker ref `MergeInto`/`MergeBranch` record so resumption can corroborate WHICH source a preserved merge belongs to. |

### Prospective-snapshot / write-ahead materialization primitives (spec 128 Bead 6, `internal/gitutil/materialize.go`)

The eight `Executor` interface methods `internal/complete` calls to
implement the #186 gate-before-mutate reorder (workflow domain, ADR-0041
§1 amendment) — no new `internal/gitutil` import crosses the ADR-0030
boundary:

| Symbol | Purpose |
|:-------|:--------|
| `SnapshotWorktreeTree(wtPath, exclude)` | Builds candidate tree `T` from wtPath's prospective content (tracked+untracked+deletions) via a TEMPORARY index seeded from HEAD first, so an excluded path (`.beads/issues.jsonl`) survives unchanged in `T` rather than being dropped. Exclusions use `:(exclude,glob)` pathspecs so a single `*` never matches `/`, agreeing with the tool-artifact matcher. Touches no real index/ref/worktree state. |
| `ChangedFilesTree(workdir, base, treeOID)` | Diffs a committed ref against a bare tree OID, `-C workdir` — the tree-vs-tree leg the doc-sync/ADR-divergence gates measure `base..T` with. Uses `--no-renames --name-only -z` and preserves exact filename bytes. |
| `MaterializeStageCommit(wtPath, tree, parent, stage, subject)` | Builds a commit via plumbing (`git commit-tree`, no hooks) carrying the pinned `Mindspec-Stage` trailer (`MindspecStageTrailerKey`; `StageMaterialization`/`StageArtifactSync`) — read back on re-entry instead of inferred from a tree diff. |
| `PublishStageMarker(beadID, oid, expectedOld)` / `ReadStageMarker(beadID)` / `ClearStageMarker(beadID, expectedOID)` | The write-ahead marker protocol at `refs/mindspec/materialized/<bead-id>`, all via per-ref compare-and-swap: publish before either stage's branch advances (CREATE semantics when `expectedOld == ""`), read to discriminate a resumed run, clear on the terminal step only against the OID this invocation owns. |
| `AdvanceBranchExpectedOld(branch, newSHA, expectedOld)` | CAS branch-ref advance a concurrent mover cannot silently clobber. |
| `ResetIndexToHead(wtPath)` | Index-only `reset --mixed HEAD` refreshing the real index to the just-advanced tip without touching worktree files. |

Together: `M` builds candidate commit `C` from `T`; `R` resets the index to
`C`; `S` re-classifies the exact delta about to be committed (any
non-artifact path outside the named set REFUSES here, before commit `D` is
built) then builds `D`. Normal and merge-only completion use the same exact
path reader. `G` is the pre-existing preserved-merge machinery (unchanged); `T` clears the marker on both completion paths. `MockExecutor`
stubs all eight with configurable results defaulting to zero values, so a
pre-existing test that never configures them exercises the
nothing-to-materialize (both stages elide) path unchanged.

### bd stderr passthrough content (spec 128 R6.4/AC-11, `internal/bead/bdcli.go`)

`ReadyJSON` also captures stderr on success. A `Showing N of M` notice refuses the read with `bd truncated the ready set (<escaped notice>) although mindspec requested no cap`, followed by `recovery: bd ready -n 0 --json`. Benign stderr leaves the JSON rows intact (spec 129 R2).

| Symbol | Purpose |
|:-------|:--------|
| `wrapBDError(err)` | Decorates a failed bd invocation so its captured `exec.ExitError.Stderr` becomes part of the returned error's rendered text (previously discarded by every `%w`-wrapping caller — a stale-binary schema error surfaced as a bare "exit status 1"). |
| `bdStderrExcerptLineCap` (20) | Bounds the surfaced excerpt for a pathological/hostile bd; legitimate bd/Dolt diagnostics are one to a handful of lines. |

This is the CONTENT half of AC-11 only — non-exit errors and whitespace-only
stderr pass through unchanged. The workflow domain's `internal/next`
applies the per-line `termsafe.Escape` RENDERING half (ADR-0042) before any
of this text reaches a terminal, since raw bd stderr is agent-writable/
hostile-adjacent.

## Consumed Interfaces

- **core**: `workspace.FindRoot()` for locating the repository root
- **beads**: `bead.WorktreeList()`, `bead.WorktreeRemove()` for worktree operations via bd CLI

## Implementations

| Type | Package | Purpose |
|:-----|:--------|:--------|
| `MindspecExecutor` | `internal/executor/mindspec_executor.go` | Production: real git+worktree operations |
| `MockExecutor` | `internal/executor/mock.go` | Testing: records calls, returns configured errors |

## Readiness advisory metadata (`internal/bead`, spec 124)

`bead.PlanBeadIndex(epicID, id string) (n int, ok bool)` (`planbead.go`,
spec 129) is the shared form predicate: exactly `<epicID>.<N>`, one
positive decimal segment with no leading zero. It checks form; workflow
callers separately verify lineage and positional plan mapping.

`internal/bead` names the two dedicated bd metadata keys spec 124's
readiness gate writes — advisory audit annotations only (ADR-0023: bd/
Dolt stays the single lifecycle-state authority; these are never
lifecycle state, and no mechanical readiness signal ever reads them —
the spec 124 R8e/AC-12 layer boundary holds by construction):

| Symbol | Purpose |
|:-------|:--------|
| `MetaKeyReadinessOverride` (`"mindspec_readiness_override"`) | Advisory schema-v2 marker: `{schema: 2, signals, fingerprints, overridden, evidence: {path, sha256, bytes}}`. Signals name the deliberately bypassed MF failures; fingerprints are sorted, unique SHA-256 digests of their canonical failure records. Evidence stores its path, hash and byte count, never its text; prefer a repository-relative evidence path. |
| `MetaKeyReadinessAttempt` (`"mindspec_readiness_attempt"`) | The append-only readiness-attempt record written by `mindspec bead clarify`: the original ordinal-keyed NOT-READY report plus span-grounded clarification entries. |
| `WriteAttemptRecord(beadID, AttemptRecord)` (`clarify.go`) | The ONLY writer of the attempt key — exactly one `MergeMetadata` write per bead, ever. Refuses fail-closed (zero write) on: a malformed bead ID; an EXISTING attempt record (the categorical, restart-proof R8d cap); an empty report or non-positive/duplicate ordinals; a clarification citing an ordinal absent from the report; an empty `span` (presence check only — whether the span SUPPORTS the answer is the re-dispatched Phase-0 subagent's judgment, never verified here). No update/finalize API exists (R8e derive-don't-write): the terminal READY/escalated disposition is derived from the re-dispatch outcome. |

`ParseOverrideMarker(raw any) (OverrideMarker, MarkerValidity)` validates
the closed schema: non-empty unique MF-1..MF-4 signals, exactly one non-empty
sorted unique 64-hex fingerprint list per signal, RFC-3339 `overridden`,
non-empty evidence path, 64-hex evidence hash, and 1..65536 evidence bytes.
Unknown keys or inconsistent fields are MALFORMED. The prior
`{signals, overridden}` shape without a schema is LEGACY; neither grants
coverage. `ReadOverrideMarker` uses `GetMetadata`, distinguishing a missing
key from a metadata read error. `NewOverrideMarkerV2` builds and validates
writer input with this same contract. Marker integrity is shape and
self-consistency only; metadata is agent-writable and unauthenticated.

`readiness.ApplyOverride` consumes marker data supplied by the command;
`EvaluateReadiness` never reads it. Current failure digests must be a subset
of recorded fingerprints, and indeterminate records never cover. Growth
uncovers and shrinkage stays covered. This read-back authorizes dispatch
ingress only; a claim still requires fresh scoped flags and evidence.

`AttemptRecord` is `{report: [{ordinal, signal, reason}], clarifications:
[{ordinal, reason, answer, span}]}` — the record carries the FULL
original report so a later reader (`bd show`, the dispatch ingress, an
auditor) never needs the long-gone subagent transcript. `internal/bead`
itself never interprets the values under either key; it only names them
so every writer/reader shares one literal definition.

## Merge-conflict handling — never-abort (spec 127 R5(d); supersedes spec 092 Reqs 13–15, 18 here)

**Spec 127 inverted this section's design.** Spec 092 had the executor
detect and unwind an in-progress merge (`abortMergeState` →
`gitutil.AbortMerge`) before reporting a guard failure. That unconditional
abort is exactly the destruction mechanism spec 127's E-r5-1 lab evidence
convicted — it discards an operator's staged hand-resolution — and the
shipped design is the opposite:

- **`abortMergeState` no longer exists.** No product path aborts a fresh
  conflict, and no product path performs a target checkout while
  `MERGE_HEAD` exists in that worktree. `gitutil.AbortMerge`
  (`gitops.go`) remains exported with ZERO production callers — the
  never-abort property is currently enforced only by that absence, not
  by an assertion that it persists (recorded final-review residual). Do
  not reintroduce a caller; the executor is NOT supposed to use it.
- **Conflicts stop in place.** A conflicted lifecycle merge is preserved
  exactly as git left it. The structured failures
  (`beadToSpecConflictFailure`, `directMergeConflictFailure`) name the
  conflicted files and end with the `--resolve-merge` re-entry
  invocation of the owning verb (`mindspec complete --resolve-merge` /
  `mindspec impl approve --resolve-merge`) plus pinned per-outcome
  resolution steps whose `git add` operands equal the emitter-computed
  conflicted set — never a raw `git merge` line (the R5(d) constructor
  conversion; the `internal/lint` scan REDs a raw merge line here).
- **Re-entry resumes the SAME merge** via `resumeAwareMerge`
  (`internal/executor/merge_resumption.go`):
  `classifyPreservedMergeBinding` gates resumption as exact / drifted /
  foreign against the expected source (merge-subject naming plus the
  `MergeSourceMarkerRef` merge-start marker); exact completes the
  preserved merge (`gitutil.CommitNoEdit` — no checkout, no abort, no
  new merge); drifted incorporates source drift via the drift-collapse
  mechanics (`CommitTreeMerge` + `ResetSoft`/`UpdateRef`, signing-aware);
  foreign or indeterminate refuses fail-closed. A plain no-flag re-run
  over a resolved index refuses WITHOUT aborting and the staged
  resolution survives byte-for-byte; `--resolve-merge` is required to
  complete someone's staged resolution deliberately.
- `internal/bead.MergeMetadata` error text still never quotes a raw
  `bd update --metadata` line (spec 092 Req 19 / HC-5 — unchanged, and
  guarded by AC-9(iii)).

The R4 work-destruction preflight in front of every merge producer, and
the full resumption state machine, are described in this domain's
architecture doc, § Merge safety layer (spec 127).

### Deferral reads and rename paths

- `internal/bead.CheckDeferral` reads status, description, parent chains and `discovered-from` dependencies through `bd show`. It checks that the follow-up exists, stays open and remains outside the owning epic. The defer verb, completion and implementation approval use the same checks. Each compares path-redacted finding text with the path-redacted description. A missing edge and missing finding text are reported together as a `DeferralRequirementsError`, whose `Recovery` starts with the exact `bd dep add` command.
- `DeferralRequirementsError.MessageLines()` returns the message as structural lines: one header line, one line per missing requirement, and one value per absent finding. A terminal formatter escapes each value and keeps the list structure. The verify step of `mindspec submit` prints these lines for a deferred finding.
- `ChangedFiles` accepts optional `ChangedFilesOptions{NoRenames: true}`. This option lists both sides of a rename. Rebind checks and records use this option. Committed ranges return git's quoted paths by default, also with `NoRenames` alone.
- `ChangedFilesOptions{ExactPaths: true}` selects `--no-renames --name-only -z` for committed ranges. Doc-sync and ADR divergence use this option. Working-tree reads use the same path rules. These reads list both rename endpoints and preserve exact filename bytes. Domain enumeration through `TreeDirsAtRef` also preserves exact name bytes with NUL separators.

## Finalization preflight

`PreflightFinalizeMerges` checks layout and work destruction for each pending
bead-to-spec merge in the lifecycle allow-set. It also checks spec-to-main when
`hasRemote` is false. It uses the finalizer's candidate helper and writes no state.
It also checks for existing naming merges through `gitutil.FindNamingMerges`,
the shared implementation of `lifecycle.FindNamingMerges`. A moved bead tip
refuses with the follow-up recovery from `complete`. The finalizer checks all
candidates before its first write and repeats the check at each live merge.
The executor repeats both guards at each live merge with the current tips.

`PushProbe` tests the `PushBranch` remote and refspec with
`git push --dry-run --no-verify` and `GIT_TERMINAL_PROMPT=0`. Only a failed probe
refuses. An HTTP(S) authentication failure adds a credential-helper hint.
A file remote needs no credential helper. The real push still runs its hooks.

`gitutil.RemoteConfigured() (bool, error)` reads `git remote` in the process cwd.
A failed read returns `(false, err)`. `lifecycle.RemoteConfigured` exposes this
query to the workflow layer. `gitutil.HasRemote` retains its bool-only contract
for its other callers. `lifecycle.HasRemote` has no production caller left.
Approval makes one decision and passes it to `FinalizeEpic`:
true selects push; false selects local merge. Finalization does not probe again.

## Landing-tree ownership inputs

| Symbol | Purpose |
|:-------|:--------|
| `gitutil.MergeTreeLanding(workdir, base, ours, theirs)` | Runs `git merge-tree --write-tree --name-only -z --merge-base=<base>`. Returns the tree and raw conflicted paths on exit 0 or 1. Other failures return an error. It changes no ref, index, or worktree. |
| `Executor.LandingTree(workdir, base, specTip, beadRef)` | Previews the bead content into the spec tip. A bare candidate tree is wrapped in an unreferenced commit for the merge. During a preserved merge in `workdir`, returns the resolved index tree instead. Unmerged entries refuse. `MockExecutor` records the call and supports a result, conflict list, error, or function. |
| `executor.IsPreservedMergeError(err)` | Identifies a preserved-merge refusal, including a wrapped refusal. |
| `executor.PreservedMergeReentryRefusal(err, expectedSource, reentryHint)` | Uses the refusal's worktree to render the unresolved `resumeAwareMerge` refusal. Checks source binding first. Returns the foreign or indeterminate refusal when binding fails, or the edit, stage, and re-run steps for the bound conflict. It changes no merge, ref, index entry, or worktree file. |
| `gitutil.LandingIndexTree(workdir)` | Runs `git write-tree` on the real index. Returns an unreferenced tree. Unmerged entries refuse. It can update the index cache-tree extension. Staged entries do not change. |

The workflow layer passes the spec worktree as `workdir` when it exists.
Source conflicts retain a preview tree with clean ownership manifests.
Ownership conflicts return their path list for the caller's path decision.

## Finalize resume interfaces

- `FinalizeStageError{Stage, Err}` preserves the inner error and identifies the
  failed stage. `Unwrap` keeps error matching available.
- `SetFinalizeStepHookForTest(fn)` installs a stage fault hook and returns its
  restore function. Tests must restore it. The production hook is nil.
- `ResumeFinalizedEpic(epicID, specID, lifecycleChildren, hasRemote)` requires a
  closed epic and stored `done` phase at the workflow boundary. It checks the
  final publication tip and every lifecycle child's landed binding against the
  target. It returns an error before cleanup when evidence is absent or unreadable.
- `FetchFinalizeTarget(workdir, branch)` fetches an exact origin head into a unique
  temporary ref. It returns the commit SHA and a release function. The caller
  holds the ref through the ancestry checks and then releases it.

`mindspec_finalize_tip` records the spec tip after export and all auto-merges.
Every finalize run overwrites it before publication. `mindspec_pre_finalize_tip`
keeps the routing checkpoint. `mindspec_finalize_branch` records use of the
protected-main carrier so a retry can finish that carrier after local spec-branch
deletion. The carrier reuses its local branch and skips an unchanged remote tip.
A changed tip uses a lease pinned to the remote head read just before the push.

`RemoteHeadSHA`, `PushBranch`, and `DeleteBranch` accept an optional working
directory. Resume reads, pushes, and branch removals use the explicit repo root.
A stale worktree row for an absent bead branch requires the recorded publication
tip and that bead's binding in the spec history before finalization can continue.

`FinalizeEpic` checks every scoped bead worktree and the spec worktree after
publication and its hooks, before forced removal of those worktrees. `ResumeFinalizedEpic` runs
the same check on all remaining worktrees before its first removal. A dirty
worktree, a failed status read, or a worktree inspection error returns
`FinalizeStageError` at `cleanup`. No worktree or branch is removed. The caller
prints the epic state and the pending-work recovery. An absent worktree can
continue through the remaining cleanup.

The temporary finalization worktree has its own removal check. It runs after
commit and push hooks, including failed publication attempts, and before removal
of a leftover checkout on retry. The check first confirms that the path is a
registered worktree of this repository. An unregistered directory stays in place.
Move that directory to a safe path, then retry approval.

Status reads disable rename and copy detection before artifact checks.
Tool artifacts, including the regenerated `.beads/issues.jsonl` tracker export,
are exempt in this temporary checkout. Other pending changes or a status or stat
read error stop removal. A registration read error also stops removal. The pending
file, worktree, and carrier branch remain. The error gives an approval retry
command. Preserve the changes at a safe path. Leave the worktree clean and
readable, then retry approval.

An export or artifact-commit failure in the spec worktree or a pending bead
returns `FinalizeStageError` before publication or cleanup. Its recovery is
`mindspec impl approve <spec>`. The caller adds the epic state line. The pending
file, worktree, and branch remain for a retry. An absent spec worktree has no
artifact commit to run. An absent pending bead worktree also has no artifact
commit to run; its branch can still merge through the spec worktree.

`internal/mergefollowup` builds the moved-tip refusal and follow-up commands for
both completion and finalization. It reads no state and executes no commands.

## Separate bead merge, publication, and cleanup

`Executor.TreeSHA(workdir, ref)` returns the exact gated tree identity.
`Executor.ResolutionPaths(workdir, commit)` returns paths changed by the resolution.
These methods run no completion gate and make no new merge.
`PublishBeadClose` omits an absent export when the index does not track it.
A remaining worktree keeps its checked-out branch and emits a cleanup command.

`Executor.MergeBead` keeps the layout guard, live work-destruction
preflight, and preserved-merge dispatch. It makes no binding or cleanup
write. `MergeBeadOptions.Closed` selects the re-entry command. For a closed
child of the spec epic, the workflow sets `Closed: true`. The executor then
omits `--merge-only` from every re-entry hint. `MergeBeadOptions.MergeOnly`
selects merge-only recovery. Normal completion uses the pre-close merge route.
All modes leave binding and cleanup to the caller. The workflow returns
executor refusals with final recovery lines unchanged.
Other merge guard failures keep their recovery.

`FirstParentMerges` returns full commit identities. `CompletionState`
reads the merge head, staged paths, and a full-SHA commit range.
The workflow layer selects the naming merge and decides whether to close.

`PublishBeadClose` exports the tracker in the spec worktree and commits
only the paths it is given. The caller includes the export path.
It exports only when the paths include the export, and empty paths commit
nothing. `BeadsExportPublished` tells the caller whether the checkout
publishes the export: a tracked export, or an untracked export that is not
ignored, is published. An untracked, ignored export is not; the beads
database is the store of record, so the close commits only the panel
ledgers, and the other export-and-commit steps skip the export.
`CleanupBead` checks ancestry and reads bead user changes immediately before
forced removal. `CompleteBead` uses the same check after its commits and merge
hooks. Tool artifacts stay exempt. The exemption preserves decoded filename
whitespace. A lookalike path is user work.
Status reads disable rename and copy detection.
New user changes or a status or stat read
error refuse with a completion retry command. A worktree list read error also
refuses before the executor can remove a checkout by name. The pending file, worktree, and
branch remain. A removal error also refuses. A retry finishes the remaining work. `MockExecutor` exposes the
same methods and records calls.

## bd types and sandbox

`bead.EnsureBeadsConfig` adds `gate` and `step` to `types.custom`.
It keeps all existing type members, including when force is set.
It leaves keys outside the required set unchanged.
`bead.CustomTypes` reads the configured members.
Doctor reports each missing required member.
Plain `mindspec setup` adds missing members in an existing Beads repository.
The harness applies these settings after sandbox initialization.
`bead.RunBDAt` runs a command in the specified repository without a process directory change.


## Sandbox tracker records

Lifecycle scenarios use a local tracker fake with complete records.
The fake keeps metadata, child links, blocking links, and status changes.
A plan approval test checks the pinned enrolment marker.
Sandbox configuration includes the required step type.

### Remaining artifact commits

The workflow passes `FinalizeArtifactPolicy` for an enrolled spec, with its spec directory, accepted subject, and recorded panel directories.
Before any finalization write, the executor checks pending paths in the spec and lifecycle bead worktrees.
It repeats the check before each artifact commit. Allowed paths are the spec's own directory,
repository-relative panel directories recorded for this spec's bead and final gates, and `.beads/issues.jsonl`.
Other pending paths refuse with a recovery to commit through the normal workflow and run a new review round,
or move the changes out. Before publication, the executor checks that the tree differs from the accepted subject
only in allowed paths. A pre-kernel spec keeps the existing whole-worktree artifact commit behavior.
Before the spec artifact export or staging, all specs refuse a pending file with a symlink component.
The refusal preserves pending files, index and branch tips, and requires committing or moving the symlink before retrying.
