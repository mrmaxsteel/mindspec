---
status: Draft
approved_at: ""
approved_by: ""
---
# Spec 135-kernel-trial-fixes: Kernel fixes from the first end-to-end trial

## Goal

Make the governed autonomy kernel usable for a full spec run without hand edits of kernel records.
After this spec, an orchestrator can run plan, beads and final review in a consumer repo.
The kernel stays fast as the store grows. Sandboxed agents can do their work and return results.
Refusals give a recovery line that works.

## Background

Spec 134 merged the kernel (commit `1e569dba`). A trial then ran one feature spec in a consumer repo.
The run went through plan, 8 beads and the final review. It took 79 hours and 59 panel rounds (about 430 slot submits).
It needed 26 operator rulings, 22 `--override-adr` uses, about 65 manual Dolt restarts and several hand edits of bd records.
The trial evidence (orchestrator transcript, lane ledger, subagent and codex sessions) identifies these kernel defects.
Each one cites source at `1e569dba`:

| # | Defect | Trial cost | Source |
|---|---|---|---|
| D1 | Every lookup dumps the whole store. One submit ran 247 s and started 82 `bd` processes. The Dolt server grew to 17-38 GB RSS while it served repeated full dumps. One full dump was 35 MB (see R1). | Submits of 2-15 min; next-action up to 11 min; i/o timeouts; 11 phase-lock timeouts; low-memory kills; 15-30 h serial wait (estimate) | `internal/next/kernel/store.go:56-66` (`All` runs `bd list --all --json -n 0`), `:69-71` (`Lookup` calls `All`), `:92` (`Collision`), `:185-224` (`owned`, up to 3 lookups); `state.go:46`; `lease.go:230-238` (re-read under the phase lock) |
| D2 | Final-gate brief uses `merge-base main`. Local `main` was stale. The brief was 53 MB (942 files, not 129). | Hand-made no-diff briefs for every final round; agents could not read the brief | `internal/next/kernel/brief.go:281-283`, `:300-312` (no cap), `:250-268` (inlines spec and every bead description) |
| D3 | Panel briefs omit the spec's acceptance criteria. All 58 briefs said "no acceptance criteria section found". | Reviewers judged against plan text only | `cmd/mindspec/panel_kernel.go:437` passes `s.Root`, not `panelRoot`; `cmd/mindspec/panel_prompt.go:35-43` discards the `present` flag |
| D4 | `submit` accepts a lens record that `panel create` refuses (path token). The closed lens step cannot be reopened. | 3 hand repairs of 3 bd fields each; 3.6 h block | `internal/next/kernel/record_submit.go:159` (`checkLens`, no hygiene check); `internal/panel/create.go:389`; `internal/panel/disposition.go:581`; `lease.go:66-67` |
| D5 | Implementer, readiness and fix briefs require `mindspec complete <id> --check`. A sandboxed agent cannot reach the bd lock. | 3 of 3 first implementers returned NOT READY; every brief needed edits | `cmd/mindspec/next_readiness_review.go:66`; `internal/next/kernel/brief.go:80-82` |
| D6 | `complete` closes before it merges. `--resolve-merge` re-runs the ADR gate and demands a coverage manifest. `--check` refuses `--override-adr`. | 3 closed-but-unmerged beads, each needing operator work | `internal/complete/complete.go`; `internal/panel/disposition_store.go:523`; `cmd/mindspec/complete.go:278` |
| D7 | Sandboxed reviewers cannot take the disposition lock. The brief mentions an "output channel" that no slot prompt defines. | 45 of 45 codex plan reviewers failed to submit; the orchestrator submitted by hand | `internal/panel/disposition_store.go:64-76`; `internal/panel/brief.go:77` |
| D8 | Config and scratch resolve from the main checkout, not the spec worktree. A missing scratch root fails the ignore check. The hint says `mindspec init`. | Wrong runners and round limit; 7 isolation-root refusals | `internal/workspace/workspace.go:34-47`; `internal/config/config.go:378`; `cmd/mindspec/panel_checkout.go:87-90` |
| D9 | Plan approval does not check that planned paths are in owned, declared domains. | 22 `--override-adr` uses; docs-only fixer rounds | `internal/validate/divergence.go:299` fires only at `complete` |
| D10 | Ten smaller defects (see R10). | One extra dispatch or operator step each | cited in R10 |

## Impacted Domains

