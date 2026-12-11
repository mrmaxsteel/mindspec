package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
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
	lens := kernel.LensRecord{Step: round.Lens, Lenses: []kernel.SlotLens{{Slot: "R1", Lens: "check the first branch"}, {Slot: "R2", Lens: "check the second branch"}, {Slot: "R3", Lens: "must not become adversarial focus"}}}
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

func TestS135SubmitStoredGrowth(t *testing.T) {
	for _, route := range []string{"submit", "panel-submit"} {
		t.Run(route, func(t *testing.T) {
			f, gate, head := kernelPanelFixture(t)
			kernelPanelAuthorise(f, gate, head, 1, 2)
			out, err := kernelPanelCreate(t, f, "1")
			kernelPanelRequire(t, out, err)
			id := gate + ".r1.R1"
			lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
			f.Must(err)
			v := paneltest.Verdict("REQUEST_CHANGES")
			v.Slot, v.Round, v.ReviewedSHA, v.Model = "R1", 1, head, "test-model"
			v.ConcreteChangesRequired = []panel.ChangeRequired{{Text: "fix the failure", Basis: "traced"}}
			v.Rationale = strings.Repeat("/tmp/ ", 70000)
			raw := paneltest.Bytes(t, v)
			_, err = panel.ParseVerdictV2(raw)
			f.Must(err)
			want, _, err := panel.NormaliseVerdict(raw, nil)
			f.Must(err)
			if len(raw) >= panel.MaxVerdictBytes || len(want) <= panel.MaxVerdictBytes {
				t.Fatal("fixture does not cross the incoming limit")
			}
			dir := filepath.Join(f.SpecDir, "reviews", "1")
			file := filepath.Join(dir, "incoming.json")
			f.Must(os.WriteFile(file, raw, 0600))
			if route == "submit" {
				old := submitCommandStateFn
				submitCommandStateFn = func(_, _ string) (kernel.State, error) { return f.State(), nil }
				t.Cleanup(func() { submitCommandStateFn = old })
				out, err = kernelPanelRun(t, submitCmd, id, "--artifact", file, "--lease", lease.Token)
			} else {
				out, err = kernelPanelRun(t, panelSubmitCmd, "1", "--spec", f.SpecID, "--slot", "R1", "--round", "1", "--file", file, "--lease", lease.Token)
			}
			kernelPanelRequire(t, out, err)
			row := f.State().Records[id]
			receipt, has, err := kernel.Decode[kernel.Receipt](row.Metadata, kernel.KeyClose)
			f.Must(err)
			if row.Status != "closed" || !has {
				t.Fatal("submit did not close and receipt the slot")
			}
			stored, err := kernel.ReceiptBytes(row, receipt)
			f.Must(err)
			published, err := os.ReadFile(filepath.Join(dir, "R1-round-1.json"))
			f.Must(err)
			if !bytes.Equal(stored, want) || !bytes.Equal(published, stored) {
				t.Fatal("publish changed the normalised receipt bytes")
			}
			got, err := panel.ParseStoredVerdictV2(stored)
			f.Must(err)
			if got.Rationale != panel.RedactFindingPaths(v.Rationale) {
				t.Fatal("submit shortened blocking text")
			}
		})
	}
}
