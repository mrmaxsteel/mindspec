package kernel_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kernelid"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

// subjectMove is a bead whose registered round 4 fails its completion check.
// The fix of round 5 also fails its check, so a fix of round 6 moves the
// authorized subject again.
type subjectMove struct {
	f                *kerneltest.Fixture
	gate, fix5, fix6 string
	c5, c6           string
	lens5            string
}

func newSubjectMove(t *testing.T) *subjectMove {
	t.Helper()
	f, impl, commit := s135Completion(t, "note.txt")
	m := &subjectMove{f: f, gate: f.Items[0] + ".review"}
	round := tallyRound(t, f, m.gate)
	round.Round, round.Slots, round.Lens = 4, nil, ""
	reg := kernel.RegistrationRecord{Slug: "review", Round: 4, Subject: commit}
	for i := 1; i <= round.SlotCount; i++ {
		round.Slots = append(round.Slots, fmt.Sprintf("%s.r4.R%d", m.gate, i))
		reg.Slots = append(reg.Slots, fmt.Sprintf("R%d", i))
	}
	kerneltest.Authorise(f, m.gate, round)
	kerneltest.Register(f, m.gate, reg)
	f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "update the content", nil }
	_, err := kernel.NextAction(f.State(), true)
	f.Must(err)
	m.fix5 = s135CheckRecord(t, f, impl).Fix
	if m.fix5 != m.gate+".r5.fix" {
		t.Fatalf("completion fix is %s", m.fix5)
	}
	lease := leaseActor(t, f, m.fix5, kernel.LeaseDeps{})
	m.c5 = actorCommit(t, f, "fixed.txt", "fixed\n", "bead/"+f.Items[0])
	_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: m.fix5, Token: lease.SubmissionToken, Commit: m.c5})
	f.Must(err)
	// The submit pass authorizes round 5 before its check runs, so the lens
	// of round 5 is issued on the unchecked commit.
	if r := tallyRound(t, f, m.gate); r.Round != 5 || r.Subject != m.c5 || r.Lens == "" {
		t.Fatalf("round 5 was not authorized on the fix commit: %+v", r)
	}
	m.lens5 = tallyRound(t, f, m.gate).Lens
	_, err = kernel.NextAction(f.State(), true)
	f.Must(err)
	m.fix6 = s135CheckRecord(t, f, m.fix5).Fix
	if m.fix6 != m.gate+".r6.fix" {
		t.Fatalf("second completion fix is %s", m.fix6)
	}
	return m
}

// staleRetry seeds the retry that a failed receipt check of the round 5 fix
// opened. It carries the old subject, as a retry made by the kernel does.
func (m *subjectMove) staleRetry(t *testing.T) string {
	t.Helper()
	tuple, err := kernelid.Parse(m.fix5)
	m.f.Must(err)
	tuple.Attempt++
	id, err := kernelid.Format(tuple)
	m.f.Must(err)
	prior := actorRecord(t, m.f, m.fix5)
	m.f.Create(id, m.gate)
	metadata := kernel.Metadata(kernel.KeyFrom, kernel.From(m.fix5))
	for _, key := range []string{kernel.KeySubject, kernel.KeyReproduced} {
		if value, ok := prior.Metadata[key]; ok {
			metadata[key] = value
		}
	}
	m.f.Must(m.f.Store.WriteMetadata(id, metadata))
	return id
}

// passLens closes the lens of round 5 passed, as an operator does while the
// gate waits on the fix of round 6.
func (m *subjectMove) passLens(t *testing.T) {
	t.Helper()
	lease := leaseActor(t, m.f, m.lens5, kernel.LeaseDeps{})
	_, err := submitLens(t, m.f, m.lens5, lease, lensRecordFor(t, m.f, m.gate, m.lens5, "Review"), nil)
	m.f.Must(err)
	if actorRecord(t, m.f, m.lens5).Status != "closed" {
		t.Fatal("lens of round 5 did not close")
	}
}

func (m *subjectMove) submitFix6(t *testing.T) {
	t.Helper()
	lease := leaseActor(t, m.f, m.fix6, kernel.LeaseDeps{})
	m.c6 = actorCommit(t, m.f, "fixed2.txt", "fixed\n", "bead/"+m.f.Items[0])
	_, err := kernel.Submit(m.f.State(), kernel.SubmitOptions{Step: m.fix6, Token: lease.SubmissionToken, Commit: m.c6})
	m.f.Must(err)
	m.f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "", nil }
}