- **workflow**: `internal/next/kernel/**` (store access, brief, lens check, reducer), `internal/panel/**` (brief regions,
  verdict schema, disposition store, checkout), `internal/complete/**` (merge order, resolve-merge), `internal/validate/**`
  and `internal/approve/**` (plan domain check, bead design field), `cmd/mindspec/**` (`submit`, `lease`, `brief`, `next-action`,
  `panel create`, `panel checkout`, `complete`, `spec create`, `instruct`).
- **core**: `internal/workspace/**` (spec worktree root), `internal/config/**` (config source), `internal/phase/**`
  (lock scope).
- **execution**: `internal/bead/**` (keyed and batched bd calls; read only if bd already supports them).

## ADR Touchpoints

- [ADR-0045](../../adr/ADR-0045-binary-owns-sequence-and-rules.md): the kernel runs `complete --check`, not the agent (R5).
- [ADR-0035](../../adr/ADR-0035-agent-error-contract.md): recovery lines must lead to a different, working step (R4, R8).
- [ADR-0041](../../adr/ADR-0041-gate-before-mutate.md): merge-before-close keeps all gates before the close (R6).
- [ADR-0037](../../adr/ADR-0037-panel-gate-enforced-contract.md): brief regions must carry the ACs (R3); kernel panels and the coverage manifest (R6).
- [ADR-0043](../../adr/ADR-0043-panel-disposition-telemetry-store.md): the disposition lock and the new verdict ingest path (R7).
- [ADR-0032](../../adr/ADR-0032-adr-semantic-gates.md), [ADR-0036](../../adr/ADR-0036-ownership-discovery.md): domain ownership checked at plan approval (R9).

## Requirements

Each requirement fixes one defect from the table. Product text (errors, hints, help) must not cite ADRs, spec numbers,
requirement ids, bead ids or issue numbers.

### R1. Store reads are bounded per command (D1)

The trial's consumer store shows two separate costs:

- **What each lookup paid.** Each lookup read the full store: 35 MB over 2,771 items. Most items belonged to more than 100 earlier specs.
  Bead `design` fields were 20.7 MB (60%), mostly older specs' copies of their requirements (six beads of one spec each held the same 143 KB copy).
  Scoped reads (R1.2) fix this cost.
- **What one spec run adds.** The trial spec's subtree was 463 items and 5.45 MB. Kernel step records were 4.0 MB (74%).
  In slot review records, `commands_run` was 2.39 MB (output `tail` 1.74 MB, `cmd` 0.56 MB) and `rationale` was 0.62 MB.
  Record caps (R1.8) fix this cost.

The whole store on disk was 202 MB. The 17-38 GB figure was the Dolt server's memory, not stored data.
Git holds code only; kernel state and records live in bd.

1. A command reads the store once. All lookups in that command use the in-memory index of that read.
2. A read is scoped to one spec. Every item the kernel creates carries the bd label `spec:<full spec slug>` in addition to `mindspec`.
   Today kernel items carry only `mindspec` (`internal/next/kernel/store.go:324`). The scoped read is one call: `bd list --label spec:<slug> --all --json -n 0`.
   `plan approve` adds the label to each item in an enrolled spec's subtree that lacks it.
   A single-record read uses a keyed bd call (for example `bd show <id>`), not a full list.
   Reason: bd indexes labels (`idx_labels_label`), the match is exact, and it composes with the `mindspec` label. The bd `--spec` filter matches by prefix and takes one value, so it is not used.
   `bd list --parent` returns direct children only, and kernel steps nest up to three levels, so it cannot scope a read.
3. The compare-and-set re-read under the phase lock reads only the records the command will write.
4. A command sends at most 4 write calls. The receipt is always the last write. bd `update` accepts many ids and repeated `--set-metadata`, but it is not atomic across ids.
   When a write fails, the command exits non-zero and writes no receipt. A rerun of the same command completes the missing writes and exits 0.
5. `plan approve` and enrolment do not copy the spec's `## Requirements` section into each bead's `design` field. Today they do (`internal/approve/plan.go:463` and `internal/approve/enrol.go:130` call `buildDesignField(specDir, requirements, ...)` with the full section text).
   The design field holds the spec path, the section name and the sha256 digest of the section, plus the ADR citation ids as today.
   Brief rendering reads the section from the spec at render time. When the digest does not match, it refuses with a recovery line.
   In the trial spec the effect was small (8 beads × 17 KB). In older stores these copies were most of a full dump.
