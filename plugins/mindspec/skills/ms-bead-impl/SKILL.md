---
name: ms-bead-impl
description: Give an implement step to one fresh agent with the brief that the binary prints
---

# Implementation Dispatch

The binary prints the implement brief: the work item, the readiness review and the checks.
This skill leases the implement step, starts one fresh agent with that brief. The agent submits its commit.
<!-- staged-rule: id=sequence.bead-impl-prompt; remove-by=2027-06-30 -->

## Inputs

- `spec-slug` (optional): the spec. Ask the user when more than one spec is active.
- `panel-slug` (optional): the panel, when the user starts this skill for a panel.

## Panel

When the user starts this skill for a panel, run `mindspec panel tally <panel-slug>`.

- It exits non-zero and prints no `decision:` line: report the error to the user and stop.
- It prints a `Next` block: run the lines of that block above `For the operator, run one of these:`, then stop. Do not run `next-action --apply`.
- It prints no `Next` block, which only a kernel gate does: go to the loop.

## Loop

1. Run `mindspec next-action --apply <spec-slug> --json`.
   If it refuses, run the commands that the refusal and `mindspec instruct` print.
2. For each entry in `actions`, run its `claim` argv (`mindspec lease <step>`).
   If it has a `launch` argv, run it next. A review-slot claim prints the generation, then the lease token. It prints no submission token.
   A harness slot gets its submission token from `launch`; a process slot runs its agent there and has no `brief` or `submit` argv.
   For implement, fix or record steps, `claim` prints the generation, then the lease token, then the submission token (the last line). Keep both tokens.
   Run the `brief` argv when present. Start a fresh agent with its output and the submission token only in its prompt.
   If the `brief` argv exits non-zero, start no agent and follow the `mindspec instruct` rules.
   Use the lease token on stdin for `mindspec lease <step> --renew --lease -` or `mindspec lease <step> --release --lease -`. A decision has no lease or token; run its printed `submit --answer` argv.
3. After the agent returns, run `mindspec next-action`. Do not
   run `submit` for the agent, and never give `--lease` to `submit` for an agent step. The agent submits its own result with its
   submission token, through its tool call or `submit <step> --token -`. If the step is closed, go to the next action. If it is not closed, do the retry for the action. For an implement, fix or record step, send the agent
   back with the same submission token while the lease is current. After the lease ends, run the action's `claim` again and give the agent the new token. For a review-slot action, run the action's `claim` if the lease ended,
   then run its `launch` argv. For a harness slot, give the agent the token that `launch` printed. For a process slot, `launch` runs the agent again, and there is no token to pass. For a decision step, run the
   `submit --answer` argv that `next-action` prints.
4. Run each `run` entry's `argv` as printed.
5. For each entry in `decisions`, follow the `mindspec instruct` rules.
6. Read `status`:
   - `work`: go to step 1.
   - `wait`: report `waiting` and `retry_at` to the user, wait, then go to step 1.
   - `done`: report the result to the user and stop.
   - any other status: report it and each flag to the user, and stop.

Run the `repair` line of each flag. Follow the orchestrator rules that `mindspec instruct` prints.
