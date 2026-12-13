# Core Domain — Interfaces

## Provided Interfaces

### Workspace

```go
package workspace

// FindRoot walks up from startDir and stops at the first directory with a
// .mindspec or .git entry (a dangling symlink counts). A regular-file start
// path walks up from its parent. A marker probe error other than not-exist
// or not-a-directory is returned. HasRootMarker is the shared marker test;
// FindLocalRoot uses the same rule but does not resolve a worktree.
func FindRoot(startDir string) (string, error)

// DocsDir returns the canonical-or-legacy docs root (no flat tier). Retained
// for consumers not yet migrated to the per-artifact accessors.
func DocsDir(root string) string

// Per-artifact, three-tier flat-first resolvers (spec 106 Req 1):
// flat (.mindspec/<artifact>) → canonical (.mindspec/docs/<artifact>) →
// legacy (docs/<artifact>), first-exists-wins.
func SpecDir(root, specID string) (string, error)
func ADRDir(root string) string
func CoreDir(root string) string
func DomainDir(root, domain string) (string, error)
func ContextMapPath(root string) string
func RecordingDir(root, specID string) (string, error)

// Flat-aware ENUMERATION roots: the parent dirs SpecDir/DomainDir resolve
// an <id>/<domain> under (same three-tier flat-first precedence). For
// filesystem enumerators that list all specs/domains without re-deriving
// the layout. Byte-identical to filepath.Join(DocsDir(root), "specs"|
// "domains") on canonical/legacy/greenfield trees.
func SpecsDir(root string) string
func DomainsDir(root string) string

// TreeRootForSpecDir resolves the checkout tree root from a spec dir in any
// of the flat / canonical / legacy shapes (preserves mindspec-ew79).
func TreeRootForSpecDir(specDir string) string

// ADR file resolution (spec 123 R5). ADRFilePath is the exact-join
// WRITE-target resolver (path a NEW file is written to); ResolveADRFile
// is the shared READ resolver every existing-file caller uses (show,
// --supersedes, Supersede, CopyDomains): accepts canonical "ADR-0001" or
// a full slugged stem, resolves canonical-number driven to the bare OR
// slugged on-disk file, and errors (a `recovery:`-prefixed prose
// diagnostic — not ADR-0035's copy-pastable command form — with
// termsafe-escaped filenames) when more than one file carries the number.
func ADRFilePath(root, adrID string) (string, error)
func ResolveADRFile(root, id string) (string, error)

// Whole-tree layout classification (spec 106 Req 2).
type Layout string // flat | canonical | legacy | greenfield | mixed

// DetectLayout classifies the tree; mixed is a hard error (ErrMixedLayout)
// except under an IN-PROGRESS (non-terminal) .mindspec/migrations/<run-id>/
// run — a completed/"applied" record does not tolerate a mixed tree.
func DetectLayout(root string) (Layout, error)

// ClassifyLayout is the pure layout-signature classifier shared by
// DetectLayout (filesystem) and the cross-layout merge guard (git refs).
type LayoutMarkers struct{ Flat, Canonical, Legacy bool }
func ClassifyLayout(m LayoutMarkers) Layout
func LayoutMarkersFromMindspecChildren(children []string) LayoutMarkers
```

Used by context-system (for glossary location) and workflow (for spec/bead resolution).

Phase reads and instruction rendering return workspace probe errors.
A phase read with no repository context may still read tracker data when no root marker exists.

`workspace.FindSlotRoot` finds the nearest ancestor with `slot.json` and `tree/`.
It returns the slot identity, absolute main root and verified slot directory.
It checks the exact path against the main root's current isolation-root setting.
It refuses invalid metadata, unsafe path parts and a path that does not match.
It stops at a nearer workspace root marker, so an outer slot never captures a nested workspace.
A marked directory counts as a slot checkout only when it is the real directory named `tree` beside `slot.json`.

### Health Check Report

```go
package doctor

type Status int // OK, Missing, Error, Warn

type Check struct {
    Name    string
    Status  Status
    Message string
}

type Report struct {
    Checks []Check
}

func (r *Report) HasFailures() bool  // true if any Error or Missing
func Run(root string) *Report        // execute all checks
```