6. The phase lock is held only for the re-read and the writes. Git work, brief rendering and verdict validation run outside the lock.
7. Bound: `submit`, `panel create` and `next-action --apply` each start at most **6** bd processes. `next-action` without `--apply` starts at most **2**. The bound is the same for a store of 50 records and of 2000 records.
   Reason: one scoped read, one keyed re-read under the lock, and at most four writes (step status, receipt, gate round, epic links). The trial submit used 82.
8. Submit makes each record smaller before it stores it. Records stay in bd. Submit applies these rules itself; it does not refuse.
   a. Each `commands_run` entry keeps only `cmd` (capped at 160 bytes) and `exit`. No output tail is stored, for any exit code.
   b. `inputs_read` is not stored.
   c. For an APPROVE verdict, `rationale` is capped at 500 bytes.
      For REQUEST_CHANGES, `rationale` and `concrete_changes_required` are stored whole. When the change list is empty, the rationale is the finding, and its hash is the finding identity
      (`internal/panel/finding.go:61-64`, `:84`; `internal/next/kernel/verify.go:87`).
   d. The stored value marks each truncation.
   e. Submit makes the record smaller before it computes the record hash that the receipt binds. The stored record matches its receipt.
   f. Lens text is stored once. The round record refers to the lens record and does not copy its lens list. Today `internal/next/kernel/lens.go:244` copies it.
   On the trial spec this makes records about 64% smaller (3.78 MB to about 1.35 MB). The lens rule removes about 0.13 MB more of round metadata.

### R2. Final-gate brief uses the right base and stays small (D2)

1. `spec create` records the fork SHA in the epic metadata. `plan approve` records it for an existing spec that has none. Today no spec base is recorded; only each lease has a `claim_base`.
2. The final-gate brief diffs `<recorded base>..<subject>`. A legacy spec with no recorded base uses `merge-base origin/<default branch> <subject>`, and the brief states that it used this fallback.
   The kernel never uses local `main`. When no base resolves, the brief command refuses.
3. The inline diff is capped at 256 KiB. Above the cap, the brief lists the changed paths with line counts and prints the exact `git diff <base>..<subject> -- <paths>` command.
4. The final-gate brief lists each bead by id and title with a path to its plan section. It does not inline every bead description or the full spec text.

### R3. Panel briefs carry the spec's acceptance criteria (D3)

1. `panel create` on a kernel gate reads `spec.md` relative to the spec worktree root that holds the spec directory.
2. When `spec.md` is absent at the reviewed commit, `panel create` refuses. It names the path and the commit.
3. When `spec.md` has no `## Acceptance Criteria` section, `panel create` refuses for a spec-scoped panel. An adhoc panel keeps its "none" text.

### R4. Lens records are checked at submit and can be repaired (D4)

1. `submit` of a lens record runs the same path-hygiene check that `panel create` runs on the roster. It refuses with the field path (for example `$.roster[5].focus`) and the token.
2. The hygiene check (`HygienePredicate`, `internal/panel/disposition.go:581`) rejects a `/Users/` or `/tmp/` token in any string leaf of a record. It runs on:
   the round record with its roster (`internal/panel/create.go:389`), legacy roster entries (`create.go:266`), every ledger line on read and append (`internal/panel/ledger.go:260`, `:346`: verdict, launch, substitution, round, refutation, deferral, deferred_to_plan, rebind, abandon), and every disposition row and coverage manifest (`internal/panel/disposition_store.go:335`).
   `submit` runs the same check on every string leaf of each record kind whose content goes into one of these records. Verify records already do (`internal/next/kernel/record_submit.go:390`).
3. A closed lens step that no `panel create` has used can be reopened by a verb (for example `lease <step> --take --reason <text>`). The verb records the reason and the old record digest.
4. The lens brief states the hygiene rule in one line.
5. A refusal's recovery line never names a command that gives the same refusal in the same state.

### R5. Agent briefs do not require the completion check (D5)

1. Implement, readiness-review and fix briefs do not tell the agent to run `mindspec complete ... --check`.
2. These briefs tell the agent to run the plan's verification commands and to make its commit.
3. The implement step's `submit` closes the step. `next-action --apply` then runs the completion check as a kernel step under the lease.
   A failed check opens a fix step with the check output. A store or tool failure marks the check UNVERIFIED, and it retries on the next `--apply`. It is never NOT READY.
