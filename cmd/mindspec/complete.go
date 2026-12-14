package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mrmaxsteel/mindspec/internal/bead"
	"github.com/mrmaxsteel/mindspec/internal/complete"
	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/instruct"
	"github.com/mrmaxsteel/mindspec/internal/next"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/resolve"
	"github.com/mrmaxsteel/mindspec/internal/state"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
	"github.com/mrmaxsteel/mindspec/internal/workspace/containment"
	"github.com/spf13/cobra"
)

var completeCmd = &cobra.Command{
	Use:   "complete <bead-id> [commit message...]",
	Short: "Merge and close a bead, remove its worktree, and advance state",
	Long: `Orchestrates the full bead close-out:
  1. Auto-commits changes if a commit message is provided
  2. Validates all changes are committed (clean worktree)
  3. Merges the bead branch into the spec branch
  4. Closes the bead and removes its worktree
  5. Advances state (next bead, plan, or idle)

Usage:
  mindspec complete <bead-id> "describe what you did"    # auto-commit + close
  mindspec complete <bead-id>                            # close (tree must be clean)

With --merge-only, run all gates and merge for verification. Keep the bead open.
Run complete again after verification to publish the close and remove the workspace.
A bead can have only one naming merge. Use a follow-up bead for later fixes.

The bead ID is required as the first argument.`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		// Spec 092 Req 4 (mindspec-qxsy): capture the shell's invocation
		// directory BEFORE any auto-chdir. `complete` removes the bead
		// worktree the shell may be sitting in; the cd-back NOTE at the
		// end is the only channel that can repair the shell's cwd.
		if err := validateCompleteCheckFlags(cmd); err != nil {
			return err
		}
		invocationCwd := captureInvocationCwd()

		root, err := findRoot()
		if err != nil {
			return err
		}
		specID, _ := cmd.Flags().GetString("spec")

		// Resolve --spec prefix (e.g. "079" → "079-location-agnostic-commands")
		if specID != "" {
			resolved, err := resolve.ResolveSpecPrefix(specID)
			if err != nil {
				return fmt.Errorf("resolving --spec prefix: %w", err)
			}
			specID = resolved
		}

		if err := bead.Preflight(root); err != nil {
			fmt.Fprintf(os.Stderr, "preflight failed: %v\n", err)
			os.Exit(1)
		}

		// Parse args: first arg is always bead ID, remaining args are commit message.
		beadID := args[0]
		var commitMsg string
		if len(args) > 1 {
			commitMsg = strings.Join(args[1:], " ")
		}

		// Auto-chdir to spec worktree or main root before calling Run.
		if specID != "" {
			cfg, cfgErr := config.Load(root)
			if cfgErr != nil {
				cfg = config.DefaultConfig()
			}
			specWtPath, swErr := workspace.SpecWorktreePath(root, cfg, specID)
			if swErr != nil {
				// specID already passed resolve.ResolveSpecPrefix above
				// (validates its RESULT) — an invalid value here should
				// be unreachable, but degrade to root rather than
				// composing a hostile path (ADR-0042 never-block policy
				// for this best-effort auto-cd convenience).
				os.Chdir(root)
			} else if fi, err := os.Stat(specWtPath); err == nil && fi.IsDir() {
				if ctErr := containment.CheckContainment(root, specWtPath); ctErr != nil {
					fmt.Fprintf(os.Stderr, "warning: refusing auto-cd into spec worktree: %v\n", ctErr)
					os.Chdir(root)
				} else {
					os.Chdir(specWtPath)
				}
			} else {
				os.Chdir(root)
			}
		}

		// Spec 086 Bead 3: --allow-doc-skew override flag.
		// An explicit empty reason (`--allow-doc-skew=""`) is rejected
		// at the CLI boundary per spec Req 12 — the override must
		// always carry a recordable reason.
		docOwner, _ := cmd.Flags().GetString("doc-owner")
		noDocImpact, _ := cmd.Flags().GetStringArray("no-doc-impact")
		allowDocSkew, _ := cmd.Flags().GetString("allow-doc-skew")
		if cmd.Flags().Changed("allow-doc-skew") && strings.TrimSpace(allowDocSkew) == "" {
			return fmt.Errorf("--allow-doc-skew requires a non-empty reason")
		}

		// Spec 087 Bead 3: --override-adr / --supersede-adr override
		// flags. Same empty-reason discipline as --allow-doc-skew.
		// The two flags are mutually exclusive — they target the
		// same gate but record DISTINCT audit namespaces.
		overrideADR, _ := cmd.Flags().GetString("override-adr")
		if cmd.Flags().Changed("override-adr") && strings.TrimSpace(overrideADR) == "" {
			return fmt.Errorf("--override-adr requires a non-empty reason")
		}
		supersedeADR, _ := cmd.Flags().GetString("supersede-adr")
		if cmd.Flags().Changed("supersede-adr") {
			if err := idvalidate.ADRID(supersedeADR); err != nil {
				return fmt.Errorf("--supersede-adr: %w", err)
			}
		}
		if cmd.Flags().Changed("override-adr") && cmd.Flags().Changed("supersede-adr") {
			return fmt.Errorf("--override-adr and --supersede-adr are mutually exclusive")
		}

		// Spec 127 R4(b): --allow-net-deletion override flag. Same
		// empty-reason discipline as the other overrides above.
		allowNetDeletion, _ := cmd.Flags().GetString("allow-net-deletion")
		if cmd.Flags().Changed("allow-net-deletion") && strings.TrimSpace(allowNetDeletion) == "" {
			return fmt.Errorf("--allow-net-deletion requires a non-empty reason")
		}

		// Spec 127 R5(d): --resolve-merge re-entry flag.
		resolveMerge, _ := cmd.Flags().GetBool("resolve-merge")
		mergeOnly, _ := cmd.Flags().GetBool("merge-only")
		check, _ := cmd.Flags().GetBool("check")

		exec := newExecutor(root)
		result, err := complete.Run(root, beadID, specID, commitMsg, exec, complete.CompleteOpts{
			AllowDocSkew:     allowDocSkew,
			DocOwner:         docOwner,
			NoDocImpact:      noDocImpact,
			OverrideADR:      overrideADR,
			SupersedeADR:     supersedeADR,
			AllowNetDeletion: allowNetDeletion,
			ResolveMerge:     resolveMerge,
			MergeOnly:        mergeOnly,
			Check:            check,
		})
		if completeOutput(os.Stdout, os.Stderr, root, invocationCwd, result, err, completeInstructFn(result)) != nil {
			os.Exit(1)
		}
		return nil
	},
}

