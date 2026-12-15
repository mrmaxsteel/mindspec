package kernel_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
)

func TestS135RepairLens(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	t.Run("ledger-after-state-read-before-lock", func(t *testing.T) {
		f, id, lease, data := recordFixture(t, "lens")
		_, err := submitActor(t, f, kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Record: recordFile(t, data)})
		f.Must(err)
		gate := f.Items[0] + ".review"
		round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
		f.Must(err)
		// Stage a ledger-only publication, with no gate registration to expose
		// its use through the store check. Publish it at the lock boundary.
		event := panel.RoundRecord{Record: panel.RecordRound, Spec: f.SpecID, Panel: "late-review", Round: round.Round, Lens: id,
			ReviewedHeadSHA: round.Subject, SubjectDigest: "subject-digest", Target: "bead/" + f.Items[0], Gate: "bead", BeadID: &f.Items[0],
			Roster:            []panel.RosterSlot{{Slot: "R1", Family: "harness", Model: "test-model", Lens: "review"}, {Slot: "R2", Family: "harness", Model: "test-model", Lens: "review"}},
			ExpectedReviewers: 2, Telemetry: "required", CreatedAt: kernel.Now().UTC().Format("2006-01-02T15:04:05Z07:00")}
		raw, err := json.Marshal(event)
		f.Must(err)
		staged := filepath.Join(t.TempDir(), "late-review")
		f.Must(panel.AppendRecords(staged, raw))
		dir := filepath.Join(f.SpecDir, "reviews", "late-review")
		f.Must(os.MkdirAll(filepath.Dir(dir), 0o755))
		stale := f.State()
		before := kerneltest.Snapshot(t, f)
		published := false
		t.Cleanup(phase.SetAcquireAttemptHookForTest(func() {
			if !published {
				published = true
				f.Must(os.Rename(staged, dir))
			}
		}))
		err = kernel.RepairLens(stale, id, "Correct the focus")
		if !published || err == nil || !strings.Contains(err.Error(), "used by a panel round") {
			t.Fatalf("late ledger did not block repair: published=%t err=%v", published, err)
		}
		if kerneltest.Snapshot(t, f) != before {
			t.Fatal("late ledger refusal changed the store")
		}
		got := f.State().Records[id]
		if got.Status != "closed" || got.Metadata[kernel.KeyRecord] != data {
			t.Fatal("late ledger refusal lost the lens evidence")
		}
	})
	t.Run("fence-after-write-failure", func(t *testing.T) {
		f, id, lease, data := recordFixture(t, "lens")
		_, err := submitActor(t, f, kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Record: recordFile(t, data)})
		f.Must(err)
		f.Fake.FailWrite = f.Fake.Writes + 2
		if err := kernel.RepairLens(f.State(), id, "Correct the focus"); err == nil {
			t.Fatal("step write did not fail")
		}
		f.Fake.FailWrite = 0
		if f.State().Records[id].Status != "closed" {
			t.Fatal("failed step write reopened the lens")
		}
		prior := kernel.NewStore(f.Root, f.Epic, f.Fake.Run)
		_, err = kernel.ReadState(prior, f.SpecID, f.SpecDir)
		f.Must(err)
		f.Must(kernel.RepairLens(f.State(), id, "Correct the focus"))
		row := f.State().Records[id]
		history, _, err := kernel.Decode[[]kernel.LensRepair](row.Metadata, kernel.KeyLensRepairs)
		f.Must(err)
		if row.Status != "open" || len(history) != 1 || history[0].Reason != "Correct the focus" || history[0].PriorRecordSHA256 != digest(data) {
			t.Fatalf("repair retry did not converge to one audit entry: row=%+v history=%+v", row, history)
		}
		err = phase.WithPhaseLock(f.Root, func() error { return prior.CheckUnchanged(f.Items[0] + ".review") })
		if err == nil {
			t.Fatal("a repair retry reused the gate revision after a failed step write")
		}
	})
	t.Run("lock-scope", func(t *testing.T) {
		f, id, lease, data := recordFixture(t, "lens")
		_, err := submitActor(t, f, kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Record: recordFile(t, data)})
		f.Must(err)
		// A command starts with its own store, without a cached metadata directory.
		store := kernel.NewStore(f.Root, f.Epic, f.Fake.Run)
		s, err := kernel.ReadState(store, f.SpecID, f.SpecDir)
		f.Must(err)
		writes, git := 0, 0
		restore := phase.SetOperationHookForTest(func(event string, held bool) {
			if event == "git" {
				git++
				if held {
					t.Error("repair ran Git under the phase lock")
				}
			}
			if event == "bd:update" {
				writes++
				if !held {
					t.Error("repair wrote outside the phase lock")
				}
			}
		})
		defer restore()
		f.Must(kernel.RepairLens(s, id, "Correct the focus"))
		if git == 0 || writes == 0 {
			t.Fatal("lock-scope fixture did not observe Git and writes")
		}
	})
	t.Run("registration-after-state-read", func(t *testing.T) {
		f, id, lease, data := recordFixture(t, "lens")
		_, err := submitActor(t, f, kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Record: recordFile(t, data)})
		f.Must(err)
		gate := f.Items[0] + ".review"
		round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
		f.Must(err)
		round.Lens = id
		f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, round)))
		stale := f.State()
		kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "late-review", Round: 1, Subject: round.Subject, Slots: []string{"R1", "R2"}})
		before, err := json.Marshal(f.Fake.Records)
		f.Must(err)
		err = kernel.RepairLens(stale, id, "Correct the focus")
		if err == nil || !strings.Contains(err.Error(), "used by a panel round") {
			t.Fatalf("stale state missed the registered round: %v", err)
		}
		after, err := json.Marshal(f.Fake.Records)
		f.Must(err)
		if string(before) != string(after) {
			t.Fatal("late registration refusal wrote the store")
		}
	})
	t.Run("registration-after-state-read-with-panel-moved", func(t *testing.T) {
		f, id, lease, data := recordFixture(t, "lens")
		_, err := submitActor(t, f, kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Record: recordFile(t, data)})
		f.Must(err)
		gate := f.Items[0] + ".review"
		round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
		f.Must(err)
		round.Lens = id
		f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, round)))
		stale := f.State()
		kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "late-review", Round: round.Round, Subject: round.Subject, Slots: []string{"R1", "R2"}})
		f.Must(os.Rename(filepath.Join(f.SpecDir, "reviews", "late-review"), filepath.Join(t.TempDir(), "moved")))
		before, err := json.Marshal(f.Fake.Records)
		f.Must(err)
		err = kernel.RepairLens(stale, id, "Replace focus")
		if err == nil || !strings.Contains(err.Error(), "used by a panel round") {
			t.Fatalf("stale state missed the stored registration: %v", err)
		}
		after, e := json.Marshal(f.Fake.Records)
		f.Must(e)
		r := f.State().Records[id]
		if string(before) != string(after) || r.Status != "closed" || r.Metadata[kernel.KeyRecord] != data {
			t.Fatal("refusal reopened the step or lost its record")
		}
	})

	for _, shape := range []string{"ledger-without-lens", "panel-moved", "superseded-round", "successor-gate", "missing-round", "damaged-round", "damaged-registration", "zero-registration", "future-registration"} {
		t.Run(shape, func(t *testing.T) {
			f, id, lease, data := recordFixture(t, "lens")
			_, err := submitActor(t, f, kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Record: recordFile(t, data)})
			f.Must(err)
			gate := f.Items[0] + ".review"
			round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
			f.Must(err)
			round.Lens = id
			f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, round)))
			kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "review", Round: round.Round, Subject: round.Subject, Slots: []string{"R1", "R2"}})
			dir := filepath.Join(f.SpecDir, "reviews", "review")
			if shape == "ledger-without-lens" {
				path := filepath.Join(dir, "dispositions.jsonl")
				data, err := os.ReadFile(path)
				f.Must(err)
				without := strings.Replace(string(data), `"lens":"`+id+`",`, "", 1)
				if without == string(data) {
					t.Fatal("fixture has no lens field")
				}
				f.Must(os.WriteFile(path, []byte(without), 0o644))
			} else {
				f.Must(os.Rename(dir, filepath.Join(t.TempDir(), "moved")))
			}
			switch shape {
			case "superseded-round":
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, kernel.GateRound{Round: round.Round + 1, Subject: round.Subject, Lens: "other", Prior: &round})))
			case "successor-gate":
				successor := gate + ".a2"
				f.Create(successor, f.Items[0])
				f.Must(f.Store.WriteMetadata(successor, map[string]any{kernel.KeyRound: round, kernel.KeyRegistration: kernel.RegistrationRecord{Round: round.Round}}))
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, kernel.GateRound{Round: round.Round + 1})))
				delete(f.Fake.Records[f.ID(gate)].Metadata, kernel.KeyRegistration)
			case "missing-round":
				delete(f.Fake.Records[f.ID(gate)].Metadata, kernel.KeyRound)
			case "damaged-round":
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, "invalid")))
			case "damaged-registration":
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRegistration, "invalid")))
			case "zero-registration":
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRegistration, kernel.RegistrationRecord{})))
			case "future-registration":
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRegistration, kernel.RegistrationRecord{Round: round.Round + 1})))
			}
			before, err := json.Marshal(f.Fake.Records)
			f.Must(err)
			err = kernel.RepairLens(f.State(), id, "Replace focus")
			if err == nil {
				t.Fatal("used lens or unreadable use evidence was accepted")
			}
			if shape != "damaged-round" && shape != "missing-round" && shape != "damaged-registration" && shape != "zero-registration" && shape != "future-registration" && !strings.Contains(err.Error(), "used by a panel round") {
				t.Fatalf("wrong refusal: %v", err)
			}
			after, e := json.Marshal(f.Fake.Records)
			f.Must(e)
			r := f.State().Records[id]
			if string(before) != string(after) || r.Status != "closed" || r.Metadata[kernel.KeyRecord] != data {
				t.Fatal("refusal changed the store, reopened the step, or lost its record")
			}
		})
	}

	// Published registration numbers survive the depth-one Prior history and
	// remain available when old panel files have moved.
	for _, current := range []int{3, 4} {
		for _, shape := range []string{"ledger-without-lens", "panel-moved"} {
			t.Run(fmt.Sprintf("round-%d/%s", current, shape), func(t *testing.T) {
				f, id, lease, data := recordFixture(t, "lens")
				_, err := submitActor(t, f, kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Record: recordFile(t, data)})
				f.Must(err)
				gate := f.Items[0] + ".review"
				round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
				f.Must(err)
				round.Lens = id
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, round)))
				kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "review", Round: 1, Subject: round.Subject, Slots: []string{"R1", "R2"}})
				dir := filepath.Join(f.SpecDir, "reviews", "review")
				if shape == "panel-moved" {
					f.Must(os.Rename(dir, filepath.Join(t.TempDir(), "moved")))
				} else {
					path := filepath.Join(dir, "dispositions.jsonl")
					raw, err := os.ReadFile(path)
					f.Must(err)
					without := strings.Replace(string(raw), `"lens":"`+id+`",`, "", 1)
					if without == string(raw) {
						t.Fatal("fixture has no lens field")
					}
					f.Must(os.WriteFile(path, []byte(without), 0o644))
				}
				prior := kernel.GateRound{Round: current - 1, Subject: round.Subject, Lens: fmt.Sprintf("%s.r%d.lens", gate, current-1)}
				pending := kernel.GateRound{Round: current, Subject: round.Subject, Lens: fmt.Sprintf("%s.r%d.lens", gate, current), Prior: &prior}
				f.Must(f.Store.WriteMetadata(gate, map[string]any{kernel.KeyRound: pending, kernel.KeyRegistration: kernel.RegistrationRecord{Slug: "review", Round: current - 1, Subject: round.Subject, Slots: []string{"R1", "R2"}}}))
				before, err := json.Marshal(f.Fake.Records)
				f.Must(err)
				err = kernel.RepairLens(f.State(), id, "Replace focus")
				if err == nil || !strings.Contains(err.Error(), "used by a panel round") {
					t.Fatalf("used round-one lens accepted: %v", err)
				}
				after, err := json.Marshal(f.Fake.Records)
				f.Must(err)
				r := f.State().Records[id]
				if string(before) != string(after) || r.Status != "closed" || r.Metadata[kernel.KeyRecord] != data {
					t.Fatal("refusal changed the store, reopened the step, or lost its record")
				}
			})
		}
	}

	t.Run("pending-next-round-is-unused", func(t *testing.T) {
		f, used, lease, data := recordFixture(t, "lens")
		_, err := submitActor(t, f, kernel.SubmitOptions{Step: used, Token: lease.SubmissionToken, Record: recordFile(t, data)})
		f.Must(err)
		gate := f.Items[0] + ".review"
		round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
		f.Must(err)
		kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "review", Round: 1, Subject: round.Subject, Slots: []string{"R1", "R2"}})
		f.Must(os.Rename(filepath.Join(f.SpecDir, "reviews", "review"), filepath.Join(t.TempDir(), "moved")))
		id := gate + ".r3.lens"
		f.Create(id, gate)
		record := strings.ReplaceAll(data, used, id)
		f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyRecord, record)))
		kerneltest.Repaired(f, id, kernel.Receipt{Kind: "passed", RecordSHA256: digest(record)})
		f.Must(f.Store.SetStatusIf(id, "open", "closed"))
		round.Round, round.Lens, round.Prior = 3, id, nil
		f.Must(f.Store.WriteMetadata(gate, map[string]any{kernel.KeyRound: round, kernel.KeyRegistration: kernel.RegistrationRecord{Round: 2}}))
		f.Must(kernel.RepairLens(f.State(), id, "Correct the pending lens"))
		if r := f.State().Records[id]; r.Status != "open" || r.Metadata[kernel.KeyRecord] != nil {
			t.Fatalf("unregistered next-round lens stayed closed: %+v", r)
		}
	})

	t.Run("invalidates-prepared-panel", func(t *testing.T) {
		f, id, lease, data := recordFixture(t, "lens")
		_, err := submitActor(t, f, kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Record: recordFile(t, data)})
		f.Must(err)
		prior := kernel.NewStore(f.Root, f.Epic, f.Fake.Run)
		_, err = kernel.ReadState(prior, f.SpecID, f.SpecDir)
		f.Must(err)
		f.Must(kernel.RepairLens(f.State(), id, "Correct the focus"))
		err = phase.WithPhaseLock(f.Root, func() error { return prior.CheckUnchanged(f.Items[0] + ".review") })
		if err == nil {
			t.Fatal("a panel prepared before repair can still publish the old lens")
		}
	})
	for _, used := range []bool{false, true} {
		name := "unused"
		if used {
			name = "used"
		}
		t.Run(name, func(t *testing.T) {
			f, id, lease, data := recordFixture(t, "lens")
			reducerGit(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], "HEAD")
			_, err := submitActor(t, f, kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Record: recordFile(t, data)})
			f.Must(err)
			gate := f.Items[0] + ".review"
			round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
			f.Must(err)
			round.Lens = id
			f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, round)))
			if used {
				kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "review", Round: 1, Subject: round.Subject, Slots: []string{"R1", "R2"}})
			}
			before, err := json.Marshal(f.Fake.Records)
			f.Must(err)
			err = kernel.RepairLens(f.State(), id, "Replace an invalid focus")
			if used {
				if err == nil || !strings.Contains(err.Error(), "used by a panel round") {
					t.Fatalf("used lens accepted: %v", err)
				}
				after, e := json.Marshal(f.Fake.Records)
				f.Must(e)
				if string(before) != string(after) || f.State().Records[id].Status != "closed" {
					t.Fatal("used refusal changed the store")
				}
				return
			}
			f.Must(err)
			r := f.State().Records[id]
			history, _, err := kernel.Decode[[]kernel.LensRepair](r.Metadata, kernel.KeyLensRepairs)
			f.Must(err)
			if r.Status != "open" || len(history) != 1 || history[0].Reason != "Replace an invalid focus" || history[0].PriorRecordSHA256 != digest(data) {
				t.Fatalf("repair lost audit: %+v %+v", r, history)
			}
			for _, key := range []string{kernel.KeyRecord, kernel.KeyClose, kernel.KeyClosing, kernel.KeyPending} {
				// The store merges updates, so a removed key is written as null.
				if value, has := r.Metadata[key]; has && value != nil {
					t.Fatalf("repair kept %s", key)
				}
			}
			next, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
			f.Must(err)
			if next.Lease.Generation <= lease.Lease.Generation {
				t.Fatal("repair reused a lease generation")
			}
			corrected := strings.Replace(data, "inspect paths", "inspect relative paths", 1)
			_, err = submitActor(t, f, kernel.SubmitOptions{Step: id, Token: next.SubmissionToken, Record: recordFile(t, corrected)})
			f.Must(err)
			f.Must(kernel.CheckRoundLens(f.State(), round))
			if f.State().Records[id].Metadata[kernel.KeyRecord] != corrected {
				t.Fatal("corrected record was not stored")
			}
		})
	}
	for _, row := range []string{"empty-reason", "open", "wrong-kind", "missing-record", "write-failure", "stale-target"} {
		t.Run(row, func(t *testing.T) {
			f, id, lease, data := recordFixture(t, "lens")
			reducerGit(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], "HEAD")
			_, err := submitActor(t, f, kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Record: recordFile(t, data)})
			f.Must(err)
			reason := "Correct the lens"
			switch row {
			case "empty-reason":
				reason = " "
			case "open":
				r := f.Fake.Records[f.ID(id)]
				r.Status = "open"
				f.Fake.Records[r.ID] = r
			case "wrong-kind":
				id = f.Items[0] + ".review"
			case "missing-record":
				r := f.Fake.Records[f.ID(id)]
				delete(r.Metadata, kernel.KeyRecord)
				f.Fake.Records[r.ID] = r
			case "write-failure":
				f.Fake.FailWrite = f.Fake.Writes + 1
			}
			s := f.State()
			if row == "stale-target" {
				r := f.Fake.Records[f.ID(id)]
				r.Metadata = map[string]any{"changed": true}
				f.Fake.Records[r.ID] = r
			}
			before, err := json.Marshal(f.Fake.Records)
			f.Must(err)
			err = kernel.RepairLens(s, id, reason)
			if err == nil {
				t.Fatal("negative case passed")
			}
			after, e := json.Marshal(f.Fake.Records)
			f.Must(e)
			if string(before) != string(after) {
				t.Fatal("refused repair changed the store")
			}
		})
	}
}