// converged checks that round 6 is authorized on the head of the fix of round
// 6, that its lens is the only listed step, and that panel create is not run.
func (m *subjectMove) converged(t *testing.T, out kernel.Output, retry string) {
	t.Helper()
	round := tallyRound(t, m.f, m.gate)
	if round.Round != 6 || round.Subject != m.c6 {
		t.Fatalf("round did not move to the fix head: round=%d subject=%s want %s", round.Round, round.Subject, m.c6)
	}
	lens := actorRecord(t, m.f, round.Lens)
	tuple, _, err := lens.Tuple()
	m.f.Must(err)
	subject, _, err := kernel.Decode[kernel.Subject](lens.Metadata, kernel.KeySubject)
	m.f.Must(err)
	if tuple.Round != 6 || lens.Status != "open" || subject.Commit != m.c6 {
		t.Fatalf("lens of round 6 is not open on the fix head: %s %s %s", round.Lens, lens.Status, subject.Commit)
	}
	if len(out.Actions) != 1 || out.Actions[0].Step != round.Lens || out.Actions[0].Subject.Commit != m.c6 {
		t.Fatalf("next-action does not list only the new lens: %+v", out.Actions)
	}
	for _, run := range out.Run {
		if len(run.Argv) > 1 && run.Argv[1] == "panel" {
			t.Fatalf("panel create offered before the new lens passed: %v", run.Argv)
		}
	}
	if retry != "" {
		r := actorRecord(t, m.f, retry)
		receipt, _, err := kernel.Decode[kernel.Receipt](r.Metadata, kernel.KeyClose)
		m.f.Must(err)
		if r.Status != "closed" || receipt.Kind != "superseded" {
			t.Fatalf("stale retry %s is not superseded: %s %+v", retry, r.Status, receipt)
		}
	}
}

func TestCompletionFixMovesLensSubject(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}
	t.Run("stale-retry-and-open-lens", func(t *testing.T) {
		m := newSubjectMove(t)
		retry := m.staleRetry(t)
		// The open retry must not hold the gate, and the held round must not
		// start a panel on the old subject.
		out, err := kernel.NextAction(m.f.State(), true)
		m.f.Must(err)
		for _, run := range out.Run {
			if len(run.Argv) > 1 && run.Argv[1] == "panel" {
				t.Fatalf("panel create offered while the fix of round 6 is open: %v", run.Argv)
			}
		}
		if actorRecord(t, m.f, retry).Status != "closed" {
			t.Fatal("stale retry stays open beside the fix of round 6")
		}
		m.submitFix6(t)
		out, err = kernel.NextAction(m.f.State(), true)
		m.f.Must(err)
		m.converged(t, out, retry)
		if r := actorRecord(t, m.f, m.lens5); r.Status != "closed" {
			t.Fatalf("open lens of round 5 was not retired: %s", r.Status)
		}
	})
	t.Run("passed-unused-lens-stays-closed", func(t *testing.T) {
		m := newSubjectMove(t)
		m.passLens(t)
		before, _, err := kernel.Decode[kernel.Receipt](actorRecord(t, m.f, m.lens5).Metadata, kernel.KeyClose)
		m.f.Must(err)
		out, err := kernel.NextAction(m.f.State(), true)
		m.f.Must(err)
		for _, run := range out.Run {
			if len(run.Argv) > 1 && run.Argv[1] == "panel" {
				t.Fatalf("panel create offered for a lens whose subject failed its check: %v", run.Argv)
			}
		}
		m.submitFix6(t)
		out, err = kernel.NextAction(m.f.State(), true)
		m.f.Must(err)
		m.converged(t, out, "")
		r := actorRecord(t, m.f, m.lens5)
		after, _, err := kernel.Decode[kernel.Receipt](r.Metadata, kernel.KeyClose)
		m.f.Must(err)
		if r.Status != "closed" || !reflect.DeepEqual(after, before) {
			t.Fatalf("closed lens of round 5 changed: %s %+v", r.Status, after)
		}
	})
}

