package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/guard"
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
	slug := "p'quoted"
	read := func(id string) (map[string]interface{}, error) {
		if id != item {
			t.Fatalf("re-read the wrong item: %s", id)
		}
		reads++
		return map[string]interface{}{"mindspec_landed_review_panel": binding}, nil
	}
	resolved, err := resolvePanelLanding(panel.SubmitResolution{}, panel.Panel{BeadID: &item}, slug, 1, read)
	if err != nil || resolved.Landed || resolved.Recheck == nil || reads != 1 {
		t.Fatalf("landing snapshot: %+v, reads=%d, error=%v", resolved, reads, err)
	}
	binding = slug + "@r1"
	err = resolved.Recheck()
	if err == nil || !strings.Contains(err.Error(), "landing state changed") || reads != 2 {
		t.Fatalf("landing re-read did not refuse a concurrent landing: %v", err)
	}
	_, recovery, found := strings.Cut(err.Error(), "\nrecovery: ")
	if want := `mindspec panel create 'p'\''quoted' --round 2`; !found || recovery != want {
		t.Fatalf("wrong landing recovery: %q", recovery)
	}
	if matches := guard.FindFloorMatches(recovery); len(matches) != 0 {
		t.Fatalf("landing recovery matches the destructive floor: %+v", matches)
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
			target := panel.SubmitTarget{Dir: dir, Slot: "R1", Round: 1, Token: paneltest.Dispatch(t, dir, "R1", id, lease.Lease.Generation)}
			old := v
			old.Rationale += "old publication"
			_, err = panel.Submit(target, paneltest.Bytes(t, old), paneltest.Resolve)
			f.Must(err)
			target.Token = paneltest.Dispatch(t, dir, "R1", id, lease.Lease.Generation)
			target.AfterAppend = func() error { return errors.New("injected append failure") }
			_, err = panel.Submit(target, raw, paneltest.Resolve)
			if err == nil || !strings.Contains(err.Error(), "injected append failure") {
				t.Fatalf("append seam did not fail: %v", err)
			}
			bad := v
			bad.Slot, bad.Rationale = "R2", strings.Repeat("x", 2*panel.MaxVerdictBytes)
			f.Must(os.WriteFile(filepath.Join(dir, "R2-round-1.json"), paneltest.Bytes(t, bad), 0600))
			if route == "submit" {
				old := submitCommandStateFn
				submitCommandStateFn = func(_, _ string) (kernel.State, error) { return f.State(), nil }
				t.Cleanup(func() { submitCommandStateFn = old })
				out, err = s135RunInput(t, submitCmd, target.Token+"\n", id, "--artifact", file, "--token", "-")
			} else {
				out, err = s135RunInput(t, panelSubmitCmd, target.Token+"\n", "1", "--spec", f.SpecID, "--slot", "R1", "--round", "1", "--file", file, "--token", "-")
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

func TestS135Schema1VerbIdentity(t *testing.T) {
	f := paneltest.NewLegacy(t)
	payload := panel.FindingVerdict{Verdict: panel.VerdictRequestChanges, Rationale: "check /tmp/private/proof.txt"}
	for _, slot := range []string{"R1", "R2"} {
		v := panel.FindingVerdict{Verdict: panel.VerdictApprove}
		if slot == "R1" {
			v = payload
		}
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.Dir, slot+"-round-1.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	v, err := panel.ReadFindingVerdict(f.Dir, "R1", 1)
	if err != nil {
		t.Fatal(err)
	}
	minted, err := pickFinding(v, "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := panel.Tally(f.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Complete() || res.PassRule(true) {
		t.Fatal("fixture must have an unresolved finding")
	}
	res.Panel.Refutations = []panel.Refutation{{Slot: "R1", Round: 1, Finding: minted.ID, FindingSHA256: minted.SHA256}}
	if !res.PassRule(true) {
		t.Fatal("verb-minted refutation did not discharge the schema-1 path finding")
	}
	res.Panel.Refutations[0].FindingSHA256 = strings.Repeat("0", 64)
	if res.PassRule(true) {
		t.Fatal("a changed identity discharged the finding")
	}
	res.Panel.Refutations = nil
	res.Panel.Deferrals = []panel.Deferral{{Slot: "R1", Round: 1, Finding: minted.ID, FindingSHA256: minted.SHA256, FindingText: minted.Text, Bead: "follow-up", By: "operator", CreatedAt: paneltest.CreatedAt}}
	if len(res.EffectiveDeferrals()) != 1 || !res.PassRule(true) {
		t.Fatal("verb-minted deferral did not discharge the schema-1 path finding")
	}
}
