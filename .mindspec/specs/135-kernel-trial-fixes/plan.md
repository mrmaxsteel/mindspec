---
adr_citations:
    - ADR-0045
    - ADR-0035
    - ADR-0041
    - ADR-0037
    - ADR-0043
    - ADR-0032
    - ADR-0036
approved_at: "2026-12-11T00:51:19Z"
approved_by: user
bead_ids:
    - mindspec-v7gm.1
    - mindspec-v7gm.2
    - mindspec-v7gm.3
    - mindspec-v7gm.4
    - mindspec-v7gm.5
    - mindspec-v7gm.6
    - mindspec-v7gm.7
    - mindspec-v7gm.8
    - mindspec-v7gm.9
spec_id: 135-kernel-trial-fixes
status: Approved
version: "1"
work_chunks:
    - depends_on: []
      id: 1
      key_file_paths:
        - internal/next/kernel/store.go
        - internal/next/kernel/state.go
        - internal/next/kernel/records.go
        - internal/next/kernel/submit.go
        - internal/next/kernel/lease.go
        - internal/next/kernel/pass.go
        - internal/complete/check.go
        - internal/next/kernel/kerneltest/fake.go
        - internal/next/kernel/kerneltest/fakebd/main.go
        - internal/phase/phaselock.go
        - internal/approve/spec.go
        - internal/approve/enrol.go
        - internal/approve/plan.go
        - cmd/mindspec/next_action.go
        - cmd/mindspec/brief.go
        - cmd/mindspec/panel_kernel.go
        - cmd/mindspec/panel_prompt.go
        - cmd/mindspec/scoped_read_test.go
    - depends_on: []
      id: 2
      key_file_paths:
        - internal/panel/verdict_v2.go
        - internal/panel/finding.go
        - internal/panel/submit.go
        - internal/panel/disposition.go
        - internal/next/kernel/verify.go
        - internal/next/kernel/lens.go
        - internal/next/kernel/slot_record.go
        - internal/next/kernel/kerneltest/seed.go
        - cmd/mindspec/panel_kernel.go
        - cmd/mindspec/panel_schema.go
    - depends_on: []
      id: 3
      key_file_paths:
        - internal/next/kernel/brief.go
        - internal/approve/plan.go
        - cmd/mindspec/panel_kernel.go
        - cmd/mindspec/panel_prompt.go
        - cmd/mindspec/repair_requirements.go
        - cmd/mindspec/kernel_e2e_test.go
    - depends_on:
        - 1
      id: 4
      key_file_paths:
        - internal/workspace/workspace.go
        - internal/config/config.go
        - cmd/mindspec/config.go
        - internal/panel/slotlayout.go
        - cmd/mindspec/panel_checkout.go
        - internal/validate/plan.go
        - internal/validate/ownership_resolve.go
        - cmd/mindspec/panel.go
        - internal/guard/guard.go
        - cmd/mindspec/instruct_tail.go
    - depends_on: []
      id: 5
      key_file_paths:
        - cmd/mindspec/tool_server.go
        - internal/panel/toolserver.go
        - internal/panel/token.go
        - internal/config/runners.go
        - internal/panellaunch/launch.go
        - cmd/mindspec/panel_launch.go
        - cmd/mindspec/panel_recover.go
        - internal/panellaunch/realcodex_test.go
    - depends_on:
        - 1
        - 7
      id: 6
      key_file_paths:
        - internal/complete/complete.go
        - internal/complete/check.go
        - internal/complete/kernel.go
        - internal/executor/merge_resumption.go
        - internal/executor/mindspec_executor.go
        - internal/panel/disposition_store.go
        - internal/next/kernel/reducer.go
        - internal/next/kernel/brief.go
        - cmd/mindspec/complete.go
        - cmd/mindspec/bead.go
        - cmd/mindspec/next_readiness_review.go
        - cmd/mindspec/panel_next_block.go
        - .mindspec/adr/ADR-0043-panel-disposition-telemetry-store.md
    - depends_on:
        - 1
        - 2
        - 5
      id: 7
      key_file_paths:
        - internal/panel/token.go
        - internal/panel/submit.go
        - internal/panel/prompt.go
        - internal/panel/brief.go
        - internal/next/kernel/lease.go
        - internal/next/kernel/submit.go
        - internal/next/kernel/record_submit.go
        - internal/next/kernel/contract.go
        - internal/next/kernel/reducer.go
        - internal/next/kernel/brief.go
        - cmd/mindspec/lease.go
        - cmd/mindspec/submit.go
        - cmd/mindspec/panel_submit.go
        - cmd/mindspec/panel_checkout.go
        - cmd/mindspec/panel_launch.go
        - cmd/mindspec/panel_prompt.go
        - cmd/mindspec/tool_server.go
    - depends_on:
        - 7
      id: 8
      key_file_paths:
        - plugins/mindspec/skills/ms-panel-run/SKILL.md
        - plugins/mindspec/skills/ms-bead-impl/SKILL.md
        - plugins/mindspec/skills/ms-bead-fix/SKILL.md
        - plugins/mindspec/skills/ms-bead-cycle/SKILL.md
        - plugins/mindspec/skills/ms-panel-tally/SKILL.md
        - plugins/mindspec/skills/ms-spec-autopilot/SKILL.md
        - plugins/mindspec/skills/ms-spec-final-review/SKILL.md
        - plugins/mindspec/workflows/ms-panel.js
        - plugins/mindspec/workflow_fixture_test.go
        - plugins/mindspec/README.md
        - internal/setup/skills.go
        - internal/setup/surface_refs_test.go
        - internal/rules/rules.yaml
        - project-docs/user/guides/autonomy.md
        - project-docs/user/guides/review-panels.md
        - .mindspec/domains/workflow/interfaces.md
        - .mindspec/domains/workflow/runbook.md
        - .mindspec/domains/workflow/architecture.md
    - depends_on:
        - 1
        - 2
        - 3
        - 5
        - 6
        - 7
      id: 9
      key_file_paths:
        - internal/next/kernel/repair.go
        - cmd/mindspec/repair_lens.go
        - cmd/mindspec/refusal_recovery_test.go
        - cmd/mindspec/scoped_read_test.go
---
# Plan: 135-kernel-trial-fixes

## ADR Fitness

Each touchpoint ADR stays sound. No ADR is superseded.

- **ADR-0045 (binary owns sequence and rules).** Applied. The kernel runs the completion check as an `--apply`
  action (Bead 6). The agent brief no longer carries it.
- **ADR-0035 (agent error contract).** Applied. Every new refusal has one `recovery:` line that leads to a different
  step. Bead 9 proves this for the whole kernel refusal set. The `next-action` exit codes 3, 4 and 5 stay (Bead 1).
- **ADR-0041 (gate before mutate).** Applied. `complete` runs every gate, stores the gate results, then merges,
  then closes (Bead 6). No lifecycle mutation (merge, close) comes before a gate. The stored gate results are a
  record, not a lifecycle mutation. No gate runs after the merge except the resolution-diff checks of
  `--resolve-merge`, which run before that verb's close.
- **ADR-0037 (panel gate contract).** Applied. Brief regions carry the spec's acceptance criteria (Bead 3).
  `panel submit` keeps its validation legs and adds the submission-token leg (Bead 7).
