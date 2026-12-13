package main

import (
	"fmt"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/spf13/cobra"
)

var repairLensCmd = &cobra.Command{
	Use:   "lens <step> --reason <text>",
	Short: "Reopen a closed lens step that no panel round has used",
	Long: `Reopen a closed, unused lens step and record the reason and prior record digest.
Take a new lease before submitting the corrected record. A used lens stays closed.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		state, err := kernelCommandState("", args[0])
		if err != nil {
			return err
		}
		reason, _ := cmd.Flags().GetString("reason")
		if err := kernel.RepairLens(state, args[0], reason); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Lens step reopened. Take a new lease and submit the corrected record.")
		return nil
	},
}

func init() {
	repairLensCmd.Flags().String("reason", "", "Reason for replacing the unused lens record")
	repairCmd.AddCommand(repairLensCmd)
}
