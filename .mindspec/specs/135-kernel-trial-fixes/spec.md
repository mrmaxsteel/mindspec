---
approved_at: "2026-12-10T23:19:33Z"
approved_by: user
status: Approved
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
| D1 | Every lookup dumps the whole store. One submit ran 247 s and started 82 `bd` processes. The Dolt server grew to 17-38 GB RSS while it served repeated full dumps. One full dump was 35 MB (see R1). | Submits of 2-15 min; next-action up to 11 min; i/o timeouts; 11 phase-lock timeouts; low-memory kills; 15-30 h serial wait (estimate) | `internal/next/kernel/store.go:56-66` (`All` runs `bd list --all --json -n 0`), `:69-71` (`Lookup` calls `All`), `:92` (`Collision`), `:185-224` (`owned`, up to 3 lookups); `state.go:46`; `lease.go:230-238` (re-read under the phase lock); `cmd/mindspec/next_action.go:51-90` (finds the epic by a scan of every record) |
| D2 | Final-gate brief uses `merge-base main`. Local `main` was stale. The brief was 53 MB (942 files, not 129). | Hand-made no-diff briefs for every final round; agents could not read the brief | `internal/next/kernel/brief.go:281-283`, `:300-312` (no cap), `:250-268` (inlines spec and every bead description) |
| D3 | Panel briefs omit the spec's acceptance criteria. All 58 briefs said "no acceptance criteria section found". | Reviewers judged against plan text only | `cmd/mindspec/panel_kernel.go:438` passes `s.Root`, not `panelRoot`; `cmd/mindspec/panel_prompt.go:35-43` discards the `present` flag |
| D4 | `submit` accepts a lens record that `panel create` refuses (path token). The closed lens step cannot be reopened. | 3 hand repairs of 3 bd fields each; 3.6 h block | `internal/next/kernel/record_submit.go:159` (`checkLens`, no hygiene check); `internal/panel/create.go:389`; `internal/panel/disposition.go:581`; `lease.go:66-67` |
| D5 | Implementer, readiness and fix briefs require `mindspec complete <id> --check`. A sandboxed agent cannot reach the bd lock. | 3 of 3 first implementers returned NOT READY; every brief needed edits | `cmd/mindspec/next_readiness_review.go:66`; `internal/next/kernel/brief.go:80-82`; `cmd/mindspec/panel_next_block.go:228` |
| D6 | `complete` closes before it merges. `--resolve-merge` re-runs the ADR gate and demands a coverage manifest. `--check` refuses `--override-adr`. | 3 closed-but-unmerged beads, each needing operator work | `internal/complete/complete.go`; `internal/executor/merge_resumption.go:1078`; `internal/panel/disposition_store.go:523`; `cmd/mindspec/complete.go:278` |
| D7 | Sandboxed agents cannot take the disposition lock or reach bd, so they cannot submit. The brief mentions an "output channel" that no slot prompt defines. | 45 of 45 codex plan reviewers failed to submit; the orchestrator submitted by hand | `internal/panel/disposition_store.go:64-76`; `internal/panel/brief.go:77`; `internal/rules/rules.yaml:9`; `plugins/mindspec/README.md:132` |
| D8 | Config resolves from the main checkout, not the spec worktree. A missing panel isolation root fails the ignore check. The hint says `mindspec init`. | Wrong runners and round limit; 7 isolation-root refusals | `internal/workspace/workspace.go:34-47`; `internal/config/config.go:378`; `cmd/mindspec/panel_checkout.go:87-90` |
| D9 | Plan approval does not check that planned paths are in owned, declared domains. | 22 `--override-adr` uses; docs-only fixer rounds | `internal/validate/divergence.go:299` fires only at `complete` |
| D10 | Ten smaller defects (see R10). | R10.1-R10.9: one extra dispatch or operator step each in the trial. R10.10: seen on 2026-12-08 during spec creation, not in the trial. | per item in R10; items without a code cite say so |

## Impacted Domains

- **workflow**: `internal/next/kernel/**` (store access, brief, lens check, reducer, completion check), `internal/panel/**`
  (brief regions, verdict schema and slimming, submit tool server, checkout), `internal/panellaunch/**` (tool server attach),
  `internal/complete/**` (merge order, resolve-merge, override source), `internal/validate/**` and `internal/approve/**`
  (plan domain check, bead design field, labels at creation, fork SHA), `internal/guard/**` (worktree redirect source),
  `internal/rules/**` (submit conduct rule), `internal/setup/**` (surface scan), `plugins/mindspec/**` (README, panel-run skill, panel workflow),
  `.mindspec/domains/workflow/interfaces.md` (submit routes),
  `cmd/mindspec/**` (`submit`, `lease`, `brief`, `next-action`, `panel create`, `panel checkout`, `panel submit`,
  `panel schema`, `panel launch`, `panel recover` (removed), `complete`, `spec create`, `spec approve`, `plan approve`, `validate plan`, `config show`,
  `repair`, `bead`, `instruct`, and the new tool server verb).
