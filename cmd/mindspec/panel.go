package main

// panel.go: `mindspec panel create | verify | tally` — the CLI half of the
// ADR-0040 portability contract (spec 110 Bead 4). Every subcommand is a
// THIN adapter over internal/panel: `create` calls panel.Create (Bead 1's
// leaf-safe writer); `verify`/`tally` call panel.ResolveGateFacts +
// panel.PanelGateDecision — the SAME decision `mindspec complete`'s gate
// enforces (internal/complete.panelGate). No subcommand re-implements the
// allow/block matrix (R7a, pinned below by
// TestPanelVerbs_DecisionIsPanelGateDecision).

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/mrmaxsteel/mindspec/internal/bead"
	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/guard"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate/idrender"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/shellquote"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
	"github.com/spf13/cobra"
)

var panelCmd = &cobra.Command{
	Use:   "panel",
	Short: "Manage review panels (create, verify, tally, refute, defer, rebind, abandon)",
	Args:  cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return cmd.Help()
		}
		return termsafe.NewFailure(fmt.Sprintf("unknown command %q for panel", args[0]), "run mindspec panel --help")
	},
}

// revParseForPanelFn resolves ref's commit SHA in root — the seam `panel
// create` uses to capture reviewed_head_sha AT WRITE TIME (swappable in
// tests, mirroring internal/complete's gateRevParseFn). Spec 113 R1 routes
// a SECOND caller through this same seam: `nonBeadTargetRevParse` (below)
// uses it to rev-parse a non-bead panel's RECORDED panel.json.target for
// `panel verify`/`panel tally` staleness — so both the write-time capture
// and the read-time non-bead staleness check are stubbable at one place in
// tests, and never spawn a real git subprocess.
var revParseForPanelFn = func(root, ref string) (string, error) {
	return newExecutor(root).RevParseRef(root, ref)
}

// lsTreeForPanelFn captures the create-time subject through the executor.
var lsTreeForPanelFn = func(workdir, rev string) (string, error) {
	return newExecutor(workdir).LsTree(workdir, rev)
}

// panelWorktreeListFn resolves the bead-worktree list for the panel gate's
// dirty-tree check (mirroring internal/complete's worktreeListFn seam).
// Swappable in tests so `panel verify`/`panel tally` never spawn a real
// `bd` subprocess.
var panelWorktreeListFn = bead.WorktreeList

// tallyWarnOut is where `panel tally` prints its Warn-path advisory
// message (mirroring internal/complete's panelAdvisoryOut seam so tests
// can capture it without redirecting the real os.Stderr).
var tallyWarnOut io.Writer = os.Stderr