4. The readiness brief separates two results: NOT READY (the work item is not ready) and UNVERIFIED (a tool or store could not run). An infrastructure failure is never NOT READY.

### R6. `complete` merges before it closes (D6)

1. `complete <id>` merges the bead branch into the spec branch first. It closes the bead only after the merge commit exists.
2. On a merge conflict, the bead stays open and in progress. `complete` prints the resolve steps.
3. `complete --resolve-merge` reuses the gate results and the `--override-adr` reason recorded by the first run. It does not ask for them again.
4. `complete` does not require a coverage manifest when the bead's review gate is a kernel gate. The kernel gate's pass is the coverage evidence.
5. `complete --resolve-merge` on a bead that is already merged and closed exits 0 and changes nothing.
6. `complete --check --override-adr <reason>` runs the check with the override applied. It writes nothing.

### R7. Sandboxed reviewers can return a verdict (D7)

1. A reviewer only writes `<slot attempt dir>/verdict.json`. The slot brief names its absolute path and a per-attempt nonce.
   The attempt dir sits under the git-ignored panel isolation root in the main checkout (`internal/panel/slotlayout.go:46`) and is never committed. Ingest copies the verdict into the store.
2. The file must echo the nonce and the reviewed SHA.
3. Ingest runs under the orchestrator's lease: `submit` by the lease holder or `next-action --apply`. The lease holder is accountable for the ingest. Ingest runs the same schema, model and hygiene checks as `panel submit`.
4. Ingest refuses a file with a wrong nonce, a file for a closed attempt, and a second file for the same attempt.
5. The reviewer needs no lease, no disposition lock and no write access outside the slot dir. Ingest needs the lease.
6. The panel brief text says "write your verdict to <path>" in leased mode. The phrase "output channel" appears only when the slot prompt defines it.

### R8. Config and scratch resolve from the spec worktree (D8)

1. When the cwd is inside a spec worktree, config loads from that worktree's `.mindspec/config.yaml`.
2. When the worktree config and the main checkout config differ, the command prints one warning line that names the two files.
3. `panel checkout` and `panel create` create the panel isolation root when it is missing, then run the ignore check.
4. When the isolation root is not ignored, the recovery line names the ignore file and the exact entry to add. It does not say `mindspec init`.

### R9. Plan approval checks domain ownership (D9)

1. `plan approve` (and `validate plan`) maps each planned file path to its owning domain with the same ownership rules that `complete` uses.
2. When an owning domain is not in the spec's `## Impacted Domains`, the command reports the path and the domain.
3. This report is an error at `plan approve`. The recovery line names the domain to add to `## Impacted Domains`.
   A test path belongs to its own owning domain. It is not co-owned by the domain of the code it tests.
4. A path with no owner is a warning, not an error.

### R10. Small defects

1. **Context rendering.** A work item's description is rendered as fenced multi-line text, not one escaped line. Control bytes stay escaped.
2. **Checkout prune.** `panel checkout --prune` removes checkouts only. It keeps every `verdict.json` and the panel's ledger files.
3. **Verdict schema.**
   a. `reviewed_sha` accepts an unambiguous short SHA (7 or more hex digits). Submit resolves it to the full SHA before it stores the verdict.
   b. A `command` field on a traced item is either ignored with a warning or refused with a message that shows the allowed shape. `panel schema` output states the rule.
4. **Lease token input.** `submit`, `lease --renew` and `lease --release` accept the token from a file (`--lease-file <path>`) or from stdin (`--lease -`). The argv form stays for compatibility. Help text recommends the file or stdin form.
5. **Status exit.** `next-action` keeps its exit codes (work 0, wait 3, halted 4, done 5). It prints no `Error:` line for wait, halted or done. Only a real failure prints `Error:`. Today `cmd/mindspec/next_action.go:37` wraps the status in an error.
6. **Lease TTL during a halt.** The lease TTL clock pauses while the spec has the kernel's `halted` status. It restarts when the halt clears.
7. **Brief selector.** `brief` accepts `--spec <id>` like the other kernel verbs.
8. **Closed bead.** `next-action` does not list `complete <id>` for a bead that is closed and merged. This holds after `--override-adr` and `--resolve-merge`.
9. **Leased-mode wording.** A leased-mode brief does not contain both "do not write a verdict file" and "write your verdict to <path>". It contains only the rule for its mode.
10. **Spec create redirect.** `spec create` prints a redirect only to the worktree of the spec it just created. It never prints another spec's worktree.
   Note: seen on 2026-12-08; likely source `instruct_tail.go:42-47` (`activeWorktreePathFn`).

