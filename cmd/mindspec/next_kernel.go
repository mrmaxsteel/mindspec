package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate/idrender"
	"github.com/mrmaxsteel/mindspec/internal/next"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
	"github.com/spf13/cobra"
)

var nextKernelStatesFn = readNextKernelStates
var nextKernelOrphansFn = checkUnmergedBeads

func readNextKernelStates(root, spec string, targets ...string) ([]kernel.State, error) {
	if _, err := os.Stat(filepath.Join(root, ".beads")); os.IsNotExist(err) && os.Getenv("BEADS_DIR") == "" {
		return nil, nil
	}
	store := kernel.NewStore(root, "", nil)
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	target := ""
	if len(targets) > 0 && idvalidate.BeadID(targets[0]) == nil {
		target = targets[0]
	}
	spec, err = kernel.ResolveScope(store, cwd, spec, target)
	if err != nil && strings.HasPrefix(err.Error(), "target has no spec epic\n") {
		return nil, nil
	}
	if err != nil && spec == "" && target == "" && strings.Contains(err.Error(), "select a spec outside a spec worktree") {
		ids, listErr := kernelProbeSpecs(root)
		if listErr != nil {
			return nil, listErr
		}
		var states []kernel.State
		for _, id := range ids {
			found, readErr := readNextKernelStates(root, id)
			if readErr != nil {
				fmt.Fprintf(os.Stderr, "warning: cannot read spec %s: %s\n", idrender.Spec(id), termsafe.Escape(readErr.Error()))
				continue
			}
			for _, state := range found {
				if state.Records[state.Epic].Status != "closed" {
					states = append(states, state)
				}
			}
		}
		return states, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := store.All()
	if err != nil {
		return nil, err
	}
	var states []kernel.State
	for _, r := range rows {
		if r.Type != "epic" || (spec == "" && r.Status == "closed") {
			continue
		}
		id, err := phase.ResolveSpec(phase.EpicInfo{ID: r.ID, Title: r.Title, Metadata: r.Metadata})
		if err != nil || (spec != "" && id != spec && !strings.HasPrefix(id, spec+"-")) {
			continue
		}
		dir, err := workspace.SpecDir(root, id)
		if err != nil {
			return nil, err
		}
		store.Epic = r.ID
		s, err := kernel.ReadState(store, id, dir)
		if err != nil {
			if spec != "" {
				return nil, err
			}
			fmt.Fprintf(os.Stderr, "warning: cannot read spec %s: %s\n", idrender.Spec(id), termsafe.Escape(err.Error()))
			continue
		}
		if s.Enrolled {
			states = append(states, s)
		}
	}
	return states, nil
}

func runKernelNext(cmd *cobra.Command, root, spec, name string, pick int, signals []string, flagGiven bool, evidence string) (bool, error) {
	states, err := nextKernelStatesFn(root, spec, name)
	if err != nil {
		return true, err
	}
	var candidates []kernel.State
	var halted []error
	for _, s := range states {
		matches := name == ""
		n, _ := strconv.Atoi(name)
		for i, item := range s.Items {
			matches = matches || name == item || strings.HasSuffix(item, "-"+name) || n == i+1
		}
		if !matches {
			continue
		}
		if s.Halted() && spec == "" && name == "" {
			halted = append(halted, kernel.CheckHalt(s))
			continue
		}
		candidates = append(candidates, s)
	}
	if len(candidates) == 0 {
		if len(halted) > 0 {
			return true, errors.Join(halted...)
		}
		return false, nil
	}
	if len(candidates) != 1 {
		return true, fmt.Errorf("select one active spec\nrecovery: mindspec next --spec <spec>")
	}
	s := candidates[0]
	if err := kernel.CheckHalt(s); err != nil {
		return true, err
	}
	if err := nextKernelOrphansFn(s.SpecID); err != nil {
		return true, err
	}
	var items []string
	for _, item := range s.Items {
		if s.Records[item].Status != "closed" {
			items = append(items, item)
		}
	}
	selected := ""
	waiting := ""
	if name != "" {
		n, _ := strconv.Atoi(name)
		for i, item := range s.Items {
			if name == item || strings.HasSuffix(item, "-"+name) || n == i+1 {
				selected = item
				break
			}
		}
	} else {
		for _, item := range items {
			step := kernel.ImplementationStep(s, item)
			if step != "" && s.Records[step].Status != "closed" {
				lease, _, err := kernel.CurrentLease(s, s.Records[step])
				if err != nil {
					return true, err
				}
				if lease.TokenHash != "" && lease.Expires.After(s.At) {
					if waiting == "" {
						waiting = item
					}
					continue
				}
				if kernel.CheckWorkItem(s, step) != nil {
					continue
				}
				selected = item
				break
			}
		}
		if pick > 0 && pick <= len(items) {
			selected = items[pick-1]
		} else if pick > len(items) {
			return true, fmt.Errorf("pick %d out of range", pick)
		}
	}
	if selected == "" && waiting != "" {
		selected = waiting
	}
	if selected == "" {
		return true, fmt.Errorf("no implementation is ready\nrecovery: mindspec next-action %s --apply; to select another spec, run mindspec next <id> or mindspec next --spec <spec>", idrender.Spec(s.SpecID))
	}
	dirt, ignored, err := next.CheckDirtyTreeProportional(root, root, s.SpecID)
	if err != nil {
		return true, err
	}
	if len(dirt) > 0 {
		return true, next.DirtyTreeFailure(root, dirt, "")
	}
	if len(ignored) > 0 {
		fmt.Fprintln(cmd.ErrOrStderr(), next.IgnoredDirtNotice(ignored))
	}
	step := kernel.ImplementationStep(s, selected)
	if step == "" {
		if _, err := kernel.NextAction(s, true); err != nil {
			return true, err
		}
		s, err = kernel.ReadState(s.Store, s.SpecID, s.SpecDir)
		if err != nil {
			return true, err
		}
		step = kernel.ImplementationStep(s, selected)
	}
	if step == "" {
		return true, fmt.Errorf("implementation is blocked\nrecovery: mindspec next-action %s", idrender.Spec(s.SpecID))
	}
	if err := liveLeaseRefusal(s, step); err != nil {
		return true, err
	}
	gate, err := nextGateReadinessFn(root, selected, next.GateOptions{ScopeSpec: s.SpecID, NamedSignals: signals, FlagGiven: flagGiven, EvidencePath: evidence})
	if err != nil {
		return true, err
	}
	if len(gate.FailingSignals) > 0 {
		if err := next.RecordReadinessOverride(selected, gate); err != nil {
			return true, err
		}
	}
	result, err := kernel.Lease(s, kernel.LeaseOptions{Step: step}, kernel.LeaseDeps{EnsureWorktree: func(root, item, spec string) (string, error) {
		return nextEnsureWorktreeFn(root, item, spec, newExecutor(root))
	}})
	if err != nil {
		return true, err
	}
	for _, warning := range result.Warnings {
		fmt.Fprintln(cmd.ErrOrStderr(), warning)
	}
	if result.Worktree != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "worktree %s\n", termsafe.Escape(result.Worktree))
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "generation %d\n%s\n", result.Lease.Generation, result.Token)
	return true, err
}

