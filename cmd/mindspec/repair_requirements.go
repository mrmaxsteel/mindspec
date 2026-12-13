package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/mrmaxsteel/mindspec/internal/bead"
	"github.com/mrmaxsteel/mindspec/internal/contextpack"
	"github.com/mrmaxsteel/mindspec/internal/guard"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate/idrender"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
	"github.com/spf13/cobra"
)

var repairRequirementsRunBD = bead.RunBDAt

var repairRequirementsCmd = &cobra.Command{
	Use:   "requirements-digest <spec-id>",
	Short: "Refresh the requirements digest of each open work item",
	Args:  cobra.ExactArgs(1),
	RunE:  repairRequirementsRunE,
}

func init() { repairCmd.AddCommand(repairRequirementsCmd) }

type requirementsBead struct {
	ID       string         `json:"id"`
	Parent   string         `json:"parent"`
	Type     string         `json:"issue_type"`
	Status   string         `json:"status"`
	Design   string         `json:"design"`
	Metadata map[string]any `json:"metadata"`
}

func repairRequirementsRunE(cmd *cobra.Command, args []string) error {
	specID := args[0]
	if err := idvalidate.SpecID(specID); err != nil {
		return err
	}
	root, err := repairFindRootFn()
	if err != nil {
		return err
	}
	specDir, err := workspace.SpecDir(root, specID)
	if err != nil {
		return err
	}
	tree := workspace.TreeRootForSpecDir(specDir)
	if tree == "" {
		tree = root
	}
	path, err := filepath.Rel(tree, filepath.Join(specDir, "spec.md"))
	if err != nil {
		return err
	}
	requirements, err := contextpack.RequirementsAtTip(root, specID, filepath.ToSlash(path))
	if err != nil {
		return err
	}
	data, err := repairRequirementsRunBD(root, "list", "--label", "spec:"+specID, "--all", "--json", "-n", "0")
	if err != nil {
		return err
	}
	var records []requirementsBead
	if err := json.Unmarshal(data, &records); err != nil {
		return err
	}
	epic := ""
	for _, r := range records {
		if r.Type == "epic" && r.Metadata["spec_id"] == specID {
			epic = r.ID
			break
		}
	}
	if epic == "" {
		return guard.NewFailure("no epic found for spec "+idrender.Spec(specID), "mindspec spec approve "+idrender.Spec(specID)+" for an unapproved spec; for a spec started by an older release, finish the spec with the release that started it")
	}
	var open []requirementsBead
	for _, r := range records {
		if r.Parent == epic && r.Type == "task" && r.Status != "closed" {
			if err := idvalidate.BeadID(r.ID); err != nil {
				return err
			}
			open = append(open, r)
		}
	}
	count := 0
	err = phase.WithPhaseLock(root, func() error {
		// Check all targets before the first write. A closed target stays unchanged.
		var fresh []requirementsBead
		for _, r := range open {
			data, err := repairRequirementsRunBD(root, "show", r.ID, "--json")
			if err != nil {
				return err
			}
			var rows []requirementsBead
			if err := json.Unmarshal(data, &rows); err != nil {
				return err
			}
			if len(rows) != 1 || rows[0].ID != r.ID || rows[0].Parent != epic || rows[0].Type != "task" {
				return fmt.Errorf("work-item identity changed during repair")
			}
			if rows[0].Status != "closed" {
				fresh = append(fresh, rows[0])
			}
		}
		for _, r := range fresh {
			design := contextpack.RefreshRequirementsDesign(specDir, requirements, r.Design)
			if _, err := repairRequirementsRunBD(root, "update", r.ID, "--design", design); err != nil {
				return err
			}
			count++
		}
		return nil
	})
	if err != nil {
		return guard.NewFailure("cannot refresh requirements digests: "+termsafe.Escape(err.Error()), "restore tracker access and run mindspec repair requirements-digest "+idrender.Spec(specID))
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Requirements digest refreshed for %d open work items.\n", count)
	return nil
}