## Scope

### In Scope
- `internal/next/kernel/` store, state, lease, brief, record submit and reducer code.
- `internal/panel/` brief regions, verdict schema, disposition store ingest, checkout prune.
- `internal/complete/` merge order, resolve-merge, coverage manifest rule.
- `internal/validate/` and `internal/approve/` plan domain check and bead design field.
- `internal/workspace/` and `internal/config/` worktree root and config source.
- `cmd/mindspec/` verbs: `submit`, `lease`, `brief`, `next-action`, `panel create`, `panel checkout`, `complete`, `spec create`, `instruct`.
- Tests for each requirement, including the bd process count test (R1.7).

### Out of Scope
- Lane-kit ledger transitions under `.agents/lane/`. They are not product.
- Consumer repo and host issues: disk, Docker, codex sandbox network, pip-audit advisories, Dolt server mode migration.
- Panel convergence policy (see Open Questions).
- A union merge driver for append-only domain docs.
- A verb to swap a slot's model in a round.

## Non-Goals

- No change to the kernel's state model, step kinds or gate rules beyond the items above.
- No change to bd itself. When bd lacks a keyed or batched call, the kernel uses the smallest set of existing calls that meets R1.7.
- No new review personas or panel sizes.
- No co-ownership of test paths. Co-ownership is a new ownership rule.

## Acceptance Criteria

- [ ] R1: A test with a counting bd runner runs `submit`, `panel create` and `next-action --apply` on stores of 50 and 2000 records. Each command starts at most 6 bd processes. `next-action` alone starts at most 2. The count is equal for both store sizes.
- [ ] R1: On a store that holds two specs, the scoped read returns only the target spec's items.
- [ ] R1: After `plan approve` on a spec with pre-existing unlabelled items, every item in its subtree carries the `spec:<slug>` label.
- [ ] R1: A slot record with 100 failing commands, each with a 50 KB output tail and a 4 KB cmd, stores no tail and is under 25 KB.
- [ ] R1: An APPROVE record with a 10 KB rationale stores at most 500 bytes of it, marked as truncated.
- [ ] R1: A REQUEST_CHANGES record with an empty change list and a 10 KB rationale stores the rationale whole. Its finding hash equals the hash of the full submitted text.
- [ ] R1: The hash of each stored record matches its receipt.
- [ ] R1: A round record holds no copy of the lens list.
- [ ] R1: After `plan approve` on a spec whose `## Requirements` section is 100 KB or more, each bead's `design` field is under 2 KB, and a brief still renders the requirements. A changed section makes brief rendering refuse with a recovery line.
- [ ] R1: A test injects a failure after each write of a command. The command exits non-zero with no receipt. A rerun of the same command exits 0 and the store converges to the no-failure result.
- [ ] R1: A test asserts that the phase lock is not held while git or brief work runs (lock-hold hook records only re-read and writes).
- [ ] R2: `spec create` writes the fork SHA to the epic metadata. `plan approve` writes it for a spec that has none.
- [ ] R2: A test repo where local `main` is 100 commits behind `origin/main` produces a final brief whose diff covers only the spec's changes.
- [ ] R2: A spec with no recorded base gets a brief that diffs from `merge-base origin/<default branch>` and states the fallback.
- [ ] R2: A diff over 256 KiB produces a path list and a `git diff` command, and the brief is under 300 KiB. The final brief has no bead description text.
- [ ] R3: A test runs `panel create` from a spec worktree. The brief's AC region equals the spec's `## Acceptance Criteria` section.
- [ ] R3: A missing `spec.md` and a missing AC section each make `panel create` exit non-zero with the path named.
- [ ] R4: `submit` of a lens record with `/tmp/` in a focus field exits non-zero and names the field. No step closes.
- [ ] R4: A closed, unused lens step is reopened by the repair verb, and the next `submit` and `panel create` pass.
- [ ] R4: A table test over every kernel refusal asserts that its recovery command, run in the same state, does not return the same refusal.
- [ ] R5: Rendered implement, readiness and fix briefs contain no `complete` command. A test with a failing check after the implement `submit` opens a fix step on the next `--apply`. A store failure in the check leaves it UNVERIFIED and the next `--apply` retries it.
- [ ] R5: A readiness run whose store call fails returns UNVERIFIED, not NOT READY.
- [ ] R6: A test with a merge conflict leaves the bead open. After resolve, `--resolve-merge` completes without `--override-adr` again and without a coverage manifest. A second `--resolve-merge` exits 0 with no change.
- [ ] R6: `complete --check --override-adr x` exits 0 on a bead that needs the override, and writes nothing (store and git unchanged).
- [ ] R7: A test writes `verdict.json` into a slot attempt dir with the disposition lock dir read-only. The lease holder's `next-action --apply` ingests and counts it. An invalid file is refused with its schema error.
- [ ] R7: Ingest refuses a file with a wrong nonce or a wrong reviewed SHA.
- [ ] R7: Ingest refuses a file for a closed attempt.
- [ ] R7: Ingest refuses a second file for the same attempt.
- [ ] R8: From a spec worktree whose config differs from main, `config show` prints the worktree values and one divergence warning.
- [ ] R8: `panel checkout` in a repo with no scratch dir creates it and succeeds. The not-ignored hint names the ignore entry, not `mindspec init`.
- [ ] R9: `plan approve` on a plan with a path owned by a domain missing from `## Impacted Domains` exits non-zero and names the path and domain. A test path whose domain is missing is refused the same way.
- [ ] R10.1: A multi-line description renders on several lines inside a fence.
- [ ] R10.2: `panel checkout --prune` leaves every `verdict.json` in place.
- [ ] R10.3: A 7-digit `reviewed_sha` is stored as 40 hex digits. `panel schema` output states the `command` rule.
- [ ] R10.4: `submit --lease -` reads the token from stdin. A test asserts the token is not in the process argv.
- [ ] R10.5: `next-action` on a `wait` state exits 3 with no `Error:` line. Halted exits 4 and done exits 5, each with no `Error:` line.
- [ ] R10.6: A test halts a spec for longer than the lease TTL, clears the halt, and the lease is still valid.
- [ ] R10.7: `brief --spec <id> <step>` works.
- [ ] R10.8: After `complete --override-adr` and after `--resolve-merge`, `next-action` does not list `complete` for that bead.
- [ ] R10.9: No rendered leased-mode brief has both verdict-file rules.
- [ ] R10.10: With an older spec worktree active, `spec create` for a new spec prints no redirect to the older worktree.
- [ ] A product-surface check finds no ADR, spec number, requirement id, bead id or issue number in new or changed messages.

