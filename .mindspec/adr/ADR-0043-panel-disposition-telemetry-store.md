# ADR-0043: Panel Disposition Telemetry Store — Per-Panel JSONL + Coverage Manifest + Go-Verb Append Contract

- **Date**: 2026-07-20
- **Status**: Accepted
- **Domain(s)**: workflow
- **Deciders**: Max
- **Supersedes**: n/a
- **Superseded-by**: n/a
- **Related**: [ADR-0037](ADR-0037-panel-gate-enforced-contract.md) (the disposition rows/manifest live inside §8's agent-writable trust boundary and the gate's decision matrix consumes none of them (superseded for integrity reads by [Amendment (Spec 130)](#amendment-spec-130)) — telemetry, decision-inert, not tamper-proofing), [ADR-0023](ADR-0023.md) (beads remain the single lifecycle-state authority; this store is an analysis dataset that POINTS at follow-up beads via `evidence_ref`, never a second state authority), [ADR-0025](ADR-0025-jsonl-as-build-artifact.md) (JSONL-as-projection precedent — this store is a git-versioned JSONL projection of orchestrator judgment, not a source of gate truth), [ADR-0040](ADR-0040-orchestration-layering-ratchet.md) (disposition JUDGMENT stays at the `/ms-panel-tally` skill layer; the binary contributes only mechanism), [ADR-0041](ADR-0041-gate-before-mutate.md) (the append op's validate-then-mutate ordering is this contract's preflight discipline), [ADR-0042](ADR-0042-render-derivation-provenance.md) (the store's agent-writable free text is untrusted-provenance and every render routes through the shipped termsafe/idrender sinks)

---

## Context

MindSpec runs multi-model review panels at every lifecycle gate (spec/plan
≈ 9–12 slots, bead = 8, final = 12), all driven to unanimous approve under the
findings-never-out-voted doctrine. Each panel produces per-reviewer verdict
JSONs, and `/ms-panel-tally` — the single decision authority — resolves every
finding (fixed, deferred, refuted, or exposed as contamination). Today that
resolution evaporates: the verdict JSONs record what a reviewer *claimed*, but
the orchestrator-decided `disposition` (was it genuine?) and `convergent_with`
(which other lenses independently raised it?) are captured NOWHERE structured.
Raw finding counts are actively misleading without that layer — they count
noise, duplicates, and contamination as genuine. Spec 117 makes the disposition
layer a durable, queryable dataset. This ADR records WHERE that store lives and
HOW it is written — the fork the spec-approve panel resolved (OQ1).

Two hard constraints shaped the decision, both repo-verified:

1. **Panels are tallied INSIDE spec worktrees.** Worktrees do not share a live
   Dolt database with main (`.beads/config.yaml`'s own `export.git-add` comment),
   and the store must survive worktree teardown WITHOUT relying on orchestrator
   diligence — spec 116's eight panels left NOTHING in the repo and were rescued
   only by a hand-built sibling archive.
2. **Both load-bearing query properties depend on per-panel slot metadata.** The
   R1(b) completeness floor needs the set of REQUEST_CHANGES/REJECT slots per
   panel; Q4's yield needs the slot COUNT per panel. That metadata lives only in
   the raw verdict files, which the spec deliberately does NOT commit (they embed
   machine-local absolute paths). So a durable store could survive while the
   evidence to prove its own floor / compute Q4 disappeared.

The public-repo posture is fixed either way: the repo and bd's Dolt remote are
public, and disposition rows are internal process data about MindSpec's own
development (code paths, SHAs, bead IDs, reviewer/model names) — never client or
private content.

## Decision

**The store is append-only JSONL, one file per panel**, at
`.mindspec/specs/<spec>/reviews/<panel>/dispositions.jsonl`, git-versioned and
riding the same lifecycle auto-commits that already persist spec artifacts
(see [Amendment (Spec 130)](#amendment-spec-130) for the tracked-again R6 contract).
Cross-panel / cross-spec reads glob `.mindspec/specs/*/reviews/*/dispositions.jsonl`;
"queryable" means glob + jq plus a small machine-checkable Go surface — NOT SQL.

Each per-panel file carries two record kinds, distinguished by a `record`
discriminator (`record ∈ {"disposition", "panel"}`), position-independent:

- **`record: "disposition"`** — one row per distinct finding:
  `{record, id, spec, gate, panel, reviewer, model, severity, summary,
  convergent_with[], disposition, evidence_ref?, note?, created_at, round?,
  backfilled}`. `gate ∈ config.PanelGateKeys`; `disposition` is a closed enum;
  `reviewer` and every `convergent_with[]` entry byte-match a verdict-file slot
  token (the slot-identity contract — verdict filenames are the sole slot
  identity); `id` is a stable content-derived key.
- **`record: "panel"` (coverage manifest)** — one per terminal panel:
  `{record, spec, gate, panel, round, slots: [{slot, model, verdict}], backfilled}`,
  where `slots` enumerates EVERY verdict-file slot (token, model, terminal
  `verdict ∈ {APPROVE, REQUEST_CHANGES, REJECT}`) and the slot count is the array
  length. This makes the completeness floor AND Q4's denominator derivable from
  the durable store ALONE — no raw-verdict commit needed. Every terminal panel
  writes its manifest regardless of finding count (a finding-less all-APPROVE
  panel still produces a manifest-only file), else that gate's Q4 denominator
  undercounts.

**Implementation note added at Bead 1 (concrete-API footnote, no decision
change).** `internal/panel` carries a pre-existing, machine-checked leaf
invariant (`TestPanelLeafImports_StdlibPlusTermsafeOnly`, spec 116 AC7,
amended spec 120 R2): its non-test files may import only
`internal/termsafe` and `internal/idvalidate`, never `internal/config`.
R2's `gate ∈ config.PanelGateKeys` enum-membership check therefore cannot
import `config.PanelGateKeys` directly from `internal/panel/disposition.go`.
Rather than relax that invariant or hand-duplicate the enum with no
safety net, Bead 1 mirrors it as `panel.CanonicalGateKeys` (a commented,
deliberate copy) and adds `cmd/mindspec`'s
`TestDispositionGateKeysMirrorConfig` — the one place in the module that
already imports both packages — asserting byte-for-byte parity on every
test run. This keeps `internal/panel`'s leaf boundary intact while still
honoring "never silently duplicate the enum": any future drift between
the two copies fails a test immediately.

**One file per panel** (not a single per-spec file) because a per-spec
`DISPOSITIONS.jsonl` is merge-safe only CROSS-spec: parallel bead worktrees/panels
WITHIN one spec would all append to the same EOF and git-conflict, or force a
hand-merge that silently drops rows. One writer per panel file is merge-safe
within a spec.

**Writes go through ONE canonical Go verb**, `mindspec panel disposition`
(leaves `validate` / `append` / `check` / `query`), invoked by the
`/ms-panel-tally` skill. Disposition rows are appended INCREMENTALLY as findings
resolve across the tally→fix→re-panel loop; the manifest is appended ONCE at
terminal state. The serialization mechanism is the shipped **`internal/journal`
dedicated-lockfile idiom** (spec 094): the op holds a cross-process advisory lock
on a SEPARATE `dispositions.lock` file — NEVER on `dispositions.jsonl` itself — via
the build-tagged `acquireDispositionLock` (unix `syscall.Flock` `LOCK_EX`, blocking;
windows `O_EXCL`-lockfile with bounded retry). Locking a separate file means lock
acquisition never opens/creates the data file before validation, and the manifest
path never needs an in-place "update". Under that lock, each write performs, as an
indivisible unit: (a) R2-schema + path-hygiene validation of the record, BEFORE
touching the data file, (b) a read of the current file + the uniqueness/idempotency
check on the stable key (a row on its `id`; a manifest on `{spec, panel, round}`),
and (c) the mutation — a row by atomic `O_APPEND`; the manifest **no-op-if-exists**
(its terminal content is deterministic per `{spec, panel, round}`, so a present
manifest is left as-is, never rewritten). Consequences guaranteed: concurrent
DISTINCT records both persist with no loss and no interleaved partial line;
concurrent DUPLICATES collapse to exactly one; any validation/hygiene refusal exits
non-zero and leaves the data file BYTE-UNCHANGED (gate-before-mutate, ADR-0041).
Because the lock is build-tagged, a `GOOS=windows go build ./...` smoke gates every
PR so the release cross-compile cannot break invisibly.

**The mechanism is a Go verb, not a tracked jq/bash script.** A Go verb — and
only a Go verb — inherits the five mechanisms the spec mandates: the ADR-0042
safe-render sinks (`internal/termsafe.Escape` + `internal/idvalidate/idrender`)
for agent-writable `summary`/`note`/`reviewer` text; the `internal/lint`
render-ratchet that mechanically flags raw renders; the ADR-0041 gate-before-mutate
ordering; the transactional-write / atomicity contract (real file-locking,
`-race`-testable); and CI-runnable unit tests pinning the acceptance numbers and
the exhaustive validator negative-fixture matrix. A script has none of these.

Disposition rows and manifests are decision-inert with respect to the panel gate
(the ADR-0037 decision matrix consumes none of them). No lifecycle verb reads the
store to make a decision (ADR-0023; superseded for integrity reads by [Amendment (Spec 130)](#amendment-spec-130)); the store is telemetry, audited-not-
authenticated exactly like the verdict files it summarizes.

## Consequences

- The completeness floor and Q4 are provable / computable after any worktree
  teardown, from committed JSONL alone — the spec-116 loss mode is closed without
  committing raw verdicts.
- The `/ms-panel-tally` skill gains a mandated capture step (both skill surfaces,
  kept byte-identical) but no new operator-facing manual step outside its own flow.
- The spec-116 seed (21 disposition rows across 8 panels + 8 synthesized coverage
  manifests) migrates in as the first data points and the schema-validation
  fixture, marked `backfilled: true` so migration provenance is distinguishable
  from live capture.
- No change to `internal/panel/gate.go`, the decision matrix, thresholds, hatches,
  or `panel.json`; no `mindspec complete` / `impl approve` gate behavior changes
  (a completeness advisory at the gate is a deliberately separate future decision).
- bd/beads core schema and verbs are untouched — the store is entirely outside
  bd's Dolt DB.

## Alternatives Considered

- **Dolt table in bd's embedded DB (REJECTED).** SQL-queryable and synced via
  `bd dolt push`, but bd's schema is upstream-owned with no custom-table verb
  (raw `dolt sql` against `.beads/embeddeddolt` contends with the shared server),
  and — decisively — worktrees do not share a live Dolt DB with main while panels
  are tallied inside worktrees, making the write path structurally hostile (the
  spec-116 loss mode).
- **Both — JSONL write-time source ingested into a SQL surface (REJECTED).** Buys
  SQL only at the cost of an ingest step that can drift; the Q1–Q5 surface is
  cheaply served by jq + a small Go surface over the JSONL without it.
- **A single per-spec `DISPOSITIONS.jsonl` (REJECTED as layout).** Merge-safe only
  cross-spec; parallel same-spec panels conflict at the shared EOF. Sharding to one
  file per panel removes the conflict.
- **A tracked jq/bash script as the write/query mechanism (REJECTED).** Forgoes the
  safe-render sinks, the render ratchet, the gate-before-mutate ordering, the
  transactional atomicity contract, and CI-runnable regression tests — every one of
  which the spec mandates. A Go verb inherits all five.

## Amendment (Spec 126): shipped default vs operator ladder

Context lines 15-17 above cite "spec/plan ≈ 9–12 slots, bead = 8, final = 12"
as a description of the panel sizes THIS PROJECT (mindspec's own
self-development) actually runs. Spec 126 (panel/review-discipline
hardening) found that citation read, uncorrected, as if it described the
PRODUCT's shipped shape — a contradiction with `config.DefaultConfig().Panel`,
which resolves 6 reviewer slots (3 `claude` + 3 `codex`, threshold `n-1`) for
every gate absent configuration. This amendment resolves the ambiguity
without touching the Decision above (the telemetry-store design is
unaffected by panel SIZE):

- **The shipped default is 6 / `n-1`, unconditionally.** (Size superseded by [Amendment (Spec 130)](#amendment-spec-130).) `DefaultConfig`
  panel VALUES are unchanged by spec 126 and remain the product's out-of-box
  shape for every gate (bead, spec_approve, plan_approve, final_review,
  adhoc) — a zero-config install keeps this size.
- **The "9–12 / 8 / 12" ladder is this ORIGIN PROJECT's own operator-scaled
  configuration**, expressed the same way any operator would: as a
  documented `panel.gates` example (family-level only — `family` + `count`
  keys, never `model:`) in `ms-panel-run`'s § Panel-size ladder. It was never
  a second product default; it is one project's `.mindspec/config.yaml`
  choice, now shipped as a commented, explicitly-labelled EXAMPLE rather than
  read off this ADR's Context as though it were the shipped shape.
- Context lines 15-17 are retained as historical record of what motivated
  the telemetry store (panels of THAT scale are what made hand-tabulation
  infeasible) — read them as project history, not as the product's
  documented default; this Amendment is the disambiguating cross-reference
  `internal/setup`'s [CI] guard greps for.


## Amendment (Spec 130)

- The default becomes 6/6/4/6 per gate (`spec_approve`/`plan_approve`/`bead`/`final_review`), with `adhoc` defaulting to 6 (R2.1); this reverses spec 112 R2. `DefaultConfig` holds no `panel.reviewers` list. Without an explicit reviewer list, families alternate `claude`, `codex` (family default superseded by [Amendment (Spec 131)](#amendment-spec-131)); an explicit global list applies to every gate without its own list, and `adhoc` inherits an explicit `bead` list. This supersedes the size in Amendment (Spec 126)'s "The shipped default is 6 / `n-1`, unconditionally" bullet.

- **Tracked again (R6).** `dispositions.jsonl` is tracked again under spec 129 R8.4 option (B). Bootstrap writes the two ledger negations by exact-line presence, idempotently. Complete commits existing matched flat-layout ledgers after the bead merge in the spec worktree, through `exec.CommitPaths`; impl approve requires every existing spec ledger committed and refuses ignored ledgers before checking status. Both checks and the commit are outside the panel hatches. Adhoc ledgers stay ignored.
- **Ledger events (R5.1).** `round`, `refutation`, `deferral`, `rebind` and `abandon` join disposition rows and coverage manifests. Only the corresponding panel verbs write events; every event carries spec and panel identity. The snapshot follows the ledger append.
- **Gate reads (R5.3).** The gate reads `round`, `rebind` and `abandon` events to check snapshot equality before abandonment, and matches refutation/deferral/rebind entry payloads against events or the first round's carried baseline, ignoring `created_at`. These integrity reads supersede the decision-inert ledger-read claims above; disposition rows remain telemetry.

- **Coverage manifest writer (R11.2).** Only the binary's `tally` writes coverage manifests, derived from roster slots only and latest-round verdict files. This supersedes "`slots` enumerates EVERY verdict-file slot": the manifest lists roster slots only, not every verdict file. Every pass-rule row except freshness must hold; an Allow and a stale non-bead panel with covering rows both write coverage. The key is `spec, panel, round, created_at`. A new manifest is appended, never rewritten, unless the last manifest of that round equals the derivation. This supersedes "one per terminal panel", "appended ONCE at terminal state" and "Every terminal panel writes its manifest regardless of finding count". A panel that never meets these conditions has no manifest and is not in the Q4 denominator. Abandonment keeps earlier manifests and their Q4 inclusion because the store is append-only. This also supersedes "Writes go through ONE canonical Go verb": `refute`, `defer` and `tally` also write the store.
- **Manifest readers (R11.3).** Every manifest reader, `ComputeQ4` included, uses only the last manifest of each panel, keyed by spec and panel. Core 3 requires that last manifest to match LatestRound, the roster and verdict files, validates every ledger record, and applies the completeness floor. An older-round manifest cannot satisfy a newer registration.
- **Consequences — lifecycle completeness (R11).** `complete` and `impl approve` gate on completeness of the required store, manifest and covering disposition rows. This supersedes the decision-inert and "No lifecycle verb reads the store" claims and the Related line's "consumes none of them" claim for these coverage reads.
- **Kernel gate coverage.** For a bead whose review gate is a kernel gate, the kernel gate pass is the coverage evidence; `complete` reads no coverage manifest.

- **Canonical writers — discharge verbs (R9.1).** This supersedes "Writes go through ONE canonical Go verb". `refute`, `defer` and `tally` also write the store. Refute and defer append their event and disposition row in one lock hold. The verbs own `audited-refuted` and `confirmed-deferred` rows. Agents do not hand-append these rows.

## Amendment (Spec 131)

- **Runner defaults.** Without an explicit reviewer list, slots follow the merged runner order. The zero-config default uses the `harness` family for every slot. Gate sizes stay the same.
- **Submission records.** The ledger accepts three more record kinds: `verdict`, `launch` and `substitution`. Each record carries `spec` and `panel`. Only the panel verbs write these records. Disposition validation, checks and queries accept them.
- **Submission keys.** A `verdict` key is `slot, round, seq`. The first submission has `seq: 1`. Each later submission adds one. The ledger keeps every submission. The latest submission replaces the prior submission for the gate. A same-bytes retry against the latest submission adds no record and repairs the verdict file.
- **Attempt keys.** A `launch` key is `slot, round, attempt, status`. A `substitution` key is `slot, round`.


## Amendment (Spec 133)

`panel defer --to-plan` accepts only a `spec_approve` panel. It refuses `--bead`.
Without `--finding`, it covers each finding of the slot. Without `--to-plan`,
a spec approval panel keeps its existing deferral refusal.

The verb appends one `deferred_to_plan` record and one `confirmed-deferred`
disposition row per finding in one ledger write. Each record has a stable `id`,
slot, round, finding id, finding hash, finding text, actor and time. It has no
`bead` field. The row uses `plan:<deferral id>` as evidence.

The snapshot stores these entries in `plan_deferrals`. Its `deferrals` list
stays separate. The integrity check refuses an entry without a matching ledger
record. A new round carries only entries with ledger records. For `spec_approve`,
a backed entry discharges a finding only when its slot, round, finding id and
finding hash match the current finding. The hash rule is the refutation rule.
The implementation approval bead-deferral check does not read `plan_deferrals`.