- **ADR-0043 (disposition store).** Applied, with one amendment. The disposition lock stays the inner lock. The
  token check runs under it (Bead 7). The tool server writes only through `panel.Submit`, so the Go-verb append
  rule holds. The rule that R6.4 relaxes is the R11 amendment of ADR-0043 ("Consequences — lifecycle
  completeness (R11)": `complete` gates on the manifest). Bead 6 adds one amendment line there: for a bead whose
  review gate is a kernel gate, the kernel gate pass is the coverage evidence, and `complete` reads no manifest.
  ADR-0037 is not the source of that rule.
- **ADR-0032, ADR-0036 (semantic gates, ownership discovery).** Applied. `plan approve` and `validate plan` use the
  same ownership resolver as `complete` (Bead 4). No co-ownership rule is added.

## Decomposition

Nine beads. Ten requirements cross four domains, and each bead owns one package cluster, so four beads start at
once.

| Wave | Beads | Edges |
|------|-------|-------|
| 1 | 1, 2, 3, 5 | None. Beads 2 and 3 build against the store contract below, not against Bead 1's code. |
| 2 | 4, 7 | 4 -> 1 (the pre-lock path of `tryKernelPanelCreate` and the ignore-result argument of `cleanupPriorRound` and `cleanupPanelCheckouts`). 7 -> 1 (keyed lease and submit reads, the kernel `Submit` lock scope, the `Brief` mark), 2 (payload normalisation for the identical-retry rule, the `panel.Submit` validation order), 5 (token primitive and tool server). |
| 3 | 6, 8 | 6 -> 1 (scoped reads for the kernel-run check), 7 (submission-token submit contract). 8 -> 7 (the workflow fixture needs the `--dispatch` token). |
| 4 | 9 | 9 -> every bead that adds a refusal in its scan set or a repair verb. 9 -> 1 also gives `repair lens` the slug-scoped State. 9 -> 2 gives it the lens record that the round record refers to. |

Longest chain: 1 -> 7 -> 6 -> 9 (also from 2 or 5). It has four beads because of the 6 -> 7 edge: Bead 6's tests
close an implement step with the submission-token submit that Bead 7 builds, and both beads edit `Brief` in
`internal/next/kernel/brief.go`, the action list in `reducer.go` and `scoped_read_test.go`.

**Concurrency overlap.** The table lists every pair of beads with no path between them in the graph (18 pairs) and
the code files that both beads edit. It is the implementer's map. It is not a proof: it comes from the files each
bead names, and it can miss a reader of data that a bead removes. These rules apply to the pairs in it:
Bead 7 owns all changes to the `panel.Submit` body after Bead 2, the `submit` hygiene refusals and the lens-brief
hygiene line; Bead 3 keeps the signatures of `buildDesignField` and `resolvePanelBriefRegions`; Bead 3 adds no test
that closes an agent step with a lease token; Bead 4 puts the plan domain check in `validate.ValidatePlan`, which
`plan approve` calls; in `tryKernelPanelCreate`, Bead 1 owns the `WithPhaseLock` wrapper and the order of the body,
Bead 2 owns the lines of the roster Focus loop, and Bead 3 edits only the kernel-gate refusals; Bead 1 moves the
roster block and the refusals as units and does not edit their lines; Bead 5 owns the config load-warning channel.

| Pair | Code files both edit | Functions (first bead / second bead) |
|---|---|---|
| 1, 3 | `internal/next/kernel/brief.go` | entry marks of `Brief` and `ReviewSlotBody` / `briefBase`, `renderBriefDiff`, `renderBriefContext`, the `ReviewSlotBody` body after its mark |
| 1, 3 | `cmd/mindspec/panel_kernel.go` | `panelKernelStateFn`; `tryKernelPanelCreate` lock wrapper and body order / `tryKernelPanelCreate` kernel-gate refusals |
| 1, 3 | `cmd/mindspec/panel_prompt.go` | entry mark of `resolvePanelBriefRegions` / its body after the mark |
| 1, 3 | `internal/approve/plan.go` | `createBeadsFromParsed` create args, `ApprovePlan` fork SHA / `buildDesignField` body |
| 3, 6 | `internal/next/kernel/brief.go` | `briefBase`, `renderBriefDiff`, `renderBriefContext`, `ReviewSlotBody` / `implement` and `fix` cases of `Brief` |
| 3, 7 | `internal/next/kernel/brief.go` | as above / record-submit tail, submit text and `lens` case of `Brief` |
| 3, 7 | `cmd/mindspec/panel_prompt.go` | `resolvePanelBriefRegions` / `resolvePanelPrompt` |
| 4, 7 | `cmd/mindspec/panel_checkout.go` | `checkoutIsolation`, `cleanupPanelCheckouts` / `dispatchSlot`, the `panelCheckoutCmd` output |
| 2, 3 | `cmd/mindspec/panel_kernel.go` | `tryKernelPanelCreate` roster Focus loop (reads the lens record) / `tryKernelPanelCreate` kernel-gate `spec.md` and AC refusals: separate hunks of one function |
| 4, 5 | `internal/config/config.go` | worktree config selection and its diff warning, outside `loadUncached` / the load-warning channel, filled in `validatePanelConfig` (`runners.go`) |
| 1, 2 | `cmd/mindspec/panel_kernel.go` | `panelKernelStateFn`; `tryKernelPanelCreate` lock wrapper and body order / `tryKernelPanelCreate` roster Focus loop lines. Bead 2 normalises a kernel slot verdict in the body of `slotRecord` (`slot_record.go`). Kernel `Submit` hashes what `slotRecord` returns (`submit.go`: `RecordSHA256: recordDigest([]byte(record))`), so Bead 2 does not edit kernel `Submit`, which Bead 1 restructures. |
| 1, 5; 2, 4; 2, 5; 3, 4; 3, 5; 3, 8; 4, 6; 4, 8; 4, 9; 6, 8; 8, 9 | None | Bead 5 calls `panel.Submit` with its signature unchanged. Bead 6 calls the ownership resolver that Bead 4 changes. |

Three controls catch an overlap that the table misses. (a) A text conflict stops `complete` with a merge conflict.
(b) Each bead that removes or changes stored data or a shared helper finds every production reader with
`grep -rn` over the tree, changes each reader it breaks, lists them in its report, and keeps a test, owned by that
bead, that holds after both beads of a pair merge, in either order. (c) The full `go test` package list of the
Validation Proofs runs on the spec branch before the final review.

**Contracts between beads.** Each contract below has one owner. A consumer bead seeds the value in its tests.

- Epic metadata key `mindspec_fork_sha` (40 hex). Bead 1 writes it. Bead 3 reads it.
- `panel.NormaliseVerdict` (redact, slim, resolve `reviewed_sha`, drop `command`; returns the stored bytes and the
  warnings). Bead 2 owns it. `panel.Submit` and Bead 7's identical-retry compare use it.
- `internal/panel/token.go`: `MintToken() (token, sha256hex string, err error)` and a constant-time hash compare.
  Bead 5 owns it. Bead 7 uses it for `panel checkout --dispatch` and `lease`.
- `toolserver.Backend` (Bead 5): `SubmitSlot(target, token, payload)` and `SubmitStep(target, token, payload)`.
  Bead 5 wires the slot route. Bead 7 wires the step route and the kernel-gate slot route. Until Bead 7 merges, the
  step route refuses and stores nothing.
- Bead metadata keys `mindspec_adr_override` and `mindspec_complete_gates`. Bead 6 owns both.
- Kernel store API (Bead 1). Bead 1 changes the reads behind these four functions and keeps their signatures:
  `(*Store).All() ([]Record, error)` (after Bead 1, only the spec's items), `(*Store).Lookup(key string) (*Record,
  error)`, `(*Store).Collision(key string, t Tuple) error` and `owned(s State, id string) bool`. New code in Beads 2
  and 3 reads kernel records only through these functions and keyed reads. A bd `list` that new code runs always
  has `--label spec:<slug>`. Their tests seed items that have the label. A new verb that builds a State from a
  target (store construction, slug resolution, `ReadState`) is in a bead that depends on Bead 1.

**Recursive verification.** Each bead runs its own tests plus `go test ./internal/setup/ -run
TestSurfaceRefs_NoInternalReferences -v` (PASS-line rule) when it changes shipped text. Kernel tests use temp dirs, the `kerneltest`
fake bd and local git fixtures. No bead touches a live store.

## Resolutions

**1. Tool server proof first (ruling 6).** Bead 5 step 1 is a host-side probe on macOS with the real codex binary
and `-s workspace-write`. It uses a throwaway stub stdio server under `/private/tmp/spec-135-lane/probe/`. It does
not need product code. The probe proves four facts: (a) codex starts the server outside its command sandbox (the
server writes a file outside the slot directory); (b) the entry `mcp_servers.probe.env_vars=["MINDSPEC_TOOL_TOKEN"]`
forwards the variable (the server records presence, never the value); (c) without
`default_tools_approval_mode="approve"` the tool call fails with "requires approval"; (d) without the two
`sandbox_workspace_write.exclude_*` options the shell can write `/tmp` and `$TMPDIR`, and with them it cannot.
**Stop condition:** if (b) fails, Bead 5 stops before any product code. The implementer reports the raw probe output
and makes no commit. The orchestrator returns the spec to the spec owner (R7.5). The probe and the final env-gated
test need network and a codex login, so they run host-side (the orchestrator, or a host-rights implementer), not in
a codex sandbox. The final proof is `TestRealCodexToolServer` in `internal/panellaunch/realcodex_test.go`, gated by
`MINDSPEC_REAL_CODEX=1`. With the gate set, a missing codex binary fails the test. **Linux:** the platform-neutral
tests (stdio protocol, bound and unbound modes, attach argv, missing variable) run in CI on Linux. The real-launcher
proof on Linux is not done in this spec. At plan approval the orchestrator files a follow-up bead "Prove the codex
tool-server attach on Linux". It must prove, with `TestRealCodexToolServer` on a Linux host: codex in
`-s workspace-write` starts the stdio server outside its sandbox; `env_vars` forwards `MINDSPEC_TOOL_TOKEN`; the
server takes the disposition lock and reaches bd; the shell cannot write `/tmp` or `$TMPDIR` with the two exclude
options; and each of the two mutations ends the slot with no result.

**2. R4.2 hygiene per record kind (Bead 2 redacts slot verdicts; Bead 7 refuses at `submit`).** The check rejects a `/Users/` or `/tmp/` token in a string leaf of
the record that the agent or orchestrator submits. It does not read commit content or git-derived data.

| Record kind | May hold absolute paths? | Treatment at submit |
|---|---|---|
| review-slot verdict | Yes, in the payload (`cmd` strings, rationale, findings) | Redacted to `<path>` before any cap (R1.9e). Never refused. The stored record holds no absolute path. |
| implement, fix | Yes, in the commit (code, fixtures, test data). No, in the record (step, lease, commit id) | Record refused on a path token. The commit content and the receipt's git-derived changed-path list are not checked. |
| lens | No | Refused, with the field path (for example `$.roster[5].focus`). |
| verify | No | Refused (exists today). |
| change-judge | No | Refused. |
| decision | No | Refused at `$.answer.option`, before the listed-option check. |
| round record, roster, ledger line, disposition row, coverage manifest | No | Refused (existing `HygienePredicate` sites stay). |

**3. Veto identity (Bead 2, `internal/next/kernel/verify.go`).** Today the veto identity is `recordDigest` of the
whole stored verdict file. After this spec it is the sha256 of the redacted rationale and change-list texts, joined
by `\n`, before any cap. The placeholder "the verdict file gives no reason" is display text only and is not hashed.
Reason: submit now slims the stored record (R1.9), so a whole-file digest would differ between the payload and the
stored record. The texts that carry identity are stored whole (R1.9c), and redaction is idempotent, so the identity
from the stored record equals the identity from the payload. A test pins
`RedactFindingPaths(RedactFindingPaths(x)) == RedactFindingPaths(x)`. An unexpected verdict file that does not parse
has no text, so its identity stays `recordDigest` of the stored bytes. **Existing records:** no dual rule is needed.
Every record written by this binary uses the new rule at submit and at verify. Records of a kernel spec started
before this change are never read: those items have no `spec:<slug>` label, so the command stops with "no epic found"
(R1.4, ruling 2).

**4. Review notes.**

- *Domain docs.* Bead 8 updates `.mindspec/domains/workflow/runbook.md` (the `fix:` line that adds
  `mindspec complete <bead> --check`) and `architecture.md` (the readiness review that names
  `mindspec complete <w> --check`) to the R5 behaviour.
- *This repo's codex runner config.* No bead edits `.mindspec/config.yaml`. The released binary refuses the key
  `tool_attach` (unknown runner key) and refuses a process runner with no `output`. A bead edit would reach main at
  merge and break every older binary there. The new binary loads the current file with two warnings, and
  `panel launch` refuses codex process slots until the change. **Operator step**, after `mindspec impl approve` and
  after the new binary is installed: in `.mindspec/config.yaml`, add `tool_attach: codex` to the codex process runner
  and remove `output: stdout`; commit to main.
- *Labels on the older bead-create path.* Bead 1 adds `--labels mindspec,spec:<slug>` to the `bd create` at
  `internal/approve/plan.go` (the per-section create in the plan-approve bead loop), with the epic and enrolment
  creates.
- *Verbs left out of the In Scope list.* `panel prompt` (the slot prompt's lease step) is in Bead 7. The `fix:` hint
  in `panel next` and the readiness-review brief are in Bead 6. The runner key `tool_attach`, its load warning and
  the removal of the `output` check are in Bead 5.
- *ADR cite for R6.4.* ADR-0043, R11 amendment. See `## ADR Fitness`.
- *Fork SHA value.* Bead 1's test checks the value. Local `main` is behind `origin/main`. The recorded SHA equals
  `git merge-base spec/<slug> origin/main` and differs from `git merge-base spec/<slug> main`.
- *Owner of the submit for a harness kernel-gate slot and a harness implement or fix step.* The agent owns the
  submission. It holds the token and submits through its tool call or `submit <step> --token -`. That call stores
  the result, closes the step and writes the receipt (R7.4j). On a failed write the agent gets the error and sends
  the same payload again, which completes the missing writes (R7.4h, R1.6). The orchestrator never writes or edits
  the payload, and the loop never runs `submit` for an agent kind.
  - (a) The action `submit` argv is the agent's harness-mode command, which the brief prints:
    `mindspec submit <step> --token - --commit <commit>` (implement, fix), `--token - --record <path>` (record kinds)
    and `--token - --artifact <path>` (harness kernel-gate slot). A process-slot action and a step whose current
    lease is in tool-server mode have no `submit` argv.
  - (b) After the agent returns, the loop runs `next-action`. A step closed with a receipt needs nothing more. For a
    step not closed with a receipt, the retry depends on the route. Implement, fix and record steps: the agent goes
    back with the same token while the lease is current; after the lease ends, the loop runs `claim` again for a new
    token. Review-slot action: the loop runs the action's `claim` if the lease ended, then its `launch` argv. A
    harness slot agent gets the token that `launch` printed. A process slot has no token to pass; `launch` runs the
    agent again. Decision step: no agent and no submission token; the loop runs the `submit --answer` argv that
    `next-action` prints.
  - (c) Step 3 of the five loop skills (Bead 8) reads: "After the agent returns, run `mindspec next-action`. Do not
    run `submit` for the agent, and never give `--lease` to `submit` for an agent step. The agent submits its own result with its
    submission token, through its tool call or `submit <step> --token -`. If the step is closed, go to the next
    action. If it is not closed, do the retry for the action. For an implement, fix or record step, send the agent
    back with the same submission token while the lease is current. After the lease ends, run the action's `claim`
    again and give the agent the new token. For a review-slot action, run the action's `claim` if the lease ended,
    then run its `launch` argv. For a harness slot, give the agent the token that `launch` printed. For a process
    slot, `launch` runs the agent again, and there is no token to pass. For a decision step, run the
    `submit --answer` argv that `next-action` prints."
  - One spec clause conflicts with R7.4e: the R7.8 loop-skill note (step 3 submits with the lease token). The plan
    follows R7.4e: the agent submits. The plan keeps the R7.4j loop order and the R7.4j rule that a review-slot token
    comes from the `launch` argv.
- *Decision submit.* `submit <decision> --answer <option>` passes with its lease token (argv, `--lease -` or
  `--lease-file`), as today, and needs no submission token. The argv that `next-action` prints has no `--lease` and
  also passes (`kernel.Submit` answers before any lease handling, `internal/next/kernel/submit.go`:
  `if options.Answer != ""`).

## Testing Strategy

- **PASS-line rule.** `go test -run` exits 0 with `[no tests to run]` when no test matches. So every `go test -run`
  verification in this plan runs with `-v` and passes only when the output has one `--- PASS: <name>` line for each
  test name in its pattern (`TestS135(A|B)` names `TestS135A` and `TestS135B`) and each subtest row it names.
- **Unit tests** per package, with temp dirs and local git fixtures.
- **Fake bd.** `internal/next/kernel/kerneltest` keeps the fake bd. Bead 1 extends it to record every call in
  order, to inject a failure at the Nth write, and to seed stores of 50 and 2000 records over two specs.
- **Scoped-read test.** `TestS135ScopedRead` in `cmd/mindspec/scoped_read_test.go`
  (`go test ./cmd/mindspec/ -run TestS135ScopedRead -v`) drives each command against the recording stub and prints
  every bd call. It has one subtest row per command or action. Bead 1 creates it with rows for each submit kind,
  `panel create`, `next-action` and each `RuleContracts` rule. Bead 6 adds the `completion-check` row. Bead 7 changes
  the submit rows to submission tokens and adds the `token-submit` rows. Bead 9 adds the `repair-lens` and
  `repair-requirements-digest` rows. A later bead never removes a row or weakens an assertion.
- **Lock-scope test.** Bead 1 adds a test-only lock-hold hook to the phase lock (`internal/phase`). The hook gets one
  event per observed call, with a flag that tells if this process holds the lock. Three sources report to it: the
  fake bd (each bd call); one kernel git function that every kernel git call goes through (today direct
  `exec.Command("git", ...)` in `state.go`, `records.go` and `actorGitBytes` in `submit.go`), plus a mark at the entry
  of the executor's `slotMainGit`; and marks at the entry
  of `kernel.Brief`, `kernel.ReviewSlotBody`, `resolvePanelBriefRegions` and the gate runner `runCheck`
  (`internal/complete/check.go`). Bead 2 adds the same hook to the
  panel disposition lock, with marks at `ParseVerdictV2`, the model check, `HygienePredicate` and `NormaliseVerdict`.
  Bead 6 adds no new event source; it may put the gate-runner mark on its own gate runner. Bead 7 adds one mark,
  `token-check`, at the token and currency check (R7.4b) of the slot and step routes. A lock-scope test fails when a
  git, brief, gate, parse, model, hygiene or normalise event has the lock flag set. Only bd re-reads, bd writes and
  `token-check` may have it. Each lock-scope test also fails when a bd write, or a `token-check` event, does not have
  the lock flag set. On the kernel-gate slot route, the parse, model, hygiene and normalise events have neither the
  phase-lock flag nor the disposition-lock flag set. Each lock-scope test names the move of one call into or out of
  the lock that turns it red.
- **Tool server tests** drive `mindspec tool-server` over stdio pipes with newline-delimited JSON-RPC. Process
  launch tests use a stub codex script that reads the `-c` entries and starts the server with the environment it
  was given.
- **Real codex proof**: `MINDSPEC_REAL_CODEX=1 go test ./internal/panellaunch/ -run TestRealCodexToolServer -v`
  under the PASS-line rule, host-side on macOS (Bead 5).
- **Surface tests.** `TestSurfaceRefs_NoInternalReferences` and the new scans in Bead 8. Shipped text never cites
  ADR numbers, spec numbers, requirement ids or bead ids. Every bead that changes errors, recovery lines, help,
  briefs, prompts, skills or guides states this and runs the surface test.
- **Mutation checks.** Each new guard test goes red on a named wrong value (for example a list call without the
  label, a cap of 501 bytes, a token for slot B). The implementer names the mutation and the assertion it hits.
- **Validation proofs** (spec): the full package list of `go test`, `make build` with a brief on a stale-`main` repo
  (Bead 3), the real codex proof (Bead 5) and `golangci-lint run`.

## Bead 1: Scoped store reads, spec labels and fork SHA

Scope: R1.1-R1.6, R1.8, R2.1, R10.5, R10.6, R10.7. Shipped-text rule applies to the new refusals and help.

**Steps**
1. Extend the `kerneltest` fake bd: record each call in order, inject a failure at the Nth write, honour
   `--label` on `list`, and seed 50 and 2000 records over two specs. Write `cmd/mindspec/scoped_read_test.go`
   with the R1 assertions (label on every list, no id in two reads except the two exemptions, same write calls at
   both sizes, receipt last).
2. Back `All`, `Lookup`, `Collision` and `owned` with one label-scoped list
   (`bd list --label spec:<slug> --all --json -n 0`) and keyed reads, with an in-memory index per command. Keep
   their signatures (the store API contract). `panelKernelStateFn` (`cmd/mindspec/panel_kernel.go`) uses this scoped
   store and no longer scans every record with `store.All()` on a store with no slug. Apply
   each command's own writes to the index between `--apply` passes. `state.go` and `next_action.go` find the epic
   in that index, not by a full scan.
3. Resolve the slug before the first list (R1.3 a-d): spec branch names for `--spec`, `kernelid.Parse` plus one
   keyed epic read for a step key, keyed reads up the parent chain for another bd id, the cwd's spec worktree or
   branch otherwise. Refuse outside a spec worktree with a recovery line naming `--spec <id>`. Refuse "no epic found
   for spec <slug>" with the R1.4 recovery lines. Add `--spec <id>` to `brief` (R10.7).
4. Add `spec:<slug>` to every create: the epic (`internal/approve/spec.go`), enrolment beads, gates and the epic
   relabel (`internal/approve/enrol.go`), the plan-approve bead create (`internal/approve/plan.go`) and kernel steps
   (`store.go`). In the same epic write, record `mindspec_fork_sha` = merge-base of the spec branch and
   `origin/<default branch>`. `plan approve` writes it when absent.
5. Hold the phase lock only for the keyed re-read of the records a pass writes and for the writes. Move git work,
   brief rendering and verdict validation out of the lock (today `nextaction.go` runs the whole pass, state load
   included, inside `phase.WithPhaseLock`). Add the lock-scope seam of the Testing Strategy: the phase-lock hook, one
   kernel git function for every kernel git call, and the `kernel.Brief` and `runCheck` marks.
   `TestS135LockScope` drives `next-action --apply` and `lease`, and goes red when the `state.go` `for-each-ref`
   read runs inside the lock.
   In `tryKernelPanelCreate` (`cmd/mindspec/panel_kernel.go`), run the state load, the ls-tree subject digest,
   `resolvePanelBriefRegions`, `kernel.ReviewSlotBody` and the slot ignore check (`CheckSlotIgnore`, which runs git
   through `slotMainGit`) before `phase.WithPhaseLock`. Pass the ignore result to `cleanupPriorRound` and
   `cleanupPanelCheckouts` as an argument, so the writes under the lock run no git. Other callers compute it before
   their call. Under the lock, do only the
   keyed re-read of the gate and round records, a compare with the values used outside the lock (refuse on a change,
   with a recovery line naming the same `panel create` command), and the writes (`cleanupPriorRound`, `panel.Create`,
   the registration metadata). After the lock is released, run the closing pass as `kernel.NextAction(state, true)`.
   Add a `panel create` row (kernel gate) to a `TestS135LockScope` in `cmd/mindspec` (the package of
   `tryKernelPanelCreate` and `lsTreeForPanelFn`). It stubs `lsTreeForPanelFn` to report a git event. Add a git mark
   at the entry of `slotMainGit` (`internal/executor`), so the row sees executor git. The row goes red when
   `resolvePanelBriefRegions`, `kernel.ReviewSlotBody` or `CheckSlotIgnore` runs inside the lock. Write the receipt last. A closed step without a receipt
   is resumable: a rerun completes the missing writes and exits 0.
6. `next-action` returns exit 3, 4 and 5 without an `Error:` line (R10.5). Pause the lease TTL while the spec is
   `halted` and restart it when the halt clears (R10.6).

**Verification**
- [ ] `go test ./cmd/mindspec/ -run TestS135ScopedRead -v` passes under the PASS-line rule and prints each bd call for 50 and 2000 records
- [ ] `go test ./internal/next/kernel/ -run 'TestS135(ScopedIndex|TwoSpecs|ResumeAfterWriteFailure|ReceiptWriteFailure|LockScope|LeaseTTLHalt)' -v` passes under the PASS-line rule
- [ ] `go test ./cmd/mindspec/ -run 'TestS135(SlugResolution|NoEpicFound|NextActionExitNoError|BriefSpecFlag|CreateLabels)' -v` passes under the PASS-line rule
- [ ] `go test ./cmd/mindspec/ -run TestS135LockScope -v` passes under the PASS-line rule, with a `--- PASS: TestS135LockScope/panel-create` line
- [ ] `go test ./internal/approve/ -run 'TestS135(ForkSHA|CreateLabels)' -v` passes under the PASS-line rule
- [ ] `go test ./internal/setup/ -run TestSurfaceRefs_NoInternalReferences -v` passes under the PASS-line rule

**Acceptance Criteria**
- [ ] The scoped-read test covers each submit kind, `panel create`, `next-action` and `next-action --apply` for each Ordinary and Halt rule at 50 and 2000 records. No list lacks `--label spec:<slug>`. No id is in two reads except the R1.1 exemptions. Write calls are equal at both sizes. The receipt is the last write.
- [ ] `spec approve`, `plan approve`, `lease`, `submit` and `next-action --apply` pass `spec:<slug>` on every create. No fixture seeds the label.
- [ ] On a store with two specs, the scoped read returns only the target spec's items.
- [ ] `--spec <short id>` from the main checkout, a step key, a non-key bd id and a spec-worktree cwd each resolve the slug before the first list. Outside a spec worktree with no spec, the command refuses and names `--spec`.
- [ ] A spec whose items lack the label exits non-zero with "no epic found" and a recovery line. A spec with a branch and no epic gets `mindspec spec approve <slug>`.
- [ ] Each non-receipt write failed in turn, and the receipt write failed: exit non-zero, no receipt, and a rerun exits 0 with a store equal to the no-failure run.
- [ ] During `next-action --apply` and `lease`, the phase-lock hook records no git or brief event with the lock held; it records only bd re-reads, bd writes and `token-check` events, and each bd write has the lock flag set. With the `state.go` `for-each-ref` read moved inside the lock, the test fails.
- [ ] During `panel create` on a kernel gate, the phase-lock hook records no git, brief or region event with the lock held; it records only bd re-reads, bd writes and `token-check` events, and each bd write has the lock flag set. With `resolvePanelBriefRegions`, `kernel.ReviewSlotBody` or `CheckSlotIgnore` moved inside the lock, the row fails.
- [ ] `spec approve` writes the fork SHA, and `plan approve` writes it when absent. With local `main` behind `origin/main`, the value equals the merge-base with `origin/main`, not with local `main`.
- [ ] `next-action` exits 3, 4 and 5 with no `Error:` line.
- [ ] With a fake clock, a halt longer than the TTL leaves the lease valid with the remaining TTL it had at the halt.
- [ ] `brief --spec <id> <step>` exits 0 with output byte-identical to `brief <step>`.

**Depends on**
None

## Bead 2: Record slimming and finding identity

Scope: R1.9, R10.3, the review-slot row of Resolution 2, Resolution 3. Shipped-text rule applies to refusals and
`panel schema` output. Bead 7 owns the `submit` hygiene refusals (R4.1, R4.2) and the lens-brief line (R4.4).

**Steps**
1. Add `panel.NormaliseVerdict` in `internal/panel`: redact paths on the full text, then cap per R1.9a-d (`cmd` at
   160 bytes, `tail` set to `""`, no `inputs_read`, APPROVE and VOID `rationale` at 500 bytes unless `hard_block`),
   cutting on a rune boundary with the ` [truncated]` marker inside the cap. Resolve a short `reviewed_sha` (7 or more
   hex, unique) to 40 hex and refuse an ambiguous one. Drop `command` on a traced item with a warning naming the
   field path. `panel schema` states the drop rule.
2. In `panel.Submit` (signature unchanged), run `ParseVerdictV2`, the model check and `NormaliseVerdict` before the
   disposition lock is taken. Under the lock, re-read the state that the checks used, compare it, and write. Hash the normalised record,
   so the stored record matches its receipt. On the kernel slot route, normalise in the body of `slotRecord`
   (`internal/next/kernel/slot_record.go`); kernel `Submit` hashes what it returns. Add the disposition-lock hook and its marks (Testing Strategy) and
   `TestS135SubmitLockScope`. It goes red when the `NormaliseVerdict` call runs inside the disposition lock.
3. Hash findings on redacted text before any cap: the per-item hash and the whole-list hash in `finding.go`, and
   the veto identity in `internal/next/kernel/verify.go` (Resolution 3).
4. Store lens text once: the round record refers to the lens record and does not copy its list
   (`internal/next/kernel/lens.go`). Add a kernel helper that returns the round's lenses from the lens record that
   `round.Lens` names. Move every reader of the round's lens list to it: the roster Focus loop in
   `tryKernelPanelCreate` (`cmd/mindspec/panel_kernel.go`) and the `kerneltest` seeder (`seed.go`). Keep the seeder
   signatures. After this step, no production code reads `GateRound.Lenses`.

**Verification**
- [ ] `go test ./internal/panel/ -run 'TestS135(Slim|CapUTF8|RedactBeforeCap|HardBlockWhole|FindingIdentity|RedactIdempotent|ShortSHA|CommandDrop|SubmitLockScope)' -v` passes under the PASS-line rule
- [ ] `go test ./internal/next/kernel/ -run 'TestS135(VetoIdentity|ReceiptMatchesRecord|LensStoredOnce)' -v` passes under the PASS-line rule
- [ ] `go test ./cmd/mindspec/ -run 'TestS135(PanelSchemaDropRule|RosterFocusFromLens)' -v` passes under the PASS-line rule
- [ ] `go test ./internal/setup/ -run TestSurfaceRefs_NoInternalReferences -v` passes under the PASS-line rule

**Acceptance Criteria**
- [ ] A REQUEST_CHANGES record with 100 commands (4096-byte tails, 4 KB `cmd`) stores each `tail` as `""`, no `inputs_read`, each `cmd` at most 160 bytes, and parses with `panel.ParseVerdictV2`.
- [ ] APPROVE and VOID records with a 10 KB rationale store at most 500 bytes, marker included, as valid UTF-8, cut before a rune that crosses byte 500. A `/Users/` path at byte 490 stores `<path>`. An APPROVE with `hard_block` stores the rationale whole.
- [ ] REQUEST_CHANGES and REJECT records store the rationale and change list whole. With `/tmp/` tokens, the veto identity and each item hash from the stored record equal those from the payload. An item with no path token keeps its current hash.
- [ ] The hash of each stored record matches its receipt.
- [ ] During `panel.Submit`, the disposition-lock hook records only bd re-reads, bd writes and `token-check` events, and each write has the lock flag set; verdict parsing, the model check, hygiene and normalising run before the lock. With `NormaliseVerdict` moved inside the lock, the test fails.
- [ ] A round record holds no copy of the lens list.
- [ ] `TestS135RosterFocusFromLens`: on a kernel gate, `panel create` writes a roster in which each non-adversarial slot's Focus equals that slot's text in the lens record that the round names. The adversarial slot has no Focus.
- [ ] A 7-digit `reviewed_sha` is stored as 40 hex; an ambiguous one is refused; a traced `command` field is dropped with a warning naming the path; `panel schema` states the rule.

**Depends on**
None

## Bead 3: Briefs carry the right base, the acceptance criteria and the requirements by digest

Scope: R1.7, R2.2-R2.4, R3, R10.1. Shipped-text rule applies to briefs, refusals and help.

**Steps**
1. Final-gate brief (`internal/next/kernel/brief.go`): diff `<mindspec_fork_sha>..<subject>`. With no recorded base,
   use `merge-base origin/<default branch> <subject>` and state the fallback. Never use local `main`. With no ref,
   refuse and name it.
2. Cap the inline diff at 256 KiB. Above it, list changed paths with line counts and print the exact
   `git diff <base>..<subject> -- <paths>` command. List each bead by id, title and plan-section path. Inline no bead
   description and no spec text.
3. Render a work item's description as fenced multi-line text, with control bytes escaped (R10.1).
4. `panel create` reads `spec.md` with `git show <reviewed sha>:<path>`, the path relative to the spec worktree root.
   Do this in the body of `resolvePanelBriefRegions` (`panel_prompt.go`), keep its signature and the `present` flag,
   and derive the relative path from the tree root of `specDir` (`workspace.TreeRootForSpecDir`; `root` when that is
   empty). The path does not depend on `root`, so `tryKernelPanelCreate` keeps passing `s.Root`. Put the kernel-gate
   refusals in `tryKernelPanelCreate` (`cmd/mindspec/panel_kernel.go`); do not change its roster loop (Bead 2). On a kernel gate, refuse when `spec.md` is absent (name path and commit) or has no
   `## Acceptance Criteria` (name path). Other spec-scoped panels do not refuse; adhoc panels keep "none".
5. Change the body of `buildDesignField` (`internal/approve/plan.go`; keep its signature, so the callers in
   `plan.go` and `enrol.go` do not change) to store the spec path, the section name, the sha256 of
   `## Requirements` and the ADR citation ids. Bead briefs read the section from
   `spec.md` at the spec branch tip and refuse on a digest mismatch with a recovery line naming
   `mindspec repair requirements-digest <spec-id>`.
6. Add `mindspec repair requirements-digest <spec-id>` in `cmd/mindspec/repair_requirements.go`. It re-records the
   digest in the design field of each open bead of the spec.
7. Tests close no agent step with a lease token. They seed closed lens and fix steps through the `kerneltest`
   seeders (`Authorise`, `PassGate`, direct record and receipt writes) or through existing shared test helpers,
   which Bead 7 changes. Add a `## Acceptance Criteria` section to the `spec.md` of the kernel e2e fixture
   (`cmd/mindspec/kernel_e2e_test.go`), so that other beads' kernel-gate tests still pass after the step 4 refusal
   merges.

**Verification**
- [ ] `go test ./internal/next/kernel/ -run 'TestS135(FinalBriefBase|FinalBriefFallback|FinalBriefNoRef|FinalBriefCap|FinalBriefNoInline|DescriptionFence|RequirementsDigest)' -v` passes under the PASS-line rule
- [ ] `go test ./cmd/mindspec/ -run 'TestS135(PanelCreateAC|PanelCreateNoSpec|PanelCreateNoACSection|PanelCreateNonKernel|RepairRequirementsDigest)' -v` passes under the PASS-line rule
- [ ] `go test ./internal/approve/ -run TestS135DesignFieldDigest -v` passes under the PASS-line rule
- [ ] `make build && ./bin/mindspec brief <final step>` on a fixture spec with a stale local `main` prints a brief under 300 KiB whose base is not local `main` (scripted in `TestS135FinalBriefBinary`, run with `go test ./cmd/mindspec/ -run TestS135FinalBriefBinary -v` under the PASS-line rule)
- [ ] `go test ./internal/setup/ -run TestSurfaceRefs_NoInternalReferences -v` passes under the PASS-line rule

**Acceptance Criteria**
- [ ] With local `main` 100 commits behind `origin/main`, the final brief's diff covers only the spec's changes.
- [ ] A spec with no recorded base diffs from `merge-base origin/<default branch>` and states the fallback. With no `origin/<default branch>`, the brief command exits non-zero and names the ref.
- [ ] A diff over 256 KiB gives a path list and a `git diff` command, no diff text, and a brief under 300 KiB. The final brief has no bead description and no spec section text.
- [ ] `panel create` from a spec worktree gives an AC region equal to the `spec.md` section at the reviewed commit.
- [ ] A missing `spec.md` exits non-zero and names path and commit. A missing AC section exits non-zero and names the path. An adhoc panel keeps "none".
- [ ] A non-kernel spec-scoped panel exits 0, with the section or "no acceptance criteria section found".
- [ ] After `plan approve` with a 100 KB `## Requirements`, each `design` field is under 2 KB and the brief renders the section from the branch tip. A changed section refuses with a recovery line naming `repair requirements-digest`; after the verb, the brief renders.
- [ ] A multi-line description renders on several lines in a fence; a control byte renders escaped.

**Depends on**
None

## Bead 4: Config from the spec worktree, isolation root and plan domain check

Scope: R8, R9, R10.2, R10.10. Shipped-text rule applies to warnings and recovery lines.

**Steps**
1. Load config from the spec worktree's `.mindspec/config.yaml` when the cwd is inside a spec worktree
   (`internal/workspace`, `internal/config/config.go`). Print one warning naming both files when they differ. Emit it
   where the worktree file is selected, not in `loadUncached` and not through the load-warning channel of Bead 5.
2. `panel checkout` and `panel create` create the isolation root in the main checkout when it is missing, then run
   the ignore check. `panel checkout` does this in `checkoutIsolation`. In `tryKernelPanelCreate`, put the create
   on Bead 1's pre-lock path, before Bead 1's `CheckSlotIgnore` call. Use that call and its result argument to
   `cleanupPriorRound`. Do not add a second `CheckSlotIgnore` call. Do not change the signature of `cleanupPriorRound`
   or `cleanupPanelCheckouts`. Do not put the create inside the lock or inside `cleanupPriorRound`.
   `TestS135IsolationRootCreate` has a `panel create` row on a kernel gate that runs the `panel create` command, so
   `tryKernelPanelCreate` runs, with no isolation root. The not-ignored recovery line names the ignore file and the exact entry, not `mindspec init`.
3. `panel checkout --prune` removes checkouts only. Keep every `verdict.json` and ledger file.
4. `validate plan` and `plan approve` map each `key_file_paths` entry to its owning domain with the resolver that
   `complete` uses. Put the check in `validate.ValidatePlan`, which `plan approve` calls. A domain missing from `## Impacted Domains` is an error naming the path and the domain, with a
   recovery line naming the domain to add. A test path belongs to its own domain. An unowned path is a warning.
5. `spec create` prints a redirect only to the worktree it created (`cmd/mindspec/instruct_tail.go`,
   `internal/guard`). Pass the new spec's id; never print another spec's worktree.

**Verification**
- [ ] `go test ./internal/config/ ./internal/workspace/ -run 'TestS135(WorktreeConfig|ConfigDiffWarning)' -v` passes under the PASS-line rule
- [ ] `go test ./cmd/mindspec/ -run 'TestS135(ConfigShowWorktree|IsolationRootCreate|IgnoreHint|PruneKeepsVerdicts|SpecCreateRedirect)' -v` passes under the PASS-line rule
- [ ] `go test ./internal/validate/ ./internal/approve/ -run 'TestS135PlanDomain' -v` passes under the PASS-line rule
- [ ] `go test ./internal/setup/ -run TestSurfaceRefs_NoInternalReferences -v` passes under the PASS-line rule

**Acceptance Criteria**
- [ ] From a spec worktree whose config differs from main, `config show` prints the worktree values and one warning naming both files. Equal configs print no warning.
- [ ] `panel checkout` and `panel create` with no isolation root create it and succeed. The not-ignored hint names the ignore entry, not `mindspec init`.
- [ ] `plan approve` and `validate plan` with a path in a domain missing from `## Impacted Domains` exit non-zero and name path and domain. A test path is treated the same. An unowned path warns and exits 0.
- [ ] `panel checkout --prune` leaves every `verdict.json` and ledger file.
- [ ] With an older spec worktree active, `spec create` prints no redirect to it.

**Depends on**
Bead 1

## Bead 5: Tool server and codex process launch

Scope: R7.1 (server), R7.3, R7.4c, R7.5, R7.7, slot-token primitive, Resolution 1. Shipped-text rule applies to tool
results, refusals, warnings and help. Runs host-side for steps 1 and 7.

**Steps**
1. **Probe first (stop condition).** On macOS, host-side, run the real codex with `-s workspace-write` and a stub
   stdio server under `/private/tmp/spec-135-lane/probe/`, as Resolution 1 states. Record presence of
   `MINDSPEC_TOOL_TOKEN`, never its value. If `env_vars` does not forward it, stop: no product code, no commit; report
   the raw output.
2. Add `internal/panel/token.go` (`MintToken`, sha256 hex, constant-time compare). `panel launch` mints a token for
   the process slot's attempt and stores only its hash in the attempt's dispatch record.
3. Add `mindspec tool-server` (`cmd/mindspec/tool_server.go`, `internal/panel/toolserver.go`): MCP stdio with
   `initialize`, `tools/list` and `tools/call` as newline-delimited JSON-RPC 2.0 with `encoding/json`. One tool takes
   `payload`; an unbound server also takes `token` and `target`. A bound server (target in args) takes the token only
   from `MINDSPEC_TOOL_TOKEN` and refuses calls with `token` or `target`. Without the variable it refuses every call,
   names the variable, and records that state in the attempt directory with no token bytes. It refuses a decision
   payload. Errors return as tool results for an in-session retry.
4. Slot route: the tool server checks the token (hash compare, current attempt, no ended outcome, round not landed),
   then calls `panel.Submit` with its signature unchanged and the existing `launch` source. Bead 7 moves this check
   under the disposition lock. The payload's slot and round must equal the target. Step route:
   refuse and store nothing until Bead 7 wires it.
5. Add runner key `tool_attach` (only value `codex`) to `internal/config/runners.go`. Remove the `output` check; warn
   once when `output` is set. Warn once for a process runner without `tool_attach`. Bead 5 owns the config
   load-warning channel and fills it in `validatePanelConfig`; `panel launch` refuses that
   runner with a recovery line naming `tool_attach: codex` and `kind: harness`. For `tool_attach: codex`, add the six
   `-c` entries of R7.5, with the token only in the child environment.
6. Remove the verdict-file hand-off: `panel launch` reads no `verdict.json` or stdout block and submits nothing. After
   exit it reads the store: a submission ends the attempt as submitted; otherwise it ends with no result and a
   recovery line naming `mindspec panel launch <slug> <slot>`. Remove the `panel recover` command. Bead 7 removes the
   `recover` source and its refusal text in `panel.Submit`.
7. Write `TestRealCodexToolServer` (env-gated, Resolution 1). Positive case: `panel launch` of a codex process slot
   whose agent makes one valid tool call stores a result bound to that attempt, and the attempt ends as submitted.
   After the run, a scan of every file under the repo, the slot dir and the panel dir finds no token bytes. Two
   mutations (wrong `env_vars` name; child environment without the variable) each end with no result. With the gate
   set and no codex binary, the test fails. Run it host-side.

**Verification**
- [ ] Probe output (step 1) shows the server ran outside the sandbox, the variable was present, the approval entry was needed, and the exclude options blocked `/tmp` and `$TMPDIR`
- [ ] `go test ./internal/panel/ -run 'TestS135(Token|ToolServerStdio|ToolServerBound|ToolServerNoVar|ToolServerDecision|ToolServerRetry)' -v` passes under the PASS-line rule
- [ ] `go test ./internal/panellaunch/ ./cmd/mindspec/ -run 'TestS135(CodexAttachArgv|NoToolAttach|OutputWarning|LaunchNoToolCall|LaunchToolCall|LaunchNoVar|NoPanelRecover)' -v` passes under the PASS-line rule
- [ ] `go test ./internal/config/ -run 'TestS135(ToolAttach|OutputIgnored)' -v` passes under the PASS-line rule
- [ ] `MINDSPEC_REAL_CODEX=1 go test ./internal/panellaunch/ -run TestRealCodexToolServer -v` passes under the PASS-line rule on macOS host-side
- [ ] `go test ./internal/setup/ -run TestSurfaceRefs_NoInternalReferences -v` passes under the PASS-line rule

**Acceptance Criteria**
- [ ] Over stdio with slot A's token: a slot B payload is refused; a slot A payload with another round is refused; an invalid payload returns its schema error; a valid retry in the same session is stored.
- [ ] A server bound to slot A refuses slot B's valid token, target and payload; refuses a call that carries slot A's own token or target; refuses a decision payload. Nothing changes.
- [ ] A server with slot A's target and no `MINDSPEC_TOOL_TOKEN`, called with harness slot B's valid token, target and payload, refuses with an error naming the variable. Nothing changes.
- [ ] A server with a slot's target and no variable refuses a valid payload; the slot ends with no result; the recovery line names the variable.
- [ ] After `panel launch`, the store holds the token hash, not the token; no file under the repo, git common dir, slot dir or panel dir holds the token; no argv that `panel launch` builds holds it.
- [ ] The codex argv holds the six `-c` entries of R7.5.
- [ ] A process runner without `tool_attach` loads with exit 0 and one warning naming the runner; `panel launch` on it exits non-zero naming `tool_attach: codex` and `kind: harness`. Any `output` value loads with one warning naming `output`.
- [ ] A process slot whose agent writes `verdict.json` and a stdout block but makes no tool call ends with no result; its recovery line names `panel launch`, and running it starts a new attempt. A valid tool call ends the attempt as submitted. `panel recover` is not a command.
- [ ] On macOS with the real codex: one valid tool call stores a result bound to that attempt, and the attempt ends as submitted; no file under the repo, the slot dir or the panel dir holds the token bytes; each of the two mutations ends the slot with no result; with `MINDSPEC_REAL_CODEX=1` and no codex binary, the test fails.

**Depends on**
None

## Bead 6: Completion check in the kernel; complete merges before it closes

Scope: R5, R6, R10.8. Shipped-text rule applies to briefs, the `fix:` hint, refusals and help. Bead 8 changes the
guides and domain docs.

**Steps**
1. Remove `mindspec complete ... --check` from the implement, readiness-review and fix briefs
   (`internal/next/kernel/brief.go`, `cmd/mindspec/next_readiness_review.go`) and from the `fix:` hint
   (`cmd/mindspec/panel_next_block.go`). The briefs name the plan's verification commands for the bead and tell the
   agent to run them and commit.
2. After an implement or fix step closes, the next `next-action --apply` runs the completion check as an action under
   the lease, with the command's scoped and keyed reads only. It is not a new step kind. A failed check opens a fix
   step with the check output. A store or tool failure records UNVERIFIED in the closed step's metadata, and the next
   `--apply` retries. The check runs its gates with the phase lock not held; only the re-read and the writes (fix
   step, UNVERIFIED) run under it. Tests close the implement step with `submit <step> --token -`. Add the
   `completion-check` row to the scoped-read test and `TestS135KernelCheckLockScope`. That test uses the Bead 1
   seam (the `runCheck` mark and the kernel git function); the check calls `runCheck` or keeps the mark on its own
   gate runner. It goes red when the gate run moves inside `phase.WithPhaseLock`.
3. The readiness brief separates NOT READY from UNVERIFIED. An infrastructure failure is never NOT READY.
4. `complete <id>` (`internal/complete`, `internal/executor`): run gates, merge the bead branch with `MergeBead`,
   then close. Store the gate results and their tree SHA in `mindspec_complete_gates` after the gates pass and before
   the merge attempt. On conflict the bead stays open and in progress, and the resolve steps print.
5. `--resolve-merge` reuses the stored gates and override, and re-runs the domain and ADR checks on the resolution
   commit's paths only. It exits 0 with no change on a merged and closed bead. No coverage manifest is required when
   the bead's review gate is a kernel gate. Add the ADR-0043 R11 amendment line (see `## ADR Fitness`).
6. Add `mindspec bead override-adr <bead-id> --reason <text>` and make `complete --override-adr` store the reason in
   `mindspec_adr_override`. `complete`, `--resolve-merge` and the kernel-run check read it. `complete --check
   --override-adr <reason>` applies the override and writes nothing.
7. `next-action` lists no `complete <id>` for a closed and merged bead, after `--override-adr` and after
   `--resolve-merge`.

**Verification**
- [ ] `go test ./internal/next/kernel/ -run 'TestS135(BriefNoCompleteCheck|KernelCheckOpensFix|KernelCheckUnverified|KernelCheckOverride|KernelCheckLockScope|ClosedBeadNoComplete)' -v` passes under the PASS-line rule
- [ ] `go test ./cmd/mindspec/ -run 'TestS135(FixHintNoComplete|ReadinessUnverified|BeadOverrideADR|CheckOverrideNoWrite)' -v` passes under the PASS-line rule
- [ ] `go test ./internal/complete/ ./internal/executor/ -run 'TestS135(MergeBeforeClose|ConflictStaysOpen|ResolveMergeReuse|ResolveMergeIdempotent|ResolveMergeNewDomain|KernelGateNoManifest)' -v` passes under the PASS-line rule
- [ ] `go test ./cmd/mindspec/ -run TestS135ScopedRead -v` passes under the PASS-line rule, with a `--- PASS: TestS135ScopedRead/completion-check` line
- [ ] `go test ./internal/setup/ -run TestSurfaceRefs_NoInternalReferences -v` passes under the PASS-line rule

**Acceptance Criteria**
- [ ] Rendered implement, readiness and fix briefs and the `fix:` hint contain no `complete` command; the briefs name the plan's verification commands.
- [ ] A failing check after the implement `submit <step> --token -` opens a fix step on the next `--apply`. A store failure records UNVERIFIED and the next `--apply` retries. A bead with an override stored by `bead override-adr` passes the kernel-run check.
- [ ] A readiness run whose store call fails returns UNVERIFIED, not NOT READY.
- [ ] The completion-check row of the scoped-read test meets the R1 read and write rules. While the check runs its gates, the phase-lock hook records no gate or git event with the lock held; it records only bd re-reads, bd writes and `token-check` events, and each write has the lock flag set. With the gate run moved inside the lock, the test fails.
- [ ] A clean `complete` makes the merge commit before the close. A conflict leaves the bead open. `--resolve-merge` completes without `--override-adr` again and without a manifest; a second run exits 0 with no change; the stored gates are not re-run; the domain and ADR checks get only the resolution commit's paths.
- [ ] A resolution commit that adds a path in a domain missing from `## Impacted Domains` makes `--resolve-merge` exit non-zero and name the path.
- [ ] `complete --check --override-adr x` exits 0 on a bead that needs the override and leaves store and git unchanged.
- [ ] After `complete --override-adr` and after `--resolve-merge`, `next-action` does not list `complete` for the bead.

**Depends on**
Bead 1, Bead 7

## Bead 7: Submission token on every route

Scope: R4.1, R4.2 (refusals at `submit`), R4.4, R7.1-R7.2 (step and kernel-gate routes), R7.4a, b, d-j, R7.6,
R10.4, R10.9, and the rendered-brief part of the R7 surface criterion. Shipped-text rule applies to briefs, prompts, action argv, refusals and help.

**Steps**
1. Mint the token at `panel checkout --slot <slot> --dispatch` (print once on its own line after the slot directory
   line) and at `lease <step>` for implement, fix, lens, verify and change-judge (print once, apart from the lease
   token). Store only the hash: in the dispatch record, or in the lease record. A new attempt or lease generation
   makes the earlier token invalid.
2. Add `--token -` to `panel submit` and `submit` (token on stdin; payload from `--file`, `--record`, `--artifact` or
   `--commit`; refuse `--token - --file -`). Refuse a slot verdict without a valid token for the current dispatched attempt, and
   an agent record kind without a valid token for the current lease. Refuse `--lease` and `--lease-file` for agent
   kinds, with the R7.4e recovery lines. `submit <decision> --answer <option>` passes with its lease token (argv,
   `--lease -` or `--lease-file`), as today, and needs no submission token (Resolution 4). Accept `--lease -` and
   `--lease-file` on `submit`, `lease --renew` and `lease --release` (R10.4).
3. Run schema, model and hygiene validation and `panel.NormaliseVerdict` before any lock. Run only the re-read, the
   token check, the currency check (R7.4b) and the writes under one lock (disposition lock for slots, phase lock for
   steps, both in phase-then-disposition order for a kernel-gate slot). Split `panel.Submit` into a check part
   (parse, model check, hygiene, `NormaliseVerdict`; no lock) and a store part (disposition lock: re-read, token
   check, writes). `panel.Submit` keeps its signature and calls both. The kernel-gate slot route runs the check part
   before it takes the phase lock, and the store part under it. So on that route the parse, model, hygiene and
   normalise marks have neither the phase-lock flag nor the disposition-lock flag set. `slotRecord` (today under
   `withActorLock`) gets a verdict that the check part already normalised. Put the `token-check` mark (Testing Strategy)
   at the token and currency check on the slot and step routes. Add `TestS135TokenLockScope` with rows for the
   kernel-gate slot submit (it drives `submit <step> --token - --artifact`), `panel submit --token -` on a non-kernel
   panel, the tool-server slot route, the
   tool-server step route and `submit <step> --token -`. It uses the Bead 1 and Bead 2 seams. Each row goes red when
   `panel.NormaliseVerdict` or the `state.go` `for-each-ref` read runs inside the lock, and when the `token-check`
   event does not have the lock flag set. Compare a normalised payload
   (`panel.NormaliseVerdict`, then R10.3) with the stored record: an equal record returns the first result and
   completes missing writes only (R7.4h).
4. Kernel-gate slot (R7.4j): `lease <review-slot step>` prints no submission token. `panel launch` and `panel
   checkout --dispatch` refuse without a current lease (recovery `lease <step>`) and bind the token to the attempt
   and lease generation. The tool server, `panel submit --token -` and `submit <step> --token -` store through one
   path: `panel.Submit`, then the step close and receipt. Remove the `panel submit --lease` branch. Add
   `Action.Launch` (`internal/next/kernel/contract.go`) and set it for review-slot actions by runner; a process-slot
   action has no `brief` or `submit` argv.
5. `lease <step> --tool-binding <family>`: print the bound attach entry (args name the step target, no token) and the
   R7.5 `-c` entries. Refuse a family without a runner or a runner without `tool_attach`, keyed on the empty
   `tool_attach` value and not on the runner kind (recovery names
   `tool_attach: codex` and `lease <step>` without the flag), and refuse it on a review-slot step; take no lease. Wire
   the tool server's step route.
6. Render mode-specific submit text (R7.6, R7.8, R10.9): the slot prompt (`internal/panel/prompt.go`,
   `cmd/mindspec/panel_prompt.go`), the slot brief (`internal/panel/brief.go`, no "output channel"), the record brief
   submit line and the action `submit` argv (`internal/next/kernel/brief.go`, `reducer.go`). The action `submit` argv
   is as Resolution 4 (a) states. Tool-server mode names the submit tool only; harness mode names `--token -` and the
   tool call only. No `--lease` for agent kinds.
7. Own the `panel.Submit` body after Beads 2 and 5. Move the slot route's token check from the tool server into
   `panel.Submit`, under the disposition lock, right after the re-read. Remove the `recover` source and the refusal
   text that names `panel recover`.
8. Run `panel.HygienePredicate` at `submit` on every string leaf of the implement, fix, lens, verify, change-judge and
   decision records, before any cap and before the phase lock, per the Resolution 2 table. Refuse with the field path
   and the token. Add the one-line hygiene rule to the `lens` case of `Brief`.
9. Change every earlier test that closes an agent step with `--lease` (Beads 1 and 2 and the existing kernel and
   cmd tests, shared helpers included) to the submission-token route. A changed test keeps its assertions. Update
   `TestS135SubmitLockScope` (Bead 2) to expect the `token-check` event with the disposition-lock flag set, and keep
   its other assertions.

**Verification**
- [ ] `go test ./internal/panel/ -run 'TestS135(DispatchToken|PanelSubmitToken|TokenCrossTarget|TokenStale|IdenticalRetry|RefusalParity|SlotPromptMode|SlotBriefMode)' -v` passes under the PASS-line rule
- [ ] `go test ./internal/next/kernel/ -run 'TestS135(LeaseToken|SubmitToken|AgentKindLeaseRefused|DecisionUnchanged|KernelGateSlot|RedispatchSameLease|LaunchNoLease|ActionLaunchOrder|ToolBinding|BriefMode|SubmitArgvMode|TokenLockScope|SubmitHygiene|LensBriefHygiene)' -v` passes under the PASS-line rule
- [ ] `go test ./cmd/mindspec/ -run 'TestS135(TokenNotStored|TokenFileStdin|LeaseFileStdin|KernelGateTwoSlots|TokenDashFileDash)' -v` passes under the PASS-line rule
- [ ] `go test ./cmd/mindspec/ -run TestS135ScopedRead -v` passes under the PASS-line rule, with a `--- PASS` line for each `TestS135ScopedRead/token-submit` row (implement, fix, lens, verify, change-judge, kernel-gate slot)
- [ ] `go test ./internal/setup/ -run TestSurfaceRefs_NoInternalReferences -v` passes under the PASS-line rule

**Acceptance Criteria**
- [ ] After `panel checkout --dispatch` and `lease <step>`, the store holds the token hash and not the token; no file under the repo, git common dir, slot dir or panel dir holds it.
- [ ] A slot A token with slot B's target and payload is refused through the tool server and `panel submit --token -`. A step A token with step B's target and payload is refused through the tool server and `submit --token -`. Nothing changes.
- [ ] States (a)-(f) of R7 each refuse a valid unstored payload on both routes with no change; after (a), the attempt-2 server stores its payload.
- [ ] A harness `panel submit` and an implement `submit`, each without a token, are refused with no change. A `panel submit` with no token on a slot with no dispatched attempt is refused; the recovery line names `panel checkout --slot <slot> --dispatch` (harness) or `panel launch` (process).
- [ ] For each agent kind, `submit` with the lease token and no submission token exits non-zero with no change, and the recovery line names `--token -`, except for a process review-slot. For a harness review-slot, it names `--token -` and `panel checkout --slot <slot> --dispatch`. For a process review-slot, it names `mindspec panel launch <slug> <slot>`, and running that line in the same state starts a new attempt. No review-slot recovery line names `lease <step>`. `submit <implement step> --token -` with no current lease names `lease <step>`.
- [ ] `TestS135DecisionUnchanged` rows: `submit <decision> --lease <token> --answer <option>` exits 0 and records the answer; the `submit <decision> --answer <option>` argv that `next-action` prints records the answer; neither needs a submission token. A build that refuses a decision submit that carries `--lease` fails the first row. A decision payload sent through the tool server is refused, and nothing changes.
- [ ] For each kind (implement, fix, lens, verify, change-judge, decision), `submit` with `/tmp/` in a string leaf exits non-zero, names the field path, and closes no step. The decision row submits `--answer /tmp/x` and asserts the field path `$.answer.option`.
- [ ] The rendered lens brief states the hygiene rule.
- [ ] For the kernel-gate slot submit, the tool-server step route and `submit <step> --token -`, the lock-hold hooks record only bd re-reads, bd writes and `token-check` events with a lock held; on the kernel-gate slot submit, the parse, model, hygiene and normalise events have neither lock flag set; validation, normalising and git reads run before the lock. With `NormaliseVerdict` or the `for-each-ref` read moved inside the lock, the row fails.
- [ ] For the kernel-gate slot submit, `panel submit --token -` on a non-kernel panel, the tool-server slot route, the tool-server step route and `submit <step> --token -`, the `token-check` event has the lock flag set: the disposition lock for a slot, the phase lock for a step. The row fails when the check runs before `withPanelDispositionLock` (slot), before the phase-lock re-read (step), or in the tool server before `panel.Submit`.
- [ ] A kernel bead gate with one process and one harness slot: each submits by its route, each review-slot step closes with a receipt, and the round tallies.
- [ ] Re-dispatch under the same lease: the attempt-1 token is refused on all three routes. `panel submit --lease <token>` is refused for each slot. `lease <review-slot step>` prints no submission token. For the harness slot, the recovery line names `--token -` and `panel checkout --slot <slot> --dispatch`. For the process slot, it names `mindspec panel launch <slug> <slot>` and not `--token -`, and running that line in the same state starts a new attempt.
- [ ] With no current lease on a review-slot step, `panel checkout --dispatch` and `panel launch` exit non-zero, store no hash, print no token, and name `lease <step>`.
- [ ] `next-action --apply` actions run as printed (`claim`, `launch`, `brief` for harness, then the test acts as the agent and runs the `submit` argv with the token on stdin; `claim`, `launch` for process) close each review-slot step with a receipt, the verdict bound to its attempt; the `launch` argv names the right verb; the process action has no `brief` or `submit`; the implement action has no `launch`. The harness `submit` argv holds `--token -` and no `--lease`. After a tool-call submission, the step is closed with a receipt and no loop `submit` runs.
- [ ] `lease <implement step> --tool-binding codex` prints a bound attach entry without token bytes and the six `-c` entries; a server from it without the variable refuses step B's call; with it, a valid payload closes the step with a receipt; the brief is the tool-server-mode brief. `lease <implement step> --tool-binding <family>` for a runner with no `tool_attach` (a harness runner, and a process runner) and for a family with no runner exits non-zero, prints no `-c` entry, and takes no lease; its recovery line names `tool_attach: codex`. `TestS135ToolBinding` has one row for the harness runner and one row for the process runner. `lease <review-slot step> --tool-binding codex` exits non-zero.
- [ ] `panel submit --token - --file -` is refused.
- [ ] An identical retry (tails, `inputs_read`, 10 KB APPROVE rationale, `/Users/` path, 7-digit `reviewed_sha`) returns the first result through the tool server and the `--token -` verb, in the three R7.4h states. After a failed receipt write, an identical tool-server retry completes the writes, and the store equals the no-failure run.
- [ ] For each refusal class (schema, model, `reviewed_sha`, hygiene for step kinds), the tool server gives the same refusal and stores nothing; a valid payload is stored equal to the verb's record.
- [ ] Rendered harness-mode implement, fix and record briefs, harness slot prompts (kernel gate and other gate) and the action `submit` argv name `--token -` and no `--lease`. Tool-server-mode prompts and briefs name the submit tool, not `--token -` or `--lease`. No rendered slot brief contains "output channel".
- [ ] `submit`, `lease --renew` and `lease --release` accept `--lease -` and `--lease-file`; the cobra args and every bd argv hold no token. The `submit` part of `TestS135LeaseFileStdin` drives a decision step with `--lease -` and with `--lease-file`, and each exits 0.
- [ ] A tool-server-mode brief names the submit tool and not `panel submit`; a harness-mode brief names `--token -` and the tool call only.

**Depends on**
Bead 1, Bead 2, Bead 5

## Bead 8: Shipped surfaces: skills, workflow, guides and domain docs

Scope: R7.8 surfaces, R5.1 guide passages, review notes on domain docs. Shipped-text rule applies to every file.

**Steps**
1. Before any edit, add a byte-exact snapshot `internal/setup/historical_skills/<name>.pre135.md` or
   `internal/setup/historical_workflows/ms-panel.pre135.js` for each skill or workflow to change whose current content
   has no snapshot. Register them as `internal/setup/skills.go` requires.
2. Update the seven skills (`ms-bead-impl`, `ms-bead-fix`, `ms-bead-cycle`, `ms-panel-tally`, `ms-spec-autopilot`,
   `ms-panel-run`, `ms-spec-final-review`) to the R7.4 routes: `claim`, `launch` when present, `brief`; the token goes
   only into the agent prompt; step 3 of the five loop skills is the text of Resolution 4 (c); harness slots submit with `panel submit --file <path> --token -`; process rows use
   `panel launch`; kernel-gate slots go `lease <step>`, then the `launch` argv; the R7.7 slot outcomes replace the
   recover rows.
3. Update `dispatch()` in `plugins/mindspec/workflows/ms-panel.js`: read the slot directory and token from
   `panel checkout --dispatch`, put the token only into the prompt, build the `--token -` submit command; remove the
   recover branch and allow-list entry. Extend `plugins/mindspec/workflow_fixture_test.go` for one harness slot.
4. Update `plugins/mindspec/README.md`, `project-docs/user/guides/review-panels.md`, `project-docs/user/guides/autonomy.md`,
   `.mindspec/domains/workflow/interfaces.md` and the `panel.submit` rule in `internal/rules/rules.yaml`: R7 routes,
   runner examples (codex process runner with `tool_attach: codex` and no `output`; harness for other tools), no
   `panel recover`, no "output channel", no `complete --check` after an implement or fix commit.
5. Update `.mindspec/domains/workflow/runbook.md` (the `fix:` line) and `architecture.md` (the readiness review) to the
   R5 behaviour.
6. Add the scans: shipped surface has no `panel recover` and no "output channel"; `plugins/mindspec/**` and
   `project-docs/user/**` have no `submit` with `--lease` plus `--commit`, `--record` or `--artifact`, and no
   `panel submit --file` without `--token -`; `project-docs/user/**` has no `mindspec complete` with `--check`. Add the
   setup refresh test over a pre-change install.

**Verification**
- [ ] `go test ./plugins/mindspec/ -run 'TestS135WorkflowHarnessToken' -v` passes under the PASS-line rule
- [ ] `go test ./internal/setup/ -run 'TestS135(SetupRefreshPre135|NoPanelRecover|NoOutputChannel|SubmitRoutesScan|NoCompleteCheckInGuides)' -v` passes under the PASS-line rule
- [ ] `go test ./internal/setup/ -run TestSurfaceRefs_NoInternalReferences -v` passes under the PASS-line rule
- [ ] `go test ./internal/rules/... ./plugins/mindspec/...` passes

**Acceptance Criteria**
- [ ] The workflow fixture with one harness slot reads the token from `panel checkout --dispatch`, puts it only into the agent prompt, and ends with the slot submitted through `panel submit --token -`.
- [ ] The shipped-surface scan (Go string literals under `cmd/` and `internal/`, `rules.yaml`, `plugins/mindspec/**`, `project-docs/user/**`, `interfaces.md`) finds no `panel recover` and no "output channel".
- [ ] The scan of `plugins/mindspec/**` and `project-docs/user/**` finds no `submit` with `--lease` and `--commit`, `--record` or `--artifact`, and no `panel submit --file` without `--token -`.
- [ ] A scan of `project-docs/user/**` finds no `mindspec complete` command with `--check`.
- [ ] Step 3 of each of the five loop skills runs no `submit` for the agent and names the submission token, not the lease token. Its review-slot retry names the `launch` argv, and its implement, fix and record retry names `claim` (checked by `TestS135SubmitRoutesScan`).
- [ ] `mindspec setup claude` over an install equal to the pre-change plugin content refreshes every edited skill and workflow with no user-modified notice.
- [ ] `TestSurfaceRefs_NoInternalReferences` passes on the changed messages, help, briefs and README.

**Depends on**
Bead 7

## Bead 9: Lens repair and refusal recovery table

Scope: R4.3, R4.5 across the kernel and the kernel verb files, and the R1.1 scoped-read rows of the two repair verbs.
Product code is the `repair lens` verb plus the recovery-line and read fixes the tests expose. Shipped-text rule
applies to the new verb's refusals and help and to any recovery line it changes. `repair lens` is here, not in Bead 7,
because Bead 9 runs alone in the last wave, so no concurrent bead shares its files and the longest chain stays at four.

**Steps**
1. Add `mindspec repair lens <step> --reason <text>` in `cmd/mindspec/repair_lens.go` with kernel logic in
   `internal/next/kernel/repair.go`. It builds its State through Bead 1's slug resolution (step key, then
   `kernelid.Parse` and one keyed epic read) and scoped store. It reopens a closed lens step that no round record
   names in `lens`, and stores the reason and the prior record digest in the step metadata. It refuses a used step.