## Validation Proofs

- `go test ./internal/next/kernel/... ./internal/panel/... ./internal/complete/... ./internal/validate/... ./internal/config/... ./internal/workspace/... ./cmd/mindspec/...`: all pass, including the new R1-R10 tests.
- `go test ./internal/next/kernel/ -run BDCallBound -v`: prints the bd process count per command for 50 and 2000 records; each is at or under its bound.
- `make build && ./bin/mindspec brief <final step>` on a test spec with a stale local `main`: the brief size is under 300 KiB and the diff base is not local `main`.
- `golangci-lint run`: no new findings.

## Open Questions

- [x] R1.5 body location: reversed — bodies stay in bd. In older stores, design copies were most of a full store dump. In the trial spec's own items they were only 3%, and kernel step records were 74% (R1.8 caps them). R1.5 now removes the copied Requirements text from bead `design` fields.
- [x] R1.4 write batching: at most 4 write calls, receipt last, rerun converges. bd `update` takes many ids but is not atomic across them, so the receipt marks completion.
- [x] R10.5 exit code: keep 0/3/4/5 and drop the `Error:` line. Skills and scripts that branch on the code keep working.
- [x] R9 test paths: strict, own domain, no co-ownership. Co-ownership is a new ownership rule and needs its own spec.
- [x] grill (interactive, 2026-12-08): completed with the spec owner; decisions applied.

Notes on candidate follow-ups (not requirements here):
- Whether test-only findings block a plan gate. The trial plan gate took 15 rounds before a ruling said they do not.
- Whether the lens step should re-focus slots every round. The trial suggests re-focus keeps a stream of new findings alive.
- Whether each bead verify step should run the repo-wide guard tests. A final round failed 9 of 9 slots on a fixture-guard test that bead verifies did not run.
- A whole-round batch submit verb.
- A union merge driver or per-bead fragments for append-only domain docs.

## Approval

- **Status**: DRAFT
- **Approved By**: -
- **Approval Date**: -
- **Notes**: -