var panelCreateCmd = &cobra.Command{
	SilenceUsage: true,
	Use:          "create <slug> --spec <id> --target <ref> [--gate bead --bead <id>] [--round N] [--reviewers N] [--reviewer R<n>=<model>] [--brief-file <absolute-path>]",
	Short:        "Register (or re-panel) a review panel",
	Long: `panel create registers the target's live commit and subject digest, writes a
reviewer roster and round event, and updates BRIEF.md's managed header.
The roster lists R1..Rn with each reviewer's model and lens. Gate defaults
are 6 reviewers for spec_approve, plan_approve, final_review and adhoc,
and 4 for bead. --reviewers N overrides the size; N must be at least 2.
A later round keeps the previous roster unless --reviewers is supplied.
Repeat --reviewer R<n>=<model> to set individual slots after roster selection;
use R<n>=<family>:<model> to change the family too. The family must have a runner.
Slot overrides are explicit choices and carry forward into later rounds.

For spec_approve, plan_approve and final_review, --target must be spec/<id>.
These gates use a semantic subject digest. Document gates exclude the fields
that approval writes.
For --gate bead, --target must be bead/<id>; bead_id is derived from it.
An explicit --bead must match and is refused for other gates.
For existing bead panels with a divergent recorded target, the gate compares
that target to the live bead/<id> branch. On a SHA mismatch, a changed subject
tree blocks; an equal subject stays fresh. A legacy panel without a digest
blocks on a SHA mismatch.
A spec or plan panel pinned to a commit, or whose named target is gone,
tracks its spec branch. A hex-looking name is read as a commit, not as a
branch or tag name. The live subject uses
exactly refs/heads/<spec branch>. Only confirmed branch absence permits
fallback to the recorded target; an unreadable branch blocks the gate.
Confirmation uses git show-ref --exists (git 2.43 or later); lookup errors
and older Git versions block the gate.
Existing ordinary branch or tag targets keep tracking their recorded target.
Existing panel.json must parse. Verdict files prevent recreating their
round or an older round; bump --round or use panel rebind.
These refusals write nothing.

A round bump preserves ledger-backed refutations, deferrals and rebinds,
and names dropped entries. Legacy entries are preserved as a baseline.
An abandoned panel is revived with history. The old BRIEF is archived as
BRIEF-round-N.md without overwriting an existing archive. The new header
includes the prior round's consolidation and keeps the authored body unless
--brief-file is supplied.
--brief-file requires an absolute path to a regular file without TODO(skill)
stubs or managed-header markers. Its content replaces the authored body below
the managed header, including on a round bump.

--gate selects spec_approve, plan_approve, bead, final_review or adhoc.
Without --gate, the roster uses adhoc defaults and the gate stays omitted.
--gate adhoc requires --spec to be omitted and writes under
.mindspec/reviews/<slug>/ on flat layouts, otherwise review/<slug>/.
Other invocations require --spec and use the spec's review directory
on flat layouts, otherwise review/<slug>/.
Ad-hoc panels are never scanned by mindspec complete.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		slug := args[0]
		if err := validatePanelSlug(slug); err != nil {
			return err
		}

		specID, _ := cmd.Flags().GetString("spec")
		target, _ := cmd.Flags().GetString("target")
		beadID, _ := cmd.Flags().GetString("bead")
		round, _ := cmd.Flags().GetInt("round")
		gate, _ := cmd.Flags().GetString("gate")
		reviewers, _ := cmd.Flags().GetInt("reviewers")
		override := cmd.Flags().Changed("reviewers")
		if override && reviewers < 2 {
			return fmt.Errorf("a panel needs at least two reviewers; use --reviewers 2")
		}

		// Control-byte discipline (spec-109-final-review G2): a --bead/
		// --target value carrying a control byte must never reach
		// panel.json or a rendered/recovery message. Same check
		// validatePanelSlug applies to the slug itself. --gate (spec 113
		// R3) gets the same discipline, applied BEFORE the enum-membership
		// check below so a control-byte value never reaches a rendered
		// message either way.
		if err := rejectControlBytes("--bead", beadID); err != nil {
			return err
		}
		if err := rejectControlBytes("--target", target); err != nil {
			return err
		}
		if err := rejectControlBytes("--gate", gate); err != nil {
			return err
		}
		// R8b (spec 123 Bead 4): --spec remains REQUIRED for every
		// non-adhoc gate (guard preserved, byte-identical to before);
		// --spec together with --gate adhoc is refused with an ADR-0035
		// recovery line naming both valid invocation forms — an ad-hoc
		// panel has no owning spec by definition, so a silent ignore
		// would misfile it. The mutual-exclusion test keys on
		// Flags().Changed("spec") (was the flag EXPLICITLY supplied)
		// rather than a TrimSpace(specID) emptiness probe: a
		// whitespace-only `--spec '   '` trims to "" and would otherwise
		// slip the guard, then flow an untrimmed-whitespace spec onward.
		// Any explicit --spec — blank or not — is refused with --gate
		// adhoc.
		if gate == "adhoc" && cmd.Flags().Changed("spec") {
			specForRecovery := specID
			if strings.TrimSpace(specForRecovery) == "" {
				specForRecovery = ""
			}
			return guard.NewFailure(
				fmt.Sprintf("--spec %q cannot be combined with --gate adhoc: an ad-hoc panel has no owning spec", idrender.Spec(specID)),
				fmt.Sprintf("use `panel create %s --spec %s --target %s` for a gated panel, or `panel create %s --gate adhoc --target %s` for an ad-hoc panel", slug, knownOr(idrender.Spec(specForRecovery), "<id>"), knownOr(target, "<ref>"), slug, knownOr(target, "<ref>")))
		}
		if handled, err := tryKernelPanelCreate(cmd, slug, specID, gate); handled || err != nil {
			return err
		}
		if reuse, _ := cmd.Flags().GetBool("reuse-orphan-slots"); reuse {
			return panelVerbFailure(fmt.Errorf("--reuse-orphan-slots requires an authorized kernel round"))
		}
		if gate != "adhoc" && strings.TrimSpace(specID) == "" {
			return fmt.Errorf("--spec is required")
		}
		if strings.TrimSpace(target) == "" {
			return fmt.Errorf("--target is required")
		}
		if round <= 0 {
			round = 1
		}
		// --gate membership, validated BEFORE any filesystem write or
		// root/config resolution side effect (spec 113 R3): a value
		// outside config.PanelGateKeys — the single enum declaration,
		// internal/config/config.go:101 — is rejected with a recovery
		// line naming all five keys (ADR-0035), never a second copy of
		// the enum.
		if gate != "" && !isValidPanelGateKey(gate) {
			keys := strings.Join(config.PanelGateKeys, ", ")
			return guard.NewFailure(
				fmt.Sprintf("--gate %q is not one of the five valid panel gate keys (%s)", gate, keys),
				fmt.Sprintf("pass one of %s to --gate", keys))
		}

		if err := panel.CheckLifecycleTarget(gate, specID, target); err != nil {
			return guard.NewFailure(err.Error(), fmt.Sprintf("mindspec panel create %s --spec %s --gate %s --target spec/%s", shellQuoteTarget(slug), idrender.Spec(specID), gate, idrender.Spec(specID)))
		}
		beadPtr, err := panel.CreateBeadID(gate, target, beadID)
		if err != nil {
			targetRef := beadRecoveryTarget(target, beadID)
			recovery := fmt.Sprintf("mindspec panel create %s --gate bead --spec %s --target %s", shellQuoteTarget(slug), knownOr(idrender.Spec(specID), "<id>"), knownOr(targetRef, "bead/<id>"))
			if beadID != "" && gate != "" && gate != "bead" {
				recovery = fmt.Sprintf("mindspec panel create %s --round %d --target %s", shellQuoteTarget(slug), round, shellQuoteTarget(target)) + panelCreateScope(specID, gate)
				if gate != "adhoc" {
					recovery += " --gate " + shellQuoteTarget(gate)
				}
			}
			return guard.NewFailure(err.Error(), recovery)
		}

		root, err := findPanelRoot(config.IsolationRootFor)
		if err != nil {
			return err
		}
		cfg, err := config.Load(root)
		if err != nil {
			return err
		}

		dir, specDir, err := panelDirFor(root, specID, slug, gate)
		if err != nil {
			return err
		}

		if err := checkPanelSlugOwner(root, slug, specID, gate, dir); err != nil {
			return err
		}

		resolvedTarget := target
		if panel.IsLifecycleGate(gate) {
			resolvedTarget = "refs/heads/" + target
		}
		sha, err := revParseForPanelFn(root, resolvedTarget)
		if err != nil {
			return fmt.Errorf("resolving --target %q: %w", target, err)
		}

		digest, err := panelSubjectReader(gate, specDir, lsTreeForPanelFn)(panel.PanelDirScanRoot(dir), sha, panel.Subject(gate, specDir))
		if err != nil {
			return fmt.Errorf("reading panel subject: %w", err)
		}

		rosterGate := gate
		if rosterGate == "" {
			rosterGate = "adhoc"
		}
		var sizes []int
		if override {
			sizes = []int{reviewers}
		}
		slots, err := cfg.PanelGateReviewerSlots(rosterGate, sizes...)
		if err != nil {
			return err
		}
		roster := make([]panel.RosterSlot, len(slots))
		for i, slot := range slots {
			roster[i] = panel.RosterSlot{Slot: slot.Slot, Family: slot.Family, Model: slot.Model, Lens: slot.Lens}
		}
		regions, err := resolvePanelBriefRegions(root, specDir, specID, sha, rosterGate, cfg)
		if err != nil {
			return err
		}
		briefFile, _ := cmd.Flags().GetString("brief-file")
		if cmd.Flags().Changed("brief-file") && briefFile == "" {
			return fmt.Errorf("brief file must be an absolute path")
		}
		reviewerOverrides, _ := cmd.Flags().GetStringArray("reviewer")
		in := panel.CreateInput{
			ReviewerOverrides: reviewerOverrides,
			BriefRegions:      regions,
			BriefFile:         briefFile,
			BeadID:            beadPtr, Spec: specID, Target: target, Round: round,
			HasRunner: func(family string) bool { _, ok := cfg.RunnerFor(family); return ok },
			Roster:    roster, ExpectedReviewers: len(roster), ReviewersOverride: override,
			ReviewedHeadSHA: sha, SubjectDigest: digest, Gate: gate,
			ReportDropped: func(message string) { fmt.Fprintln(cmd.OutOrStdout(), message) },
		}
		if err := panel.CheckCreate(dir, in); err != nil {
			return panelCreateFailure(err, slug, in)
		}
		isolation, err := config.IsolationRootFor(root)
		if err != nil {
			return err
		}
		if err := createIsolationRoot(root, isolation); err != nil {
			return err
		}
		ignored := newExecutor(root).CheckSlotIgnore(root, isolation) == nil
		releaseCheckouts, err := cleanupPriorRound(root, dir, round, ignored)
		if err != nil {
			return checkoutError(err, "check the panel scratch paths, then repeat panel create")
		}
		defer releaseCheckouts()
		if (gate == "spec_approve" || gate == "plan_approve") && panelCountsDocumentRounds(root, specDir, specID) {
			count, err := panel.RoundsForGate(panel.Scan(root, specDir), specID, gate, "")
			if err == nil && count+1 > cfg.Panel.MaxRounds {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: review round count %d exceeds the configured limit\n", count+1)
			}
		}
		if err := panel.Create(dir, in); err != nil {
			return panelCreateFailure(err, slug, in)
		}

		fmt.Fprintf(cmd.OutOrStdout(), "panel %s registered: round %d, %d expected reviewer(s), reviewed_head_sha %s\n",
			slug, round, recordedPanelReviewerCount(dir), sha)
		fmt.Fprintf(cmd.OutOrStdout(), "panel directory: %s\n", dir)
		return nil
	},
}

func recordedPanelReviewerCount(dir string) int {
	data, err := os.ReadFile(filepath.Join(dir, panel.FileName))
	if err != nil {
		return 0
	}
	var p panel.Panel
	if json.Unmarshal(data, &p) != nil {
		return 0
	}
	return len(p.Roster)
}

var panelVerifyCmd = &cobra.Command{
	SilenceUsage: true,
	Use:          "verify <slug>",
	Short:        "Print a read-only completeness/staleness report; writes nothing",
	Long: `panel verify prints, for the named panel: verdicts present vs
expected_reviewers, per-slot parse status (malformed files named),
reviewed_head_sha vs the live target tip, and a PASS/BLOCK preview
computed by the gate decision function — the
SAME decision ` + "`mindspec complete`" + `'s gate enforces, never a second
implementation. It writes no file. Exit codes are 0 when every slot is
final, 1 while a slot is pending, and 2 for other incomplete states.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		asJSON, _ := cmd.Flags().GetBool("json")
		cmd.SilenceErrors = asJSON
		fail := func(err error) error {
			if asJSON {
				if encodeErr := json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]string{"error": err.Error()}); encodeErr != nil {
					return exitErr(2, encodeErr)
				}
			}
			return exitErr(2, err)
		}
		slug := args[0]
		if err := validatePanelSlug(slug); err != nil {
			return fail(err)
		}
		root, err := findPanelRoot(config.IsolationRootFor)
		if err != nil {
			return fail(err)
		}
		specID, _ := cmd.Flags().GetString("spec")
		reg, err := findPanelRegistration(root, slug, specID)
		if err != nil {
			return fail(err)
		}
		// Read the slot records once, so the verdict line and the slot table
		// show the same records.
		records, recordsErr := panelRecords(root, reg.Dir)
		facts := resolvePanelGateFactsSource(root, reg, func(string) (map[string][]byte, error) { return records, recordsErr })
		line, _ := renderPanelVerify(facts.Res, facts)
		slots, err := []panel.SlotStatus(nil), recordsErr
		if err == nil {
			slots, err = panelSlotStatusesRecords(root, facts.Res, records)
		}
		if err != nil {
			if !asJSON {
				fmt.Fprintf(cmd.OutOrStdout(), "panel directory: %s\nresolved round: %d\n", termsafe.Escape(reg.Dir), reg.Panel.Round)
				fmt.Fprintln(cmd.OutOrStdout(), line)
			}
			return fail(err)
		}
		if asJSON {
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(slots); err != nil {
				return err
			}
		} else {
			fmt.Fprintf(cmd.OutOrStdout(), "panel directory: %s\nresolved round: %d\n", termsafe.Escape(reg.Dir), reg.Panel.Round)
			for _, slot := range slots {
				fmt.Fprintf(cmd.OutOrStdout(), "%s %s family=%s model=%s lens=%s kind=%s", termsafe.Escape(slot.Slot), slot.Status, termsafe.Escape(slot.Family), termsafe.Escape(slot.Model), termsafe.Escape(slot.Lens), termsafe.Escape(slot.Kind))
				for _, annotation := range slot.Annotations {
					fmt.Fprintf(cmd.OutOrStdout(), "; %s", termsafe.Escape(annotation))
				}
				fmt.Fprintln(cmd.OutOrStdout())
			}
			fmt.Fprintln(cmd.OutOrStdout(), line)
		}
		if code := panel.VerifyExitCode(slots); code != 0 {
			return exitErr(code, fmt.Errorf("panel has incomplete slots"))
		}
		return nil
	},
}

