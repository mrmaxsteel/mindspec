package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/phase"
)

func TestS135RefusalRecoveryOrphanSlot(t *testing.T) {
	t.Run("changed-before-publication", func(t *testing.T) {
		f, gate, head := kernelPanelFixtureIDs(t, false)
		kernelPanelAuthorise(f, gate, head, 1, 2)
		s135Runner(t, f)
		step := gate + ".r1.R1"
		f.Create(step, gate)
		gateID, stepID := f.ID(gate), f.ID(step)
		held, changed := false, false
		t.Cleanup(phase.SetOperationHookForTest(func(_ string, locked bool) { held = locked }))
		f.Fake.Hook = func(args []string) error {
			if held && !changed && len(args) > 1 && args[0] == "show" && args[1] == gateID {
				changed = true
				r := f.Fake.Records[stepID]
				r.Metadata["late_change"] = true
				f.Fake.Records[stepID] = r
			}
			return nil
		}
		writes := f.Fake.Writes
		_, err := kernelPanelCreate(t, f, "review", "--bead", f.Items[0], "--reuse-orphan-slots")
		if !changed || err == nil || !strings.Contains(err.Error(), "panel inputs changed before the write") {
			t.Fatalf("publication missed the changed slot: changed=%t err=%v", changed, err)
		}
		if f.Fake.Writes != writes {
			t.Fatal("reuse wrote after its input changed")
		}
		if _, has, err := kernel.Decode[kernel.RegistrationRecord](f.State().Records[gate].Metadata, kernel.KeyRegistration); err != nil || has {
			t.Fatalf("reuse published a changed slot: %t %v", has, err)
		}
	})
	for _, native := range []bool{false, true} {
		t.Run(fmt.Sprintf("native=%t", native), func(t *testing.T) {
			f, gate, head := kernelPanelFixtureIDs(t, native)
			kernelPanelAuthorise(f, gate, head, 1, 2)
			s135Runner(t, f)
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			step := gate + ".r1.R1"
			f.Create(step, gate)
			f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeyLease, kernel.LeaseRecord{Generation: 3, TokenHash: "old", SubmissionSHA256: "old-submission", Expires: kernel.Now().Add(time.Hour)})))
			before := kerneltest.Snapshot(t, f)
			_, err := kernelPanelCreate(t, f, "review", "--bead", f.Items[0])
			if err == nil || !strings.Contains(err.Error(), "slot "+step+" is open") {
				t.Fatalf("want orphan refusal: %v", err)
			}
			if kerneltest.Snapshot(t, f) != before {
				t.Fatal("orphan refusal wrote state")
			}
			_, line, ok := strings.Cut(err.Error(), "\nrecovery: ")
			if !ok || !strings.Contains(line, "--reuse-orphan-slots") {
				t.Fatalf("missing reuse command: %v", err)
			}
			if err := runRefusalRecovery(t, f, line); err != nil {
				t.Fatal(err)
			}
			state := f.State()
			reg, has, err := kernel.Decode[kernel.RegistrationRecord](state.Records[gate].Metadata, kernel.KeyRegistration)
			f.Must(err)
			if !has || reg.Round != 1 {
				t.Fatalf("recovery did not publish the panel: %+v", reg)
			}
			subject, _, err := kernel.Decode[kernel.Subject](state.Records[step].Metadata, kernel.KeySubject)
			f.Must(err)
			lease, _, err := kernel.Decode[kernel.LeaseRecord](state.Records[step].Metadata, kernel.KeyLease)
			f.Must(err)
			if subject.Commit != head || lease.Generation != 3 || lease.TokenHash != "" || lease.SubmissionSHA256 != "" {
				t.Fatalf("slot was not made ready: subject=%+v lease=%+v", subject, lease)
			}
			path, err := kernel.SlotVerdictPath(state, step)
			f.Must(err)
			if path == "" {
				t.Fatal("published slot has no verdict path")
			}
			next, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: step}, kernel.LeaseDeps{})
			f.Must(err)
			if next.Lease.Generation != 4 {
				t.Fatalf("new lease reused the old generation: %+v", next.Lease)
			}
			// A published round cannot be reused, even with the recovery option.
			before = kerneltest.Snapshot(t, f)
			_, err = kernelPanelCreate(t, f, "review", "--bead", f.Items[0], "--reuse-orphan-slots")
			if err == nil {
				t.Fatal("reused a published round")
			}
			if kerneltest.Snapshot(t, f) != before {
				t.Fatal("published round refusal wrote state")
			}
		})
	}
	for _, evidence := range []string{kernel.KeyRecord, kernel.KeyClose, kernel.KeyClosing, kernel.KeyPending, kernel.KeyLease} {
		t.Run("preserve/"+evidence, func(t *testing.T) {
			f, gate, head := kernelPanelFixtureIDs(t, false)
			kernelPanelAuthorise(f, gate, head, 1, 2)
			s135Runner(t, f)
			step := gate + ".r1.R1"
			f.Create(step, gate)
			f.Must(f.Store.WriteMetadata(step, kernel.Metadata(evidence, "invalid")))
			before := kerneltest.Snapshot(t, f)
			_, err := kernelPanelCreate(t, f, "review", "--bead", f.Items[0], "--reuse-orphan-slots")
			if err == nil {
				t.Fatal("reused a slot with stored evidence or a damaged lease")
			}
			if kerneltest.Snapshot(t, f) != before {
				t.Fatal("reuse refusal changed state")
			}
		})
	}
}
