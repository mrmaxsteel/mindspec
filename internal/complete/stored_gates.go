package complete

import (
	"fmt"
	"os"
	"strings"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/guard"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/validate"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
)

var resolutionDocsFn = validate.ValidateDocsRange
var resolutionADRsFn = validate.CheckADRDivergence

const completeGatesKey = "mindspec_complete_gates"

// CompleteGates is written after preflight and before the first merge attempt.
type CompleteGates struct {
	Commit       string                    `json:"commit"`
	Tree         string                    `json:"tree"`
	Content      string                    `json:"content"`
	Review       string                    `json:"review"`
	Resolution   string                    `json:"resolution,omitempty"`
	Finalized    bool                      `json:"finalized,omitempty"`
	Declarations []validate.DocDeclaration `json:"doc_declarations,omitempty"`
	Deferrals    []validate.DocDeferral    `json:"doc_deferrals,omitempty"`
}

// resolutionExecutor restricts both content gates to the resolution's paths.
type resolutionExecutor struct {
	executor.Executor
	paths []string
}

func (e resolutionExecutor) ChangedFiles(string, string, ...executor.ChangedFilesOptions) ([]string, error) {
	return append([]string{}, e.paths...), nil
}
func (e resolutionExecutor) ChangedFilesTree(string, string, string) ([]string, error) {
	return append([]string{}, e.paths...), nil
}