2. Enumerate the R4.5 set by syntax: every `actorFailure`, `termsafe.NewFailure`, `termsafe.NewWrappedFailure` and
   `guard.NewFailure` call in non-test files of `internal/next/kernel/` and of
   `cmd/mindspec/{submit,lease,brief,next_action,next_kernel,state,panel_kernel,repair}.go`, the new
   `repair_lens.go` and `repair_requirements.go`, and `tool_server.go`. Use `go/ast`, not a substring count.
3. Write `cmd/mindspec/refusal_recovery_test.go`: one row per call site with a fixture that reaches the refusal, then
   runs its recovery command in the same store and git state, and asserts the refusal does not repeat.
4. Add the source scan that fails when a call site in the set has no row.
5. Fix any recovery line that repeats its refusal. Keep each fix inside the owning file.
6. Add the `repair-lens` and `repair-requirements-digest` rows to `TestS135ScopedRead`. Fix any list without the spec
   label that they expose.

**Verification**
- [ ] `go test ./internal/next/kernel/ ./cmd/mindspec/ -run TestS135RepairLens -v` passes under the PASS-line rule, with a `--- PASS: TestS135RepairLens` line in each package
- [ ] `go test ./cmd/mindspec/ -run 'TestS135RefusalRecovery' -v` passes under the PASS-line rule
- [ ] `go test ./cmd/mindspec/ -run TestS135ScopedRead -v` passes under the PASS-line rule, with a `--- PASS` line for `TestS135ScopedRead/repair-lens` and `TestS135ScopedRead/repair-requirements-digest`
- [ ] `go test ./cmd/mindspec/ -run 'TestS135RefusalSetCoverage' -v` passes under the PASS-line rule, and goes red when a row is removed
- [ ] `go test ./internal/setup/ -run TestSurfaceRefs_NoInternalReferences -v` passes under the PASS-line rule