// completeInstructFn picks the instruct tail for complete. Run moves
// this process to the repo root, so the tail must never derive bead or
// worktree context from the process cwd (that read claimed "main
// worktree" and could name a peer's bead worktree).
func completeInstructFn(result *complete.Result) func(string) error {
	if result == nil {
		return emitInstruct
	}
	return func(root string) error { return emitCompleteTail(root, result) }
}

// resolveContextFromDirFn is a test seam for emitCompleteTail.
var resolveContextFromDirFn = phase.ResolveContextFromDir

// completeTailDir returns the directory the post-complete tail resolves
// context from, or ok=false for no tail. Implement mode prints no tail:
// the summary already carries the next-bead line, cd, and STOP guidance,
// and implement guidance would tell the agent to claim a bead.
func completeTailDir(r *complete.Result) (dir string, ok bool) {
	if r == nil || r.Check || r.MergeOnly || r.NextMode == state.ModeImplement || r.SpecWorktree == "" {
		return "", false
	}
	if fi, err := os.Stat(r.SpecWorktree); err != nil || !fi.IsDir() {
		return "", false
	}
	return r.SpecWorktree, true
}

// emitCompleteTail renders plan/review guidance resolved from the spec
// worktree, never the process cwd, and with no worktree redirect.
func emitCompleteTail(root string, r *complete.Result) error {
	dir, ok := completeTailDir(r)
	if !ok {
		return nil
	}
	ctx, _ := resolveContextFromDirFn(root, dir)
	if ctx != nil && ctx.Phase == state.ModeImplement {
		return nil
	}
	return renderInstructTail(root, ctx, false)
}