### CLI Command Registration

Other domains register subcommands via cobra in `cmd/mindspec/`. Core owns the top-level `mindspec` command group.

Registering a NEW top-level command also requires adding its name to
`internal/redact.CommandTokens` (`internal/redact/redact.go`), the
closed-set enum `RedactEvent` checks before letting a friction/success
journal event carry a `Command` value — an unregistered command's events
are silently DROPPED, not merely unredacted. `TestRedactEnum_NoCobraDrift`
(`cmd/mindspec/redact_enum_drift_test.go`) walks the real cobra tree and
fails on drift, catching a missed registration at test time rather than
silently at runtime (spec 109 Bead 4 hit this adding `config`; spec 125
followed the same rule adding `reattest` — a one-token, core-owned
registration for the workflow domain's new verb, no other core change).

The same registration duty applies to SUBcommand names via the sibling
closed-set enum `internal/redact.SubcommandTokens` — a new subcommand on
an existing command group must add its name there or the drift guard
fails the same way (spec 124 registered `ready-check` and `clarify` for
the new `bead ready-check`/`bead clarify` verbs).

The `rebind`, `refute`, `abandon` and `defer` panel verbs register telemetry tokens in `internal/redact/redact.go`.

`rules` is registered in `internal/redact.CommandTokens`.
`next-action` is registered in `internal/redact.CommandTokens`.
`lease` is registered in `internal/redact.CommandTokens`.
`submit` is registered in `internal/redact.CommandTokens`.
`brief` (for `mindspec brief`) is registered in `internal/redact.CommandTokens`.
Redaction keeps this verb name in accepted journal events.

`internal/redact.SubcommandTokens` also contains `schema`, `submit`, `checkout`,
`prompt`, `launch` and `recover` for panel telemetry.

Spec 127 made both registrations: `adopt` joined `SubcommandTokens` for
the new `mindspec impl adopt` verb (R1's audited, merge-free terminal
transition), and `allow-net-deletion` joined the third closed set,
`internal/redact.EscapeHatchTokens` — the enum of escape-hatch tokens a
friction/success journal event may carry (R4(b)'s audited
work-destruction override, registered so repeated use is visible to
friction reporting). The same drop-don't-guess rule applies: an
unregistered escape-hatch token TAINTS and silently DROPS the event, so
any new audited override flag must register its token here in the same
diff.

### Config

`Config` has no `MergeStrategy` field or default. The loader ignores the
legacy `merge_strategy` key. The remote configuration selects publication:
push when a git remote exists, otherwise merge locally.

```go
package config

// Config represents .mindspec/config.yaml settings.
type Config struct {
    // ... pre-existing fields (ProtectedBranches,
    // WorktreeRoot, AutoFinalize, Enforcement, Recording, Decomposition,
    // SourceGlobs) — unchanged by spec 109.

    // Orchestration substrate (spec 109, ADR-0040). Panel supplies the
    // creation-time defaults for a fresh panel.json (the spec-110 writer
    // consumes the resolvers below); it never overrides an already-recorded
    // panel's decision inputs — internal/panel stays a config-free leaf.
    // Models selects reviewer models through reviewer.<family> keys.
    // Other model keys and Runner supply skill guidance.
    Panel  Panel             `yaml:"panel"`
    Models map[string]string `yaml:"models"` // phase -> model id; free-form (runner-specific); default {}
    Runner string            `yaml:"runner"` // claude-code-skills | claude-code-workflow | external; default claude-code-skills

    // Commands is the CONSUMER's declared build/test guidance (spec 123
    // R7, ADR-0040 consumer-identity clause): a free-form task -> shell
    // command map (documented vocabulary keys: "build", "test"). NOT
    // inert: `mindspec init` and every
    // `mindspec setup <agent>` verb render populated entries as the
    // managed AGENTS.md "Build & Test" section via
    // RenderBuildTestSection; unset means the section is OMITTED (ZFC —
    // the framework never guesses a consumer's build system).
    Commands map[string]string `yaml:"commands"`
}

// Declared-key predicates + the single Build & Test renderer (spec 123).
// An all-blank map is NOT declared (empty≠declared): doctor's
// missing-models/missing-commands Warns key off these, never bare len().
func (c *Config) HasDeclaredModels() bool
func (c *Config) HasDeclaredCommands() bool
func (c *Config) CommandLines() []string              // "<command>   # <task>" lines; stable order build, test, then sorted; termsafe-escaped
func (c *Config) RenderBuildTestSection(level int) string // "" when Commands unset — section omitted, never a placeholder

type Panel struct {
    MaxRounds int `yaml:"max_rounds"` // default 5
    LeaseTTL string `yaml:"lease_ttl"` // default "2h"
    Reviewers        []Reviewer   `yaml:"reviewers"`         // explicit ALL-GATES list; default empty (per-gate sizes)
    ApproveThreshold string       `yaml:"approve_threshold"` // RAW "n-1" or integer string; default "n-1"; never resolved here
    Runners          []Runner          `yaml:"runners"`
    Lenses           map[string]string `yaml:"lenses"`
    IsolationRoot    string            `yaml:"isolation_root"`
    // Gates is the optional per-gate override map (spec 112 R1), keyed by
    // one of PanelGateKeys. Absent and present-but-empty (`gates: {}`) are
    // EQUIVALENT everywhere — every "gates is configured" predicate keys
    // off len(Gates) > 0, never key presence. Default: empty (the standing
    // per-gate protocol below is the documented EXAMPLE, never the
    // default — sizes resolve per gate, with no global reviewer list).
    Gates map[string]GatePanel `yaml:"gates"`
    // Note is optional free-text advisory metadata (spec 112 R1): parsed
    // and echoed verbatim by `config show`; never read by any validation
    // or resolver.
    Note string `yaml:"note"`
}

// GatePanel is one panel.gates entry: a per-gate override of the reviewer
// mix, approve_threshold, lenses or acceptance. A gate must set at least one.
type GatePanel struct {
    Reviewers        []Reviewer `yaml:"reviewers"`
    ApproveThreshold string     `yaml:"approve_threshold"` // RAW expression, same grammar as Panel's
    Lenses           []string   `yaml:"lenses"`
    Acceptance       *Acceptance `yaml:"acceptance"`
}

// PanelGateKeys fixes the order of review events.
var PanelGateKeys = []string{"spec_approve", "plan_approve", "bead", "final_review", "adhoc"}

// Reviewer is one entry of a reviewer mix (global or per-gate).
// Family selects a declared runner. Model overrides the family model.
// Model and reviewer lens names use an open vocabulary.
// Count is a POINTER so an absent count (nil) is
// distinguishable from an explicit `count: 0`/negative: nil resolves to 1
// via CountValue() (spec 112 R2's one deliberate monotone relaxation over
// 109, which refused count < 1 wholesale); non-nil non-positive is refused.
type Reviewer struct {
    Family string `yaml:"family"`
    Model  string `yaml:"model"`
    Lens   string `yaml:"lens"`
    Count  *int   `yaml:"count"` // nil -> defaults to 1; explicit <= 0 refused
}

// CountValue returns the resolved count (nil -> 1). EXPORTED because
// cmd/mindspec's config-show renderer is an out-of-package consumer (Go
// forbids a Count() method beside the Count field); every consumer
// (validation, resolvers, slot expansion, that renderer) goes through this
// one accessor.
func (r Reviewer) CountValue() int

// PanelExpectedReviewers uses adhoc resolution for create without --gate (default 6).
// PanelApproveThresholdExpr is the RAW panel.approve_threshold expression —
// it does NOT resolve to an int; resolution is single-homed in
// internal/panel.Panel.ApproveThreshold (workflow domain). Config display
// uses this legacy expression. Panel create does not write approve_threshold.
func (c *Config) PanelExpectedReviewers() int
func (c *Config) PanelApproveThresholdExpr() string

// ReviewerSlot is one expanded reviewer position (spec 112 R3):
// deterministic, declaration-ordered, ids "R1".."Rn".
type ReviewerSlot struct {
    Slot  string
    Family string
    Model string
    Lens  string
}

// Gate-scoped resolvers (spec 112 R3) — the creation-time-default surface
// the spec-110 panel.json writer and ms-panel-run step 0 consume; NOTHING
// reads these at gate-decision time (internal/panel stays the sole
// decision authority, ADR-0037). Each returns an error for a gate name
// outside PanelGateKeys (fail loud on a caller typo, never silently fall
// back to defaults). Resolution walks a PER-FIELD chain — reviewers and
// approve_threshold resolve independently: the gate's own configured value
// -> (for "adhoc" only) an explicit "bead" list -> the explicit global
// reviewers -> per-gate default sizes 6/6/4/6 for spec/plan/bead/final;
// adhoc defaults to 6. Default families cycle through the merged runner order.
// Thresholds independently inherit adhoc -> bead -> global -> "n-1".
// PanelGateApproveThresholdExpr returns the RAW expression, NEVER a
// resolved integer — resolution to an int stays single-homed in
// internal/panel.Panel.ApproveThreshold (ADR-0037 §3).
func (c *Config) PanelGateExpectedReviewers(gate string) (int, error)
func (c *Config) PanelGateApproveThresholdExpr(gate string) (string, error)
func (c *Config) PanelGateReviewerSlots(gate string, count ...int) ([]ReviewerSlot, error)

// PanelGateAdvisoryDefault is the single-home selection rule (spec 112 R7)
// both cmd/mindspec's `config show` and internal/complete's panel advisory
// resolve through, so the two callers cannot drift. recordedGate is a
// panel.json Panel.Gate value (possibly empty or outside PanelGateKeys);
// isBead is Panel.IsBead(). Returns (0, false) when the advisory must be
// SKIPPED. Never calls a gate-scoped resolver with a value outside
// PanelGateKeys, so no resolver error can surface through this helper.
//
//   - recordedGate is a known gate key: that gate's PanelGateExpectedReviewers, true.
//   - recordedGate is empty and isBead: the "bead" gate's PanelGateExpectedReviewers, true.
//   - a legacy non-bead panel with no recorded gate and no gate overrides
//     compares against the adhoc default, preserving its historical advisory.
//   - a non-bead panel with no recorded gate and configured gate overrides,
//     or a non-empty recorded value outside the enum: (0, false) — skip the note.
func (c *Config) PanelGateAdvisoryDefault(recordedGate string, isBead bool) (int, bool)
```

An optional count argument to `PanelGateReviewerSlots` requires at least 2
slots. It selects resolved reviewer entries round-robin in list order,
ignores their configured counts, and preserves model and lens selection.
With no count argument, the configured expansion is unchanged.

**Deterministic slot expansion:** `PanelGateReviewerSlots` expands each entry's `CountValue()` in declaration order. Slots have IDs `R1` through `Rn`. An explicit reviewer `lens` applies to all slots from that entry. Other slots cycle through `GateLenses(gate)`. One cursor starts at zero and advances only for slots without an explicit lens.

`Load` refuses an unknown runner. It also refuses invalid reviewer counts
and invalid global thresholds. An explicit global list needs at least two
slots. Its threshold must be `n-1` or an integer from one to the slot count.
Without a global list, the global threshold has no range check.


**Per-gate refusals:** `Load` refuses a gate key outside `PanelGateKeys`. A gate must set `reviewers`, `approve_threshold`, `lenses` or `acceptance`. Each reviewer must set `model` or `family`. An explicit count must be positive. An explicit reviewer list must produce at least two slots. Legacy per-gate thresholds are not range-checked against reviewer counts. Model IDs have no name list, but must pass `ValidateModel`. Reviewer lens names remain open vocabulary. Gate lens lists must name entries in `panel.lenses`.

Used by workflow: `internal/panel` stays a config-free leaf and never imports this package. Panel create resolves `PanelGateReviewerSlots()` here and passes the roster as plain values. It does not use `PanelApproveThresholdExpr()` or write `approve_threshold`. `cmd/mindspec config show` and `internal/complete`'s panel-advisory path render the legacy config values alongside `panel.ReviewerCountNote`.

### Config keys

`panel.max_rounds` sets the round allowance. It defaults to 5.
`Config.RoundLimit()` returns this value. The deprecated loop alias applies
only when `panel.max_rounds` is unset or null. Its warning names the supplied value.
`panel.lease_ttl` sets the lease duration. It defaults to `2h`.
The round limit must be positive. The lease duration must be positive.
The enrolment step will add the "set at enrolment" behaviour: it will pin
`round_limit` and `lease_ttl` for that spec.

The loader ignores removed loop settings. It emits one warning per setting
on the first load of a root. It caches later loads for that root.
`RemovedLoopKeys` and `RemovedLoopValue` expose supplied values for display.
They do not supply policy. `Runner` supplies skill guidance.

### Panel runners, local config and lenses

A process runner uses `tool_attach: codex` to bind its submission tool.
Config load warns when a process runner has no attachment. Launch refuses it.
The runner key `output` has no effect. Config load warns when it is present.
`LoadFromRoot` reads the named root without a cwd redirect.
The config cache uses both the selected config root and the main root.

`panel.runners` declares reviewer families with kind `harness` or `process`.
The default is `{family: harness, kind: harness}`. A process timeout defaults to 60 minutes.
Process `argv` permits `{prompt}`, `{prompt_file}`, `{model}`, `{slot_dir}` and `{tree}` as whole arguments after the command.
Runner lists merge by family. A later entry replaces the whole entry in place. A new family is appended.
Slot models resolve from reviewer `model`, then `models.reviewer.<family>`, then the family name.
A model-only reviewer uses the harness family. Slot expansion refuses a family without a runner.
`ValidateModel` refuses empty values, whitespace, control characters and a leading dash.
`Load` refuses `panel.substitution`. Use a runner's `on_quota` to name another declared family.
`SubstituteModel(toFamily)` uses the target family's model key, then its family name.

`.mindspec/config.local.yaml` may set only `panel.runners` and `models`.
Merge order is defaults, `.mindspec/config.yaml`, then the local file. Model keys merge individually.
The local reader refuses files over 65536 bytes, unknown keys and extra YAML documents.
It also refuses invalid runner entries and empty or duplicate runner families in one layer.

`panel.isolation_root` defaults to `.mindspec-scratch`. `IsolationRootFor(mainRoot)` returns this relative path.
Validation requires a non-empty, clean relative path with `/` separators. One trailing slash is allowed.
It refuses `.`, paths under `.git`, `.worktrees` or `.mindspec`, `..` anywhere, colons and backslashes.
It also refuses bytes below `0x20` and the byte `0x7f`. The command layer supplies a tracked-path check to `Load`.
That check refuses a root that the index tracks, or that contains tracked files.

`panel.lenses` maps lens names to focus text. `GateLenses` returns the configured list or these defaults:

| Gates | Default lenses, in order |
|:------|:-------------------------|
| `spec_approve`, `plan_approve` | `falsifiability`, `scope-honesty`, `contradiction`, `feasibility` |
| `bead`, `final_review`, `adhoc` | `author-of-record`, `empirical-prober`, `codebase-pin`, `adversarial`, `contract-stability`, `integration` |

`GateAcceptance` returns the gate's `acceptance.question` and `acceptance.not_blocking`, or its default data.
`ResolveSlots(gate)` previews slots and the source of each value. `resolve` is in `SubcommandTokens`.

### Per-gate panel config example (spec 112)

This example sets an explicit review protocol. The defaults have no global reviewer list and an empty `gates` map. Default sizes are 6/6/4/6 for spec/plan/bead/final, and 6 for adhoc.

```yaml
panel:
  note: "fable-window 2026-07, codex-enabled"   # optional free-text; echoed by `config show`, never consumed
  reviewers:                       # 109 global list — the default for any gate not configured below
    - {family: harness, count: 6}
  approve_threshold: "n-1"
  gates:
    spec_approve:                  # 9 reviewers, pass >= 8 ("n-1")
      reviewers:
        - {model: claude-fable-5, count: 3}
        - {model: claude-opus-4-8, count: 3}
        - {model: gpt-5.5, count: 3}
    plan_approve:                  # same 9-reviewer mix as spec_approve
      reviewers:
        - {model: claude-fable-5, count: 3}
        - {model: claude-opus-4-8, count: 3}
        - {model: gpt-5.5, count: 3}
    bead:                          # 6 reviewers, pass >= 5; exploded form with explicit lenses
      reviewers:
        - {model: claude-opus-4-8, lens: author-of-record}
        - {model: claude-opus-4-8, lens: codebase-pin}
        - {model: claude-opus-4-8, lens: contract-stability}
        - {model: claude-sonnet-5, lens: empirical-prober}
        - {model: claude-sonnet-5, lens: adversarial}
        - {model: claude-sonnet-5, lens: integration}
    final_review:                  # 12 reviewers, pass >= 11
      reviewers:
        - {model: claude-fable-5, count: 3}
        - {model: claude-opus-4-8, count: 3}
        - {model: gpt-5.5, count: 3}
        - {model: claude-sonnet-5, count: 3}
      approve_threshold: "11"      # equals "n-1" for N=12; explicit for illustration
    # adhoc: absent -> resolves to bead's mix
```

### Phase write lock, backward comparator, sanctioned sync (spec 128 R3.3, `internal/phase`)

```go
package phase

// PhaseLockRelPath is the repo-relative lockfile path: ".mindspec/phase.lock".
const PhaseLockRelPath = ".mindspec/phase.lock"

// ErrPhaseLockTimeout is returned (wrapped; errors.Is matches) when the
// bounded poll-with-deadline wait for the lock expires.
var ErrPhaseLockTimeout error

// WithPhaseWriteLock acquires the repo-scoped, kernel-held phase lock,
// reads epicID's stored mindspec_phase, calls fn(stored, present) for the
// caller's decision, performs fn's returned conditional MergeMetadata
// write (mergeMetadata), and releases. EVERY mindspec_phase writer in the
// codebase routes through this, including implementation leases
// (internal/next/kernel/lease.go's Lease).
//
// The optional readStored reader is called fresh after the lock is held, so
// the stored phase comes from the caller's scoped store. Without it, the lock
// reads through a new default cache. At most one reader is allowed; an invalid
// phase value reads as empty.
func WithPhaseWriteLock(root, epicID string, mergeMetadata MergeMetadataFunc, fn func(stored string, present bool) (updates map[string]interface{}, err error), readStored ...func() (string, bool, error)) error

// DescribeLockFailure renders the ADR-0035 recovery text for a lock
// failure (naming the lock path + recoveryCommand) when
// errors.Is(err, ErrPhaseLockTimeout); passes non-lock errors through.
func DescribeLockFailure(err error, recoveryCommand string) string

// SetLockWaitForTest overrides the bounded wait/poll-interval for one
// test; never called from production code.
func SetLockWaitForTest(wait, poll time.Duration) func()

// IsBackwardMove reports whether moving stored mindspec_phase from `from`
// to `to` is backward in the lifecycle total order (spec < plan <
// implement < review < done). Either value outside the five named phases
// (including "") is UNKNOWN — incomparable pairs report backward.
func IsBackwardMove(from, to string) bool

// SanctionedDerivedSync is the ONE sanctioned internal backward-write
// surface: re-derives epicID's child-derived phase and writes it inside
// the lock's own critical section, backward permitted, no force/reason.
// Its only production caller is cmd/mindspec/release.go's releaseSyncPhase
// (enforced by a call-site enumeration test).
func SanctionedDerivedSync(root, epicID string) error

// PhaseSemanticsV2MarkerKey/PhaseSemanticsV2Value name the durable
// per-epic marker ("mindspec_phase_semantics": "v2") that makes the
// legacy-to-v2 phase-semantics rewrite below a true one-shot.
const PhaseSemanticsV2MarkerKey = "mindspec_phase_semantics"
const PhaseSemanticsV2Value = "v2"

// LegacyPhaseSignature reports whether stored/children match the pre-v2
// plan-approve signature (stored "implement", every lifecycle child
// still "open") that EnsurePhaseSemanticsV2 rewrites to "plan" + the marker.
func LegacyPhaseSignature(stored string, children []ChildInfo) bool

// EnsurePhaseSemanticsV2 performs that one-shot rewrite for epicID under
// the phase write lock, gated by the marker so it can never re-fire.
func EnsurePhaseSemanticsV2(root, epicID string) (bool, error)

// DerivePhaseWithStatus(WithCache) is the STATUS-AWARE derivation surface
// (spec 128 AC-2's per-row agreement-table derivation leg): trusts a
// present stored mindspec_phase, but runs the child-derived phase as a
// consistency check and emits a direction-conditional stderr warning on
// disagreement — a forward disagreement recommends `mindspec repair
// phase`; a backward one recommends only inspection (`bd show <epic>`),
// never a command that would move the epic backward.
func DerivePhaseWithStatus(epicID, epicStatus string) (string, error)
func DerivePhaseWithStatusWithCache(c *Cache, epicID, epicStatus string) (string, error)
```

## Consumed Interfaces

- **context-system**: Glossary parsing (for broken-link validation in doctor)
- **workflow**: None currently

## Events

None defined yet. Future: health check completion events for observability.

### Epic lineage and full spec IDs

`phase.FindEpicLineageWithCache(cache, beadID)` returns `(epicID, specID,
LineageProvenance, error)`. `LineageProvenance` records `ParentChild` and
`NonEpicParent` from one bead read. Only one parent-child dependency on an
epic supplies lineage. A blocks edge does not supply lineage. Two epic
parents refuse with `bd dep remove` recovery. A bead title supplies no lineage.
`FindEpicForBead` and `FindEpicForBeadWithCache` keep their signatures.

`phase.ResolveSpec(epic)` reads `spec_id`, then the legacy `spec_num` and
`spec_title` pair, then a full ID in the epic's `[SPEC <id>]` title.
A valid stored full ID decides. An invalid stored full ID refuses.
Zero numeric metadata or an empty title makes the legacy pair absent.
A legacy/title disagreement requires `bd update <epic> --set-metadata
spec_id=<title-id>`. No source requires the spec directory name as the ID.
A lettered ID keeps its letter. The numeric format applies only to the legacy pair.
`ErrNoSpecID` marks an absent source. `ErrNoEpicLineage` marks an absent edge.
`ErrNoEpicForSpec` marks a successful scoped lookup with no match.
`ErrSpecResolution` marks a spec binding refusal; callers use `errors.Is` to branch on it.

`Cache.FindEpicBySpecID` checks all epics, including closed epics, before
it stores a match. Duplicate bindings refuse that spec and name all matching
epics. The cache stores these resolution errors. It retries I/O errors.

### Panel presence policy

`Enforcement.PanelPresence` accepts `warn` and `enforce`. The default is
`warn`. Config load refuses other values and names
`enforcement.panel_presence`. The policy controls only a missing panel.
A registered panel with a failed decision leg still refuses.

## Phase lock

`phase.WithPhaseLock(root, fn)` holds the repository phase lock while `fn` runs.
Read kernel decision inputs before the lock.
Re-read only the write targets inside `fn`.
Do not acquire the lock again inside `fn`.
The operating system releases the lock when the process exits.
The function returns lock errors and callback errors to the caller.

## Phase derivation

An enrolled epic counts recorded work items and kernel identities.
The issue type does not decide ownership.
A foreign task under the epic does not affect its phase.
A closed kernel identity still witnesses enrolment after its type changes.
The shared identity package checks enrolment. Phase code does not import the
kernel workflow package.

An epic policy record, a kernel identity, or an orchestrated panel can witness
enrolment. The reader uses the plan-order record to select work items.
It uses recorded plan IDs when that record is absent.
An older approval with no witness keeps the task-type rule.
The stored phase remains a cache. The derived phase uses the selected children.