**Acceptance Criteria**
- [ ] `repair lens` reopens a closed unused lens step; the next `submit` and `panel create` pass; the metadata holds the reason and prior digest. On a used step it exits non-zero and the step stays closed.
- [ ] A table test runs each refusal in the R4.5 set and its recovery command in the same state, and the recovery does not return the same refusal.
- [ ] A source scan fails when a call site in the set has no table row.
- [ ] The `repair lens` and `repair requirements-digest` rows meet the R1 read rules: every list has `--label spec:<slug>`.

**Depends on**
Bead 1, Bead 2, Bead 3, Bead 5, Bead 6, Bead 7

## Provenance

| Acceptance Criterion | Verified By |
|---------------------|-------------|
| R1: scoped-read stub over every command, 50 and 2000 records, label, no double read, equal writes, receipt last | Bead 1 `TestS135ScopedRead`; Bead 6 `completion-check` row; Bead 7 `token-submit` rows; Bead 9 repair-verb rows |
| R1: `spec:<slug>` on every create; no fixture seeds it | Bead 1 `TestS135CreateLabels` (cmd and approve) |
| R1: two-spec store returns only the target's items | Bead 1 `TestS135TwoSpecs` |
| R1: slug resolution for short id, step key, bd id, worktree; refusal names `--spec` | Bead 1 `TestS135SlugResolution` |
| R1: unlabelled spec gives "no epic found"; branch without epic names `spec approve` | Bead 1 `TestS135NoEpicFound` |
| R1: write failure in turn and receipt failure converge on rerun | Bead 1 `TestS135ResumeAfterWriteFailure`, `TestS135ReceiptWriteFailure` |
| R1: 100 commands slimmed; parses with `ParseVerdictV2` | Bead 2 `TestS135Slim` |
| R1: APPROVE/VOID cap, rune cut, path at byte 490, `hard_block` whole | Bead 2 `TestS135CapUTF8`, `TestS135RedactBeforeCap`, `TestS135HardBlockWhole` |
| R1: REQUEST_CHANGES/REJECT whole; identities equal; no-path item hash kept | Bead 2 `TestS135FindingIdentity`, `TestS135VetoIdentity` |
| R1: stored record hash matches receipt | Bead 2 `TestS135ReceiptMatchesRecord` |
| R1: round record holds no lens copy | Bead 2 `TestS135LensStoredOnce`, `TestS135RosterFocusFromLens` |
| R1: design field under 2 KB; digest refusal; `repair requirements-digest` | Bead 3 `TestS135DesignFieldDigest`, `TestS135RequirementsDigest`, `TestS135RepairRequirementsDigest` |
| R1: phase lock not held during git or brief work; validation before the lock | Bead 1 `TestS135LockScope` (`internal/next/kernel`, and `cmd/mindspec` for the `panel create` row); Bead 2 `TestS135SubmitLockScope`; Bead 6 `TestS135KernelCheckLockScope`; Bead 7 `TestS135TokenLockScope` |
| R2: fork SHA written by `spec approve` and `plan approve` | Bead 1 `TestS135ForkSHA` |
| R2: stale local `main` gives a spec-only diff | Bead 3 `TestS135FinalBriefBase`, `TestS135FinalBriefBinary` |
| R2: fallback stated; no ref refuses and names it | Bead 3 `TestS135FinalBriefFallback`, `TestS135FinalBriefNoRef` |
| R2: over 256 KiB gives path list and command; no bead or spec text | Bead 3 `TestS135FinalBriefCap`, `TestS135FinalBriefNoInline` |
| R3: AC region equals the section at the reviewed commit | Bead 3 `TestS135PanelCreateAC` |
| R3: missing `spec.md` or AC section refuses; adhoc keeps "none" | Bead 3 `TestS135PanelCreateNoSpec`, `TestS135PanelCreateNoACSection` |
| R3: non-kernel spec panel exits 0 with section or fallback text | Bead 3 `TestS135PanelCreateNonKernel` |
| R4: hygiene refusal per kind at `submit` | Bead 7 `TestS135SubmitHygiene` |
| R4: lens brief states the rule | Bead 7 `TestS135LensBriefHygiene` |
| R4: `repair lens` reopens unused, refuses used | Bead 9 `TestS135RepairLens` (kernel and cmd) |
| R4: refusal table and source scan | Bead 9 `TestS135RefusalRecovery`, `TestS135RefusalSetCoverage` |
| R5: briefs and `fix:` hint have no `complete`; briefs name verification commands | Bead 6 `TestS135BriefNoCompleteCheck`, `TestS135FixHintNoComplete` |
| R5: failing check opens fix; UNVERIFIED retried; stored override passes | Bead 6 `TestS135KernelCheckOpensFix`, `TestS135KernelCheckUnverified`, `TestS135KernelCheckOverride` |
| R5: readiness store failure gives UNVERIFIED | Bead 6 `TestS135ReadinessUnverified` |
| R5: no `complete --check` in `project-docs/user/**` | Bead 8 `TestS135NoCompleteCheckInGuides` |
| R6: merge before close, conflict, resolve-merge reuse, idempotent, resolution paths only | Bead 6 `TestS135MergeBeforeClose`, `TestS135ConflictStaysOpen`, `TestS135ResolveMergeReuse`, `TestS135ResolveMergeIdempotent`, `TestS135KernelGateNoManifest` |
| R6: resolution path in a missing domain refuses | Bead 6 `TestS135ResolveMergeNewDomain` |
| R6: `--check --override-adr` exits 0 and writes nothing | Bead 6 `TestS135CheckOverrideNoWrite` |
| R7: tool server slot A/B, round, schema error, retry stored | Bead 5 `TestS135ToolServerStdio`, `TestS135ToolServerRetry` |
| R7: token hash stored, not token, after launch, dispatch and lease; no file or argv holds it | Bead 5 `TestS135Token` (launch); Bead 7 `TestS135TokenNotStored` (dispatch, lease) |
| R7: cross-target token refused on server and verbs | Bead 7 `TestS135TokenCrossTarget` |
| R7: stale states (a)-(f) refused; attempt-2 server stores | Bead 7 `TestS135TokenStale` |
| R7: no-token harness `panel submit` and implement `submit` refused | Bead 7 `TestS135PanelSubmitToken`, `TestS135SubmitToken` |
| R7: no dispatched attempt refused with the right recovery line | Bead 7 `TestS135PanelSubmitToken` |
| R7: lease token refused for agent kinds; recovery lines; no lease names `lease <step>` | Bead 7 `TestS135AgentKindLeaseRefused` |
| R7: decision submit with the lease token passes, with no submission token; decision through the tool server refused | Bead 7 `TestS135DecisionUnchanged` |
| R7: bound server refuses B's token, own token or target args, decision | Bead 5 `TestS135ToolServerBound`, `TestS135ToolServerDecision` |
| R7: bound server without variable refuses harness B's call | Bead 5 `TestS135ToolServerNoVar` |
| R7: kernel gate with process and harness slot tallies | Bead 7 `TestS135KernelGateTwoSlots`, `TestS135KernelGateSlot` |
| R7: re-dispatch under same lease refuses attempt-1 token; `--lease` refused; recovery lines | Bead 7 `TestS135RedispatchSameLease` |
| R7: no current lease refuses dispatch and launch | Bead 7 `TestS135LaunchNoLease` |
| R7: `next-action --apply` actions in order with `launch` argv | Bead 7 `TestS135ActionLaunchOrder` |
| R7: `--tool-binding` attach, refusals, tool-server-mode brief | Bead 7 `TestS135ToolBinding` |
| R7: `panel submit --token - --file -` refused | Bead 7 `TestS135TokenDashFileDash` |
| R7: identical retry in three states; receipt-failure retry converges | Bead 7 `TestS135IdenticalRetry` |
| R7: refusal-class parity and equal stored record | Bead 7 `TestS135RefusalParity` |
| R7: codex argv holds the six `-c` entries | Bead 5 `TestS135CodexAttachArgv` |
| R7: runner without `tool_attach` warns and launch refuses; `output` warns | Bead 5 `TestS135NoToolAttach`, `TestS135OutputWarning`, `TestS135ToolAttach`, `TestS135OutputIgnored` |
| R7: verdict file without tool call ends no result; tool call submits; no `panel recover` | Bead 5 `TestS135LaunchNoToolCall`, `TestS135LaunchToolCall`, `TestS135NoPanelRecover` |
| R7: server without variable; slot ends no result; recovery names variable | Bead 5 `TestS135LaunchNoVar` |
| R7: workflow fixture with harness token | Bead 8 `TestS135WorkflowHarnessToken` |
| R7: scan of submit routes; rendered briefs, prompts and argv by mode | Bead 8 `TestS135SubmitRoutesScan`; Bead 7 `TestS135SlotPromptMode`, `TestS135BriefMode`, `TestS135SubmitArgvMode` |
| R7: setup refreshes a pre-change install | Bead 8 `TestS135SetupRefreshPre135` |
| R7: no `panel recover` or "output channel" on the shipped surface; none in a rendered slot brief | Bead 8 `TestS135NoPanelRecover`, `TestS135NoOutputChannel`; Bead 7 `TestS135SlotBriefMode` |
| R8: worktree config and one warning | Bead 4 `TestS135WorktreeConfig`, `TestS135ConfigDiffWarning`, `TestS135ConfigShowWorktree` |
| R8: isolation root created; hint names the ignore entry | Bead 4 `TestS135IsolationRootCreate`, `TestS135IgnoreHint` |
| R9: missing domain refuses at both verbs; test path same; unowned warns | Bead 4 `TestS135PlanDomain` |
| R10.1: fenced multi-line description, control byte escaped | Bead 3 `TestS135DescriptionFence` |
| R10.2: prune keeps verdicts and ledger | Bead 4 `TestS135PruneKeepsVerdicts` |
| R10.3: short SHA, ambiguous refused, `command` dropped, `panel schema` rule | Bead 2 `TestS135ShortSHA`, `TestS135CommandDrop`, `TestS135PanelSchemaDropRule` |
| R10.4: `--lease -` and `--lease-file`; no token in args or bd argv | Bead 7 `TestS135LeaseFileStdin`, `TestS135TokenFileStdin` |
| R10.5: exit 3, 4, 5 with no `Error:` line | Bead 1 `TestS135NextActionExitNoError` |
| R10.6: lease TTL pauses during a halt | Bead 1 `TestS135LeaseTTLHalt` |
| R10.7: `brief --spec` byte-identical | Bead 1 `TestS135BriefSpecFlag` |
| R10.8: no `complete` listed for a closed merged bead | Bead 6 `TestS135ClosedBeadNoComplete` |
| R10.9: brief names only its mode's submit route | Bead 7 `TestS135BriefMode` |
| R10.10: `spec create` prints no redirect to an older worktree | Bead 4 `TestS135SpecCreateRedirect` |
| `TestSurfaceRefs_NoInternalReferences` passes | Every bead's surface-test step; final in Bead 8 |
| Validation proof: real codex launcher | Bead 5 `TestRealCodexToolServer` (host-side, macOS) |