var panelTallyCmd = &cobra.Command{
	SilenceUsage: true,
	Use:          "tally <slug>",
	Short:        "Print the per-slot verdicts, decision, and aggregated concrete changes required",
	Long: `panel tally prints each slot's verdict, the verdict counts, the pass
rule, the decision, and the combined concrete changes required.
A panel passes when it is complete, fresh, intact, and has no veto or
unresolved finding. The APPROVE count does not control the decision.
An allowed decision exits with code 0. A warning also exits with code 0
and prints the advisory. A blocked decision exits with a non-zero code
and prints a recovery line.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		slug := args[0]
		if err := validatePanelSlug(slug); err != nil {
			return err
		}
		root, err := findPanelRoot(config.IsolationRootFor)
		if err != nil {
			return err
		}
		specID, _ := cmd.Flags().GetString("spec")
		reg, err := findPanelRegistration(root, slug, specID)
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "panel directory: %s\nresolved round: %d\n", termsafe.Escape(reg.Dir), reg.Panel.Round)
		// A bead or final review gate reads the kernel state once. The
		// slot records and the exit decision both use that one read.
		kernelGate := panelHoldsSlotRecords(reg)
		var state *kernel.State
		var stateErr error
		if kernelGate {
			state, stateErr = panelKernelStateFn(root, reg.Panel.Spec)
			if stateErr != nil && reg.Panel.Orchestrated {
				// The slot verdicts of an orchestrated panel are tracker
				// records. No disk file substitutes for them, so the tally
				// counts nothing and names the tracker failure.
				return stateErr
			}
		}
		facts := resolvePanelGateFactsSource(root, reg, func(string) (map[string][]byte, error) {
			if !kernelGate {
				return nil, nil
			}
			return panelStateRecords(reg, state, stateErr)
		})
		var records map[string][]byte
		if kernelGate {
			records, _ = panelStateRecords(reg, state, stateErr)
		}
		changes := collectSlotChanges(reg, facts.Res, records)
		if err := panel.WriteCoverageManifest(facts.Res); err != nil {
			return panelCoverageWriteFailure(reg, err)
		}
		slots, slotsErr := panelSlotStatusesRecords(root, facts.Res, records)
		if slotsErr == nil {
			for _, annotation := range panel.ReplacementAnnotations(slots) {
				fmt.Fprintln(cmd.OutOrStdout(), termsafe.Escape(annotation))
			}
		}
		body, d := renderPanelTally(facts.Res, facts, changes)
		fmt.Fprintln(cmd.OutOrStdout(), body)

		target := ""
		if facts.Res != nil && facts.Res.Panel != nil {
			target = facts.Res.Panel.Target
		}

		// A non-bead panel is not complete-gated, so it goes through
		// tallyExitActionNonBead, whose Next block never names
		// `mindspec complete <bead>`. A bead panel carries the bead binding
		// of the matched registration into its next round.
		// A kernel gate (bead or final_review of an enrolled spec) prints
		// no Next block: next-action decides. Every other gate prints the
		// Next block that the decision leg selects.
		if kernelGate && stateErr == nil && state != nil && state.Enrolled {
			return tallyExitAction(d, tallyRecoveryFacts{SpecID: state.SpecID, Kernel: true})
		}
		recovery := tallyRecoveryFacts{
			Slug:            slug,
			Target:          target,
			NextRound:       nextPanelRound(reg, facts.Res),
			MissingSlots:    tallyMissingSlots(slots, slotsErr),
			SlotsErr:        slotsErr,
			ArtifactMissing: facts.ArtifactDetails != "",
			Out:             cmd.OutOrStdout(),
		}
		if reg.Err == nil {
			recovery.SpecID = reg.Panel.Spec
			recovery.Gate = reg.Panel.Gate
		}
		if reg.Err == nil && reg.Panel.IsBead() {
			recovery.BeadID = *reg.Panel.BeadID
			return tallyExitAction(d, recovery)
		}
		return tallyExitActionNonBead(d, recovery)
	},
}

func init() {
	panelVerifyCmd.Flags().Bool("json", false, "Print the slot roster and statuses as JSON")
	panelVerifyCmd.Flags().String("spec", "", "Select the owning spec when the slug is ambiguous")
	panelTallyCmd.Flags().String("spec", "", "Select the owning spec when the slug is ambiguous")
	panelCreateCmd.Flags().Bool("reuse-orphan-slots", false, "Reuse unpublished slots of the authorized kernel round")
	panelCreateCmd.Flags().String("brief-file", "", "Absolute path to a filled authored body; preserves the managed header on every round")
	panelCreateCmd.Flags().String("spec", "", "Owning spec ID")
	panelCreateCmd.Flags().String("target", "", "Reviewed ref (e.g. bead/<id>)")
	panelCreateCmd.Flags().String("bead", "", "Optional bead ID; requires --gate bead and must match --target bead/<id>")
	panelCreateCmd.Flags().Int("round", 1, "Panel round (default 1; bump on re-panel)")
	panelCreateCmd.Flags().String("gate", "", "Panel gate (spec_approve|plan_approve|bead|final_review|adhoc); omit for adhoc reviewer defaults")
	panelCreateCmd.Flags().StringArray("reviewer", nil, "Override an existing slot: R<n>=<model> or R<n>=<family>:<model>; a model id containing ':' must use R<n>=<family>:<model>; repeat for multiple slots")
	panelCreateCmd.Flags().Int("reviewers", 0, "Set roster size (at least 2); on a round bump, omission keeps the previous roster")

	panelCmd.AddCommand(panelCreateCmd)
	panelCmd.AddCommand(panelVerifyCmd)
	panelCmd.AddCommand(panelTallyCmd)
}

// validatePanelSlug rejects an unsafe <slug> positional argument BEFORE any
// filepath.Join reaches it (spec 110 R1): empty, `.`, `..`, any occurrence
// of `/` or `\`, an absolute path, or any control character. This closes
// both the path-traversal class (a slug like "../../etc" escaping the
// panel-directory root) and the terminal-injection class (the
// spec-109-final-review G2 finding). All three subcommands (create/
// verify/tally) call this first.
func validatePanelSlug(slug string) error {
	const recovery = "pass a plain slug: a single path segment with no `.`/`..`, no `/` or `\\`, and no control characters"
	if slug == "" {
		return guard.NewFailure("panel slug must not be empty", recovery)
	}
	if slug == "." || slug == ".." {
		return guard.NewFailure(fmt.Sprintf("panel slug %q is not a valid directory name", slug), recovery)
	}
	if strings.ContainsAny(slug, "/\\") {
		return guard.NewFailure(fmt.Sprintf("panel slug %q must not contain a path separator", slug), recovery)
	}
	if filepath.IsAbs(slug) {
		return guard.NewFailure(fmt.Sprintf("panel slug %q must not be an absolute path", slug), recovery)
	}
	return rejectControlBytes("slug", slug)
}

// rejectControlBytes rejects control and format characters, and line and
// paragraph separators. Printable Unicode remains valid in panel identities.
func rejectControlBytes(label, value string) error {
	for _, r := range value {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return guard.NewFailure(
				fmt.Sprintf("%s %q contains an unsafe character and is rejected", label, value),
				"remove control characters, format characters, and line or paragraph separators from the value")
		}
	}
	return nil
}

// isValidPanelGateKey reports whether gate is a member of
// config.PanelGateKeys — the SINGLE enum declaration
// (internal/config/config.go:101). This iterates that slice rather than
// duplicating its literal values, per spec 113 R3: `panel create --gate`
// must never carry a second copy of the five-key enum.
func isValidPanelGateKey(gate string) bool {
	for _, k := range config.PanelGateKeys {
		if k == gate {
			return true
		}
	}
	return false
}

// panelDirFor resolves the panel and subject spec directories, layout-aware —
// reusing the same workspace.DetectLayout + workspace.SpecDir logic
// internal/complete.panelGateRoots uses: flat -> co-located
// <spec-dir>/reviews/<slug>, otherwise the repo-root review/<slug>
// convention.
//
// R8a (spec 123 Bead 4): an ad-hoc panel (gate == "adhoc") resolves
// WITHOUT a spec — flat layout -> the workspace-level
// .mindspec/reviews/<slug> (the location ms-panel-run documents,
// plugins/mindspec/skills/ms-panel-run/SKILL.md), legacy/canonical/
// greenfield layout -> the same repo-root review/<slug> convention the
// non-flat gated branch already uses (the Open Questions resolution).
// Non-adhoc panels share one validated spec-dir resolution with the digest.
func panelDirFor(root, specID, slug, gate string) (dir, specDir string, err error) {
	layout, _ := workspace.DetectLayout(root)
	if gate == "adhoc" {
		specDir = workspace.SpecsDir(root)
		if layout == workspace.LayoutFlat {
			return filepath.Join(workspace.MindspecDir(root), "reviews", slug), specDir, nil
		}
		return filepath.Join(root, "review", slug), specDir, nil
	}
	specDir, err = workspace.SpecDir(root, specID)
	if err != nil {
		return "", "", fmt.Errorf("resolving spec dir for %q: %w", specID, err)
	}
	if layout == workspace.LayoutFlat {
		return filepath.Join(specDir, "reviews", slug), specDir, nil
	}
	// Root-level panels use the repository's spec layout. SpecDir can resolve
	// a spec worktree with a different layout; its validated basename is shared.
	specDir = filepath.Join(workspace.SpecsDir(root), filepath.Base(specDir))
	return filepath.Join(root, "review", slug), specDir, nil
}

// panelSlugMatches collects every registration, preserving ambiguity.
func panelSlugMatches(root, slug string) []panel.Registration {
	var matches []panel.Registration
	isolation, _ := config.IsolationRootFor(root)
	var skip []string
	if isolation != "" {
		skip = []string{filepath.Join(root, isolation)}
	}
	regs := panel.ScanSkipping(skip, configShowReviewRoots(root)...)
	regs = append(regs, panelWorktreeSlugMatches(root, slug, skip)...)
	for _, reg := range regs {
		if reg.Slug() == slug {
			matches = append(matches, reg)
		}
	}
	return matches
}

// panelWorktreeSlugMatches reads only the requested slug in spec worktree roots.
// Spec-directory panels use the normal inventory. Root panels belong to the spec
// named by the worktree; other panels there are checkout copies.
func panelWorktreeSlugMatches(root, slug string, skip []string) []panel.Registration {
	var matches []panel.Registration
	if validatePanelSlug(slug) != nil {
		return matches
	}
	entries, _ := os.ReadDir(workspace.DefaultWorktreesDir(root))
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), workspace.SpecWorktreePrefix) {
			continue
		}
		specID := strings.TrimPrefix(entry.Name(), workspace.SpecWorktreePrefix)
		if idvalidate.SpecID(specID) != nil {
			continue
		}
		tree := filepath.Join(workspace.DefaultWorktreesDir(root), entry.Name())
		for _, base := range workspace.PanelReviewRoots(tree) {
			for _, segment := range []string{"review", "reviews"} {
				dir := filepath.Join(base, segment, slug)
				if panelLookupExcluded(dir, skip) {
					continue
				}
				if _, err := os.Stat(filepath.Join(dir, panel.FileName)); err != nil {
					continue
				}
				reg := panel.ReadRegistration(dir)
				if reg.Err != nil || reg.Panel.Spec == specID {
					matches = append(matches, reg)
				}
			}
		}
	}
	return matches
}

// panelLookupExcluded keeps lexical and physical isolation roots out of lookup.
func panelLookupExcluded(dir string, skip []string) bool {
	for _, base := range skip {
		pairs := [][2]string{{base, dir}}
		resolvedBase, baseErr := filepath.EvalSymlinks(base)
		resolvedDir, dirErr := filepath.EvalSymlinks(dir)
		if baseErr == nil && dirErr == nil {
			pairs = append(pairs, [2]string{resolvedBase, resolvedDir})
		}
		for _, pair := range pairs {
			rel, err := filepath.Rel(pair[0], pair[1])
			if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return true
			}
		}
	}
	return false
}

// findPanelRegistration selects a spec before preferring its checkout copy.
// A malformed registration never gains a speculative spec identity.
func findPanelRegistration(root, slug string, specIDs ...string) (panel.Registration, error) {
	specID := ""
	if len(specIDs) > 0 {
		specID = specIDs[0]
	}
	var matches []panel.Registration
	for _, reg := range panelSlugMatches(root, slug) {
		if specID == "" || (reg.Err == nil && reg.Panel.Spec == specID) {
			matches = append(matches, reg)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		sameSpec := true
		var checkout []panel.Registration
		for _, reg := range matches {
			if reg.Err != nil || reg.Panel.Spec != matches[0].Panel.Spec {
				sameSpec = false
			}
			rel, err := filepath.Rel(root, reg.Dir)
			if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) &&
				rel != ".worktrees" && !strings.HasPrefix(rel, ".worktrees"+string(filepath.Separator)) {
				checkout = append(checkout, reg)
			}
		}
		if sameSpec && len(checkout) == 1 {
			return checkout[0], nil
		}
		var details []string
		for _, reg := range matches {
			details = append(details, fmt.Sprintf("spec %s: %s", termsafe.Escape(reg.Panel.Spec), termsafe.Escape(reg.Dir)))
		}
		return panel.Registration{}, guard.NewFailure(
			fmt.Sprintf("ambiguous panel slug %q:\n%s", slug, strings.Join(details, "\n")),
			"repeat the command with --spec <id> (choose a listed spec; if copies remain, run from that checkout)")
	}
	return panel.Registration{}, guard.NewFailure(
		fmt.Sprintf("no registered panel found for slug %q and spec %q", slug, idrender.Spec(specID)),
		fmt.Sprintf("mindspec panel create %s --spec %s --target <ref>", shellQuoteTarget(slug), knownOr(idrender.Spec(specID), "<id>")))
}

// knownOr renders a known value for a recovery line, shell-quoted and
// terminal-safe, or the placeholder when the value is blank.
func knownOr(value, placeholder string) string {
	if strings.TrimSpace(value) == "" {
		return placeholder
	}
	return shellQuoteTarget(escapeConfigValue(value))
}

// beadRecoveryTarget picks the bead/<id> target a bead-panel recovery line
// can name: the given target when it is a valid bead/<id>, else the valid
// --bead value, else "" (the caller prints the placeholder).
func beadRecoveryTarget(target, beadID string) string {
	if strings.HasPrefix(target, "bead/") && idvalidate.BeadID(strings.TrimPrefix(target, "bead/")) == nil {
		return target
	}
	if branch, err := workspace.BeadBranch(beadID); err == nil {
		return branch
	}
	return ""
}

// checkPanelSlugOwner refuses cross-spec and adhoc collisions before any write.
func checkPanelSlugOwner(root, slug, specID, gate, dir string) error {
	destination, destinationErr := filepath.EvalSymlinks(dir)
	for _, reg := range panelSlugMatches(root, slug) {
		registered, registeredErr := filepath.EvalSymlinks(reg.Dir)
		sameDir := destinationErr == nil && registeredErr == nil && destination == registered
		// Leave the destination's parse and round checks to Create.
		if sameDir && (reg.Err != nil || (gate == "adhoc" && reg.Panel.Gate == "adhoc")) {
			continue
		}
		if reg.Err != nil {
			return guard.NewFailure(fmt.Sprintf("panel copy is damaged in %s: %s", termsafe.Escape(reg.Dir), termsafe.Escape(reg.Err.Error())),
				"repair panel.json in that directory or move the damaged panel out of the review root, then retry")
		}
		if gate == "adhoc" || reg.Panel.Gate == "adhoc" || reg.Panel.Spec != specID {
			return guard.NewFailure(fmt.Sprintf("panel slug %q is already registered in %s (spec %s)", slug, termsafe.Escape(reg.Dir), termsafe.Escape(reg.Panel.Spec)),
				"mindspec panel create <new-slug> --target <ref>"+panelCreateScope(specID, gate))
		}
	}
	return nil
}

// panelCreateScope preserves the spec-less adhoc invocation in all new recoveries.
func panelCreateScope(specID, gate string) string {
	if gate == "adhoc" {
		return " --gate adhoc"
	}
	return " --spec " + shellQuoteTarget(escapeConfigValue(specID))
}

func panelCreateFailure(err error, slug string, in panel.CreateInput) error {
	var legacyPath *panel.CreateLegacyPathError
	if errors.As(err, &legacyPath) {
		return guard.NewFailure(legacyPath.Error(), legacyPath.Recovery())
	}
	round := in.Round
	var conflict *panel.CreateRoundConflict
	if errors.As(err, &conflict) {
		round = conflict.LatestRound + 1
	}
	command := fmt.Sprintf("mindspec panel create %s --round %d --target %s", shellQuoteTarget(slug), round, shellQuoteTarget(escapeConfigValue(in.Target))) + panelCreateScope(in.Spec, in.Gate)
	if in.Gate != "" && in.Gate != "adhoc" {
		command += " --gate " + shellQuoteTarget(in.Gate)
	}
	if in.BriefFile != "" {
		command += " --brief-file " + shellQuoteTarget(escapeConfigValue(in.BriefFile))
	}
	recovery := "repair the registration or BRIEF if needed, then " + command
	if conflict != nil {
		recovery = command + fmt.Sprintf("; or mindspec panel rebind %s --reason '<who>: <why>'", shellQuoteTarget(slug))
	}
	return guard.NewFailure(err.Error(), recovery)
}

// resolvePanelGateFacts gathers panel.GateFacts for reg exactly as
// internal/complete.panelGate does: beadID from the matched panel.json
// (empty for a non-bead panel), scanRoot the panel dir's grandparent, and
// the git I/O wired through the executor. facts.Res is always non-nil
// (panel.ResolveGateFacts tallies reg.Dir internally).
//
// Spec 113 R1: for a NON-BEAD panel (beadID == ""), internal/panel.
// ResolveGateFacts unconditionally rev-parses "bead/"+beadID — the
// always-absent literal ref "bead/" when beadID is empty. Rather than let
// that doomed rev-parse run (it always fails ErrRefNotFound, short-
// circuiting PanelGateDecision at the missing-ref leg and shadowing
// staleness/incomplete/REJECT/threshold), the bead-path's
// exec.RevParseRef is swapped for nonBeadTargetRevParse, which ignores the
// "bead/"-derived ref argument ResolveGateFacts passes and instead
// rev-parses the panel's RECORDED reg.Panel.Target. internal/panel itself
// is untouched (zero-byte diff) — this is purely caller-side fact
// gathering through the GateIO seam ADR-0037 designed for exactly this.
func resolvePanelGateFacts(root string, reg panel.Registration) panel.GateFacts {
	return resolvePanelGateFactsSource(root, reg, panelRecordSource(root))
}

// resolvePanelGateFactsSource is resolvePanelGateFacts with the slot records
// from records, so a caller that read the kernel state reads it once.
func resolvePanelGateFactsSource(root string, reg panel.Registration, records panel.RecordSource) panel.GateFacts {
	beadID := ""
	if reg.Err == nil && reg.Panel.IsBead() {
		beadID = *reg.Panel.BeadID
	}
	scanRoot := panel.PanelDirScanRoot(reg.Dir)
	exec := newExecutor(root)

	revParse := exec.RevParseRef
	if beadID == "" {
		revParse = nonBeadTargetRevParse(reg)
	}

	return panel.ResolveGateFacts(reg, beadID, scanRoot, panel.GateIO{
		SpecDir:       filepath.Join(workspace.SpecsDir(root), reg.Panel.Spec),
		SubjectTree:   panelSubjectReader(reg.Panel.Gate, panel.PanelSpecDir(reg.Dir, filepath.Join(workspace.SpecsDir(root), reg.Panel.Spec)), exec.LsTree),
		ArtifactTree:  exec.LsTree,
		RevParse:      revParse,
		Status:        exec.Status,
		IsRefNotFound: exec.IsRefNotFound,
		Worktree:      panelBeadWorktreePath(beadID),
		Records:       records,
	})
}

// nonBeadTargetRevParse adapts the shared live-subject resolver for non-bead
// verify, tally and rebind. Commit-pinned spec/plan panels follow the exact spec
// branch; other panels follow their recorded target. The create-time rev-parse
// seam is shared here, while exact-ref existence comes from the executor.
// Invalid registrations return an ordinary error rather than claiming absence.
func nonBeadTargetRevParse(reg panel.Registration) func(scanRoot, ref string) (string, error) {
	return func(scanRoot, _ string) (string, error) {
		if reg.Err != nil {
			return "", fmt.Errorf("panel.json records no target ref: %w", reg.Err)
		}
		exec := newExecutor(scanRoot)
		return panel.ResolveSubjectHead(reg.Panel, scanRoot, func(specID string) (string, error) {
			return workspace.SpecBranch(specID)
		}, revParseForPanelFn, exec.ExactRefExists, exec.IsRefNotFound)
	}
}

// panelBeadWorktreePath resolves the bead worktree path for the dirty-tree
// check ("" = absent -> dirty check skipped), lazily so its cost (and the
// panelWorktreeListFn subprocess) is only paid on the dirty-check path —
// mirroring internal/complete's own lazy Worktree closure.
func panelBeadWorktreePath(beadID string) func() string {
	return func() string {
		if beadID == "" {
			return ""
		}
		entries, err := panelWorktreeListFn()
		if err != nil {
			return ""
		}
		// Best-effort lookup: a malformed beadID (panel.json is
		// agent-writable) simply matches nothing below rather than
		// composing a hostile name (ADR-0042 degrade-vs-error policy).
		expectedName, nameErr := workspace.BeadWorktreeName(beadID)
		expectedBranch, branchErr := workspace.BeadBranch(beadID)
		if nameErr != nil && branchErr != nil {
			return ""
		}
		for _, e := range entries {
			if e.Name == expectedName || e.Branch == expectedBranch {
				return e.Path
			}
		}
		return ""
	}
}

// escapeEach returns vals with each element passed through
// termsafe.Escape (Spec 116 R3(c)/(d)) — the per-field-not-per-message
// discipline: every render site below that joins a slice of panel-dir-
// sourced strings (malformed verdict filenames) escapes PER ELEMENT
// before joining, since escaping the already-joined whole would also
// quote the ", " separators.
func escapeEach(vals []string) []string {
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = termsafe.Escape(v)
	}
	return out
}

// renderPanelVerify renders `panel verify`'s read-only completeness/
// staleness report from res/facts (Bead 4 step 2). It is PURE: no I/O. The
// returned action is panel.PanelGateDecision(facts).Action — the identical
// decision `mindspec complete`'s gate enforces (R7a); this function
// computes no allow/block logic of its own.
func renderPanelVerify(res *panel.Result, facts panel.GateFacts) (string, panel.GateAction) {
	d := panel.PanelGateDecision(facts)

	slug := ""
	if facts.Reg != nil {
		slug = facts.Reg.Slug()
	}

	nonBead := res == nil || res.Panel == nil || !res.Panel.IsBead()
	target, gate := "", ""
	if res != nil && res.Panel != nil {
		target, gate = res.Panel.Target, res.Panel.Gate
	}
	if nonBead {
		d = sanitizeNonBeadDecision(d, slug, target, gate, facts.GitErr)
	}

	var b strings.Builder
	present := 0
	for _, v := range res.Verdicts {
		if v.ReadError == "" {
			present++
		}
	}
	fmt.Fprintf(&b, "panel %s: %d/%d verdict(s) present", slug, present, res.ExpectedReviewers())
	if len(res.Malformed) > 0 {
		// R3(c): each malformed filename is panel-dir-sourced (the
		// verdictFileRE slot group admits ESC/CSI bytes) — escape PER
		// ELEMENT before joining, never the joined whole (which would
		// also quote the ", " separators).
		fmt.Fprintf(&b, " (malformed: %s)", strings.Join(escapeEach(res.Malformed), ", "))
	}
	b.WriteString("\n")

	if res.Panel != nil && res.Panel.ReviewedHeadSHA != "" {
		// displayTarget renders target (read RAW from a repo-write-
		// attacker-poisonable panel.json) via escapeConfigValue
		// (config.go, spec 109 G2's escaper) so a control byte/ANSI
		// sequence/embedded newline in a hand-edited panel.json's
		// "target" can never forge extra terminal lines here (spec-113-
		// final G2, finding 2). A no-op for any clean target (every
		// printable-ASCII value, including every real branch/spec ref).
		displayTarget := escapeConfigValue(target)
		// headSHA (R3(b)) renders res.Panel.ReviewedHeadSHA — read RAW
		// from the same attacker-poisonable panel.json — through
		// termsafe.Escape at this one shared render site, covering
		// every branch of the switch below (bead and non-bead alike).
		headSHA := termsafe.Escape(res.Panel.ReviewedHeadSHA)
		switch {
		case facts.MissingRef && nonBead:
			fmt.Fprintf(&b, "reviewed_head_sha: %s (target %s no longer exists)\n", headSHA, displayTarget)
		case facts.MissingRef:
			fmt.Fprintf(&b, "reviewed_head_sha: %s (target branch no longer exists — assumed merged)\n", headSHA)
		case facts.GitErr != nil && nonBead:
			// facts.GitErr wraps "rev-parse %s: %w" (gitutil.RevParseRef)
			// with the RAW target — a NUL byte in target defeats the
			// ErrRefNotFound sentinel match, routing here instead of the
			// escaped MissingRef leg above (spec-113-final S2, empirically
			// confirmed with the real binary: a NUL/ESC/newline-bearing
			// target re-leaked through this exact %v). Render the error's
			// STRING through escapeConfigValue, never raw, so those
			// control bytes can never reach the terminal here either.
			fmt.Fprintf(&b, "reviewed_head_sha: %s (could not verify target %s: %s)\n", headSHA, displayTarget, escapeConfigValue(facts.GitErr.Error()))
		case facts.GitErr != nil:
			// R3(a): the BEAD-path twin of the non-bead branch above —
			// facts.GitErr wraps "rev-parse bead/<BeadID>: …", re-embedding
			// a hostile bead ID. Render the error's STRING through
			// termsafe.Escape, never raw via %v.
			fmt.Fprintf(&b, "reviewed_head_sha: %s (could not verify live tip: %s)\n", headSHA, termsafe.Escape(facts.GitErr.Error()))
		case facts.HeadSHA != "" && nonBead:
			fmt.Fprintf(&b, "reviewed_head_sha: %s — target %s live tip: %s\n", headSHA, displayTarget, facts.HeadSHA)
		case facts.HeadSHA != "":
			fmt.Fprintf(&b, "reviewed_head_sha: %s — live tip: %s\n", headSHA, facts.HeadSHA)
		}
	}

	fmt.Fprintln(&b, panel.RuleLine(res))
	if notice := panel.LegacyThresholdNotice(res.Panel); notice != "" {
		fmt.Fprintln(&b, notice)
	}

	switch d.Action {
	case panel.Allow:
		b.WriteString("PASS\n")
	case panel.Warn:
		fmt.Fprintf(&b, "PASS (advisory: %s)\n", d.Message)
	case panel.Block:
		fmt.Fprintf(&b, "BLOCK: %s\n", d.Message)
	}

	return strings.TrimRight(b.String(), "\n"), d.Action
}

// slotChanges is one reviewer slot's presentation-only
// concrete_changes_required aggregation for `panel tally` (Bead 4 step 3).
// DecodeErr, when non-empty, is an advisory note — the file could not be
// re-read/re-parsed, or its concrete_changes_required key was absent or
// not an array of strings. This NEVER affects the gate decision or the
// exit code; it is presentation only.
type slotChanges struct {
	Slot      string
	Changes   []string
	DecodeErr string
}

// panelVerdictChangesJSON is the on-disk shape `panel tally` re-reads for
// its concrete_changes_required aggregation. panel.Tally's own verdictJSON
// parser strips this field (it is presentation-only, never gate input),
// so tally re-decodes it itself.
type panelVerdictChangesJSON struct {
	ConcreteChangesRequired json.RawMessage `json:"concrete_changes_required"`
}

// collectSlotChanges iterates res.Verdicts of the latest round and, for
// each REQUEST_CHANGES/REJECT verdict, re-decodes its verdict file's
// concrete_changes_required array (Bead 4 step 3). A stored record in
// records gives the verdict bytes of its name, as the tally reads them. A re-parse failure, an
// absent key, or a non-array-of-strings type attributes ZERO items to
// that slot with an advisory DecodeErr — never fatal, never silently
// dropped. This read never feeds panel.PanelGateDecision or the exit code.
func collectSlotChanges(reg panel.Registration, res *panel.Result, records map[string][]byte) []slotChanges {
	if res == nil {
		return nil
	}
	var out []slotChanges
	for _, v := range res.Verdicts {
		if v.Verdict != panel.VerdictRequestChanges && v.Verdict != panel.VerdictReject {
			continue
		}
		sc := slotChanges{Slot: v.Slot}
		data, err := panel.RecordVerdictBytes(reg.Dir, v.File, res.VerdictSchema, records)
		if err != nil {
			sc.DecodeErr = fmt.Sprintf("could not re-read %s: %v", v.File, err)
			out = append(out, sc)
			continue
		}
		var parsed panelVerdictChangesJSON
		if err := json.Unmarshal(data, &parsed); err != nil {
			sc.DecodeErr = fmt.Sprintf("could not re-parse %s: %v", v.File, err)
			out = append(out, sc)
			continue
		}
		if len(parsed.ConcreteChangesRequired) == 0 {
			sc.DecodeErr = fmt.Sprintf("%s has no concrete_changes_required key", v.File)
			out = append(out, sc)
			continue
		}
		var items []string
		if res.VerdictSchema == 2 {
			v2, err := panel.ParseStoredVerdictV2(data)
			if err != nil {
				sc.DecodeErr = err.Error()
			} else {
				for _, item := range v2.ConcreteChangesRequired {
					sc.Changes = append(sc.Changes, item.Text)
				}
			}
			out = append(out, sc)
			continue
		}
		if err := json.Unmarshal(parsed.ConcreteChangesRequired, &items); err != nil {
			sc.DecodeErr = fmt.Sprintf("%s's concrete_changes_required is not an array of strings", v.File)
			out = append(out, sc)
			continue
		}
		sc.Changes = items
		out = append(out, sc)
	}
	return out
}

// renderPanelTally renders `panel tally`'s body from res/facts/changes
// (Bead 4 step 3). It is PURE: no I/O. The returned Decision is
// panel.PanelGateDecision(facts) — the identical decision `mindspec
// complete`'s gate enforces (R7a); this function computes no allow/block
// logic of its own. changes entries are escaped (escapeConfigValue,
// config.go) before rendering, so a REQUEST_CHANGES author cannot inject
// extra lines into the aggregated output via a newline/control byte.
func renderPanelTally(res *panel.Result, facts panel.GateFacts, changes []slotChanges) (string, panel.Decision) {
	d := panel.PanelGateDecision(facts)

	slug := ""
	if facts.Reg != nil {
		slug = facts.Reg.Slug()
	}

	if res == nil || res.Panel == nil || !res.Panel.IsBead() {
		target, gate := "", ""
		if res != nil && res.Panel != nil {
			target, gate = res.Panel.Target, res.Panel.Gate
		}
		d = sanitizeNonBeadDecision(d, slug, target, gate, facts.GitErr)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "panel %s — per-slot verdicts:\n", slug)
	if len(res.Verdicts) == 0 {
		b.WriteString("  (none)\n")
	}
	for _, v := range res.Verdicts {
		hb := ""
		if v.HardBlock {
			hb = " hard_block"
		}
		// R3(d): v.Slot (filename-derived) and v.Verdict (the raw JSON
		// "verdict" string, ToUpper+TrimSpace — a control byte survives
		// both) are both panel-dir-sourced; escape each at this render
		// site.
		fmt.Fprintf(&b, "  %s: %s%s\n", termsafe.Escape(v.Slot), termsafe.Escape(v.Verdict), hb)
		if v.ReadError != "" {
			fmt.Fprintf(&b, "    verdict read failed: %s\n    recovery: submit a new verdict with mindspec panel submit\n", termsafe.Escape(v.ReadError))
		}
	}
	if len(res.Malformed) > 0 {
		// R3(c): per-element, same discipline as renderPanelVerify above.
		fmt.Fprintf(&b, "  malformed (counted as missing): %s\n", strings.Join(escapeEach(res.Malformed), ", "))
	}
	for _, line := range res.ExclusionLines() {
		fmt.Fprintf(&b, "  %s\n", line)
	}

	fmt.Fprintln(&b, panel.RuleLine(res))
	if notice := panel.LegacyThresholdNotice(res.Panel); notice != "" {
		fmt.Fprintln(&b, notice)
	}
	for _, v := range res.Unexpected {
		fmt.Fprintf(&b, "unexpected slot: %s (%s)\n", termsafe.Escape(v.Slot), termsafe.Escape(v.File))
		if v.ReadError != "" {
			fmt.Fprintf(&b, "    verdict read failed: %s\n    recovery: use only roster verdict files in the panel directory\n", termsafe.Escape(v.ReadError))
		}
	}

	b.WriteString("\ndecision: ")
	switch d.Action {
	case panel.Allow:
		b.WriteString("PASS\n")
	case panel.Warn:
		fmt.Fprintf(&b, "PASS (advisory)\n%s\n", d.Message)
	case panel.Block:
		fmt.Fprintf(&b, "BLOCK\n%s\n", d.Message)
	}

	if len(changes) > 0 {
		b.WriteString("\nconcrete_changes_required (aggregated):\n")
		for _, sc := range changes {
			// R3(d): sc.Slot is the same filename-derived label as v.Slot
			// above — the *changes*/*DecodeErr* text is already escaped
			// via escapeConfigValue; only the label was unescaped.
			slot := termsafe.Escape(sc.Slot)
			if sc.DecodeErr != "" {
				fmt.Fprintf(&b, "  %s: (advisory) %s\n", slot, escapeConfigValue(sc.DecodeErr))
				continue
			}
			for _, c := range sc.Changes {
				fmt.Fprintf(&b, "  %s: %s\n", slot, escapeConfigValue(c))
			}
		}
	}

	return strings.TrimRight(b.String(), "\n"), d
}

// tallyRecoveryFacts carries the MATCHED REGISTRATION's own operands into
// tallyExitAction's Block recovery (spec 127 final review, mindspec-tyi3).
// Every field is derived at the `panel tally` call site from the same
// panel.Registration the decision was computed over — never re-read, never
// guessed — so the recovery command it renders reproduces THIS panel's
// binding rather than a placeholder argv the follower must reconstruct.
//
// SpecID/Target/BeadID/Gate are read RAW from a repo-write-attacker-
// poisonable panel.json, so none of them is rendered raw: the ID-typed
// pair goes through idrender. Shell arguments also need shellQuoteTarget.
// The free-form pair goes through escapeConfigValue + shellQuoteTarget. Slug is the
// already-validated positional (validatePanelSlug), carried here so the
// re-panel names the SAME panel this tally adjudicated.
//
// MissingSlots names the slots of the round that are not final, for the
// incomplete route of the Next block. ArtifactMissing is true when an
// unresolved finding names a measurement artifact absent from the round tree.
// SlotsErr is the error of the slot-status read; the incomplete route then
// prints it in place of the slot lines.
// Out receives the Next block of a passing gate; nil prints none.
type tallyRecoveryFacts struct {
	Kernel          bool
	Slug            string
	SpecID          string
	Target          string
	BeadID          string
	Gate            string
	NextRound       int
	MissingSlots    []string
	SlotsErr        error
	ArtifactMissing bool
	Out             io.Writer
}

// nextPanelRound is the round a re-panel recovery must be created at: one
// past whichever round this tally actually adjudicated. Res.LatestRound is
// the FILENAME-derived latest round (the verdicts the decision was
// computed over) and is preferred; the registration's own recorded Round
// is the fallback when no result was resolvable. Rendering the concrete
// number rather than a `<N+1>` placeholder is what makes the recovery
// copyable — a placeholder is precisely how the binding got dropped.
func nextPanelRound(reg panel.Registration, res *panel.Result) int {
	round := 0
	if reg.Err == nil {
		round = reg.Panel.Round
	}
	if res != nil && res.LatestRound > round {
		round = res.LatestRound
	}
	if round < 1 {
		round = 1
	}
	return round + 1
}

// tallyExitAction derives the exit of `panel tally` from d.Action only,
// never from raw verdict counts. Allow exits 0; Warn prints the advisory
// to tallyWarnOut and exits 0; Block returns a failure with one recovery
// line. TestPanelTally_ExitCodeTracksDecision catches a regression that
// re-derives the exit from the counts.
//
// On a kernel gate (f.Kernel) no Next block prints: the Block recovery is
// `mindspec next-action <spec> --apply`. On any other gate the Next block
// comes from Decision.Leg (renderPanelNextBlock). Its operands come from
// the matched registration, and a bead gate always renders `--bead`: a
// next round without it registers with no bead binding, panel.ForBead
// then selects nothing, and complete fails open against stale verdicts.
// TestPanelTally_BlockRecoveryRebindsBeadAndForBeadFinds runs the rendered
// create line through the command tree and checks that ForBead finds it.
func tallyExitAction(d panel.Decision, f tallyRecoveryFacts) error {
	if f.Kernel {
		// A kernel gate prints no Next block: next-action decides.
		switch d.Action {
		case panel.Block:
			return guard.NewFailure(d.Message, fmt.Sprintf("mindspec next-action %s --apply", shellQuoteTarget(idrender.Spec(f.SpecID))))
		case panel.Warn:
			fmt.Fprintf(tallyWarnOut, "panel advisory: %s\n", d.Message)
		}
		return nil
	}
	// Legacy bead panels omitted gate; their Next block keeps the bead gate.
	if f.Gate == "" {
		f.Gate = "bead"
	}
	return tallyNextBlockExit(d, f)
}

// tallyExitActionNonBead mirrors tallyExitAction's Action -> exit contract
// for a NON-BEAD panel. d.Message has ALREADY been sanitized by
// renderPanelTally/sanitizeNonBeadDecision, so it carries no bead/<empty>
// fragment and no RawMergeFence. Its Next block NEVER names
// `mindspec complete <bead>`: a non-bead panel is not complete-gated.
// Target, gate and spec are read raw from panel.json, so the Next block
// renders them through escapeConfigValue (or idrender) then
// shellQuoteTarget; an unrecorded operand renders as a placeholder, never
// as a dangling flag.
func tallyExitActionNonBead(d panel.Decision, f tallyRecoveryFacts) error {
	f.BeadID = ""
	if f.Gate == "bead" {
		f.Gate = ""
	}
	return tallyNextBlockExit(d, f)
}

// tallyNextBlockExit derives the exit of a non-kernel tally purely from
// d.Action and prints the Next block that d.Leg selects. Allow exits 0 and
// prints the gate verb to f.Out. Warn exits 0 and prints the advisory and
// the halt lines to tallyWarnOut. Block exits non-zero: the Next block is in
// the failure body, in place of one re-run recovery, and the one recovery
// line re-runs the tally after those steps.
func tallyNextBlockExit(d panel.Decision, f tallyRecoveryFacts) error {
	block := formatPanelNextBlock(renderPanelNextBlock(d, f))
	switch d.Action {
	case panel.Allow:
		if block != "" && f.Out != nil {
			fmt.Fprintln(f.Out, block)
		}
		return nil
	case panel.Warn:
		fmt.Fprintf(tallyWarnOut, "panel advisory: %s\n", d.Message)
		if block != "" {
			fmt.Fprintln(tallyWarnOut, block)
		}
		return nil
	case panel.Block:
		return guard.NewFailure(d.Message+"\n\n"+block, tallyRerunRecovery(f.Slug))
	default:
		return nil
	}
}

// tallyMissingSlots names the slots that are not final. It returns nil when
// the slot statuses are unavailable; the Next block then prints a placeholder.
func tallyMissingSlots(slots []panel.SlotStatus, err error) []string {
	if err != nil {
		return nil
	}
	var missing []string
	for _, s := range slots {
		if s.Status != "final" {
			missing = append(missing, s.Slot)
		}
	}
	return missing
}

// shellQuoteTarget quotes a literal POSIX shell argument.
func shellQuoteTarget(s string) string { return shellquote.Quote(s) }

// sanitizeNonBeadDecision rewrites d's Message for a NON-BEAD panel (Bead 1
// Half 2, R1). panel.PanelGateDecision's shared templates are keyed by
// f.BeadID; a non-bead panel's BeadID is always "" (Bead 1 Half 1 feeds it
// the recorded target instead of a doomed "bead/"+beadID rev-parse), which
// produces malformed empty-interpolation fragments in three of its
// templates: the missing-ref leg's `references branch bead/,`, the
// transient-git-error leg's `panel for : ` / `could not verify branch
// bead/`, and the trailing RawMergeFence("") (`git merge bead/ ` with
// nothing to name) appended by legs (2)/(4)/(6)/(8)/(9)/(10). This
// function renames all three to the panel's recorded slug/target and NEVER
// introduces a `mindspec complete` instruction — a non-bead panel is not
// complete-gated.
//
// It NEVER touches d.Action, and it never mutates the shared
// panel.Decision internal/instruct/internal/complete read for BEAD panels
// — those callers never reach this function (it is applied only in this
// package's render layer, gated strictly on non-bead), so the shared
// Decision.Message stays byte-identical for every bead panel (the
// TestPanelVerbs_DecisionIsPanelGateDecision /
// TestPanelTally_ExitCodeTracksDecision pins, and the AC-global
// internal/instruct + internal/complete unmodified-test fence).
//
// target is rendered here TWICE with two different disciplines (spec-113-
// final G2, both findings): as plain display text ("target %s no longer
// exists") it is escapeConfigValue'd so a control byte/embedded newline in
// a hand-edited panel.json can never forge extra output lines (finding 2);
// inside the parenthetical copyable `mindspec panel create ... --target
// <target>` advisory it is ADDITIONALLY shell single-quoted
// (shellQuoteTarget) so a shell metacharacter (`;`, `$`, backtick, ...) in
// target can never execute if that line is copied into a shell (finding
// 1). Leg (5) is only reachable with a non-empty target (an empty target
// never rev-parses to a real gitutil.ErrRefNotFound — see
// nonBeadTargetRevParse), so no dangling/empty `--target` case arises
// here; that edge belongs to tallyExitActionNonBead (F3-2).
//
// gitErr is facts.GitErr (leg (5b) only): internal/panel's shared
// PanelGateDecision template interpolates f.GitErr RAW (%v) into
// d.Message BEFORE this function ever runs. A hostile target containing a
// NUL byte defeats gitutil.RevParseRef's ErrRefNotFound sentinel match (a
// non-*exec.ExitError wrap), routing the panel to this leg (5b) INSTEAD
// of the escaped leg (5) missing-ref path above — and the wrapped error
// string ("rev-parse <target>: <err>") re-embeds the target's raw control
// bytes (spec-113-final S2, empirically confirmed: a captured stderr held
// a raw NUL, a raw ESC/ANSI sequence, and a bare newline splitting the
// advisory into a forged extra line). Rather than patch substrings of the
// already-interpolated message (fragile if gitErr.Error() ever collided
// with template text), leg (5b) rebuilds its whole sentence from scratch
// with gitErr.Error() run through escapeConfigValue — never raw.
func sanitizeNonBeadDecision(d panel.Decision, slug, target, gate string, gitErr error) panel.Decision {
	msg := d.Message
	if msg == "" {
		return d
	}

	// Legs (2)/(4)/(6)/(8)/(9)/(10): strip the trailing empty-bead fence.
	// A non-bead panel is not complete-gated and must not carry
	// `git merge bead/ ` advice with an empty interpolation.
	if fence := panel.RawMergeFence(""); strings.HasSuffix(msg, fence) {
		msg = strings.TrimSuffix(msg, fence)
	}

	displayTarget := escapeConfigValue(target)

	// Leg (5) missing-ref: the whole sentence is malformed when BeadID is
	// "" ("panel for  references branch bead/, which no longer exists —
	// ..."); replace it wholesale with a target-naming missing-ref
	// advisory (the Warn Action is preserved — only the Message changes).
	if strings.Contains(msg, "references branch bead/,") {
		scope := " --spec <id>"
		if gate == "adhoc" {
			scope = panelCreateScope("", gate)
		}
		msg = fmt.Sprintf(
			"panel %s target %s no longer exists — the reviewed ref was deleted; "+
				"re-create the panel against a live ref (mindspec panel create %s%s --target %s)",
			slug, displayTarget, shellQuoteTarget(escapeConfigValue(slug)), scope, shellQuoteTarget(displayTarget))
	}

	// Leg (5b) transient git error: the shared template's message is
	// "panel for : could not verify branch bead/ (transient git error:
	// <RAW gitErr>) — staleness check skipped; ..." (BeadID == ""). Detect
	// it by its stable "could not verify branch bead/" fragment and
	// rebuild the ENTIRE sentence — renaming the empty bead/ fragments to
	// the recorded slug/target AND re-interpolating gitErr through
	// escapeConfigValue instead of carrying forward its already-raw %v
	// text (spec-113-final S2).
	if gitErr != nil && strings.Contains(msg, "could not verify branch bead/") {
		msg = fmt.Sprintf(
			"panel %s: could not verify target %s (transient git error: %s) — staleness check skipped; "+
				"proceeding per the gate's fail-open posture, but this is NOT a confirmed merge",
			slug, displayTarget, escapeConfigValue(gitErr.Error()))
	}

	d.Message = msg
	return d
}

func panelCoverageWriteFailure(reg panel.Registration, err error) error {
	return guard.NewFailure("could not record panel coverage: "+termsafe.Escape(err.Error()),
		fmt.Sprintf("mindspec panel tally %s%s", shellQuoteTarget(reg.Slug()), panelCreateScope(reg.Panel.Spec, reg.Panel.Gate)))
}

// panelSlotStatuses supplies config and non-blocking lock probes to the leaf.
// An enrolled bead or final review gate reads the stored slot records, so a
// slot whose file is absent keeps the status of its record.
func panelSlotStatuses(root string, res *panel.Result) ([]panel.SlotStatus, error) {
	records, err := panelRecords(root, res.Dir)
	if err != nil {
		return nil, err
	}
	return panelSlotStatusesRecords(root, res, records)
}

// panelSlotStatusesRecords is panelSlotStatuses with the slot records that
// the caller read once.
func panelSlotStatusesRecords(root string, res *panel.Result, records map[string][]byte) ([]panel.SlotStatus, error) {
	cfg, err := config.Load(root)
	if err != nil {
		return nil, err
	}
	if res == nil || res.Panel == nil {
		return nil, fmt.Errorf("panel registration unreadable")
	}
	p := *res.Panel
	attempts, err := panel.SlotAttempts(res.Dir, p.Round)
	if err != nil {
		return nil, err
	}
	runtime := map[string]panel.SlotRuntime{}
	for _, slot := range p.Roster {
		resolved, err := resolveEffectivePanelSlot(cfg, res.Dir, p, slot)
		if err != nil {
			return nil, err
		}
		runner, _ := cfg.RunnerFor(resolved.Family)
		originalFamily := slot.Family
		if originalFamily == "" {
			originalFamily = "harness"
		}
		original, _ := cfg.RunnerFor(originalFamily)
		layout, err := panel.NewSlotLayout(root, cfg.Panel.IsolationRoot, p.Spec, filepath.Base(res.Dir), p.Round, slot.Slot)
		if err != nil {
			return nil, err
		}
		held, err := panel.ProbeSlotLock(layout.Lock)
		if err != nil {
			return nil, err
		}
		rt := panel.SlotRuntime{Family: resolved.Family, Model: resolved.Model, Kind: resolved.RunnerKind, TimeoutMinutes: runner.TimeoutMinutes, OriginalKind: original.Kind, SlotLockHeld: held, RunLockHeld: map[int]bool{}}
		for _, event := range attempts[slot.Slot] {
			if event.Status != "started" {
				continue
			}
			held, err := panel.ProbeSlotLock(filepath.Join(layout.AttemptDir(event.Attempt), "run.lock"))
			if err != nil {
				held = false
				rt.LockErrors = append(rt.LockErrors, fmt.Sprintf("attempt %d run.lock probe failed: %s", event.Attempt, termsafe.Escape(err.Error())))
			}
			rt.RunLockHeld[event.Attempt] = held
		}
		runtime[slot.Slot] = rt
	}
	return panel.ReadSlotStatusesRecords(res, runtime, time.Now(), records)
}

// panelSubjectReader supplies the same document digest to each panel verb.
func panelSubjectReader(gate, specDir string, lsTree func(string, string) (string, error)) func(string, string, panel.SubjectRoots) (string, error) {
	return panel.DocumentSubjectTreeReader(gate, specDir, lsTree, func(workdir, ref, name string) ([]byte, error) {
		return newExecutor(workdir).FileAtRef(ref, name)
	})
}
