package phase

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/mrmaxsteel/mindspec/internal/frontmatter"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kernelid"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
	"gopkg.in/yaml.v3"
)

// lifecycleChildrenWithCache selects recorded work and kernel identities once enrolled.
// The legacy type rule remains in DerivePhaseFromChildren for older approvals.
func lifecycleChildrenWithCache(c *Cache, epicID string, children []ChildInfo) ([]ChildInfo, error) {
	epic, err := c.FindEpic(epicID)
	if err != nil {
		return nil, err
	}
	if epic == nil {
		return children, nil
	}
	w := kernelid.Witnesses{Epic: epicID}
	_, w.RunPresent = epic.Metadata["mindspec_run"]
	recorded := map[string]bool{}
	var links []struct {
		ID string `json:"id"`
	}
	if raw, ok := epic.Metadata["mindspec_links"]; ok {
		data, err := json.Marshal(raw)
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &links); err != nil {
			return nil, err
		}
		for _, link := range links {
			recorded[link.ID] = true
		}
	}
	root, err := c.repositoryRoot()
	if err != nil {
		return nil, err
	}
	// Optional files that cannot prove enrollment are not witnesses.
	if specID, err := ResolveSpec(*epic); err == nil {
		if dir, err := workspace.SpecDir(root, specID); err == nil {
			w.Orchestrated, _ = kernelid.PanelOrchestrated(dir)
			if len(recorded) == 0 {
				data, err := os.ReadFile(filepath.Join(dir, "plan.md"))
				if err == nil {
					var plan struct {
						IDs []string `yaml:"bead_ids"`
					}
					parts, _, _ := frontmatter.Parse(data)
					if err = yaml.Unmarshal(parts, &plan); err == nil {
						for _, id := range plan.IDs {
							recorded[id] = true
						}
					}
				}
			}
		}
	}
	addWitnesses := func(items []ChildInfo) {
		for _, child := range items {
			w.IDs = append(w.IDs, child.ID)
			if key, ok := child.Metadata["mindspec_key"].(string); ok {
				w.Keys = append(w.Keys, key)
			}
		}
	}
	addWitnesses(children)
	enrolled, _ := kernelid.Enrolled(w)
	if !enrolled {
		// A labelled epic has a complete scoped view. Older epics need
		// bounded child reads to find closed or retyped nested witnesses.
		slug, err := ResolveSpec(*epic)
		if err != nil {
			return children, nil
		}
		records, err := c.allRecords(slug)
		if err != nil {
			return nil, err
		}
		labelled := false
		for _, r := range records {
			labelled = labelled || r.ID == epicID
		}
		if !labelled {
			pending, seen := append([]ChildInfo{}, children...), map[string]bool{epicID: true}
			for i := 0; i < len(pending); i++ {
				id := pending[i].ID
				if seen[id] || pending[i].Parent == "" {
					continue
				}
				seen[id] = true
				nested, err := c.GetChildren(id)
				if err != nil {
					return nil, err
				}
				pending = append(pending, nested...)
			}
			records = pending
		}
		addWitnesses(records)
		enrolled, _ = kernelid.Enrolled(w)
	}
	if !enrolled {
		return children, nil
	}
	candidates := append([]ChildInfo{}, children...)
	// Include nested kernel steps so a leased actor advances the phase.
	queried := map[string]bool{}
	for i := 0; i < len(candidates); i++ {
		child := candidates[i]
		key, _ := child.Metadata["mindspec_key"].(string)
		if queried[child.ID] || !(recorded[child.ID] || kernelid.UnderEpic(child.ID, epicID) || kernelid.UnderEpic(key, epicID)) {
			continue
		}
		queried[child.ID] = true
		nested, err := c.GetChildren(child.ID)
		if err != nil {
			return nil, err
		}
		for _, item := range nested {
			if !queried[item.ID] {
				candidates = append(candidates, item)
			}
		}
	}
	selected := []ChildInfo{}
	for _, child := range candidates {
		key, _ := child.Metadata["mindspec_key"].(string)
		if finalGateRecord(key, epicID) || finalGateRecord(child.ID, epicID) {
			// The final gate and its steps are review work after every
			// bead of the plan, not beads of the plan. They stay
			// enrollment witnesses but do not count in the derived phase.
			continue
		}
		if recorded[child.ID] || kernelid.UnderEpic(child.ID, epicID) || kernelid.UnderEpic(key, epicID) {
			child.IssueType = "task"
			selected = append(selected, child)
		}
	}
	return selected, nil
}

// finalGateRecord reports whether id is the final gate of the epic or a step
// of that gate.
func finalGateRecord(id, epicID string) bool {
	t, err := kernelid.Parse(id)
	return err == nil && t.Epic == epicID && t.WorkItem == "" && t.Gate == epicID+".final"
}
