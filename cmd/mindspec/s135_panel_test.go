package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
)

func TestS135PanelSchemaDropRule(t *testing.T) {
	out, err := kernelPanelRun(t, panelSchemaCmd)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]struct {
			Items struct {
				Properties map[string]struct {
					Description string `json:"description"`
				} `json:"properties"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(out), &schema); err != nil {
		t.Fatal(err)
	}
	rule := schema.Properties["concrete_changes_required"].Items.Properties["command"].Description
	for _, word := range []string{"drops command", "traced", "warns", "field path"} {
		if !strings.Contains(rule, word) {
			t.Fatalf("panel schema omits %q from the command drop rule: %s", word, rule)
		}
	}
}

func TestS135SubmitSHAResolver(t *testing.T) {
	f, _, head := kernelPanelFixture(t)
	cfg, err := config.Load(f.Root)
	f.Must(err)
	effective, err := resolveEffectivePanelSlot(cfg, f.Root, panel.Panel{Round: 1}, panel.RosterSlot{Slot: "R1", Family: "harness", Model: "test-model"})
	f.Must(err)
	if effective.ResolveSHA == nil {
		t.Fatal("slot resolver has no commit resolver")
	}
	full, err := effective.ResolveSHA(head[:7])
	f.Must(err)
	if full != head {
		t.Fatalf("slot resolver returned %s, want %s", full, head)
	}
}

func TestS135SubmitLandingRecheck(t *testing.T) {
	item, binding, reads := "work-item", "", 0
	read := func(id string) (map[string]interface{}, error) {
		if id != item {
			t.Fatalf("re-read the wrong item: %s", id)
		}
		reads++
		return map[string]interface{}{"mindspec_landed_review_panel": binding}, nil
	}
	resolved, err := resolvePanelLanding(panel.SubmitResolution{}, panel.Panel{BeadID: &item}, "p", 1, read)
	if err != nil || resolved.Landed || resolved.Recheck == nil || reads != 1 {
		t.Fatalf("landing snapshot: %+v, reads=%d, error=%v", resolved, reads, err)
	}
	binding = "p@r1"
	if err := resolved.Recheck(); err == nil || !strings.Contains(err.Error(), "landing state changed") || reads != 2 {
		t.Fatalf("landing re-read did not refuse a concurrent landing: %v", err)
	}
}

func TestS135RosterFocusFromLens(t *testing.T) {
	f, gate, head := kernelPanelFixture(t)
	rebindWrite(t, f.Root, ".mindspec/config.yaml", "panel:\n  reviewers:\n    - family: harness\n      model: test-model\n      lens: test-lens\n      count: 2\n    - family: harness\n      model: test-model\n      lens: adversarial\n      count: 1\n")
	config.ResetCache()
	kernelPanelAuthorise(f, gate, head, 1, 3)
	round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
	f.Must(err)
	lens := kernel.LensRecord{Step: round.Lens, Lenses: []kernel.SlotLens{{Slot: "R1", Lens: "check the first branch"}, {Slot: "R2", Lens: "check the second branch"}}}
	kerneltest.Lens(f, gate, lens)
	// The newest attempt is not the attempt this round names.
	other := lens
	other.Step += ".a2"
	other.Lenses = []kernel.SlotLens{{Slot: "R1", Lens: "wrong focus"}}
	f.Create(other.Step, gate)
	data, err := json.Marshal(other)
	f.Must(err)
	f.Must(f.Store.WriteMetadata(other.Step, kernel.Metadata(kernel.KeyRecord, string(data))))
	f.Must(f.Store.SetStatusIf(other.Step, "open", "closed"))
	out, err := kernelPanelCreate(t, f, "1")
	kernelPanelRequire(t, out, err)
	data, err = os.ReadFile(filepath.Join(f.SpecDir, "reviews", "1", panel.FileName))
	f.Must(err)
	var snapshot panel.Panel
	f.Must(json.Unmarshal(data, &snapshot))
	if len(snapshot.Roster) != 3 {
		t.Fatalf("wrong roster: %+v", snapshot.Roster)
	}
	want := map[string]string{"R1": lens.Lenses[0].Lens, "R2": lens.Lenses[1].Lens}
	for _, slot := range snapshot.Roster {
		if slot.Lens == "adversarial" {
			if slot.Focus != "" {
				t.Fatal("adversarial slot has focus")
			}
			continue
		}
		if slot.Focus == "" || slot.Focus != want[slot.Slot] {
			t.Fatalf("%s focus %q does not match the named lens record", slot.Slot, slot.Focus)
		}
	}
}
