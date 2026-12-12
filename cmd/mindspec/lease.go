package main

import (
	"encoding/json"
	"fmt"
	"github.com/mrmaxsteel/mindspec/internal/next"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kernelid"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/panellaunch"
	"github.com/spf13/cobra"
	"os"
	"strings"
)

var leaseCmd = &cobra.Command{Use: "lease <step>", Short: "Lease a kernel actor step", Args: cobra.RangeArgs(1, 2), SilenceUsage: true, RunE: func(cmd *cobra.Command, args []string) error {
	step := args[0]
	legacy := ""
	if len(args) == 2 {
		legacy = args[1]
		parts := strings.SplitN(args[0], ".", 2)
		_, secondStepErr := kernelid.Parse(args[1])
		if secondStepErr == nil || (len(parts) == 2 && len(parts[1]) == 64) {
			step, legacy = args[1], args[0]
		}
	}
	state, err := kernelCommandState("", step)
	if err != nil {
		return err
	}
	options := kernel.LeaseOptions{Step: step}
	options.Renew, _ = cmd.Flags().GetString("renew")
	options.Release, _ = cmd.Flags().GetString("release")
	options.Take, _ = cmd.Flags().GetBool("take")
	options.Reason, _ = cmd.Flags().GetString("reason")
	options.ToolBinding, _ = cmd.Flags().GetString("tool-binding")
	if len(args) == 2 {
		if options.Renew != "<lease>" && options.Release != "<lease>" {
			return fmt.Errorf("accepts one step argument")
		}
		if cmd.Flags().Changed("lease") || cmd.Flags().Changed("lease-file") {
			return fmt.Errorf("use one lease input")
		}
		if options.Renew == "<lease>" {
			options.Renew = legacy
		} else {
			options.Release = legacy
		}
	}
	if options.Renew != "" || options.Release != "" {
		token, err := leaseTokenInput(cmd)
		if err != nil {
			return err
		}
		if token != "" {
			if options.Renew != "" {
				options.Renew = token
			} else {
				options.Release = token
			}
		} else if options.Renew == "<lease>" || options.Release == "<lease>" {
			return checkoutFailure("a lease input is required", "use --lease - or --lease-file with --renew or --release")
		}
	}
	result, err := kernel.Lease(state, options, kernel.LeaseDeps{EnsureWorktree: func(root, item, spec string) (string, error) {
		return next.EnsureWorktree(root, item, spec, newExecutor(root))
	}})
	if err != nil {
		return err
	}
	for _, warning := range result.Warnings {
		fmt.Fprintln(cmd.ErrOrStderr(), warning)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "generation %d\n", result.Lease.Generation)
	if err == nil && result.Token != "" {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), result.Token)
	}
	if err == nil && result.SubmissionToken != "" {
		_, err = fmt.Fprintln(cmd.OutOrStdout(), result.SubmissionToken)
	}
	if err == nil && options.ToolBinding != "" {
		executable, e := os.Executable()
		if e != nil {
			return e
		}
		actor, lookupErr := state.Store.Lookup(options.Step)
		if lookupErr != nil {
			return lookupErr
		}
		target := panel.ToolTarget{Kind: "step", Step: actor.Key(), Spec: state.SpecID, Generation: result.Lease.Generation}
		raw, _ := json.Marshal(map[string]any{"command": executable, "args": []string{"tool-server", "--root", state.Root, "--target", mustToolTarget(target)}, "env_vars": []string{panel.ToolTokenVariable}})
		fmt.Fprintln(cmd.OutOrStdout(), string(raw))
		for _, entry := range panellaunch.CodexAttach(executable, state.Root, target) {
			fmt.Fprintln(cmd.OutOrStdout(), entry)
		}
	}
	return err
}}

func init() {
	leaseCmd.Flags().String("renew", "", "Renew with the current lease token")
	leaseCmd.Flags().String("release", "", "Release the current lease")
	leaseCmd.Flags().Lookup("renew").NoOptDefVal = "<lease>"
	leaseCmd.Flags().Lookup("release").NoOptDefVal = "<lease>"
	leaseCmd.Flags().String("lease", "", "Lease token, or - for stdin")
	leaseCmd.Flags().String("lease-file", "", "Read the lease token from a file")
	leaseCmd.Flags().String("tool-binding", "", "Runner family for a bound submission tool")
	leaseCmd.Flags().Bool("take", false, "Revoke the current lease and issue a new generation")
	leaseCmd.Flags().String("reason", "", "Reason for taking the lease")
	leaseCmd.MarkFlagsMutuallyExclusive("renew", "release", "take")
	rootCmd.AddCommand(leaseCmd)
}

func mustToolTarget(target panel.ToolTarget) string {
	raw, _ := json.Marshal(target)
	return string(raw)
}
