package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/spf13/cobra"
)

var submitCommandStateFn = kernelCommandState

var submitCmd = &cobra.Command{SilenceUsage: true, Use: "submit <step-or-decision>", Short: "Submit evidence or answer a kernel decision", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
	cmd.SilenceErrors = false
	state, err := submitCommandStateFn("", args[0])
	if err != nil {
		return err
	}
	options := kernel.SubmitOptions{Step: args[0]}
	options.Token, err = submissionTokenInput(cmd)
	if err != nil {
		return err
	}
	options.Lease, err = leaseTokenInput(cmd)
	if err != nil {
		return err
	}
	leaseFile, _ := cmd.Flags().GetString("lease-file")
	if leaseFile != "" && options.Lease == "" {
		options.Lease = "<lease-file>"
	}
	options.Repair, _ = cmd.Flags().GetBool("repair")
	options.Reason, _ = cmd.Flags().GetString("reason")
	options.Record, _ = cmd.Flags().GetString("record")
	options.Artifact, _ = cmd.Flags().GetString("artifact")
	for _, path := range []*string{&options.Record, &options.Artifact} {
		if *path != "" && !filepath.IsAbs(*path) {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			// The kernel checks the supplied spelling before it cleans the path.
			*path = cwd + string(filepath.Separator) + *path
		}
	}
	options.Commit, _ = cmd.Flags().GetString("commit")
	options.Answer, _ = cmd.Flags().GetString("answer")
	out, err := kernel.Submit(state, options)
	if err != nil {
		return err
	}
	if err = json.NewEncoder(cmd.OutOrStdout()).Encode(out); err != nil {
		return err
	}
	if out.Status == "halted" {
		fresh, err := kernel.ReadState(state.Store, state.SpecID, state.SpecDir)
		if err != nil {
			return err
		}
		var halts []string
		for id, answer := range fresh.Answers() {
			if answer.Option == "halt" {
				halts = append(halts, id)
			}
		}
		sort.Strings(halts)
		message := "spec is halted"
		if len(halts) > 0 {
			message += " by " + termsafe.Escape(halts[0])
		}
		fmt.Fprintln(cmd.ErrOrStderr(), message+"\nrecovery: mindspec next-action")
		cmd.SilenceErrors = true
		return exitErr(4, fmt.Errorf("%s", message))
	}
	return nil
}}

func init() {
	submitCmd.Flags().String("lease", "", "Decision lease token, or - for stdin")
	submitCmd.Flags().String("lease-file", "", "Read a decision lease token from a file")
	submitCmd.Flags().String("token", "", "Read the submission token from stdin with -")
	submitCmd.Flags().String("record", "", "Record file outside this repository")
	submitCmd.Flags().String("artifact", "", "Artifact path. A review slot takes its attempt verdict file or a file in the registered panel directory of its gate (with no registered panel, a file in a worktree of this repository). Other steps take a file held by a commit.")
	submitCmd.Flags().String("commit", "", "Commit that holds the implementation or fix")
	submitCmd.Flags().String("answer", "", "Listed option for a decision")
	submitCmd.Flags().Bool("repair", false, "Receipt an unreceipted closed step with fitting evidence")
	submitCmd.Flags().String("reason", "", "Reason for repairing a closed step")
	submitCmd.MarkFlagsMutuallyExclusive("record", "artifact", "commit", "answer")
	rootCmd.AddCommand(submitCmd)
}

// panelOwnsSlotParent reports whether the registered panel reg holds the
// verdicts of slots under the gate record parent. A gate retry keeps the
// panel that is registered on an earlier attempt of the same gate, when the
// retry carries the registration of that panel slug.
func panelOwnsSlotParent(state kernel.State, reg panel.Registration, parent string) bool {
	gate := reg.Panel.KernelGate
	if state.Records[gate].ID == parent {
		return true
	}
	active := kernelPanelGate(state, reg.Panel)
	if active == gate || state.Records[active].ID != parent || gateBase(state, active) != gateBase(state, gate) {
		return false
	}
	registration, has, err := kernel.Decode[kernel.RegistrationRecord](state.Records[active].Metadata, kernel.KeyRegistration)
	return err == nil && has && registration.Slug == reg.Slug()
}
