---
name: ms-panel-run
description: Create a review panel and dispatch each slot through its configured runner
---

# Run a Review Panel

## Inputs

Use `panel-slug`, `spec`, `gate`, `target`, `bead-id` and `round` from the caller.
The binary resolves the roster, lenses, acceptance question and verdict contract.

## Prepare the brief

Before starting a workflow or creating a panel, write a filled brief to an absolute
scratch file. Include Summary, Files in Scope, Prior-Round Asks (or "none"), and
Lens assignments per slot. Include known implementation or fixer deviations.
Use the configured roster to assign lenses, and confirm it with verify after creation.
Remove every `TODO(skill)` stub. Pass this absolute path as `brief_file`.
For a later round, write a fresh brief with the previous asks and their outcomes.

## Runner dispatch

For a kernel gate, use the action route under Dispatch and wait. For a panel outside the kernel with `runner: claude-code-workflow`, invoke `/ms-panel` once with `{slug, spec, gate, target, bead_id, round, brief_file}`.
Use the returned verify and tally output. If workflows are unavailable, use the steps below.
For a panel outside the kernel with `runner: claude-code-skills` or `runner: external`, use the steps below.

## Step 0 — create

Run `mindspec panel create <panel-slug> --spec <spec-id> --gate <gate> --target <ref> --round <N> --brief-file <absolute-brief-file>`.
For `spec_approve`, `plan_approve` and `final_review`, use `--target spec/<id>`.
An older live registration with another target blocks the gate until a new round
at `spec/<id>` replaces it or it is abandoned with a reason. A round created by an
older binary can also need a new round at `spec/<id>`.
For a bead panel, add `--bead <bead-id>`. Keep the reported panel directory path.
For an adhoc panel, run `mindspec panel create <panel-slug> --gate adhoc --target <ref> --brief-file <absolute-brief-file>`.
Its artifacts are at `<repo>/.mindspec/reviews/<panel-slug>/`.

## Dispatch and wait

Run `mindspec panel verify <panel-slug> --json`. Read each slot's effective kind from this output.
Use the current roster, not a preview from `config resolve`.
For a kernel gate, use each review-slot action from `mindspec next-action --apply <spec> --json`. Run its `claim` argv (`mindspec lease <step>`), then its `launch` argv. The claim prints the generation, then the lease token. Keep the lease token for `--renew` and `--release` on stdin. It prints no submission token.
A harness launch prints the submission token; give it only to that slot agent in its prompt.
A process launch runs the agent and stores its tool submission. It has no `brief` or `submit` argv.
After the agent returns, read `mindspec next-action` again. The loop does not submit for the agent. If the lease ended, run `claim` again before the next `launch`.
For a panel outside the kernel, act on each slot with this table. "Once" means one retry per slot and round. After that retry, report the next non-final, non-running status.

| Status | Process slot | Harness slot |
|:-------|:-------------|:-------------|
| `missing` | `panel launch` | redispatch |
| `running` | wait | wait while the agent runs; if the agent returned and the slot is still running, redispatch once, then report |
| `draft` | `panel launch` once more, then report | redispatch once, then report |
| `unsubmitted` | `panel launch` once more, then report | redispatch once, then report |
| `void` | `panel launch` once more, then report | redispatch once, then report |
| `no_result` | `panel launch` once more, then report | redispatch once, then report |
| `launch_failed` | `panel launch` once more, then report | redispatch once, then report |
| `malformed` | `panel launch` once more, then report | redispatch once, then report |
| `quota_wall` | report | with `handoff_pending`: redispatch; else report |
| `damaged` | report | report |

For a process slot, run `mindspec panel launch <panel-slug> <slot>`.
Launch reads the stored submission after the process ends. With no submission, the attempt ends with no result. Run the printed launch recovery line to start a new attempt. A verdict file alone does not count.
A harness substitute uses the harness column in the latest verify output.
For each harness redispatch:
1. Run `mindspec panel checkout <panel-slug> --slot <slot> --dispatch`. Keep the slot directory and submission token from its two output lines. Add `--replace` after a final verdict other than VOID.
2. Run `mindspec panel prompt <panel-slug> --slot <slot>`.
If checkout or prompt fails, report its reason for that slot and stop that branch. A setup failure does not use the reviewer retry. Continue the other slots.
3. Put the submission token only into that agent's prompt. Dispatch it once with the harness agent tool, in the slot tree.
Pass the slot's effective model to the agent tool. If it cannot run that model, report the slot.
When model equals family, use the harness default model. Keep the slot model as the verdict label.
The prompt gives the absolute attempt path and the `mindspec panel submit --file <path> --token -` command. The agent sends its submission token on stdin, or calls the submit tool with token, target and payload.
Run verify again after each process or agent ends. On exit 0, invoke `/ms-panel-tally`.

## Rules and decision

Apply `panel.isolated-checkout`, `panel.scratch-in-slot`, `panel.submit`, `review.classifier-redispatch` and `review.no-vote`.
Use `mindspec rules show <id>` for conduct. Use `panel.verbs-only` for panel artifacts.
`mindspec panel tally` writes the coverage manifest only when the panel passes. PASS requires a fresh and intact panel, all roster slots present, 0 REJECT, 0 hard_block, 0 INVALID and 0 unresolved REQUEST_CHANGES.
Resolve findings with fixes, `mindspec panel refute` or `mindspec panel defer`. Use `mindspec panel abandon` when work leaves the panel flow.
