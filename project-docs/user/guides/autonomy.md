# Governed autonomy

MindSpec has one workflow for every newly approved plan. The binary selects the
next steps. An orchestrator executes them. You can also execute the returned
commands yourself. `/ms-spec-autopilot` uses `/ms-bead-cycle` for this workflow.

## Configure the policy

Set defaults before plan approval:

```yaml
panel:
  reviewers: [{family: harness, count: 4}]
  max_rounds: 5
  lease_ttl: 2h
```

Plan approval pins the round allowance and lease duration for that spec.
Later config edits do not change its policy. Panel rounds count across every
registration for a gate, including abandoned registrations. Redispatch of a slot
uses no extra round.

Run `mindspec setup <agent>` after an upgrade. Setup refreshes unchanged shipped
skills. It keeps user edits and reports them. Setup adds required Beads types
and keeps existing custom types. Plans approved before enrolment was available
finish through the existing lifecycle commands. They are not enrolled by a read
or by a repeated plan approval.

## Execute the workflow

The loop skills are thin adapters. They run the commands that the binary prints.
The binary selects the work, checks each gate and writes each brief.

1. Inspect with `mindspec next-action <spec> --json`. This command writes nothing.
2. Run `mindspec next-action --apply <spec> --json` to create authorised steps.
3. Read `actions`, `run`, `waiting`, `decisions`, `flags` and `status`.
4. Run each action's `claim` argv. For an implement, fix or record step,
   `mindspec lease <step>` prints the generation, then the lease token, then the
   submission token (the last line). Keep both tokens. Use the lease token on
   stdin for `--renew` and `--release`. Give the submission token to the agent.
5. If the action has a `launch` argv, run it next. A review-slot claim prints
   the generation, then the lease token. It prints no submission token. A harness slot gets that token from `launch`. A process
   launch runs its agent and has no `brief` or `submit` argv.
6. Run the `brief` argv when present. Give its output and the submission token
   only to that fresh agent in its prompt. The agent submits its own result.
7. After the agent returns, read `mindspec next-action` again. A closed step needs
   no loop submission. For an open implement, fix or record step, send the agent
   back with the same submission token while the lease is current. After the
   lease ends, run `claim` again for a new token. For an open review slot, run
   `claim` if the lease ended, then `launch` for a new attempt.
8. Run each `run` entry's `argv` as printed, then read the next action again.

A decision has no lease or token. Run its printed `submit --answer` argv.

Renew a long lease with `mindspec lease <step> --renew --lease -`. Release a lease
that you do not use with `mindspec lease <step> --release --lease -`.
Send the lease token on stdin. You can also use `--lease-file <path>`.

The implementation and fix briefs name the work, context and verification commands.
The agent returns `NOT READY: <id>` with numbered reasons when the work item is
not ready. After the agent submits, the kernel runs the completion check before
it opens the bead panel. A failed check opens a fix step. The agent runs the
verification commands before it commits.

For a harness implementation or fix, the agent submits its commit:

```bash
mindspec submit <step> --token - --commit <oid>
```

For a harness review slot, the agent submits its verdict:

```bash
mindspec submit <step> --token - --artifact <path>
```

For a harness lens, verify or change-judge step, the agent submits its record:

```bash
mindspec submit <step> --token - --record <path>
```

The agent sends its submission token on stdin. It can instead call its submit
tool with token, target and payload. A process agent uses its attached submit
tool; the server gets the token from its launch environment. Keep token bytes
out of command arguments and files. A lease token cannot submit an agent result.

The brief names the record path. That path is outside every worktree of the
repository. Do not commit the record. The binary stores it with the step.

Keep implementation and fix commits in git. The binary stores review verdicts
and records with their steps. A harness review-slot verdict comes from the
file that the agent names with `--artifact` or `panel submit --file <path> --token -`.
If a write fails, the agent sends the same payload again to complete the missing
writes. An identical retry returns the first result. A different result for an
already closed step is refused.

The `run` entries include panel creation, work-item completion and final approval.
Use those commands as returned. Only `panel create` opens a panel round.
Actor agents do not close work with bd or merge their branches.
The orchestrator runs completion after the review gate passes.

## Handle decisions and waiting

A REJECT opens a decision for its gate. Return its `fix` and `halt` options to the
user. Other eligible work can continue. At the round limit, return the
`continue:<n>` and `halt` options. Submit the user's selected option:

```bash
mindspec submit <decision> --answer <option>
```

A `halt` answer stops every work item in the spec. The halt is durable and has
no resume command. Read commands remain available. Implementation approval
prints the policy and audit counts before final publication.

For `wait`, report blockers and `retry_at`. Wait for the missing input or lease
expiry. Renew a live lease with `mindspec lease <step> --renew --lease -` and the lease token on stdin.
For `indeterminate`, surface the diagnostic. Follow each refusal's recovery line.
Return a failed merge or dependency mismatch to the user before more dispatches.
A missing artifact, stale subject or invalid token leaves the step open.

After a passing gate's subject changes, an actor judges the change. It can record
`carry-over` with a reason or request `re-panel` with paths and a slot count.
The binary checks the judgement and returns the authorised next commands.

## Run a panel outside the kernel

A plan approved before enrolment, and an adhoc panel, use `mindspec panel tally`.
On such a gate, the tally prints a `Next` block. Run its lines in order.

- A pass prints the next lifecycle command, for example `mindspec complete <bead>`.
  An adhoc pass prints a line that tells the agent to report the result and stop.
- A round with missing slots names each slot and its prompt command.
- Unresolved findings print the refute and defer lines and the `fix:` lines.
  The fix lines run the verify step, give the reproduced findings to one fresh fixer
  agent, and open the next round with `panel create`.
- A REJECT, a `hard_block` or a missing measurement artifact prints the operator-action line.
- A stale subject prints the create, rebind and abandon lines with their conditions.
- Other results print the halt line.

A kernel gate prints no `Next` block. The kernel loop continues with
`mindspec next-action --apply`.

## Share the Beads store

People who do not use MindSpec need only bd and git. No MindSpec setup is required
for their work. To hide MindSpec items, run:

```bash
bd ready --exclude-label mindspec
```

MindSpec labels its own items and prefixes their titles with `[mindspec]`.
It preserves other items and their links. An external blocker holds the affected
step. Follow the printed recovery to close the blocker or remove its link with bd.
An open external child can also prevent a parent close.
