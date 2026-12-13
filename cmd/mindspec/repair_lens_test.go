package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
)

func TestS135RepairLens(t *testing.T) {
	t.Run("binary", func(t *testing.T) {
		bin := buildMindspecBinary(t)
		f, gate, head := kernelPanelFixtureIDs(t, false)
		kernelPanelAuthorise(f, gate, head, 1, 2)
		round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
		f.Must(err)
		path := actorCmdStore(t, f)
		out, code := actorCmdRun(t, f, bin, "repair", "lens", round.Lens, "--reason", "Correct the focus")
		if code != 0 || actorCmdRead(t, path, round.Lens).Status != "open" {
			t.Fatalf("repair exit %d: %s", code, out)
		}
		out, code = actorCmdRun(t, f, bin, "lease", round.Lens)
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if code != 0 || len(lines) != 3 {
			t.Fatalf("lease exit %d: %s", code, out)
		}
		token := lines[2]
		file := s135RecordFile(t, f, kernel.LensRecord{Step: round.Lens, Lenses: []kernel.SlotLens{{Slot: "R1", Lens: "Check paths"}, {Slot: "R2", Lens: "Check tests"}}})
		out, code = actorCmdRun(t, f, bin, "submit", round.Lens, "--token", token, "--record", file)
		if code != 0 {
			t.Fatalf("submit exit %d: %s", code, out)
		}
		out, code = actorCmdRun(t, f, bin, "panel", "create", "review", "--spec", f.SpecID, "--bead", f.Items[0])
		if code != 0 {
			t.Fatalf("panel create exit %d: %s", code, out)
		}
		before, err := os.ReadFile(path)
		f.Must(err)
		out, code = actorCmdRun(t, f, bin, "repair", "lens", round.Lens, "--reason", "Replace a used lens")
		if code == 0 || !strings.Contains(out, "used by a panel round") || actorCmdRead(t, path, round.Lens).Status != "closed" {
			t.Fatalf("used lens exit %d: %s", code, out)
		}
		after, err := os.ReadFile(path)
		f.Must(err)
		if string(before) != string(after) {
			t.Fatal("used refusal wrote the serialized store")
		}
	})
	for _, native := range []bool{false, true} {
		t.Run(fmt.Sprintf("native=%t", native), func(t *testing.T) {
			f, gate, head := kernelPanelFixtureIDs(t, native)
			kernelPanelAuthorise(f, gate, head, 1, 2)
			s135Runner(t, f)
			round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
			f.Must(err)
			id := round.Lens
			prior, _, err := kernel.Decode[string](f.State().Records[id].Metadata, kernel.KeyRecord)
			f.Must(err)
			out, err := kernelPanelRun(t, repairLensCmd, id, "--reason", "Correct the focus")
			if err != nil {
				t.Fatalf("%s %v", out, err)
			}
			row := f.State().Records[id]
			history, _, err := kernel.Decode[[]kernel.LensRepair](row.Metadata, kernel.KeyLensRepairs)
			f.Must(err)
			if row.Status != "open" || len(history) != 1 || history[0].Reason != "Correct the focus" || history[0].PriorRecordSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(prior))) {
				t.Fatal("repair lost audit or did not reopen")
			}
			lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
			f.Must(err)
			corrected := strings.ReplaceAll(prior, "Review test-lens.", "Check repository relative paths.")
			path, err := f.RecordFile([]byte(corrected))
			f.Must(err)
			out, err = kernelPanelRun(t, submitCmd, id, "--token", lease.SubmissionToken, "--record", path)
			if err != nil {
				t.Fatalf("resubmit: %s %v", out, err)
			}
			out, err = kernelPanelCreate(t, f, "review", "--bead", f.Items[0])
			if err != nil {
				t.Fatalf("panel create: %s %v", out, err)
			}
			res, err := panel.RoundSchema(f.SpecDir + "/reviews/review")
			f.Must(err)
			if res.Lens != id {
				t.Fatalf("round did not pin lens: %+v", res)
			}
			before := kerneltest.Snapshot(t, f)
			_, err = kernelPanelRun(t, repairLensCmd, id, "--reason", "Replace a used lens")
			if err == nil || !strings.Contains(err.Error(), "used by a panel round") {
				t.Fatalf("used lens accepted: %v", err)
			}
			if kerneltest.Snapshot(t, f) != before || f.State().Records[id].Status != "closed" {
				t.Fatal("used refusal changed state")
			}
		})
	}
}
