package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	states, _, err := probeKernelStates(root, spec, targetArgument(targets))
	return states, err
}

func targetArgument(targets []string) string {
	if len(targets) > 0 && idvalidate.BeadID(targets[0]) == nil {
		return targets[0]
	}
	return ""
}

// probeKernelStates uses one discovery snapshot for all non-closed epics.
func probeKernelStates(root, spec, target string) ([]kernel.State, bool, error) {
	store := kernel.NewStore(root, "", nil)
	cwd, err := os.Getwd()
	if err != nil {
		return nil, false, err
	}
	spec, err = kernel.ResolveScope(store, cwd, spec, target)
	if err != nil && strings.HasPrefix(err.Error(), "target has no spec epic\n") {
		return nil, false, nil
	}
	discovery := err != nil && target == "" && strings.Contains(err.Error(), "select a spec outside a spec worktree")
	if err != nil && !discovery && !errors.Is(err, phase.ErrNoSpecID) {
		return nil, false, err
	}
	if errors.Is(err, phase.ErrNoSpecID) {
		epic, readErr := store.ReadKey(store.Epic)
		if readErr != nil {
			return nil, false, readErr
		}
		enrolled, readErr := store.EpicWitness(*epic, "")
		if readErr != nil || !enrolled {
			return nil, false, readErr
		}
		return nil, false, err
	}
	var rows []kernel.Record
	if discovery {
		rows, err = store.Discover()
	} else {
		rows, err = store.All()
	}
	if err != nil {
		return nil, discovery, err
	}
	if store.Spec == "" && store.Epic != "" {
		epic, e := store.ReadKey(store.Epic)
		if e != nil {
			return nil, false, e
		}
		rows = append(rows, *epic)
	}
	var states []kernel.State
	for _, r := range rows {
		if r.Type != "epic" || discovery && r.Status == "closed" || store.Epic != "" && r.ID != store.Epic {
			continue
		}
		id, e := phase.ResolveSpec(phase.EpicInfo{ID: r.ID, Title: r.Title, Metadata: r.Metadata})
		if e != nil {
			enrolled, _ := kernel.EnrolmentWitness(r, rows, "")
			if !enrolled {
				continue
			}
			return nil, discovery, e
		}
		if spec != "" && id != spec {
			continue
		}
		dir, e := workspace.SpecDir(root, id)
		if e != nil {
			return nil, discovery, e
		}
		if discovery {
			enrolled, e := kernel.EnrolmentWitness(r, rows, dir)
			if e != nil {
				return nil, true, e
			}
			if enrolled {
				states = append(states, kernel.State{Enrolled: true})
			}
			continue
		}
		candidate := *store
		candidate.Epic = r.ID
		state, e := kernel.ReadState(&candidate, id, dir)
		if e != nil {
			return nil, discovery, e
		}
		if state.Enrolled {
			states = append(states, state)
		}
	}
	if discovery && len(states) > 0 {
		return nil, true, termsafe.NewFailure("select a spec outside a spec worktree", "rerun with --spec <id>")
	}
	return states, discovery, nil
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