func resumeStoredCompletion(root, beadID, specID, epicID string, gates CompleteGates, exec executor.Executor, opts CompleteOpts) (*Result, error) {
	if gates.Content != "PASS" || gates.Review != "PASS" || gates.Commit == "" {
		return nil, guard.NewFailure("stored completion gates are incomplete", completionCommand(beadID, opts))
	}
	branch, err := workspace.BeadBranch(beadID)
	if err != nil {
		return nil, err
	}
	target, err := workspace.SpecBranch(specID)
	if err != nil {
		return nil, err
	}
	info, err := fetchBeadByIDFn(beadID)
	if err != nil {
		return nil, completionFailure(beadID, opts, "reading bead status", err)
	}
	closed := strings.EqualFold(strings.TrimSpace(info.Status), "closed")
	rows, err := namingMerges(exec, target, beadID)
	if err != nil {
		return nil, err
	}
	tip, tipErr := exec.RevParseRef(root, branch)
	if tipErr != nil && (len(rows) == 0 || !exec.IsRefNotFound(tipErr)) {
		return nil, completionFailure(beadID, opts, "reading gated branch", tipErr)
	}
	if len(rows) > 0 {
		if len(rows) != 1 || rows[0].Parents[1] != gates.Commit {
			return nil, guard.NewFailure("expected one merge of the gated bead", completionCommand(beadID, opts))
		}
		if tipErr == nil && tip != gates.Commit {
			base, err := exec.MergeBase(tip, target)
			if err != nil {
				return nil, completionFailure(beadID, opts, "checking landed branch tip", err)
			}
			if base != tip {
				return nil, guard.NewFailure("the bead branch has commits that have not landed", "land the extra commits on the spec branch, then retry completion")
			}
		}
	} else if tip != gates.Commit {
		return nil, guard.NewFailure("bead changed after its completion gates passed", "run completion again without --resolve-merge to check the new commits")
	}
	if closed && gates.Finalized && len(rows) == 1 {
		return &Result{BeadID: beadID, BeadClosed: true, AlreadyMerged: true, NextSpec: specID}, nil
	}
	gatedRef := gates.Commit
	tree, err := exec.TreeSHA(root, gatedRef)
	if err != nil {
		return nil, err
	}
	if tree != gates.Tree {
		return nil, guard.NewFailure("bead tree differs from its stored completion gates", completionCommand(beadID, opts))
	}
	opts.docAudit = &docCompletionAudit{declarations: gates.Declarations, deferrals: gates.Deferrals}

	state, err := completeKernelStateFn(root, specID, epicID)
	if err != nil {
		return nil, err
	}
	if state != nil {
		checked, err := prepareKernelComplete(*state, beadID, true)
		if err != nil {
			return nil, err
		}
		state = &checked
		opts.kernelState = state
	}
	entries, err := worktreeListFn()
	if err != nil {
		return nil, err
	}
	name, err := workspace.BeadWorktreeName(beadID)
	if err != nil {
		return nil, err
	}
	beadWT, _ := resolveBeadWorktree(entries, name, branch)
	cfg, err := config.Load(root)
	if err != nil {
		return nil, err
	}
	specWT, err := workspace.SpecWorktreePath(root, cfg, specID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		if err := exec.MergeBead(beadID, target, opts.AllowNetDeletion, true, executor.MergeBeadOptions{Closed: closed}); err != nil {
			return nil, err
		}
		rows, err = namingMerges(exec, target, beadID)
		if err != nil {
			return nil, err
		}
	}
	if len(rows) != 1 || rows[0].Parents[1] != gates.Commit {
		return nil, guard.NewFailure("expected one merge of the gated bead", completionCommand(beadID, opts))
	}
	row := rows[0]
	if gates.Resolution != row.SHA {
		paths, err := exec.ResolutionPaths(specWT, row.SHA)
		if err != nil {
			return nil, err
		}
		specDir, err := workspace.SpecDir(root, specID)
		if err != nil {
			return nil, err
		}
		scoped := resolutionExecutor{exec, paths}
		docs := resolutionDocsFn(root, row.Parents[0], row.SHA, row.SHA, scoped)
		adrs, findings := resolutionADRsFn(root, row.Parents[0], scoped, specDir, beadID, row.SHA, row.SHA)
		for _, issue := range adrs.Issues {
			if issue.Severity == validate.SevError && issue.Name == "adr-divergence-unowned" {
				return nil, guard.NewFailure("resolution domain check: "+issue.Message, "add the owning domain to ## Impacted Domains, then retry "+completionCommand(beadID, opts))
			}
		}
		resolutionOpts := opts
		resolutionOpts.docAudit = &docCompletionAudit{}
		if err := reportContentGates(root, beadID, resolutionOpts, docs, adrs, findings, warnWriter); err != nil {
			return nil, err
		}
		opts.docAudit.declarations = append(opts.docAudit.declarations, resolutionOpts.docAudit.declarations...)
		opts.docAudit.deferrals = append(opts.docAudit.deferrals, resolutionOpts.docAudit.deferrals...)
		gates.Declarations, gates.Deferrals = opts.docAudit.declarations, opts.docAudit.deferrals
		gates.Resolution = row.SHA
		if err := completeMergeMetadataFn(beadID, map[string]any{completeGatesKey: gates}); err != nil {
			return nil, err
		}
	}
	ledgerWT, ledgers, err := SpecLedgerPaths(root, specID, beadID)
	if err != nil {
		return nil, err
	}
	ledgers, err = unignoredLedgers(ledgerWT, ledgers, exec, completionCommand(beadID, opts))
	if err != nil {
		return nil, err
	}
	result, err := closeMergedBead(root, beadID, specID, epicID, target, specWT, beadWT, row, nil, ledgers, closed, exec, opts)
	if err != nil {
		return result, err
	}
	if state != nil {
		if err := finishKernelComplete(*state, beadID); err != nil {
			return result, err
		}
	}
	gates.Finalized = true
	if err := completeMergeMetadataFn(beadID, map[string]any{completeGatesKey: gates}); err != nil {
		return result, fmt.Errorf("recording completion: %w", err)
	}
	// closeMergedBead can remove the invocation directory.
	_ = os.Chdir(root)
	return result, nil
}

func finalizeGateRecord(item string) error {
	meta, err := completeGetMetadataFn(item)
	if err != nil {
		return err
	}
	gates, has, err := kernel.Decode[CompleteGates](meta, completeGatesKey)
	if err != nil || !has || gates.Finalized {
		return err
	}
	gates.Finalized = true
	return completeMergeMetadataFn(item, map[string]any{completeGatesKey: gates})
}