- **core**: `internal/workspace/**` (spec worktree root), `internal/config/**` (config source, runner `tool_attach` key, `output` check removed),
  `.mindspec/config.yaml` (this repo's codex runner gets `tool_attach: codex`), `internal/phase/**` (lock scope).
- **execution**: `internal/executor/**` (merge before close, resume), `internal/bead/**` (keyed bd calls; read only if bd
  already supports them).

## ADR Touchpoints

- [ADR-0045](../../adr/ADR-0045-binary-owns-sequence-and-rules.md): the kernel runs the completion check, not the agent (R5).
- [ADR-0035](../../adr/ADR-0035-agent-error-contract.md): recovery lines must lead to a different, working step (R1, R4, R8).
- [ADR-0041](../../adr/ADR-0041-gate-before-mutate.md): merge-before-close keeps all gates before the close (R6).
- [ADR-0037](../../adr/ADR-0037-panel-gate-enforced-contract.md): brief regions must carry the ACs (R3); kernel panels and the coverage manifest (R6).
- [ADR-0043](../../adr/ADR-0043-panel-disposition-telemetry-store.md): the disposition lock and the launch-bound submit path (R7).
- [ADR-0032](../../adr/ADR-0032-adr-semantic-gates.md), [ADR-0036](../../adr/ADR-0036-ownership-discovery.md): domain ownership checked at plan approval (R9).

## Requirements

Each requirement fixes one defect from the table. Product text (errors, hints, help) must not cite ADRs, spec numbers,
requirement ids, bead ids or issue numbers.

### R1. Store reads are scoped per command (D1)

The trial's consumer store shows two separate costs:

- **What each lookup paid.** Each lookup read the full store: 35 MB over 2,771 items. Most items belonged to more than 100 earlier specs.
  Bead `design` fields were 20.7 MB (60%), mostly older specs' copies of their requirements (six beads of one spec each held the same 143 KB copy).
  Scoped reads (R1.2) fix this cost.
- **What one spec run adds.** The trial spec's subtree was 463 items and 5.45 MB. Kernel step records were 4.0 MB (74%).
  In slot review records, `commands_run` was 2.39 MB (output `tail` 1.74 MB, `cmd` 0.56 MB) and `rationale` was 0.62 MB.
  Record caps (R1.9) fix this cost.

The whole store on disk was 202 MB. The 17-38 GB figure was the Dolt server's memory, not stored data.
Git holds code only; kernel state and records live in bd.

1. Each command reads only what it needs. It reads through label-scoped lists and keyed single-record reads.
   It never runs a list without the spec label. It reads each item at most once.
   Two exemptions apply. The keyed reads that resolve the slug before the first list (R1.3b, R1.3c) may return items that the scoped list returns again.
   Under the phase lock, each write pass re-reads the records that it will write (R1.5).
   All lookups in a command use the in-memory index of its reads. Between `--apply` passes, the command updates
   the index from its own writes. It does not list again.
2. Every item in a spec subtree carries the bd label `spec:<full spec slug>` in addition to `mindspec`, from its creation. This includes:
   the epic (`spec approve`, `internal/approve/spec.go:167`), the beads and gates (`internal/approve/enrol.go:141`, and the epic relabel at `enrol.go:386`), and every kernel step (`internal/next/kernel/store.go:324`).
   `spec create` makes no bd item (`internal/spec/create.go`: epic creation moved to `spec approve`).
   A scoped read is `bd list --label spec:<slug> --all --json -n 0`. A single-record read is a keyed call (for example `bd show <id>`).
   Reason: bd indexes labels, the match is exact, and it composes with the `mindspec` label. The bd `--spec` filter matches by prefix and takes one value.
   `bd list --parent` returns direct children only, and kernel steps nest up to three levels.
3. The command resolves the full slug before its first list, without a full-store scan:
   a. `--spec <id>`: match against the local spec branch names (`refs/heads/spec/<slug>`), exact first, then a unique prefix or suffix, as today. No bd call.
      The main checkout's `.mindspec/specs/` is not the source: it holds only merged specs.
   b. A target step key: `kernelid.Parse` gives the epic id. One keyed read of the epic gives its `spec_id`.
   c. A target bd id that is not a key: keyed reads up the parent chain to the epic.
   d. No spec and no target: the spec worktree or `spec/<slug>` branch of the cwd. Outside a spec worktree, the command refuses with a recovery line that names `--spec <id>`.
4. When the scoped read finds no epic, the command refuses with "no epic found for spec <slug>". The recovery line names `mindspec spec approve <slug>` for an unapproved spec. For a spec started before this change, it says to finish the spec with the release that started it.
5. The compare-and-set re-read under the phase lock reads only the records the command will write, with keyed reads.
6. The receipt is always the last write. Writes may scale with roster size and link count. They never scale with store size.
   bd `update` accepts many ids and repeated `--set-metadata`, but it is not atomic across ids.
   When a write fails, the command exits non-zero and writes no receipt. A closed step or attempt with no receipt is the resumable state:
   a rerun of the same command completes the missing writes and exits 0. Closed-step refusals apply only when the receipt exists.
7. `plan approve` and enrolment do not copy the spec's `## Requirements` section into each bead's `design` field. Today they do (`internal/approve/plan.go:463` and `internal/approve/enrol.go:130` call `buildDesignField(specDir, requirements, ...)` with the full section text).
   The design field holds the spec path, the section name and the sha256 digest of the section, plus the ADR citation ids as today.
   Brief rendering reads the section from `spec.md` at the spec branch tip. When the digest does not match, it refuses.
   The recovery line names `mindspec repair requirements-digest <spec-id>`. This new verb re-records the digest in the design field of each open bead of the spec.
8. The phase lock is held only for the re-read and the writes. Git work, brief rendering and verdict validation run outside the lock.
9. Submit makes each record smaller before it stores it. Records stay in bd. Submit applies these rules itself; it does not refuse.
   a. Each `commands_run` entry keeps `cmd` (capped at 160 bytes), `exit` and `tail` set to `""`. No output text is stored, for any exit code. The stored record parses with the full v2 schema, which requires `tail` (`internal/panel/verdict_v2.go:99`). The schema limit of 4096 bytes per tail (`internal/panel/verdict_v2.go:322`) stays.
   b. `inputs_read` is not stored.
   c. REQUEST_CHANGES, REJECT and any verdict with `hard_block`: `rationale` and `concrete_changes_required` are stored whole.
      `hard_block` takes precedence over the cap: an APPROVE or VOID verdict with `hard_block` is stored whole.
      Other APPROVE and VOID verdicts: `rationale` is capped at 500 bytes.
      The rule that REQUEST_CHANGES needs a non-empty change list (`verdict_v2.go:316`) stays.
   d. A capped value, marker included, is at most the cap and is valid UTF-8. The cut is on a rune boundary. The marker is ` [truncated]` at the end.
   e. Path redaction (`RedactFindingPaths`) runs on the full submitted text, before any cap. Slot verdict bodies are redacted, not refused by the hygiene check: absolute slot paths in `cmd` strings are expected.
   f. Submit makes the record smaller before it computes the record hash that the receipt binds. The stored record matches its receipt.
   g. Finding identity survives slimming. Every finding identity hashes the redacted text before any cap (R1.9e): the per-item hash
      (`internal/panel/finding.go:68`, today over the raw text), the whole-list hash (`finding.go:84`) and the veto identity.
      The veto identity (REJECT or `hard_block`) is the sha256 of the joined redacted rationale and change-list text. Today it hashes the whole verdict file (`internal/next/kernel/verify.go:97`).
      Text with no path token keeps its current item hash. Identity-bearing text is stored whole (R1.9c), so the identity computed from the stored record equals the one computed from the payload.
   h. Lens text is stored once. The round record refers to the lens record and does not copy its lens list. Today `internal/next/kernel/lens.go:244` copies it.
   On the trial spec this makes records about 64% smaller (3.78 MB to about 1.35 MB). The lens rule removes about 0.13 MB more of round metadata.

### R2. Final-gate brief uses the right base and stays small (D2)

1. `spec approve` records the spec's fork SHA in the epic metadata when it creates the epic: the merge-base of the spec branch and `origin/<default branch>`.
   `plan approve` records it the same way for a spec that has none. Today no spec base is recorded; only each lease has a `claim_base`.
2. The final-gate brief diffs `<recorded base>..<subject>`. A spec with no recorded base uses `merge-base origin/<default branch> <subject>`, and the brief states that it used this fallback.
   The kernel never uses local `main`. When no base resolves, the brief command refuses and names the missing ref.
3. The inline diff is capped at 256 KiB. Above the cap, the brief inlines no diff text. It lists the changed paths with line counts and prints the exact `git diff <base>..<subject> -- <paths>` command.
4. The final-gate brief lists each bead by id and title with a path to its plan section. It does not inline any bead description or the spec text.

### R3. Panel briefs carry the spec's acceptance criteria (D3)

1. `panel create` on a kernel gate reads `spec.md` at the reviewed commit (`git show <reviewed sha>:<spec path>`), with the path relative to the spec worktree root that holds the spec directory.
2. When `spec.md` is absent at the reviewed commit, `panel create` refuses. It names the path and the commit.
3. When `spec.md` has no `## Acceptance Criteria` section, `panel create` on a kernel gate refuses. It names the path.
4. R3.2 and R3.3 apply only to kernel gates. A spec-scoped panel that is not a kernel gate reads `spec.md` by the R3.1 rule (the code is shared, `cmd/mindspec/panel.go:265`) and does not refuse.
   Its AC region is the section when one exists, and "no acceptance criteria section found" otherwise. An adhoc panel keeps its "none" text.

### R4. Records are checked at submit and lens steps can be repaired (D4)

1. `submit` of a lens record runs the same path-hygiene check that `panel create` runs on the roster. It refuses with the field path (for example `$.roster[5].focus`) and the token.
2. The hygiene check (`HygienePredicate`, `internal/panel/disposition.go:581`) rejects a `/Users/` or `/tmp/` token in any string leaf of a record. It runs on:
   the round record with its roster (`internal/panel/create.go:389`), legacy roster entries (`create.go:266`), every ledger line on read and append (`internal/panel/ledger.go:260`, `:346`), and every disposition row and coverage manifest (`internal/panel/disposition_store.go:335`).
   `submit` runs it on every string leaf of these record kinds: implement, fix, lens, verify (already, `internal/next/kernel/record_submit.go:390`), change-judge and decision. It runs on the text before any R1.9 cap.
   Slot verdicts (review-slot) are redacted, not refused (R1.9e).
3. `mindspec repair lens <step> --reason <text>` reopens a closed lens step that is unused. A lens step is used when a panel round record names it in its `lens` field (`internal/next/kernel/lens.go:256`).
   The verb refuses a used step, and the step stays closed. It stores the reason and the prior record digest in the step's bd metadata.
4. The lens brief states the hygiene rule in one line.
5. A refusal's recovery line never names a command that gives the same refusal in the same state. The refusal set is every `actorFailure`, `termsafe.NewFailure`, `termsafe.NewWrappedFailure` and `guard.NewFailure` call site in non-test files of `internal/next/kernel/` and of the kernel verb files `cmd/mindspec/{submit,lease,brief,next_action,next_kernel,state,panel_kernel,repair}.go`, and of the file that holds the new `tool-server` verb.
   "Same state" means the store and git tree as they were at the refusal, unchanged.

### R5. Agent briefs do not require the completion check (D5)

1. Implement, readiness-review and fix briefs, and the `fix:` hint (`cmd/mindspec/panel_next_block.go:228`), do not tell the agent to run `mindspec complete ... --check`.
   The user guides do not tell the user to run it after an implement or fix commit: `project-docs/user/guides/autonomy.md` (the fix-step brief text) and `project-docs/user/guides/review-panels.md` (the step before the bead panel).
2. These briefs name the plan's verification commands for the bead and tell the agent to run them and make its commit.
3. The implement or fix step's `submit` closes the step. The next `next-action --apply` then runs the completion check as an action under the lease. It is not a new step kind.
   The check uses the command's scoped and keyed reads only. It reads an override reason from the bead's bd metadata (R6.6).
   A failed check opens a fix step with the check output. A store or tool failure records UNVERIFIED in the closed step's bd metadata, and the next `--apply` retries. It is never NOT READY.
4. The readiness brief separates two results: NOT READY (the work item is not ready) and UNVERIFIED (a tool or store could not run). An infrastructure failure is never NOT READY.

### R6. `complete` merges before it closes (D6)

1. `complete <id>` merges the bead branch into the spec branch first (`internal/executor`, `MergeBead`). It closes the bead only after the merge commit exists.
2. On a merge conflict, the bead stays open and in progress. `complete` prints the resolve steps.
3. The first run stores its gate results, with the tree SHA they ran on, in the bead's bd metadata.
   `complete --resolve-merge` reuses them and the stored override reason. It does not ask for them again.
   It re-runs the domain and ADR checks on the resolution diff only (paths the resolution commit changes). New findings there block as in a first run.
4. `complete` does not require a coverage manifest when the bead's review gate is a kernel gate. The kernel gate's pass is the coverage evidence.
5. `complete --resolve-merge` on a bead that is already merged and closed exits 0 and changes nothing.
6. `mindspec bead override-adr <bead-id> --reason <text>` stores the override reason once in the bead's bd metadata. `complete`, `--resolve-merge` and the kernel-run check (R5.3) read it from there.
   `complete --override-adr <reason>` stores it the same way.
7. `complete --check --override-adr <reason>` runs the check with the override applied. It writes nothing.

### R7. Agents submit through a launch-bound submission (D7)

1. Every agent result goes through a launch-bound submission. Agent results are slot verdicts (process and harness slots) and the implement, fix, lens, verify and change-judge records.
   The orchestrator records a decision with its own verb, `submit <decision>` with its lease token, as today (`internal/next/kernel/lease.go:263-265`). No agent is dispatched for a decision, so no submission token applies to it. The tool server refuses a decision record and stores nothing.
   A mindspec tool server (MCP over stdio, new verb `mindspec tool-server`) serves the tool call. It runs host-side with the user's rights, outside the agent's command sandbox.
   It uses no new Go module: it implements the MCP stdio subset it needs (`initialize`, `tools/list`, `tools/call`) as JSON-RPC 2.0 with `encoding/json`.
2. The tool calls the same validation and storage code as `panel submit` for slot verdicts (`panel.Submit`, `cmd/mindspec/panel_submit.go:193`; on a kernel gate, the path of R7.4j) and as `submit` for other step records.
   This includes the schema, model, `reviewed_sha` and hygiene checks and R1.9 slimming. For each refusal that `panel submit` or `submit` gives, the tool gives the same refusal and stores nothing.
   It takes the same locks and writes to bd.
3. A validation error returns to the agent as the tool result. The agent can retry in the same session. There is no relaunch and no new step.
4. Authority comes from a submission token that mindspec mints at launch. No file grants authority.
   a. Each launch mints a random 256-bit token for one target: `panel launch <slug> <slot>` (process slot), `panel checkout --slot <slot> --dispatch` (harness slot) and `lease <step>` for an agent step kind other than review-slot.
      A slot target is one panel, round, slot and attempt. A step target is one step and lease generation. A kernel-gate slot has one token (R7.4j).
      The store keeps only the token's sha256, in the attempt's dispatch record or the lease record. No file, log or process argv that mindspec writes holds the token.
      For those step kinds, `lease <step>` prints the submission token once, on its own line, apart from the lease token. `panel checkout --dispatch` prints it once, on its own line after the slot directory line.
   b. A token is valid only while its target is current. For a slot: the attempt is the latest dispatched attempt, it has no ended outcome, and the round has not landed.
      For a step: the lease generation is current, and the lease is not released or expired (R10.6 pauses expiry during a halt). A new attempt or a new lease generation makes the earlier token invalid.
   c. Process slot: `panel launch` passes the token to the tool server in the MCP attach entry that it builds, through the server's environment variable `MINDSPEC_TOOL_TOKEN`.
      The server args name the target and hold no token. The agent does not need the token.
      The launch args set the server's mode. The variable does not. A server whose args name a target is bound. A server whose args name no target is unbound (R7.4d).
      A bound server takes its token only from `MINDSPEC_TOOL_TOKEN` and its target only from its args. It refuses a call that has a `token` or `target` argument, and stores nothing. Without the variable, it refuses every call (R7.5).
      The tool call has the argument `payload` (the verdict or record). A call to an unbound server also has the arguments `token` and `target`.
      The target is a launch arg or a call argument, separate from the payload. The payload's slot, round, step and lease fields must equal the target (R7.4g). A payload is not refused because it names its own slot and round.
   d. Harness slot and step: the dispatch verb prints the token once. The orchestrator puts it only into that agent's prompt.
      The agent passes the token and the target in its tool call when its harness attaches an unbound tool server.
      Otherwise it runs `panel submit` or `submit` with `--token -` and the token on stdin.
      With `--token -`, the verdict or record comes from a path (`--file <path>`, `--record <path>`). `panel submit --token - --file -` is refused.
      This second route is also launch-bound and target-bound: the verb checks the token and runs the same validation as the server.
   e. No agent result is stored without a valid submission token for its target. `panel submit` refuses every slot verdict that has no valid token for the slot's current dispatched attempt.
      A slot with no dispatched attempt is refused. The recovery line names `panel checkout --slot <slot> --dispatch` for a harness slot and `panel launch <slug> <slot>` for a process slot.
      `submit` refuses an agent record kind (implement, fix, lens, verify, change-judge, review-slot) without a valid submission token for the step's current lease. For a review-slot step, that token is the kernel-gate slot token (R7.4j). The lease token never authorises an agent record kind:
      `submit` of an agent record kind with `--lease` or `--lease-file` refuses, and its recovery line names `--token -` with the submission token that `lease <step>` printed.
      For a review-slot step on a harness slot, the recovery line names `--token -` with the token that `panel checkout --slot <slot> --dispatch` printed. On a process slot, it names `mindspec panel launch <slug> <slot>`, because only the bound tool server holds that token. It does not name `lease <step>`.
      A step with no current lease is refused, and the recovery line names `lease <step>`.
      `submit <decision>` takes the lease token, as today.
   f. For steps in tool-server mode, `lease <step> --tool-binding <family>` names a `panel.runners` entry by its `family`. That runner's `tool_attach` value (R7.5) selects the attach entries.
      `lease` then also prints the MCP attach entry (command, args and the variable name) and the R7.5 `-c` entries for that `tool_attach` value. The entry's args name the step target, so the server is bound. The orchestrator sets `MINDSPEC_TOOL_TOKEN` on the process that it launches.
      `lease --tool-binding <family>` refuses a family that has no runner and a runner that has no `tool_attach`, and takes no lease. The recovery line names `tool_attach: codex` and `lease <step>` without `--tool-binding`.
      `lease` of a review-slot step refuses `--tool-binding`.
   g. On every call, the server and the submit verbs compare the token's sha256 with the stored hash of the named target. Then they check that the target is current (R7.4b).
      These checks and the writes run under one lock: for a slot verdict, the panel disposition lock that `panel.Submit` takes (`internal/panel/submit.go:58`); for a step record, the phase lock of the compare-and-set re-read (R1.5); for a kernel-gate slot, both, in the R7.4j order.
      Schema, model and hygiene validation run before the lock (R1.8).
      The payload's slot, round, step and lease must equal the target. A token for target A never stores a result for target B. On any failed check, the call refuses and writes no record, no receipt and no state.
   h. Submit normalises a payload before it compares it: R1.9 redaction and slimming, then R10.3 SHA resolution and `command` drop. When the normalised payload equals the record already stored for the same target (the same record hash, R1.9f), the call returns success with the same result as the first call, on both routes. It completes the missing writes when the receipt is missing (R1.6) and writes nothing else.
      This holds while the target is current, after that submission ended the attempt as submitted, and after the step closed with its receipt. Every other payload must pass R7.4b.
   i. Threat model. The codex sandbox limits writes, not reads. A sandboxed agent can read the host's files, prompt files and session transcripts included. So it can read a token that the orchestrator put into a harness prompt.
      The token defends against a sandboxed process-slot agent for two reasons. Its tool server takes its token and its target only from its launch environment and args, never from the tool call (R7.4c).
      The sandbox cannot write bd, the panel ledger or the disposition lock, so the agent cannot store a result through `panel submit` or `submit`.
      A tool-server-mode step agent (a step leased with `--tool-binding <family>`, for example a sandboxed codex agent) has the same protection: its bound server takes its token and target only from its launch environment and args.
      Harness agents and harness-mode step agents run without a sandbox, with the user's rights. For them, the token prevents mistakes (a wrong slot, a stale attempt), not attacks.
   j. Kernel-gate slot. A slot of a bead or final-review gate panel is also a review-slot step. It has one token, one target and one storage path.
      `lease <review-slot step>` takes the lease and prints no submission token. The slot launch (`panel launch` or `panel checkout --dispatch`) mints the token. It refuses when the step has no current lease, and its recovery line names `lease <step>`.
      The target is the slot attempt together with the step's lease generation at that launch. The token is valid only while the R7.4b slot checks and step checks both pass. A re-dispatch under the same lease makes the earlier token invalid.
      The tool server, `panel submit --token -` and `submit <step> --token -` store through one path: the kernel submit stores the verdict through `panel.Submit`, then closes the step and writes its receipt.
      The verdict is the call's payload or the `--file` or `--artifact` path that the call names, never the attempt's `verdict.json`.
      The phase lock is the outer lock and the panel disposition lock is the inner lock, as today. `panel submit` refuses `--lease`.
      For a harness slot, the recovery line names `--token -` with the token that `panel checkout --slot <slot> --dispatch` printed. For a process slot, it names `mindspec panel launch <slug> <slot>`.
      The kernel loop runs the slot launch from the action. A review-slot action has a `launch` argv (new field of `Action`, `internal/next/kernel/contract.go`), chosen by the slot's runner:
      `mindspec panel checkout <slug> --slot <slot> --dispatch` for a harness runner, and `mindspec panel launch <slug> <slot>` for a process runner. Other action kinds have no `launch` argv.
      The loop runs the actions in this order: `claim`, then `launch`, then `brief` and `submit`. For a harness slot, the orchestrator keeps the token that `launch` printed and puts it only into the agent's prompt.
      For a process slot, `launch` runs the agent, and the tool server stores the verdict; the action has no `brief` and no `submit` argv.
5. A process runner selects its tool attach with the new runner key `tool_attach` (`internal/config/runners.go`, `Runner`). The only value is `codex`.
   For `tool_attach: codex` the launcher adds `-c mcp_servers.<name>.command=...`, `-c mcp_servers.<name>.args=[...]`, `-c mcp_servers.<name>.env_vars=["MINDSPEC_TOOL_TOKEN"]` and `-c mcp_servers.<name>.default_tools_approval_mode="approve"`.
   The `env_vars` entry makes codex pass the variable to the server; the spike did not test it. A Validation Proof tests it on the real launcher.
   When a bound server starts without the variable, it answers every call with an error that names `MINDSPEC_TOOL_TOKEN` and stores nothing.
   It records that state in the attempt directory, with no token bytes. The slot then ends with no result (R7.7), and the recovery line says that the tool server got no `MINDSPEC_TOOL_TOKEN`.
   If codex does not forward the variable through `env_vars`, the plan stops and returns to the spec owner. The token must not go into argv (R7.4a). Without the approval entry, exec mode fails every tool call ("requires approval, but approval policy is never").
   It also adds `-c sandbox_workspace_write.exclude_slash_tmp=true` and `-c sandbox_workspace_write.exclude_tmpdir_env_var=true`. Without them, workspace-write lets shell commands write `/tmp` and `$TMPDIR`.
   Config load accepts a process runner without `tool_attach` and prints one warning that names the runner. `panel launch` refuses a slot on that runner, because the runner has no result path.
   The recovery line says to add `tool_attach: codex` for a codex runner, or to change the runner to `kind: harness`.
   The runner key `output` is optional and is not validated (the check "output must be stdout or file" in `internal/config/runners.go` is removed). It has no effect. Config load prints one warning that names it.
6. The mode follows the runner. A process runner slot is in tool-server mode. A harness runner slot is in harness mode (R7.4d).
   A step is in tool-server mode when its current lease was taken with `--tool-binding <family>`. Otherwise it is in harness mode (R7.4d).
   A kernel-gate slot follows its runner, as a slot (R7.4j).
7. The verdict-file hand-off is removed. `panel launch` must not read `verdict.json` or a stdout verdict block, and must not submit a verdict (today `internal/panellaunch/launch.go:176-178`, `cmd/mindspec/panel_launch.go:360`).
   After the process exits, `panel launch` reads the store. When the bound attempt has a submission, the attempt ends as submitted. Otherwise it ends with no result, and the recovery line names `mindspec panel launch <slug> <slot>` in the form that starts a new attempt in that state.
   `panel recover` reads the same hand-off (`cmd/mindspec/panel_recover.go:78`) and is removed, with its `recover` submission source in `panel.Submit`.
8. The slot brief and the conduct rule `panel.submit` (`internal/rules/rules.yaml:9`) name the submit tool in tool-server mode and `panel submit --token -` in harness mode. No brief and no rule says "output channel".
   Every shipped surface that names `panel recover`, the `recover` source or the "output channel" changes to the R7 routes and the R7.7 outcomes:
   the panel-run skill (`plugins/mindspec/skills/ms-panel-run/SKILL.md`: its slot-state table and recovery line), the panel workflow (`plugins/mindspec/workflows/ms-panel.js`: its allow-list and recover branch),
   the process-slot refusal in `internal/panel/submit.go` (today it names `panel recover`), the plugin README (`plugins/mindspec/README.md:132`), the user guide `project-docs/user/guides/review-panels.md` and `.mindspec/domains/workflow/interfaces.md`.
   The README and user guide runner examples show a codex process runner with `tool_attach: codex` and no `output`, and a harness runner for any other tool.
   Every shipped surface that tells an agent or orchestrator how to submit an agent result changes to the R7.4 routes:
   - the loop skills `ms-bead-impl`, `ms-bead-fix`, `ms-bead-cycle`, `ms-panel-tally` and `ms-spec-autopilot` (step 2 runs `claim` and `brief`; step 3 submits with the lease token after the agent returns). Step 2 runs the `launch` argv after `claim` when the action has one (R7.4j). The orchestrator puts the submission token into the agent's prompt, and the agent submits;
   - the `ms-panel-run` harness steps (the prompt gives the token and `panel submit --file <path> --token -`) and its process-slot rows (`panel launch`). On a kernel gate, each slot is run by the action route of R7.4j: `lease <step>`, then the `launch` argv;
   - `ms-spec-final-review` (steps 2-3 run the `final_review` gate through `ms-panel-run` and `panel checkout`): it runs each kernel-gate slot by the same action route;
   - `dispatch()` in `plugins/mindspec/workflows/ms-panel.js`: it reads the slot directory and the token from `panel checkout --dispatch`, puts the token only into the agent prompt, and builds the `--token -` submit command;
   - the slot prompt (`internal/panel/prompt.go:83-86`), the action `submit` argv (`internal/next/kernel/reducer.go:389`) and the record brief's submit line (`internal/next/kernel/brief.go:146`), which name `--lease` today;
   - the kernel-gate slot path (R7.4j): the `panel submit --lease` branch and its refusal (`cmd/mindspec/panel_submit.go:219-241`) and the slot prompt's lease step (`cmd/mindspec/panel_prompt.go:165`);
   - `project-docs/user/guides/autonomy.md` (the `submit <step> --lease <token>` examples) and `project-docs/user/guides/review-panels.md` (the harness `panel submit --file` lines).
   Setup writes the copies under `.claude/` from the plugin sources. They are not edited by hand.
   Setup refreshes an installed skill or workflow only when it equals the shipped content or a byte-exact snapshot under `internal/setup/historical_skills/<name>.<tag>.md` or `internal/setup/historical_workflows/<stem>.<tag>.js` (`internal/setup/skills.go:29`).
   So each edited skill or workflow whose current content has no snapshot gets one before the edit.

Feasibility evidence (spike, macOS only; Linux is untested): Codex 0.163 in `-s workspace-write` started the stdio MCP server outside its command sandbox.
The shell could not write outside the slot or connect to localhost. The tool server wrote a file and opened a localhost TCP connection.
An invalid payload got an error, and the agent retried in-session about 3 s later.

### R8. Config resolves from the spec worktree (D8)

1. When the cwd is inside a spec worktree, config loads from that worktree's `.mindspec/config.yaml`.
2. When the worktree config and the main checkout config differ, the command prints one warning line that names the two files.
3. The panel isolation root stays in the main checkout (`internal/panel/slotlayout.go:46`). `panel checkout` and `panel create` create it when it is missing, then run the ignore check.
4. When the isolation root is not ignored, the recovery line names the ignore file and the exact entry to add. It does not say `mindspec init`.

### R9. Plan approval checks domain ownership (D9)

1. `plan approve` and `validate plan` map each planned file path to its owning domain with the same ownership rules that `complete` uses.
2. When an owning domain is not in the spec's `## Impacted Domains`, the command reports the path and the domain.
3. This report is an error at `plan approve` and at `validate plan`. The recovery line names the domain to add to `## Impacted Domains`.
   A test path belongs to its own owning domain. It is not co-owned by the domain of the code it tests.
4. A path with no owner is a warning, not an error.

### R10. Small defects

1. **Context rendering.** A work item's description is rendered as fenced multi-line text, not one escaped line. Control bytes stay escaped. No code cite.
2. **Checkout prune.** `panel checkout --prune` removes checkouts only. It keeps every `verdict.json` and the panel's ledger files. Source: `cmd/mindspec/panel_checkout.go:295`.
3. **Verdict schema.** Source: `internal/panel/verdict_v2.go:36`, `:90-91`.
   a. `reviewed_sha` accepts an unambiguous short SHA (7 or more hex digits). Submit resolves it to the full SHA before it stores the verdict. An ambiguous short SHA is refused.
   b. A `command` field on a traced item is dropped from the stored record. Submit prints a warning that names the field path. `panel schema` output states this rule.
4. **Lease token input.** `submit`, `lease --renew` and `lease --release` accept the token from a file (`--lease-file <path>`) or from stdin (`--lease -`). The argv form stays for compatibility. Help text recommends the file or stdin form. Source: `cmd/mindspec/submit.go:79`.
5. **Status exit.** `next-action` keeps its exit codes (work 0, wait 3, halted 4, done 5). It prints no `Error:` line for wait, halted or done. Only a real failure prints `Error:`. Today `cmd/mindspec/next_action.go:37` wraps the status in an error.
6. **Lease TTL during a halt.** The lease TTL clock pauses while the spec has the kernel's `halted` status. It restarts when the halt clears. Source: `internal/next/kernel/lease.go:81-104`.
7. **Brief selector.** `brief` accepts `--spec <id>` like the other kernel verbs. Source: `cmd/mindspec/brief.go:13`.
8. **Closed bead.** `next-action` does not list `complete <id>` for a bead that is closed and merged. This holds after `--override-adr` and `--resolve-merge`. No code cite.
9. **Brief wording.** A brief contains only the submit rule for its mode (R7.4d, R7.6, R7.8). No code cite beyond R7.8.
10. **Spec create redirect.** `spec create` prints a redirect only to the worktree of the spec it just created. It never prints another spec's worktree.
    Source: `worktreeRedirect` (`cmd/mindspec/instruct_tail.go:42-47`) prints `guard.ActiveWorktreePath` (`internal/guard/guard.go:177`), the active worktree from state. It does not take the new spec's id.

## Scope

### In Scope
- `internal/next/kernel/` store, state, lease, brief, record submit, completion check and reducer code.
- `internal/panel/` brief regions, verdict schema and slimming, submit tool server, checkout prune; `internal/panellaunch/` tool server attach and removal of the verdict-file read.
- The submission token minted by `panel launch`, `panel checkout --dispatch` and `lease`; the tool attach printed by `lease --tool-binding`; the token check in `panel submit` and `submit`; the kernel-gate slot token and storage path (R7.4j), which replaces the `panel submit --lease` branch; the removal of `panel recover` and its `recover` source.
- Every shipped surface that names `panel recover` or the "output channel" (R7.8): `plugins/mindspec/skills/ms-panel-run/SKILL.md`, `plugins/mindspec/workflows/ms-panel.js`, the refusal in `internal/panel/submit.go`, `plugins/mindspec/README.md`, `project-docs/user/guides/review-panels.md` and `.mindspec/domains/workflow/interfaces.md`.
  The README and user guide runner examples. The `.claude/` copies follow from setup and are not edited.
- Every shipped surface that tells an agent or orchestrator how to submit (R7.8): the five loop skills, the `ms-panel-run` harness steps and process-slot rows, `ms-spec-final-review`, `dispatch()` in `ms-panel.js`, the slot prompt, the action `submit` argv and the new action `launch` argv (`Action` in `internal/next/kernel/contract.go`), the record brief, `autonomy.md` and `review-panels.md`.
  A pre-change snapshot under `internal/setup/historical_skills/` or `historical_workflows/` for each edited skill or workflow that has none.
- The `complete --check` passages of `autonomy.md` and `review-panels.md` (R5.1).
- This repo's `.mindspec/config.yaml`: its codex process runner gets `tool_attach: codex`.
- `internal/complete/` and `internal/executor/` merge order, resolve-merge, override source, coverage manifest rule.
- `internal/validate/` and `internal/approve/` plan domain check, bead design field, labels at creation, fork SHA.
- `internal/workspace/`, `internal/config/` and `internal/phase/` worktree root, config source and lock scope.
- `internal/bead/` keyed bd calls; `internal/setup/` surface scan; `internal/guard/` redirect source; `internal/rules/rules.yaml` submit rule.
- `cmd/mindspec/` verbs listed under Impacted Domains, and the new verbs `tool-server`, `repair lens`, `repair requirements-digest` and `bead override-adr`.
- Tests for each requirement, including the scoped-read test (R1).

### Out of Scope
- Lane-kit ledger transitions under `.agents/lane/`. They are not product.
- Consumer repo and host issues: disk, Docker, codex sandbox network, pip-audit advisories, Dolt server mode migration.
- Panel convergence policy (see "Notes on candidate follow-ups" below Open Questions).
- A union merge driver for append-only domain docs.
- A verb to swap a slot's model in a round.
- A result path for a process runner other than codex. Such a runner loads with a warning, and `panel launch` refuses it (R7.5). Its path is `kind: harness`.

## Non-Goals

- No change to the kernel's state model, step kinds or gate rules except: the completion check as an `--apply` action with an UNVERIFIED result (R5.3), the lease TTL pause during a halt (R10.6), the lens reopen transition (R4.3), the epic fork SHA field (R2.1), merge-before-close (R6.1),
  the closed-without-receipt resumable state (R1.6), the redacted-text finding and veto identity (R1.9g), the new `panel create` refusals on kernel gates (R3.2, R3.3), the wider hygiene refusal at `submit` (R4.2), and the tool submission source with the launch-bound submission token and its checks (R7.4).
- Kernel specs started before this change are not supported. There is no label migration or backfill. Such a spec gets "no epic found" (R1.4).
- No change to bd itself. When bd lacks a keyed call, the kernel uses the smallest set of existing calls that meets R1.1.
- No new review personas or panel sizes.
- No co-ownership of test paths. Co-ownership is a new ownership rule.

## Acceptance Criteria

- [ ] R1: A recording bd stub runs `submit` for each record kind (review-slot, lens, verify, implement, fix, change-judge, decision), `panel create`, `next-action`, and `next-action --apply` for each Ordinary and Halt rule in `RuleContracts` (`internal/next/kernel/contract.go`) and for the completion check, on stores of 50 and 2000 records.
  No `list` call lacks `--label spec:<slug>`. No id appears in two read results (list or keyed) of one command, except: an id that a slug-resolution keyed read returned before the first list, and one keyed re-read per write pass of an id that the pass writes. After the first list, no keyed read returns an id that the list returned, except that re-read. The write calls are the same for both store sizes. The receipt is the last write.
- [ ] R1: `spec approve`, `plan approve`, `lease`, `submit` and `next-action --apply`, run against the recording stub, pass `spec:<slug>` on every `create` they send. No test fixture seeds the label.
- [ ] R1: On a store that holds two specs, the scoped read returns only the target spec's items.
- [ ] R1: `next-action --spec <short id>` run from the main checkout (spec directory absent there, local spec branch present), `next-action <step key>`, `next-action <bd id that is not a step key>` and `next-action` from a spec worktree each resolve the slug before the first list. Outside a spec worktree with no spec, the command refuses and names `--spec`.
- [ ] R1: On a spec whose items lack the label, a kernel command exits non-zero with "no epic found" and a recovery line. For a spec with a spec branch and no epic, the recovery line names `mindspec spec approve <slug>`.
- [ ] R1: A test fails each non-receipt write of a command in turn. For each, the exit is non-zero, no receipt exists, and a rerun exits 0 with a store equal to the no-failure run. A second case fails the receipt write itself, with the same checks.
- [ ] R1: A REQUEST_CHANGES slot record with 100 commands, each with a 4096-byte tail and a 4 KB `cmd`, stores each `tail` as `""` and no `inputs_read`, and each stored `cmd` is at most 160 bytes. The stored record parses with `panel.ParseVerdictV2`.
- [ ] R1: An APPROVE and a VOID record with a 10 KB rationale each store at most 500 bytes of it, marker included, as valid UTF-8. A rationale with a multi-byte rune across byte 500 is cut before that rune. An APPROVE rationale with a `/Users/` path that starts at byte 490 stores `<path>`, not part of the path. An APPROVE record with `hard_block` and a 10 KB rationale stores it whole.
- [ ] R1: A REQUEST_CHANGES and a REJECT record with a 10 KB rationale store the rationale and change list whole. For payloads whose rationale and items hold a `/tmp/` path token, the REJECT veto identity and each REQUEST_CHANGES item hash computed from the stored record equal the ones computed from the submitted payload. An item with no path token keeps its current hash.
- [ ] R1: The hash of each stored record matches its receipt.
- [ ] R1: A round record holds no copy of the lens list.
- [ ] R1: After `plan approve` on a spec whose `## Requirements` section is 100 KB or more, each bead's `design` field is under 2 KB, and a brief renders the requirements from the spec branch tip. A changed section makes brief rendering refuse with a recovery line that names `repair requirements-digest`. After that verb runs, the brief renders.
- [ ] R1: A test asserts that the phase lock is not held while git or brief work runs (lock-hold hook records only re-read and writes).
- [ ] R2: `spec approve` writes the fork SHA to the epic metadata. `plan approve` writes it for a spec that has none.
- [ ] R2: A test repo where local `main` is 100 commits behind `origin/main` produces a final brief whose diff covers only the spec's changes.
- [ ] R2: A spec with no recorded base gets a brief that diffs from `merge-base origin/<default branch>` and states the fallback. With no `origin/<default branch>`, the brief command exits non-zero and names the ref.
- [ ] R2: A diff over 256 KiB produces a path list and a `git diff` command, no diff text, and a brief under 300 KiB. The final brief has no bead description text and no spec section text.
- [ ] R3: A test runs `panel create` from a spec worktree. The brief's AC region equals the `## Acceptance Criteria` section of `spec.md` at the reviewed commit.
- [ ] R3: A `spec.md` missing at the reviewed commit makes `panel create` exit non-zero and name the path and the commit. A missing AC section makes it exit non-zero and name the path. An adhoc panel with no AC section keeps the "none" text.
- [ ] R3: On a spec-scoped panel that is not a kernel gate, run from a spec worktree, `panel create` exits 0. Its AC region equals the `spec.md` section at the reviewed commit, or is "no acceptance criteria section found" when the section is absent.
- [ ] R4: For each kind (implement, fix, lens, verify, change-judge, decision), `submit` of a record with `/tmp/` in a string leaf exits non-zero and names the field path. No step closes.
- [ ] R4: The rendered lens brief states the hygiene rule.
- [ ] R4: `repair lens` reopens a closed, unused lens step, and the next `submit` and `panel create` pass. The step's metadata then holds the reason and the prior record digest. `repair lens` on a used step exits non-zero, and the step stays closed.
- [ ] R4: A table test runs each refusal in the R4.5 set and its recovery command in the same state, and the recovery does not return the same refusal. A source scan fails when a call site in the set has no table row.
- [ ] R5: Rendered implement, readiness and fix briefs and the `fix:` hint contain no `complete` command, and the briefs name the plan's verification commands.
- [ ] R5: A failing check after the implement `submit` opens a fix step on the next `--apply`. A store failure in the check records UNVERIFIED, and the next `--apply` retries it. A bead with an override stored by `bead override-adr` passes the kernel-run check.
- [ ] R5: A readiness run whose store call fails returns UNVERIFIED, not NOT READY.
- [ ] R5: A scan of `project-docs/user/**` finds no `mindspec complete` command with `--check`.
- [ ] R6: A clean `complete` produces the merge commit before the close (recorded call order). A merge conflict leaves the bead open. After resolve, `--resolve-merge` completes without `--override-adr` again and without a coverage manifest. A second `--resolve-merge` exits 0 with no change. The recorded calls show that `--resolve-merge` does not re-run the stored gates, and that the domain and ADR checks get only the resolution commit's paths.
- [ ] R6: A resolution commit that adds a path in a domain missing from `## Impacted Domains` makes `--resolve-merge` exit non-zero and name the path.
- [ ] R6: `complete --check --override-adr x` exits 0 on a bead that needs the override, and writes nothing (store and git unchanged).
- [ ] R7: A test drives `mindspec tool-server` over stdio with the token of slot A. A payload for slot B is refused. A payload for slot A with a different round is refused. An invalid payload returns its schema error. A valid retry in the same session is stored.
- [ ] R7: After `panel launch`, `panel checkout --dispatch` and `lease <step>`, the store holds the token's sha256 and not the token. No file under the repo, the git common dir, the slot dir or the panel dir holds the token bytes. No argv that `panel launch` builds holds them.
- [ ] R7: A token minted for slot A, sent with slot B's target and slot B's payload, is refused through the tool server and through `panel submit --token -`. A token for step A, sent with step B's target and payload, is refused through the tool server and through `submit --token -`. No record, receipt or state changes.
- [ ] R7: For each state below, a valid payload that is not yet stored, sent with the token through the tool server and through the submit verb, is refused, and no record, receipt or state changes:
  (a) attempt 2 is dispatched while the attempt-1 server stays alive; (b) the round has landed; (c) the attempt ended with no result; (d) the lease is released; (e) a new lease generation exists; (f) a fake clock is past the lease TTL with no halt. After (a), the attempt-2 server stores its payload.
- [ ] R7: A harness `panel submit` for a dispatched attempt and a `submit` of an implement record for a leased step, each with no token, are refused, and no record, receipt or state changes.
- [ ] R7: A `panel submit` with no token for a slot that has no dispatched attempt is refused, and nothing changes. The recovery line names `panel checkout --slot <slot> --dispatch` for a harness slot and `panel launch` for a process slot.
- [ ] R7: For each agent record kind (implement, fix, lens, verify, change-judge, review-slot), `submit` with the current lease token and no submission token exits non-zero, and no record, receipt or state changes. The recovery line names `--token -`, except for a process review-slot. For a harness review-slot, it names `--token -` and `panel checkout --slot <slot> --dispatch`. For a process review-slot, it names `mindspec panel launch <slug> <slot>`, and running that line in the same state starts a new attempt. No review-slot recovery line names `lease <step>`. `submit <decision>` with the lease token passes.
  `submit <implement step> --token -` on a step with no current lease exits non-zero, and its recovery line names `lease <step>`.
- [ ] R7: A tool server started with slot A's token, called with slot B's valid token and slot B's target and payload, refuses, and nothing changes. The same server refuses a call that carries slot A's own token or target. A decision payload through the tool server is refused.
- [ ] R7: A tool server started with slot A's target args and no `MINDSPEC_TOOL_TOKEN`, called with harness slot B's valid token, target and payload, refuses with an error that names the variable. No record, receipt or state changes.
- [ ] R7: A kernel bead gate has one process slot and one harness slot. The process slot submits through the tool server, and the harness slot through `panel submit --token -`. Each review-slot step closes with a receipt, and the round tallies.
- [ ] R7: On a kernel bead gate, a slot is re-dispatched under the same lease generation. The attempt-1 token, with a valid payload, is refused through the tool server, `panel submit --token -` and `submit <step> --token -`, and nothing changes.
  `panel submit --lease <current lease token>` with no submission token is refused for each slot, and nothing changes. `lease <review-slot step>` prints no submission token.
  For the harness slot, the recovery line names `--token -` and `panel checkout --slot <slot> --dispatch`. For the process slot, it names `mindspec panel launch <slug> <slot>` and not `--token -`, and running that line in the same state starts a new attempt.
- [ ] R7: On a kernel bead gate with no current lease on a slot's review-slot step, `panel checkout --slot <slot> --dispatch` and `panel launch <slug> <slot>` exit non-zero, store no token hash and print no token. The recovery line names `lease <step>`.
- [ ] R7: On a kernel bead gate with one harness slot and one process slot, a test runs the `next-action --apply` actions as printed, in order (`claim`, `launch`, `brief`, `submit` for the harness slot; `claim`, `launch` for the process slot), with stub agents that submit a valid verdict. Each review-slot step closes with a receipt, and the stored verdict is bound to its attempt. Each review-slot action's `launch` argv names `panel checkout --dispatch` for the harness slot and `panel launch` for the process slot. The process-slot action has no `brief` argv and no `submit` argv. The bead's implement action, printed earlier in the same run, has no `launch` argv.
- [ ] R7: With a runner `{family: codex, kind: process, tool_attach: codex}`, `lease <implement step> --tool-binding codex` prints an attach entry whose args name that step's target and hold no token bytes, and the six `-c` entries of R7.5. A server started from that entry without `MINDSPEC_TOOL_TOKEN` refuses a call that carries step B's valid token, target and payload, and nothing changes. With the variable set, a valid payload closes the step with a receipt.
  The step's rendered brief is the tool-server-mode brief. `lease <review-slot step> --tool-binding codex` exits non-zero.
  `lease <implement step> --tool-binding <family>` for a runner with no `tool_attach` (a harness runner, and a process runner) and for a family with no runner exits non-zero, prints no `-c` entry, and takes no lease. Its recovery line names `tool_attach: codex`.
- [ ] R7: `panel submit --token - --file -` is refused.
- [ ] R7: An identical retry of a stored payload returns success with a result equal to the first call's. The payload has `commands_run` tails, `inputs_read`, a 10 KB APPROVE rationale, a `/Users/` path and a 7-digit `reviewed_sha`. This holds through the tool server and through `panel submit --token -` (or `submit --token -` for a step), in three states: the target is current, the attempt ended as submitted, and the step closed with its receipt.
  With the receipt write failed on the first tool call, an identical retry through the tool server completes the missing writes, and the store equals the no-failure run.
- [ ] R7: For each refusal class of `panel submit` and `submit` (schema, model, `reviewed_sha`, path hygiene for implement, fix, lens, verify and change-judge), the tool server returns the same refusal for the same payload and stores nothing. For a valid payload, the stored record equals the one `panel submit` (or `submit` for a step record) stores.
- [ ] R7: The codex runner argv that `panel launch` builds holds the six `-c` entries of R7.5: `mcp_servers.<name>.command`, `mcp_servers.<name>.args`, `mcp_servers.<name>.env_vars=["MINDSPEC_TOOL_TOKEN"]`, `mcp_servers.<name>.default_tools_approval_mode="approve"`, `sandbox_workspace_write.exclude_slash_tmp=true` and `sandbox_workspace_write.exclude_tmpdir_env_var=true`.
- [ ] R7: A config with a process runner that has no `tool_attach` loads with exit 0 and one warning that names the runner. `panel launch` on that runner exits non-zero, and its recovery line names `tool_attach: codex` and `kind: harness`. A runner with any `output` value loads with one warning that names `output`.
- [ ] R7: A process slot whose agent writes `verdict.json` and a stdout verdict block but makes no tool call ends with no result. No verdict is stored. Its recovery line names `panel launch`, and running that line starts a new attempt. A process slot whose agent makes a valid tool call ends as submitted. `panel recover` is not a command.
- [ ] R7: A tool server started with a slot's target args and without `MINDSPEC_TOOL_TOKEN` refuses a valid payload with an error that names the variable. The slot ends with no result, and its recovery line names the variable.
- [ ] R7: A workflow fixture (`plugins/mindspec/workflow_fixture_test.go`) with one harness slot reads the token from `panel checkout --dispatch`, puts it only into the agent prompt, and ends with the slot submitted through `panel submit --token -`.
- [ ] R7: A scan of `plugins/mindspec/**` and `project-docs/user/**` finds no `submit` command that passes `--lease` with `--commit`, `--record` or `--artifact`, and no `panel submit --file` without `--token -`. A rendered harness-mode implement, fix and record brief, a harness-mode slot prompt on a kernel gate and on another gate, and an action `submit` argv name `--token -` and no `--lease`. A tool-server-mode slot prompt and step brief name the submit tool, and neither `--token -` nor `--lease`.
- [ ] R7: `mindspec setup claude` over an install equal to the pre-change plugin content refreshes every edited skill and workflow, with no user-modified notice.
- [ ] R7: A test scans the shipped surface (string literals in non-test Go files under `cmd/` and `internal/`, `internal/rules/rules.yaml`, `plugins/mindspec/**`, `project-docs/user/**` and `.mindspec/domains/workflow/interfaces.md`) and finds no `panel recover` and no "output channel". No rendered slot brief contains "output channel".
- [ ] R8: From a spec worktree whose config differs from main, `config show` prints the worktree values and one warning that names both files. With equal configs it prints no warning.
- [ ] R8: `panel checkout` and `panel create` in a repo with no isolation root create it and succeed. The not-ignored hint names the ignore entry, not `mindspec init`.
- [ ] R9: `plan approve` and `validate plan` on a plan with a path owned by a domain missing from `## Impacted Domains` exit non-zero and name the path and domain. A test path whose domain is missing is refused the same way. An unowned path gives a warning and exit 0.
- [ ] R10.1: A multi-line description renders on several lines inside a fence. A control byte in it renders escaped.
- [ ] R10.2: `panel checkout --prune` leaves every `verdict.json` and ledger file in place.
- [ ] R10.3: A 7-digit `reviewed_sha` is stored as 40 hex digits. An ambiguous short SHA is refused. A traced item with a `command` field is stored without it, with a warning that names the field path. `panel schema` output states the drop rule.
- [ ] R10.4: `submit`, `lease --renew` and `lease --release` each accept `--lease -` (stdin) and `--lease-file`. The test drives the cobra command; its args slice and every argv the recording bd stub sees contain no token.
- [ ] R10.5: `next-action` on a `wait` state exits 3 with no `Error:` line. Halted exits 4 and done exits 5, each with no `Error:` line.
- [ ] R10.6: With a fake clock, a test halts a spec for longer than the lease TTL and clears the halt. The lease is still valid, and its remaining TTL equals the remaining TTL at the start of the halt.
- [ ] R10.7: `brief --spec <id> <step>` exits 0, and its output is byte-identical to `brief <step>`.
- [ ] R10.8: After `complete --override-adr` and after `--resolve-merge`, `next-action` does not list `complete` for that bead.
- [ ] R10.9: A tool-server-mode brief names the submit tool and not `panel submit`. A harness-mode brief names `panel submit --token -` (or `submit --token -` for a step) and the tool call, and no other submit route.
- [ ] R10.10: With an older spec worktree active, `spec create` for a new spec prints no redirect to the older worktree.
- [ ] `TestSurfaceRefs_NoInternalReferences` (`internal/setup/surface_refs_test.go:391`) passes on the changed messages, help text, briefs and README.

## Validation Proofs

- `go test ./internal/next/... ./internal/panel/... ./internal/panellaunch/... ./internal/complete/... ./internal/executor/... ./internal/validate/... ./internal/approve/... ./internal/config/... ./internal/workspace/... ./internal/phase/... ./internal/bead/... ./internal/guard/... ./internal/rules/... ./internal/setup/... ./cmd/mindspec/...`: all pass, including the new R1-R10 tests.
- `go test ./cmd/mindspec/ -run ScopedRead -v`: prints each bd call per command and action for 50 and 2000 records. It lives in `cmd/mindspec` so it can drive `panel create` (`tryKernelPanelCreate`, `cmd/mindspec/panel_kernel.go:262`).
- `make build && ./bin/mindspec brief <final step>` on a test spec with a stale local `main`: the brief size is under 300 KiB and the diff base is not local `main`.
- Real codex launcher (macOS, codex 0.163, `-s workspace-write`): `panel launch` of a codex process slot whose agent makes one valid tool call stores a result bound to that attempt, and the attempt ends as submitted.
  No file under the repo, the slot dir or the panel dir holds the token bytes. Two mutations must each make the run end with no result: a wrong variable name in the `env_vars` entry, and a codex child environment without `MINDSPEC_TOOL_TOKEN`.
  The plan names the env-gated test that runs this proof. A missing codex binary fails the proof; it does not skip.
- `golangci-lint run`: no new findings.

## Open Questions

- [x] R1.7 body location: reversed — bodies stay in bd. In older stores, design copies were most of a full store dump. In the trial spec's own items they were only 3%, and kernel step records were 74% (R1.9 caps them). R1.7 now removes the copied Requirements text from bead `design` fields.
- [x] R1 bounds: no fixed counts. Reads are label-scoped or keyed, the receipt is last, and a rerun converges.
- [x] R1 labels: no migration or backfill. Specs started before this change are not supported.
- [x] R7 submission: every agent result, harness slots and steps included, goes through a launch-bound submission token. There is no verdict file hand-off. The orchestrator records a decision with `submit <decision>`.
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

- **Status**: APPROVED
- **Approved By**: user
- **Approval Date**: 2026-12-10
- **Notes**: Approved via mindspec approve spec