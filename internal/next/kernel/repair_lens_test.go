package kernel_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/phase"
)

func TestS135RepairLens(t *testing.T) {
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
				if _, has := r.Metadata[key]; has {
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
