package main

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/spf13/cobra"
)

var toolServerCmd = &cobra.Command{
	Use: "tool-server", Short: "Serve the result submission tool over stdio",
	Args: cobra.NoArgs, SilenceUsage: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		root, _ := cmd.Flags().GetString("root")
		raw, _ := cmd.Flags().GetString("target")
		server := panel.ToolServer{}
		if raw != "" {
			var target panel.ToolTarget
			if err := json.Unmarshal([]byte(raw), &target); err != nil {
				return checkoutFailure("invalid bound tool target", "use the attach arguments from the launcher")
			}
			server.Bound, server.Token = &target, os.Getenv(panel.ToolTokenVariable)
		}
		server.Backend = commandToolBackend{root: root}
		return server.Serve(cmd.InOrStdin(), cmd.OutOrStdout())
	},
}

func init() {
	toolServerCmd.Flags().String("root", "", "Repository root for result validation")
	toolServerCmd.Flags().String("target", "", "Host-bound submission target as JSON")
	rootCmd.AddCommand(toolServerCmd)
}

type commandToolBackend struct{ root string }

func (b commandToolBackend) SubmitSlot(t panel.ToolTarget, token string, payload json.RawMessage) (any, error) {
	backend := panel.SlotToolBackend{Resolve: func(p panel.Panel, slot panel.RosterSlot) (panel.SubmitResolution, error) {
		cfg, err := config.Load(b.root)
		if err != nil {
			return panel.SubmitResolution{}, err
		}
		resolved, err := resolveEffectivePanelSlot(cfg, t.Dir, p, slot)
		if err != nil {
			return resolved, err
		}
		beadID := ""
		if p.BeadID != nil {
			beadID = *p.BeadID
		}
		resolved.Landed, err = landedBindingFor(checkoutReadMetadataFn, beadID, filepath.Base(t.Dir), p.Round)
		return resolved, err
	}}
	return backend.SubmitSlot(t, token, payload)
}
func (b commandToolBackend) SubmitStep(t panel.ToolTarget, token string, payload json.RawMessage) (any, error) {
	return (panel.SlotToolBackend{}).SubmitStep(t, token, payload)
}
