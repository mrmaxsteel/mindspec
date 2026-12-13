# Workflow Domain — Runbook

## Common Operations

### Onboard a greenfield repo (spec 123)

In an empty directory, the first-run verbs now compose in any order:

```bash
git init .
mindspec init                      # scaffolds .mindspec/, context-map.md skeleton,
                                   # neutral AGENTS.md, and gitignores the runtime files
mindspec domain add alpha          # scaffolds the domain AND its context-map entry
mindspec adr create "First decision" --domain alpha   # writes ADR-0001-first-decision.md
mindspec setup codex               # refreshes the managed AGENTS.md block; also
                                   # ensures the runtime gitignore entries
mindspec doctor                    # green on the governed lanes; four advisory Warns
                                   # + a Beads [MISSING] line remain (see below)
```

- On this untouched greenfield state doctor reports FOUR Warns plus one
  Missing — none of them structural failures on the lanes spec 123
  governs (context-map, gitignore, scaffolding):
  - `missing-models` and `missing-commands` are the two Warns spec 123
    DESIGNED as ZFC nudges (and what its AC-1/AC-19 assertions scope
    to): run `mindspec models populate` (declare the per-phase
    protocol) and `mindspec commands populate` (declare this repo's
    real build/test — the framework never guesses; while unset, the
    managed AGENTS.md "Build & Test" section is omitted entirely).
  - Two further pre-existing advisory Warns also appear because the
    fresh scaffold hasn't been populated yet: `dead-manifest` (the
    scaffolded `OWNERSHIP.yaml` paths glob is empty — run
    `mindspec ownership populate alpha`) and `missing-source-globs`
    (doc-sync is classifying source with the built-in default — run
    `mindspec source populate`).
  - `Beads: [MISSING]` (".beads/ directory not found — run
    `beads init`"). Warns never fail doctor, so this Missing line is
    the only reason the untouched sequence exits non-zero.
- Recovering a pre-123 partial state (`domains/<name>/` present but no
  context-map entry, or missing standard files): re-run
  `mindspec domain add <name>` — it backfills whatever is missing and
  never overwrites existing files. `mindspec doctor` names each
  unmapped domain with exactly that recovery line.
- A runtime file reported "not gitignored" by doctor: `mindspec doctor
  --fix` appends the entry; a TRACKED runtime file is the worse state
  and gets the existing untrack `--fix`.

### Start a New Spec

Use `/spec-init` or create manually:
```
.mindspec/specs/<NNN-slug>/
  spec.md
  context-pack.md (placeholder)
```

### Approve a Spec

1. Verify all acceptance criteria are defined and measurable
2. Verify impacted domains and ADR touchpoints are declared
3. Verify all open questions are resolved
4. Use `/spec-approve` or update the spec's Approval section to `Status: APPROVED`

### Create Implementation Plan

1. Review accepted ADRs for impacted domains
2. Review domain docs (overview, architecture, interfaces)
3. Check Context Map for neighbor contracts
4. Decompose spec into bounded implementation beads
5. Use `/plan-approve` when ready

### Execute an Implementation Bead

1. Claim via `mindspec next` — the mechanical readiness floor (MF-1..MF-4)
   is evaluated BEFORE the claim; a NOT-READY refusal mutates nothing
   (spec 124). `mindspec bead ready-check <bead-id>` prints the same
   per-signal report standalone at any time (pure read).
2. Create worktree: `worktree-<bead-id>`
3. Load context pack for the bead
4. Dispatch via `/ms-bead-impl` — its ingress re-runs `ready-check` on
   every dispatch path, and the staged prompt's Phase 0 has the subagent
   judge the semantic signals (SR-1..SR-5) before any edit
5. Implement within the bead's scope
6. Capture proof (test outputs, command results)
7. Update documentation
8. Close bead with evidence

### Triage a NOT-READY bead (spec 124 R5/R8)

A subagent return whose first line is `NOT READY: <bead-id>` is a
pre-damage refusal, not an implementation failure: no panel round is
consumed. It does not add an implementation failure. It
never routes to `/ms-bead-fix`, and the worktree is intact (zero
commits). Choose exactly one disposition:

1. **ACCEPT (default)** — halt the bead, surface the ordinal-numbered
   report, revise the plan/spec section the reasons quote, re-dispatch
   via `/ms-bead-impl`.
2. **Clarify (once per bead, ever)** — author the reason-keyed record
   (each entry: ordinal, verbatim reason, concrete answer, authoritative
   source span) and write it:
   ```bash
   mindspec bead clarify <bead-id> --file <record.json>
   ```
   then re-dispatch; the ingress pairs each original reason with its
   clarification for the fresh Phase-0 judgment. The cap is categorical
   and restart-proof — a second `bead clarify` on the same bead is
   refused by the verb; the next NOT READY must ACCEPT.

A clarification can only DISAMBIGUATE existing spec/plan/landed-code
authority — when no span supports the answer, ACCEPT is correct, not
clarify. For a known-acceptable MECHANICAL fail, the lever is
`mindspec next --allow-not-ready=<ids> --evidence <path>` (recorded override marker), never
`bead clarify` — the two are not interchangeable.

### Handle ADR Divergence

1. Stop work immediately
2. Identify the ADR and nature of divergence
3. Present options to user: continue-as-is vs propose new ADR
4. If user approves divergence: create superseding ADR
5. Resume only after new ADR is accepted

## Troubleshooting

### Mode Confusion

Check current mode with `/spec-status`. If unclear:
- No approved spec? You're in Spec Mode.
- Approved spec but no approved plan? You're in Plan Mode.
- Both approved + active bead? You're in Implementation Mode.

### Missing or stale landed-binding on a merged bead (spec 125)

For an off-first-parent candidate (spec 129), the reachable reader names
the merge and asks for `mindspec reattest <bead-id>`; it does not accept a
binding or panel alone. Reattest requires exactly one admitted source-named
merge, no contradictory surviving bead tip, and content not reverted or
cleanly removed at the current spec tip. Git/metadata read errors refuse.
Registrations are advisory: outside-history or locally absent SHAs change
printed output, never the binding tuple or exit status. Missing objects
print `(not determinable locally)`; inspect the printed checkout roots
when a review appears in one checkout only.

Acceptance writes a valid audited tuple with the binding. Subsequent
read-back rechecks current git safety and requires audit == binding ==
candidate; an old audit left after a binding rewrite grants nothing. A
same-tuple re-run is a no-op only with a valid audit. This recovery does
not make the first-parent-only merged-unclosed close path accept fallback
merges. If fallback reattest refuses, the dependent's audited forward
exit is `mindspec next <dependent> --allow-not-ready=MF-3 --evidence <path-to-justification>`;
q9ea attested-restore cannot resolve a fallback refusal.

Symptom: `FindLandedMerge`-backed surfaces (`complete`'s
merged-unclosed reconcile, `doctor`, `next`) refuse to identify a bead
that you know merged — typically a pre-125 bead (the fleet state spec
125 fixed forward: the old exact-subject scan missed every
conflict-recovery merge and silently swallowed the miss) or a
hand-crafted operator merge.

Recovery: `mindspec reattest <bead-id>`. It derives the binding from an
independent exact-second-parent git scan of the spec branch (resolved
from the bead's epic linkage; pass `--spec-branch spec/<id>` only when
the linkage is underivable) and writes the scan-derived SHAs plus a
`mindspec_landed_reattest_*` audit record — inspect with
`bd show <bead-id> --json`. Ambiguity, a contradictory tip, or reverted
content refuses and writes nothing.

When neither merge scan finds a candidate, reattest checks the bead's full
work range. `ancestor-without-naming-merge` means the changes are present,
but no merge names the prerequisite. A re-merge cannot help. A person must
verify the work before using the printed override for each open dependent:
`mindspec next <dependent> --allow-not-ready=MF-3 --evidence <file>`.
With no dependent, it prints `mindspec doctor`. Doctor names the prerequisite
at Warn and makes no automatic fix.

`no-owned-exact-merge` with a history line means the tool cannot show that
the changes remain present. An unknown base or another bead's exact tip
also gets no override recommendation. An absent branch, a non-ancestor tip,
or an empty range makes no history claim. The attested restore exit
requires a person to verify the merge and its diff first. Only then restore
the bead branch at the verified second parent. Re-run reattest after the
restore. An anonymous merge cannot provide ownership by itself.

Also: if `mindspec complete` refuses with "has landed … but the
landed-merge commit could not be located by identity", that is the spec
125 loud-miss guard — cleanup was suppressed and the bead branch
survives; re-run the lifecycle command after addressing the named
cause rather than deleting the branch.

### Lifecycle-verb behaviour changes an operator will notice (spec 127)

Four operator-visible changes shipped with spec 127 (bd `mindspec-jax8`'s
enumeration):

1. **`mindspec plan approve` now has THREE outcomes where docs used to
   describe one** (R3a/AC-4): it proceeds when the spec branch exists;
   it REFUSES — naming the `mindspec impl adopt` path — when the branch
   is positively missing (previously a raw merge-base error); and it
   refuses DISTINCTLY when branch existence is INDETERMINATE (a git
   evidence error is never folded into "absent"). See the merge-safety
   operator guide (`project-docs/user/guides/merge-safety.md`) for the
   adopt flow itself.
2. **The closed-child `bd delete <id> --force` hint is gone in
   practice** (R3c/AC-6): the deletion hint is now gated on POSITIVE
   merge provenance and, as shipped, is UNREACHABLE in production —
   every closed child with zero merge candidates gets an inspect-first
   recovery (inspect, verify, then delete BY HAND if warranted), never a
   pasteable force-delete. If you previously saw a delete hint on a
   supersede-crash retry, this is why you now see inspection steps.
   bd `mindspec-nixq` tracks restoring a positive producer for the hint.
3. **Every lifecycle merge is preflighted for work destruction**
   (R4): `complete` and `impl approve` refuse — before any mutation —
   when the merge would net-delete target content the branch never
   authored (superseded / stale-deletion outcomes) or when evidence
   cannot be computed. The audited override is
   `--allow-net-deletion "<reason>"`, recorded on durable metadata AND
   in the escape-hatch friction registry, so repeated use is visible to
   friction reporting (like `--allow-doc-skew`). A conflicted merge is
   now PRESERVED in place, never aborted; the refusal names the
   `--resolve-merge` re-entry (execution domain architecture doc,
   § Merge safety layer).
4. **Destructive-command guidance is mechanically policed** (R5/AC-11):
   a 17-family destructive-command classifier floor (`internal/guard`)
   plus a repo-wide `internal/lint` scan ensure no lifecycle diagnostic,
   recovery line, or shipped guidance file emits a destructive command
   outside the evidence-carrying constructor or a rationale-carrying
   registry entry. The one legitimate `bd delete <id> --force` emission
   is constructor-routed from a single source of truth shared by both
   `internal/approve/plan.go` emitters.

### Lifecycle-verb behaviour changes an operator will notice (spec 128)

1. **Retry after a content gate refusal.** Fix the affected docs, then run
   `mindspec complete` again. To defer doc updates, use
   `--allow-doc-skew "<reason>" --doc-owner <open-bead>`. The owner must be
   another open bead in the same epic. It must update the deferred docs.
   If the change has no doc impact, use
   `--no-doc-impact "<domain>: <reason>"` instead. Repeat it for each domain.
   Use `--override-adr "<reason>"` to record an architecture exception.
   The content gates run in order. A retry can reveal another gate refusal.
   A refusal leaves the reviewed bead tip unchanged.
   For merge conflicts and close failures, follow the recovery in the refusal.
   See `project-docs/user/guides/merge-safety.md` for these recovery paths.
   The artifact check also runs in merge-only mode. It disables rename
   detection and keeps exact filename bytes. A user path stops completion
   before the artifact commit.
2. **`mindspec repair phase` now refuses a backward move by default**
   (R3.3): moving an epic's stored phase backward in lifecycle order
   (`spec < plan < implement < review < done`) requires
   `--force-backward "<reason>"`; the forced success line names the
   recorded reason. A stuck lock (`.mindspec/phase.lock`) refusal is a
   genuine concurrent writer, not a stale file — see the core domain
   runbook.
3. **A replayed `mindspec spec approve` no longer regresses phase** (R3.6,
   #248-class): re-running `spec approve` against an epic already past
   `plan` leaves the stored phase unchanged and reports a no-op rather
   than silently backfilling `plan` over `implement`/`review`/`done`.
4. **`mindspec next --spec <id>` never silently widens scope** (R6.7,
   AC-15): an explicit `--spec` whose epic can't be resolved (a genuinely
   nonexistent spec, a not-yet-approved draft, or a real discovery
   failure) now refuses naming the cause instead of falling back to the
   global unscoped `bd ready` query.
5. **`mindspec next`'s selection is deterministic and every drop is
   loud** (R6, #187/#146): `--pick N` behaves identically on the claim and
   `--emit-only` paths for the same ready set; a spec-title filter that
   excludes ready beads always prints the excluded count and reason —
   "No ready work found" never means "some were excluded and I didn't
   tell you." A failing `bd` shell-out's stderr now surfaces in
   mindspec's own error text (escaped, never raw).
6. **`mindspec next`'s dirty-tree guard on a worktree-creating claim no
   longer blocks on unrelated user dirt** (R5, #179): the guard now
   blocks only on the claim's actual derived entanglement — an
   entry-absent `.gitignore` at the claim anchor, or (when recording is
   enabled) the target spec's recording paths — and names every other
   dirty path on stderr instead of silently ignoring it ("note: claiming
   despite unrelated dirty path(s) this claim does not touch..."); every
   other verb's dirty-tree guard is unaffected.

## Maintenance Notes

- **2026-07-02 (spec 107 wave 1):** The hidden `spec init` alias
  (`cmd/mindspec/spec_init.go`) was de-duplicated to reuse `specCreateCmd.RunE`
  instead of carrying a byte-identical copy of the create flow, so future
  `spec create` changes propagate to the alias automatically. Behavior of
  `mindspec spec init` is unchanged; the alias still registers its own `--title`
  flag.
- **2026-07-02 (spec 108 wave 2, Bead 4):** `mindspec doctor`'s dead-manifest
  check (`internal/doctor/ownership.go`) now walks the workspace tree **once per
  ownership check** instead of once per domain. A single enumeration collects the
  live file list (still skipping `.git/`, `.worktrees/`, and `.beads/`, V2-6), and
  every domain's `paths:` globs are tested against that cached list. The walk is
  routed through the package-level `walkWorkspaceFn` seam so a test can count its
  invocations. Doctor output is unchanged: the same dead-manifest Warn/pass result
  per domain, just fewer directory walks on the `doctor` hot path.
- **2026-07-09 (spec 110 Bead 5):** The panel operator procedure is now
  mechanized behind `mindspec panel create|verify|tally` (spec 110 Bead 4) — a
  thin CLI layer over `internal/panel`'s single-home writer + `PanelGateDecision`.
  `/ms-panel-run` Step 0 registers (or re-panels) with one `panel create` call
  instead of a hand-typed `panel.json` schema and a skill-re-authored
  verdict-JSON template; `/ms-panel-tally` renders its decision and the
  aggregated `concrete_changes_required` with one `panel tally` call instead of
  a hand-tabulated decision matrix. The judgment sections both skills retain —
  `/ms-panel-run`'s **Launch the panel**, **Codex failure detection**,
  **Working directory matters**, **Slot lens defaults**, and
  **Anti-patterns**; `/ms-panel-tally`'s **Artifact gates** (the HARD-vs-soft `hard_block`
  judgment), **Consolidate** (semantic dedup + criticality ranking), and
  halt-recovery/escape-hatch procedure — are unchanged: the verbs mechanize the
  decision function and the artifact registration, not the human judgment
  layered on top of them.
- **2026-07-09 (spec 111 Bead 3):** The panel operator procedure now selects
  its runner via the spec 109 `runner:` config key (`mindspec config show`),
  read by `/ms-panel-run`'s new **Runner dispatch** section:
  `claude-code-workflow` composes the slot lenses (§ Slot lens defaults, the
  retained judgment step) and invokes the `/ms-panel` workflow (spec 111 Bead 2)
  **once** with the resolved `{slug, spec, target, bead_id?, round, lenses[],
  mix, claude_sub_on_quota}` (the latter resolved from config
  `panel.substitution.claude_sub_on_quota`, spec 109, the same way `mix` is
  resolved from `panel:` — the workflow cannot read config itself and
  fail-closes an omitted flag to `false`), letting the workflow's own
  registration + fan-out + verify/tally-return mechanics stand in for the
  manual **Launch the panel**, **Codex failure detection**, and **Working
  directory matters** sections (those sections are labelled
  `claude-code-skills` path only and superseded, not deleted, for the
  workflow path); `claude-code-skills` retains the hand-driven launch path
  unchanged as the default runner; `external` is a documented out-of-scope stub
  (human/skills-path per ADR-0040 degraded modes). `/ms-panel-tally` gained a
  matching note: on the workflow path the per-slot table and decision arrive
  pre-rendered in the workflow result, so its own job narrows to the Artifact
  gates Allow-screen, consolidation, and the merge terminal. Judgment sections
  in both skills — Slot lens defaults, Consolidate, Artifact gates, After a
  halt — recovery, and Escape hatch — are retained unchanged on both paths.
- **2026-07-18 (spec 119 Bead 5):** `mindspec complete` now emits an
  ADVISORY, non-fatal `WARN bead-scope: ...` (exit code unchanged) when a
  bead's changed files touch a domain OTHER than the domain(s) attributed
  to the bead's own declared `file_paths` scope (Bead 4's
  `work_chunks[].key_file_paths` metadata), while that file's domain is
  still one of the spec's Impacted Domains
  (`internal/complete/bead_scope.go`). It is a pure signal for a
  human/panel to judge — legitimate seams routinely cross a domain
  boundary atomically — never a gate. A bead with no declared `file_paths`
  baseline (a plan without structured `work_chunks`, or a bead created
  outside `plan approve`) is silently skipped — there is nothing to
  compare against. `mindspec plan approve` separately runs a
  double-assignment plan-lint (`internal/approve/plan_lint.go`,
  advisory-only): a single file referenced in TWO OR MORE beads'
  `**Steps**` lists is named in a warning alongside both bead headings —
  the unambiguous case a spec-118 plan panel had to catch by hand. Both
  checks route any path/ID-bearing text through `internal/termsafe`
  (spec 116). Separately, `internal/instruct`'s `setupRunTestProject` test
  fixture is now HERMETIC (a real `git init` + `os.Chdir` into the sandbox
  + `GIT_CEILING_DIRECTORIES`, restored via `t.Cleanup`) so
  `TestRun_IdleNoBeads` no longer reads live lifecycle state when `go
  test` happens to run from inside an active bead worktree
  (mindspec-z4ps).
- **2026-07-24 (spec 125):** The landed-merge attestation substrate is
  rebuilt on exact-second-parent git topology (see this domain's
  architecture doc, § Landed-merge attestation integrity): `complete`
  persists the binding regardless of the merge's subject format, a
  genuine locate miss is loud and cleanup-suppressing, the bead→spec
  conflict-recovery message now supplies `-m "Merge <beadBranch>"`,
  `FindLandedMerge` corroborates by exact equality only (ancestor
  tolerance removed; anonymous-subject merges fail closed), the
  CleanDivergence arm is sub-classified by `gitutil.RevertShape` so
  evolved-but-present content identifies while true reverts refuse, and
  the new `mindspec reattest <bead-id>` verb is the explicit audited
  recovery (troubleshooting entry above).

## Resume implementation approval

Read the state line after an approval failure. It shows the current epic status
and the failed stage. Follow the final recovery commands in order. Resolve a
merge when the recovery command includes `--resolve-merge`. A bare failure gives
`mindspec impl approve <spec>` as its recovery command.

An export or artifact-commit failure keeps pending files, worktrees, and
branches. It stops before publication and cleanup. Fix the export or commit
fault, then run the printed approval command again. An absent spec or pending
bead worktree has no artifact commit to run. A pending bead branch can still
merge through the spec worktree.

A pending bead whose tip moved after its naming merge stops approval before
any write. Use the printed follow-up recovery from `complete`. Approval cannot
make a second naming merge for that bead.

Re-run approval after the fault is fixed. It checks all pre-close gates again
while the spec branch exists. New source changes must include their domain docs.
After local branch deletion, `already landed` means the final publication tip and
all lifecycle child bindings are ancestors of the target. A push path reads the
remote spec branch, or remote main if the host deleted the spec branch. A fetch
failure or missing ancestry retains the adopt recovery. A host squash or rebase
merge needs that recovery too. A retry does not recreate a deleted remote head.

After publication and its hooks, approval checks every scoped bead worktree and
the spec worktree before forced removal of those worktrees. A retry after local spec-branch
deletion checks all remaining worktrees too. Pending changes, an unreadable
status, or a worktree inspection error stop cleanup. The state line names the
cleanup stage. All remaining worktrees and branches survive. Preserve pending
changes in a follow-up branch, or move them to a safe path. Leave the original
worktree clean and readable. Then run `mindspec impl approve <spec>` again.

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

## Verify a merge before close

Run `mindspec complete <bead> --merge-only`. Inspect the printed merge SHA
and both parents. Run the verification commands on the spec branch.
Then run `mindspec complete <bead>` until it exits 0.

After close publication and its hooks, completion reads bead user changes again
before removal. Tool artifacts stay exempt. The exemption preserves decoded
filename whitespace. A lookalike path blocks the close.
Status reads disable rename and copy detection.
New user changes or a status or stat
read error stop cleanup. The pending file, worktree, and branch remain. Preserve
the changes at a safe path. Leave the worktree clean and readable, then run the
printed completion command again.

A bead can have only one naming merge. Send later fixes to a follow-up
bead. If the tip moved, preserve the fix branch and use the printed
reset-with-keep recovery. Re-panel the original tip when required.
Close it before you add and claim the follow-up bead. Append the new
Nth Bead heading and its work_chunks entry to plan.md on the spec branch.
Give the new bead a concrete acceptance criterion and key_file_paths.
The new bead needs its own panel.

Do not revert a `--merge-only` merge by hand. If it was reverted, use the
printed restore recovery. Inspect each listed commit; a revert undoes
the whole commit. The path-scoped alternative applies only in a clean
spec worktree. Restore and commit the named paths, then run complete
until it exits 0. The restore commit keeps the one naming merge.

A content gate on a committed merge measures that merge. A later doc
commit cannot change it. When the merge is still the spec tip and has
no landed binding, stage only the named ownership or doc repairs,
amend the merge, clear the old merge-only SHA, and run complete again.
The command also prints the impacted-domain and audited override exits.

For a conflict, resolve and stage the files. Re-enter with
`mindspec complete <bead> --merge-only --resolve-merge`. A pending
merge-only call stays merge-only on a plain retry. After it records the
merge, run complete again to close. To abandon pending mode before its
merge, unset the `mindspec_merge_only` metadata key.


## Kernel loop

After an agent submits, run `mindspec next-action --spec <id> --apply`.
Let the binary run the completion check before the bead panel.
Follow a fix action for a failed check. Retry an UNVERIFIED check after tool recovery.
After a merge conflict, resolve it and run `mindspec complete <bead-id> --resolve-merge`.
The retry reuses the recorded gates and checks the resolution diff.

Run the full lifecycle tests with `go test ./cmd/mindspec/... -run '^TestS134E2E_' -count=1 -v -timeout 90m`.
The group is sensitive to host load. Its long lifecycle tests skip in `-short` mode.
The test deadline bounds each binary command and leaves time to report a timeout.

Approve a new plan to enrol its work items and pin its policy.
Run the loop from the spec worktree.
Panel creation resolves work-item and final-review targets from its approved plan.
Run `mindspec next-action <spec> --apply --json` to create authorised steps.
Lease each returned actor step with `mindspec lease <step>`.
For an implement, fix or record step, the command prints the generation, then
the lease token, then the submission token (the last line). Keep both tokens.
Give the submission token to the agent. A review-slot claim prints the generation,
then the lease token. Its launch prints the submission token for a harness slot.
A process launch runs its agent. A decision has no lease or token.
Run its printed `submit --answer` argv.
Run the action's `brief` argv and give its output to a fresh agent.
The loop skills do only these steps. They run the printed commands and
follow the orchestrator rules that `mindspec instruct` prints.
Renew a long lease with `mindspec lease <step> --renew --lease -`.
Release an unused lease with `mindspec lease <step> --release --lease -`.
Send the lease token on stdin.
Use `mindspec next <work-item>` to lease its current implementation step.
The command prints the lease generation and token.
The first implementation lease advances the phase to implementation.
A phase-cache warning preserves the token.
Use the printed repair command before continuing.
A live lease requires `mindspec lease --take` with a reason.
An automatic selection skips halted specs.
An older approved plan selects only its recorded work items.

The agent submits the implementation commit with its submission token.
Run each command in the returned `run` list.
Run apply again to obtain the review slots after panel creation.
A separate evidence worktree is useful for keeping review files together.
You can also commit evidence on the subject branch. A commit that changes only
directories registered to that gate does not move the review subject.
The slot agent submits its artifact path with its submission token.
Submit a lens, verify or change-judge step with `--record <path>`.
Its brief names that path. The path is outside every worktree of the
repository. Do not commit the record; the binary stores it with the step.
The submission publishes the committed verdict before it closes the slot.
Answer an open decision before leasing its fix.
Submit the fix commit before opening the next round.
Repeat apply, lease, submission, and the returned commands until the status is `done`.
After all work items merge and the final gate passes, apply returns implementation approval.
Open children and blockers hold that command.
The final approval prints durable audit counts and exports the tracker state.
An approval retry preserves those counts.
Complete a work item after its highest review attempt passes.
Close every child first.
Completion checks the accepted subject from the gate receipt and panel ledger.
A carry-over or a successful rebind can extend that subject.
A commit that changes only a registered panel directory needs no new judgement.
An open judge and an unaccepted head both appear in the refusal.
The final review uses the same subject checks.
A panel skip setting cannot pass an enrolled gate.

Completion merges a raw-closed item only when its gate passed.
Reopen a force-closed item before finishing its gate.
A completion retry of a merged item writes nothing.
The pass after a merge creates each newly authorised implementation step.
Foreign items and links stay unchanged.
Remove a foreign cycle link with the tracker before retrying apply.

A gate that is not a kernel gate prints a `Next` block from `mindspec panel tally`.
This applies to an older approved plan and to an adhoc panel.
The block selects its lines from the decision leg, not from the message text.
A pass prints the next lifecycle command. An adhoc pass prints a line to report and stop.
Missing slots print their prompt lines.
Unresolved findings print the refute, defer and `fix:` lines. The fixer runs the
verification commands before its one commit. After submission, the kernel runs
the completion check before it opens the bead panel. A failed check opens a fix step.
A REJECT, a `hard_block` or a missing measurement artifact prints the operator-action line.
A stale subject prints the create, rebind and abandon lines. Other results print the halt line.
A kernel gate prints no `Next` block.