// TestCompletionFixStuckLensRecovers starts from the state an earlier binary
// left: round 5 still names the old subject, its lens was reopened by a lens
// repair whose removed keys the store kept, a stale retry of the round 5 fix
// is open, and the fix of round 6 passed its check on a newer head.
func TestCompletionFixStuckLensRecovers(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}
	m := newSubjectMove(t)
	m.passLens(t)
	stuck := actorRecord(t, m.f, m.gate).Metadata[kernel.KeyRound]
	m.submitFix6(t)
	// Put the gate back on round 5 and remove the lens of round 6, as the
	// earlier binary never opened them.
	round := tallyRound(t, m.f, m.gate)
	if round.Round == 6 {
		delete(m.f.Fake.Records, m.f.ID(round.Lens))
	}
	m.f.Must(m.f.Store.WriteMetadata(m.gate, kernel.Metadata(kernel.KeyRound, stuck)))
	retry := m.staleRetry(t)
	fix6 := actorRecord(t, m.f, m.fix6)
	lease, _, err := kernel.Decode[kernel.LeaseRecord](fix6.Metadata, kernel.KeyLease)
	m.f.Must(err)
	m.f.Must(m.f.Store.WriteMetadata(m.fix6, kernel.Metadata(kernel.KeyCompletionCheck, kernel.CompletionCheck{Status: "PASS", Commit: m.c6, Generation: lease.Generation})))
	// An operator ran the lens repair. The store merged the update, so the old
	// receipt, record and pending submission are still present.
	lens := actorRecord(t, m.f, m.lens5)
	kept := map[string]any{}
	for _, key := range []string{kernel.KeyRecord, kernel.KeyClose, kernel.KeyPending} {
		if value, ok := lens.Metadata[key]; ok && value != nil {
			kept[key] = value
		}
	}
	m.f.Must(kernel.RepairLens(m.f.State(), m.lens5, "authorized subject moved after the completion-check fix"))
	m.f.Must(m.f.Store.WriteMetadata(m.lens5, kept))
	if r := tallyRound(t, m.f, m.gate); r.Round != 5 || r.Subject != m.c5 {
		t.Fatalf("stuck state not built: %+v", r)
	}
	if actorRecord(t, m.f, m.lens5).Status != "open" || actorRecord(t, m.f, retry).Status != "open" {
		t.Fatal("stuck state needs an open lens and an open stale retry")
	}
	out, err := kernel.NextAction(m.f.State(), true)
	m.f.Must(err)
	m.converged(t, out, retry)
	r := actorRecord(t, m.f, m.lens5)
	receipt, _, err := kernel.Decode[kernel.Receipt](r.Metadata, kernel.KeyClose)
	m.f.Must(err)
	if r.Status != "closed" || receipt.Kind != "superseded" {
		t.Fatalf("reopened lens of round 5 was not superseded: %s %+v", r.Status, receipt)
	}
	m.panelRoundSix(t)
}

// panelRoundSix passes the lens of round 6 and registers its panel. Round 5
// has no panel, so round 6 follows round 4 in the ledger.
func (m *subjectMove) panelRoundSix(t *testing.T) {
	t.Helper()
	round := tallyRound(t, m.f, m.gate)
	lease := leaseActor(t, m.f, round.Lens, kernel.LeaseDeps{})
	out, err := submitLens(t, m.f, round.Lens, lease, lensRecordFor(t, m.f, m.gate, round.Lens, "Review"), nil)
	m.f.Must(err)
	out, err = kernel.NextAction(m.f.State(), true)
	m.f.Must(err)
	create := false
	for _, run := range out.Run {
		create = create || len(run.Argv) > 2 && run.Argv[1] == "panel" && run.Argv[2] == "create"
	}
	if !create {
		t.Fatalf("next-action does not run panel create after the lens of round 6: %+v", out)
	}
	if n, err := kernel.NextRound(m.f.State(), m.gate); err != nil || n != 5 {
		t.Fatalf("next round before round 6 registers is %d (%v), want 5", n, err)
	}
	reg := kernel.RegistrationRecord{Slug: "review", Round: 6, Subject: m.c6}
	for i := 1; i <= round.SlotCount; i++ {
		reg.Slots = append(reg.Slots, fmt.Sprintf("R%d", i))
	}
	kerneltest.Register(m.f, m.gate, reg)
	if n, err := kernel.NextRound(m.f.State(), m.gate); err != nil || n != 7 {
		t.Fatalf("next round after round 6 registers is %d (%v), want 7", n, err)
	}
	out, err = kernel.NextAction(m.f.State(), true)
	m.f.Must(err)
	listed := map[string]bool{}
	for _, a := range out.Actions {
		listed[a.Step] = true
	}
	for _, slot := range round.Slots {
		if !listed[slot] || !strings.Contains(slot, ".r6.R") {
			t.Fatalf("next-action does not list slot %s of round 6: %+v", slot, out.Actions)
		}
	}
}

// TestRepairLensClearsEvidenceInMergingStore checks that a lens repair clears
// the old evidence when the store merges a metadata update into the old map.
func TestRepairLensClearsEvidenceInMergingStore(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}
	m := newSubjectMove(t)
	m.passLens(t)
	prior := actorRecord(t, m.f, m.lens5).Metadata
	m.f.Must(kernel.RepairLens(m.f.State(), m.lens5, "Correct the focus"))
	merged := map[string]any{}
	for k, v := range prior {
		merged[k] = v
	}
	for k, v := range actorRecord(t, m.f, m.lens5).Metadata {
		merged[k] = v
	}
	for _, key := range []string{kernel.KeyRecord, kernel.KeyClose, kernel.KeyClosing, kernel.KeyPending} {
		if _, has, _ := kernel.Decode[any](merged, key); has {
			t.Fatalf("merged repair keeps %s", key)
		}
	}
}