// liveLeaseRefusal refuses next for a step with a live lease, before any
// readiness marker is written. A takeover alone issues a new live lease, so
// next would refuse again. The recovery releases the lease first, with the
// token that the holder has or that a takeover prints, so a rerun of the same
// next command takes the lease.
func liveLeaseRefusal(s kernel.State, step string) error {
	r := s.Records[step]
	if r.Status == "closed" {
		return nil
	}
	lease, _, err := kernel.CurrentLease(s, r)
	if err != nil {
		return err
	}
	if lease.TokenHash == "" || !lease.Expires.After(s.At) {
		return nil
	}
	key := r.Key()
	return termsafe.NewFailure("step has a live lease: "+key,
		"mindspec lease --release <token> "+key+", then run this mindspec next command again; without the token, run mindspec lease --take "+key+" --reason <text> first and release with the token it prints")
}

// kernelProbeSpecs keeps legacy discovery available without an unscoped store list.
func kernelProbeSpecs(root string) ([]string, error) {
	out, err := exec.Command("git", "-C", root, "for-each-ref", "--format=%(refname:strip=3)", "refs/heads/spec/").Output()
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(out))
	entries, err := os.ReadDir(workspace.SpecsDir(root))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() && idvalidate.SpecID(entry.Name()) == nil {
			ids = append(ids, entry.Name())
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}
