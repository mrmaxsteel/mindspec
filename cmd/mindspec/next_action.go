package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
	"github.com/spf13/cobra"
)

var nextActionCmd = &cobra.Command{
	SilenceUsage: true,
	Use:          "next-action [spec]", Short: "Show the next kernel actions", Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceErrors = false
		spec, _ := cmd.Flags().GetString("spec")
		if len(args) > 0 {
			spec = args[0]
		}
		state, err := kernelCommandState(spec, "")
		if err != nil {
			return err
		}
		apply, _ := cmd.Flags().GetBool("apply")
		out, err := kernel.NextAction(state, apply)
		if err != nil {
			return err
		}
		if err := json.NewEncoder(cmd.OutOrStdout()).Encode(out); err != nil {
			return err
		}
		if code := kernel.OutputExitCode(out); code != 0 {
			cmd.SilenceErrors = true
			return exitErr(code, fmt.Errorf("next action: %s", out.Status))
		}
		return nil
	},
}

// kernelStoreRunner is nil in production. Tests supply the local recording store.
var kernelStoreRunner kernel.Runner

func init() {
	nextActionCmd.Flags().String("spec", "", "Select a local spec branch")
	nextActionCmd.Flags().Bool("apply", false, "Apply one reduction under the phase lock")
	nextActionCmd.Flags().Bool("json", false, "Print JSON (the default output format)")
	rootCmd.AddCommand(nextActionCmd)
}

// kernelFindRoot is a test seam for root discovery failures.
var kernelFindRoot = workspace.FindRoot

// kernelCommandState resolves an epic without migration or lifecycle writes.
func kernelCommandState(spec, target string) (kernel.State, error) {
	root, err := kernelFindRoot(".")
	if err != nil {
		return kernel.State{}, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return kernel.State{}, err
	}
	return kernelCommandStateAt(root, cwd, spec, target)
}

// kernelCommandStateAt keeps a host-bound server independent of its working directory.
func kernelCommandStateAt(root, cwd, spec, target string) (kernel.State, error) {
	store := kernel.NewStore(root, "", kernelStoreRunner)
	var err error
	spec, err = kernel.ResolveScope(store, cwd, spec, target)
	if err != nil {
		return kernel.State{}, err
	}
	records, err := store.All()
	if err != nil {
		return kernel.State{}, termsafe.NewWrappedFailure(err, "read store: "+err.Error(), "mindspec state show")
	}
	var candidates []kernel.Record
	for _, r := range records {
		if r.Type != "epic" || (store.Epic != "" && r.ID != store.Epic) {
			continue
		}
		id, err := phase.ResolveSpec(phase.EpicInfo{ID: r.ID, Title: r.Title, Metadata: r.Metadata})
		if err == nil && id == spec {
			candidates = append(candidates, r)
		}
	}
	if len(candidates) == 0 {
		return kernel.State{}, kernel.NoEpicFailure(store)
	}
	if len(candidates) != 1 {
		return kernel.State{}, termsafe.NewFailure("select one spec epic", "rerun with --spec <id>")
	}
	epic := candidates[0]
	dir, err := workspace.SpecDir(root, spec)
	if err != nil {
		return kernel.State{}, err
	}
	store.Epic = epic.ID
	state, err := kernel.ReadState(store, spec, dir)
	if err != nil {
		var failure *termsafe.Failure
		if errors.As(err, &failure) {
			return state, termsafe.PrefixFailure(err, "read kernel state: ")
		}
		return state, termsafe.NewWrappedFailure(err, "read kernel state: "+err.Error(), "restore the spec metadata from a valid backup, then run mindspec next-action --spec "+shellQuoteTarget(spec))
	}
	return state, nil
}