// completeOutput preserves the normal tail after a completed merge even when
// Run reported a ledger failure. Other errors keep their early-exit behavior.
func completeOutput(stdout, stderr io.Writer, root, invocationCwd string, result *complete.Result, runErr error, instructFn func(string) error) error {
	if result != nil && result.Check {
		fmt.Fprint(stdout, complete.FormatResult(result))
		return runErr
	}
	var reported *complete.ReportedError
	alreadyReported := errors.As(runErr, &reported)
	if runErr == nil || (alreadyReported && result != nil) {
		completeTail(stdout, stderr, root, invocationCwd, result, instructFn)
	}
	if runErr != nil && !alreadyReported {
		fmt.Fprintf(stderr, "error: %v\n", runErr)
	}
	return runErr
}

// completeTail is the production tail of `mindspec complete` after a
// completed merge: result summary, instruct guidance, then the spec 092
// Req 4 cd-back NOTE as the LAST line of stdout (the bead worktree the
// shell sat in may have been removed by the terminal mutation).
// Extracted (spec 092 panel R3-2) so the last-line ordering is pinned
// by a unit test against the real wiring, not a simulation.
func completeTail(stdout, stderr io.Writer, root, invocationCwd string, result *complete.Result, instructFn func(string) error) {
	fmt.Fprint(stdout, complete.FormatResult(result))

	// Instruct-tail: emit guidance for the new mode
	fmt.Fprintln(stdout) // separator between summary and guidance
	if result.NextModeIndeterminate {
		// AC-4b (spec 128 bead 5): route through the SAME indeterminate
		// reason Run already resolved, never a fresh independent
		// re-derivation via instructFn — that re-derivation could
		// disagree with (or paper over) the exact failure the result
		// summary just reported, since the step-6.5 phase-sync write was
		// skipped on this path and stale metadata could otherwise answer
		// a different, fabricated mode.
		output, err := instruct.RenderIndeterminate(root, result.IndeterminateReason)
		if err != nil {
			fmt.Fprintf(stderr, "warning: could not emit guidance: %v\n", next.RenderBDError(err))
		} else {
			fmt.Fprint(stdout, output)
		}
	} else if err := instructFn(root); err != nil {
		fmt.Fprintf(stderr, "warning: could not emit guidance: %v\n", next.RenderBDError(err))
	}

	emitCdBackNote(stdout, invocationCwd, root)
}

func init() {
	completeCmd.Flags().Bool("check", false, "Report all content gates without changing the bead or workspace; skip panel review")
	completeCmd.Flags().Bool("merge-only", false, "Merge for verification and keep the bead open; run complete again to close it")
	completeCmd.Flags().String("spec", "", "Target spec ID when multiple specs are active")
	completeCmd.Flags().String("allow-doc-skew", "", "Defer doc updates with a recorded reason and --doc-owner")
	completeCmd.Flags().String("doc-owner", "", "Open bead in the same epic that will update the deferred docs")
	completeCmd.Flags().StringArray("no-doc-impact", nil, "Declare <domain>: <reason> for a touched domain; can repeat")
	completeCmd.Flags().String("override-adr", "", "Override the ADR-divergence gate with a recorded reason (records mindspec_adr_override_* on bead metadata)")
	completeCmd.Flags().String("supersede-adr", "", "Pre-create a placeholder ADR (Status: Proposed) at the supplied ID and bypass the divergence gate (records mindspec_adr_supersede_* on bead metadata)")
	completeCmd.Flags().String("allow-net-deletion", "", "Override the work-destruction preflight with a recorded reason (records mindspec_net_deletion_override_* on bead metadata)")
	completeCmd.Flags().Bool("resolve-merge", false, "Resume a preserved bead→spec merge conflict: re-print resolution steps if unresolved, or complete it once the index is resolved and staged")
}

// validateCompleteCheckFlags rejects explicit flags before any external preflight.
func validateCompleteCheckFlags(cmd *cobra.Command) error {
	check, _ := cmd.Flags().GetBool("check")
	if !check {
		return nil
	}
	for _, name := range []string{"merge-only", "resolve-merge", "supersede-adr", "allow-net-deletion"} {
		if cmd.Flags().Changed(name) {
			return fmt.Errorf("--check cannot be used with --%s\nrecovery: remove --%s and run complete --check again", name, name)
		}
	}
	return nil
}
