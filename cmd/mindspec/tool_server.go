package main

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
	"github.com/spf13/cobra"
)

var toolServerCmd = &cobra.Command{
	Use: "tool-server", Short: "Run the result submission tool over stdio",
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
	root := b.root
	if root == "" {
		var err error
		root, err = workspace.FindRoot(t.Dir)
		if err != nil {
			return nil, err
		}
	}
	reg := panel.Registration{Dir: t.Dir}
	registration, err := os.ReadFile(filepath.Join(t.Dir, panel.FileName))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(registration, &reg.Panel); err != nil {
		return nil, err
	}
	if reg.Panel.KernelGate != "" {
		state, err := panelKernelStateFn(root, reg.Panel.Spec)
		if err != nil {
			return nil, err
		}
		if state == nil {
			return nil, checkoutFailure("slot has no kernel state", "run mindspec next-action")
		}
		step, err := kernelSlotStep(*state, reg.Panel, t.Slot)
		if err != nil {
			return nil, err
		}
		if _, err := kernel.Submit(*state, kernel.SubmitOptions{Step: step, Token: token, Payload: payload, Target: &t}); err != nil {
			return nil, err
		}
		latest, err := panel.LatestSubmissions(reg.Dir, t.Round)
		return latest[t.Slot], err
	}
	backend := panel.SlotToolBackend{Resolve: func(p panel.Panel, slot panel.RosterSlot) (panel.SubmitResolution, error) {
		cfg, err := config.Load(root)
		if err != nil {
			return panel.SubmitResolution{}, err
		}
		resolved, err := resolveEffectivePanelSlot(cfg, t.Dir, p, slot)
		if err != nil {
			return resolved, err
		}
		return resolvePanelLanding(resolved, p, filepath.Base(t.Dir), p.Round, checkoutReadMetadataFn)
	}}
	return backend.SubmitSlot(t, token, payload)
}
func (b commandToolBackend) SubmitStep(t panel.ToolTarget, token string, payload json.RawMessage) (any, error) {
	read := func() (kernel.State, error) { return kernelCommandState("", t.Step) }
	if b.root != "" {
		read = func() (kernel.State, error) { return kernelCommandStateAt(b.root, b.root, "", t.Step) }
	}
	state, err := read()
	if err != nil {
		return nil, err
	}
	if _, err := kernel.StepToolSubmit(state, t, token, payload); err != nil {
		return nil, err
	}
	record, err := state.Store.Lookup(t.Step)
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, checkoutFailure("step is absent", "run mindspec next-action")
	}
	receipt, _, err := kernel.Decode[kernel.Receipt](record.Metadata, kernel.KeyClose)
	return receipt, err
}
