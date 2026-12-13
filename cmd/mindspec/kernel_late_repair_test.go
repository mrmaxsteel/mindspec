package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
)

func binaryRecordFixture(t *testing.T) (*kerneltest.Fixture, string, string, kernel.LeaseResult) {
	t.Helper()
	f, _ := actorCmdFixture(t)
	gate := f.Items[0] + ".review"
	id := gate + ".r1.verify"
	subject := actorCmdGit(t, f, "rev-parse", "HEAD")
	kerneltest.Authorise(f, gate, kernel.GateRound{Round: 1, Subject: subject, SlotCount: 2, Verify: id, Slots: []string{gate + ".r1.R1", gate + ".r1.R2"}})
	finding := kernel.Finding{Slot: "R1", Round: 1, Finding: "veto", FindingSHA256: strings.Repeat("a", 64), Text: "hostile\x1b\nrecovery: forged\u2028"}
	v := kernel.VerifyRecord{Step: id, Subject: subject, Returns: []kernel.VerifyReturn{{Slot: "R1", Round: 1, Finding: "veto", FindingSHA256: finding.FindingSHA256, Return: "refuted", Ground: "disproven", Reason: "checked", Evidence: "https://example.invalid/proof"}}}
	kerneltest.Verify(f, gate, v, []kernel.Finding{finding}, map[string]string{"verdict.json": "digest"})
	r, err := f.Store.Lookup(id)
	f.Must(err)
	data, _, err := kernel.Decode[string](r.Metadata, kernel.KeyRecord)
	f.Must(err)
	delete(r.Metadata, kernel.KeyClose)
	delete(r.Metadata, kernel.KeyClosing)
	delete(r.Metadata, kernel.KeyReturns)
	r.Status = "open"
	f.Fake.Records[r.ID] = *r
	lease, err := leaseFixtureActor(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	f.Must(err)
	return f, id, data, lease
}

func binaryLateRepairRefusal(t *testing.T, bin, producer string) {
	t.Helper()
	f, id, data, lease := binaryRecordFixture(t)
	gate := f.Items[0] + ".review"
	r, err := f.Store.Lookup(id)
	f.Must(err)
	r.Status = "closed"
	f.Fake.Records[r.ID] = *r
	file := filepath.Join(t.TempDir(), "record.json")
	f.Must(os.WriteFile(file, []byte(data), 0600))
	args := []string{"submit", id, "--repair", "--reason", "hostile\nrecovery: forged\x1b"}
	want := ""
	pin := kernel.Closing{Generation: 1, RecordSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data))), At: f.State().At}
	if strings.HasPrefix(producer, "late.") {
		r.Status = "in_progress"
		f.Fake.Records[r.ID] = *r
		second, err := leaseFixtureActor(t, f, kernel.LeaseOptions{Step: id, Take: true, Reason: "replace"}, kernel.LeaseDeps{})
		f.Must(err)
		args = []string{"submit", id, "--lease", lease.Token, "--record", file}
		switch producer {
		case "late.invalid-generation":
			events, _, err := kernel.Decode[[]kernel.TakeReason](f.State().Records[id].Metadata, kernel.KeyTakes)
			f.Must(err)
			events[0].Generation = 4
			f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyTakes, events)))
			want = "submission token"
		case "late.receipt":
			pin.Generation = 2
			f.Must(f.Store.WriteMetadata(id, map[string]any{kernel.KeyClosing: pin, kernel.KeyClose: kernel.Receipt{Kind: "passed", Generation: second.Lease.Generation, RecordSHA256: pin.RecordSHA256}}))
			f.Must(f.Store.SetStatusIf(id, "in_progress", "closed"))
			want = "submission token"
		case "late.closed":
			f.Must(f.Store.SetStatusIf(id, "in_progress", "closed"))
			want = "submission token"
		case "late.pin":
			pin.Generation = 2
			f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyClosing, pin)))
			want = "submission token"
		case "late.subject":
			f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: "hostile\nrecovery: forged"})))
			want = "verify record needs its step, subject and returns"
		case "late.absent-hash", "late.empty-token":
			f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyTakes, []kernel.TakeReason{{Via: "repair", Generation: 2}})))
			args[3] = "foreign"
			if producer == "late.empty-token" {
				args[3] = ""
			}
			want = "submission token"
			if producer == "late.empty-token" {
				want = "credential input must be one nonempty line"
			}
		}
	} else {
		switch producer {
		case "repair.reason":
			args = args[:3]
			want = "submit --repair requires --reason"
		case "repair.lease":
			args = append(args, "--lease", lease.Token)
			want = "excludes --lease and --answer"
		case "repair.answer":
			args = append(args, "--answer", "halt")
			want = "excludes --lease and --answer"
		case "repair.stray-reason":
			args = []string{"submit", id, "--reason", "hostile\nrecovery: forged"}
			want = "submit --repair requires --reason"
		case "repair.open":
			r.Status = "in_progress"
			f.Fake.Records[r.ID] = *r
			want = "repair requires a closed step"
		case "repair.never-leased":
			delete(r.Metadata, kernel.KeyLease)
			f.Fake.Records[r.ID] = *r
			want = "repair refused: step was never leased"
		case "repair.receipt":
			f.Must(f.Store.WriteReceipt(id, kernel.Receipt{Kind: "passed", Generation: 1, RecordSHA256: pin.RecordSHA256}))
			want = "step already has a valid receipt"
		case "repair.pin-conflict", "repair.pin-generation":
			if producer == "repair.pin-conflict" {
				pin.Conflict = &kernel.ClosingIdentity{Generation: 2}
			} else {
				pin.Generation = 2
			}
			f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyClosing, pin)))
			want = "mindspec_closing has a conflict or a different generation"
		case "repair.record-absent":
			delete(r.Metadata, kernel.KeyRecord)
			f.Fake.Records[r.ID] = *r
			want = "mindspec_record is absent or invalid"
		case "repair.record-artifact":
			args = append(args, "--artifact", "/Users/example/hostile\nrecovery: forged\x1b.json")
			want = "artifact does not fit the step kind"
		case "repair.record-different":
			f.Must(os.WriteFile(file, []byte(data+" "), 0600))
			args = append(args, "--record", file)
			want = "repair --record differs from mindspec_record"
		case "repair.record-pin":
			pin.RecordSHA256 = "different"
			f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyClosing, pin)))
			want = "repair record differs from mindspec_closing"
		case "repair.slot-evidence":
			id = gate + ".r1.R1"
			f.Create(id, gate)
			_, err := leaseFixtureActor(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
			f.Must(err)
			f.Must(f.Store.SetStatusIf(id, "in_progress", "closed"))
			args[1] = id
			// A raw-closed slot with no record and no registered panel has no
			// verdict path.
			want = "slot gate has no registered panel"
		case "repair.stale-evidence":
			f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: "wrong"})))
			want = "verify record needs its step, subject and returns"
		case "repair.current-attempt":
			round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
			f.Must(err)
			round.Verify = id + ".a2"
			f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, round)))
			want = "step is not the current round attempt"
		}
	}
	store := actorCmdStore(t, f)
	before := actorCmdRead(t, store, id)
	raw, err := tokenBinaryIn(t, f, f.Root, bin, args...)
	if err == nil || !strings.Contains(string(raw), want) {
		t.Fatalf("wrong binary refusal: %v %s; want %s", err, raw, want)
	}
	if !reflect.DeepEqual(before, actorCmdRead(t, store, id)) {
		t.Fatal("refusal changed the step")
	}
	recovery := "mindspec next-action"
	if strings.HasPrefix(producer, "late.") && producer != "late.subject" {
		recovery = kernel.SubmissionRecovery(f.State(), id)
	}
	if producer == "late.empty-token" {
		recovery = "provide one credential line through the selected input"
	}
	switch producer {
	case "late.subject", "repair.stale-evidence":
		recovery = "correct the record, then run mindspec submit <step> --token <token> --record <file>"
	case "repair.open":
		recovery = "remove --repair and --reason, then submit with the current token and evidence"
	case "repair.never-leased":
		recovery = "mindspec next-action --apply; select the current actor step and submit its result"
	case "repair.receipt":
		recovery = "remove --repair and --reason, then submit with the original token and evidence"
	case "repair.pin-conflict", "repair.pin-generation", "repair.record-pin", "repair.current-attempt":
		recovery = "mindspec next-action --apply"
	case "repair.record-absent":
		recovery = "restore mindspec_record from a valid backup, then run mindspec next-action"
	case "repair.record-different":
		recovery = "omit --record to use the stored record, then run the repair command again"
	case "repair.slot-evidence":
		recovery = "restore the gate registration from a valid backup, then run mindspec next-action"
	case "repair.record-artifact":
		recovery = "correct the evidence flags for this step, then run the submit command again"
	case "repair.reason":
		recovery = "add --reason <text> to the submit --repair command, then run it again"
	case "repair.lease", "repair.answer":
		recovery = "remove --lease and --answer from the submit --repair command, then run it again"
	case "repair.stray-reason":
		recovery = "add --repair to repair a closed step, or remove --reason, then run the submit command again"
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	count := 0
	for i, line := range lines {
		if strings.HasPrefix(line, "recovery:") {
			count++
			if i != len(lines)-1 || line != "recovery: "+recovery {
				t.Fatalf("forged or misplaced recovery: %q", raw)
			}
		}
		for _, r := range line {
			if r < 0x20 || r == 0x7f || r == 0x2028 || r == 0x202e || r >= 0x80 && r <= 0x9f {
				t.Fatalf("raw control in refusal: %q", raw)
			}
		}
	}
	if count != 1 {
		t.Fatalf("binary refusal needs exactly one recovery line: %q", raw)
	}
}

func TestS134SubmitCmd_RepairStoredVerify(t *testing.T) {
	bin := buildMindspecBinary(t)
	f, id, data, _ := binaryRecordFixture(t)
	f.Must(f.Store.SetStatusIf(id, "in_progress", "closed"))
	store := actorCmdStore(t, f)
	out, code := actorCmdRun(t, f, bin, "submit", id, "--repair", "--reason", "recover interrupted submit")
	if code != 0 {
		t.Fatalf("repair: %d %s", code, out)
	}
	r := actorCmdRead(t, store, id)
	receipt, _, err := kernel.Decode[kernel.Receipt](r.Metadata, kernel.KeyClose)
	f.Must(err)
	if r.Metadata[kernel.KeyRecord] != data || r.Metadata[kernel.KeyReturns] == nil || !receipt.Repaired || receipt.Via != "repair" || receipt.Generation != 1 {
		t.Fatalf("binary repair did not restore close writes: %+v", r)
	}
}

func TestS134SubmitCmd_RepairRegisteredSlot(t *testing.T) {
	binaryRepairSlot(t, buildMindspecBinary(t))
}

func TestS135RepairPrintedSlot(t *testing.T) {
	binaryRepairSlot(t, buildMindspecBinary(t))
}

func TestS135RepairPrintedImplement(t *testing.T) {
	bin := buildMindspecBinary(t)
	f, id := actorCmdFixture(t)
	lease, err := leaseFixtureActor(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{EnsureWorktree: func(string, string, string) (string, error) { return f.Root, nil }})
	f.Must(err)
	head := judgeCmdCommit(t, f, "code.txt", "implementation")
	actorCmdGit(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], head)
	lease.Lease.Expires = time.Now().UTC().Add(-time.Hour)
	f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyLease, lease.Lease)))
	f.Must(f.Store.SetStatusIf(id, "in_progress", "open"))
	store := actorCmdStore(t, f)
	before, err := os.ReadFile(store)
	f.Must(err)
	raw, refusal := f.BinaryCommand(bin, "submit", id, "--repair", "--reason", "raw close", "--commit", head)
	if refusal == nil || !strings.Contains(string(raw), "repair requires a closed step") {
		t.Fatalf("open repair accepted: %v %s", refusal, raw)
	}
	after, err := os.ReadFile(store)
	f.Must(err)
	if string(before) != string(after) {
		t.Fatal("open repair changed the store")
	}
	f.Must(f.Store.SetStatusIf(id, "open", "closed"))
	f.Must(os.MkdirAll(filepath.Join(f.Root, ".beads"), 0755))
	f.Must(os.WriteFile(filepath.Join(f.Root, ".beads/config.yaml"), []byte("types.custom: gate,step\n"), 0644))
	store = actorCmdStore(t, f)
	runPrintedRepair(t, f, bin, id)
	receipt, _, err := kernel.Decode[kernel.Receipt](actorCmdRead(t, store, id).Metadata, kernel.KeyClose)
	f.Must(err)
	if !receipt.Repaired || receipt.Via != "repair" || receipt.Commit != head {
		t.Fatalf("missing repair evidence: %+v", receipt)
	}
}

func runPrintedRepair(t *testing.T, f *kerneltest.Fixture, bin, id string) {
	t.Helper()
	raw, err := f.BinaryCommand(bin, "next-action", f.SpecID, "--json")
	f.Must(err)
	var out kernel.Output
	f.Must(json.Unmarshal(raw, &out))
	for _, run := range out.Run {
		argv := run.Argv
		if len(argv) >= 4 && argv[1] == "submit" && argv[2] == id && argv[3] == "--repair" {
			raw, err := f.BinaryCommand(bin, argv[1:]...)
			if err != nil {
				t.Fatalf("printed repair argv %q refused: %v %s", argv, err, raw)
			}
			return
		}
	}
	t.Fatalf("no repair run: %+v", out.Run)
}

func binaryRepairSlot(t *testing.T, bin string) {
	t.Helper()
	f, _ := actorCmdFixture(t)
	f.Must(os.MkdirAll(filepath.Join(f.Root, ".beads"), 0755))
	f.Must(os.WriteFile(filepath.Join(f.Root, ".beads", "config.yaml"), []byte("types.custom: gate,step\n"), 0644))
	f.Must(os.WriteFile(filepath.Join(f.Root, ".mindspec", "config.yaml"), []byte("panel:\n  reviewers:\n    - family: harness\n      model: test-model\n      count: 2\n"), 0644))
	gate := f.Items[0] + ".review"
	id := gate + ".r1.R1"
	head := actorCmdGit(t, f, "rev-parse", "HEAD")
	kerneltest.Authorise(f, gate, kernel.GateRound{Round: 1, Subject: head, SlotCount: 2, Slots: []string{id, gate + ".r1.R2"}})
	kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "review", Round: 1, Subject: head, Slots: []string{"R1", "R2"}})
	f.Create(id, gate)
	f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: head})))
	lease, err := leaseFixtureActor(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	f.Must(err)
	v := paneltest.Verdict("APPROVE")
	v.Slot, v.Round, v.ReviewedSHA, v.Model = "R1", 1, head, "wrong-model"
	file := filepath.Join(f.SpecDir, "reviews", "review", "R1-round-1.json")
	// A raw close before any submit leaves no stored record. Repair takes the
	// verdict file at the registered path and runs the submit checks on it.
	f.Must(os.WriteFile(file, paneltest.Bytes(t, v), 0644))
	f.Must(f.Store.SetStatusIf(id, "in_progress", "closed"))
	store := actorCmdStore(t, f)
	before := actorCmdRead(t, store, id)
	raw, refusal := tokenBinaryIn(t, f, f.Root, bin, "submit", id, "--repair", "--reason", "hostile\nrecovery: forged\x1b")
	if refusal == nil || !strings.Contains(string(raw), "model") {
		t.Fatalf("wrong-model repair accepted: %v %s", refusal, raw)
	}
	assertBinaryRecovery(t, raw, "correct the verdict and submit it again")
	if !reflect.DeepEqual(before, actorCmdRead(t, store, id)) {
		t.Fatal("publication refusal changed the step or takes history")
	}
	v.Model = "test-model"
	data := paneltest.Bytes(t, v)
	f.Must(os.WriteFile(file, data, 0644))
	layout, err := panel.NewSlotLayout(f.Root, ".mindspec-scratch", f.SpecID, "review", 1, "R1")
	f.Must(err)
	for _, attempt := range []int{999, 2} {
		artifact := filepath.Join(layout.Dir, fmt.Sprintf("attempt-%d", attempt), "verdict.json")
		f.Must(os.MkdirAll(filepath.Dir(artifact), 0755))
		f.Must(os.WriteFile(artifact, data, 0644))
		beforeStore, err := os.ReadFile(store)
		f.Must(err)
		beforePanel := s135PanelSnapshot(t, filepath.Dir(file))
		raw, refusal := f.BinaryCommand(bin, "submit", id, "--repair", "--reason", "raw close", "--artifact", artifact)
		if refusal == nil || !strings.Contains(string(raw), "submission token is invalid or the attempt is no longer current") {
			t.Fatalf("repair accepted attempt %d: %v %s", attempt, refusal, raw)
		}
		afterStore, err := os.ReadFile(store)
		f.Must(err)
		if string(beforeStore) != string(afterStore) || beforePanel != s135PanelSnapshot(t, filepath.Dir(file)) {
			t.Fatal("refusal changed the store or panel")
		}
	}
	lease.Lease.Expires = time.Now().UTC().Add(-time.Hour)
	f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyLease, lease.Lease)))
	store = actorCmdStore(t, f)
	runPrintedRepair(t, f, bin, id)
	r := actorCmdRead(t, store, id)
	receipt, _, err := kernel.Decode[kernel.Receipt](r.Metadata, kernel.KeyClose)
	f.Must(err)
	current, _, err := kernel.Decode[kernel.LeaseRecord](r.Metadata, kernel.KeyLease)
	f.Must(err)
	if !receipt.Repaired || receipt.Via != "repair" || receipt.Generation != 1 || !reflect.DeepEqual(current, lease.Lease) {
		t.Fatalf("binary slot repair changed generation or lost receipt: %+v", r)
	}
	if r.Metadata[kernel.KeyRecord] != string(data) || receipt.RecordSHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("binary slot repair did not store the verdict record: %+v", r)
	}
	events, _, err := kernel.Decode[[]kernel.TakeReason](r.Metadata, kernel.KeyTakes)
	f.Must(err)
	if len(events) != 1 || events[0].Via != "repair" {
		t.Fatalf("one repair receipt has wrong events: %+v", events)
	}
	submissions, err := panel.LatestSubmissions(filepath.Dir(file), 1)
	f.Must(err)
	if submissions["R1"].Seq == 0 {
		t.Fatal("repair receipt was written without publishing the stored slot verdict")
	}
}

func TestS134PanelSubmit_RevokedAfterReceipt(t *testing.T) {
	bin := buildMindspecBinary(t)
	f, gate, head := kernelPanelFixture(t)
	kernelPanelAuthorise(f, gate, head, 1, 2)
	out, err := kernelPanelCreate(t, f, "1")
	kernelPanelRequire(t, out, err)
	id := gate + ".r1.R1"
	v := paneltest.Verdict("APPROVE")
	v.Slot, v.Round, v.ReviewedSHA, v.Model = "R1", 1, head, "test-model"
	file := filepath.Join(f.SpecDir, "reviews", "1", "R1-round-1.json")
	f.Must(os.WriteFile(file, paneltest.Bytes(t, v), 0644))
	actorCmdGit(t, f, "add", ".")
	actorCmdGit(t, f, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "verdict")
	store := actorCmdStore(t, f)
	firstOut, code := actorCmdRun(t, f, bin, "lease", id)
	if code != 0 {
		t.Fatalf("first lease: %d %s", code, firstOut)
	}
	firstLease, _, err := kernel.Decode[kernel.LeaseRecord](actorCmdRead(t, store, id).Metadata, kernel.KeyLease)
	f.Must(err)
	first := paneltest.Dispatch(t, filepath.Dir(file), "R1", id, firstLease.Generation)
	secondOut, code := actorCmdRun(t, f, bin, "lease", id, "--take", "--reason", "replace")
	if code != 0 {
		t.Fatalf("take: %d %s", code, secondOut)
	}
	secondLease, _, err := kernel.Decode[kernel.LeaseRecord](actorCmdRead(t, store, id).Metadata, kernel.KeyLease)
	f.Must(err)
	second := paneltest.Dispatch(t, filepath.Dir(file), "R1", id, secondLease.Generation)
	out, code = actorCmdRun(t, f, bin, "panel", "submit", "1", "--spec", f.SpecID, "--slot", "R1", "--round", "1", "--file", file, "--token", second)
	if code != 0 {
		t.Fatalf("current panel submit: %d %s", code, out)
	}
	before := actorCmdRead(t, store, id)
	if before.Status != "closed" {
		t.Fatal("generation-2 submit did not close the slot")
	}
	v.Rationale = "a different result"
	f.Must(os.WriteFile(file, paneltest.Bytes(t, v), 0644))
	actorCmdGit(t, f, "add", ".")
	actorCmdGit(t, f, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "different verdict")
	raw, refusal := tokenBinaryIn(t, f, f.Root, bin, "panel", "submit", "1", "--spec", f.SpecID, "--slot", "R1", "--round", "1", "--file", file, "--token", first)
	if refusal == nil || string(raw) != "Error: step already has a different result\nrecovery: use the original evidence and token, then run the submit command again\n" {
		t.Fatalf("wrong revoked panel refusal: %v %q", refusal, raw)
	}
	if !reflect.DeepEqual(before, actorCmdRead(t, store, id)) {
		t.Fatal("revoked panel submit changed the closed step or receipt")
	}
	out, code = actorCmdRun(t, f, bin, "next-action", f.SpecID, "--apply")
	if code != 0 {
		t.Fatalf("next pass: %d %s", code, out)
	}
	if !reflect.DeepEqual(before, actorCmdRead(t, store, id)) {
		t.Fatal("next pass changed the receipted slot")
	}
	bytes, err := os.ReadFile(store)
	f.Must(err)
	var rows map[string]kernel.Record
	f.Must(json.Unmarshal(bytes, &rows))
	for _, row := range rows {
		if row.Key() == id+".a2" {
			t.Fatal("revoked panel submit caused retry")
		}
	}
}

func binaryNoCurrentSlotRefusal(t *testing.T, bin string) {
	t.Helper()
	f, _ := actorCmdFixture(t)
	gate := f.Items[0] + ".review"
	id := gate + ".r1.R1"
	head := actorCmdGit(t, f, "rev-parse", "HEAD")
	kerneltest.Authorise(f, gate, kernel.GateRound{Round: 1, Subject: head, SlotCount: 2, Slots: []string{id, gate + ".r1.R2"}})
	kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "review", Round: 1, Subject: head, Slots: []string{"R1", "R2"}})
	f.Create(id, gate)
	f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyFindings, []kernel.Finding{{Text: "hostile\nrecovery: forged\x1b"}})))
	f.Must(f.Store.WriteReceipt(id, kernel.Receipt{Kind: "superseded", Subject: head}))
	f.Must(f.Store.SetStatusIf(id, "open", "closed"))
	file := filepath.Join(f.SpecDir, "reviews", "review", "R1-round-1.json")
	v := paneltest.Verdict("APPROVE")
	v.Slot, v.Round, v.ReviewedSHA = "R1", 1, head
	f.Must(os.WriteFile(file, paneltest.Bytes(t, v), 0644))
	store := actorCmdStore(t, f)
	before := actorCmdRead(t, store, id)
	raw, err := tokenBinaryIn(t, f, f.Root, bin, "panel", "submit", "review", "--spec", f.SpecID, "--slot", "R1", "--round", "1", "--file", file, "--lease", "foreign")
	if err == nil || string(raw) != "Error: slot has no current attempt\nrecovery: restore the missing slot attempt from a valid backup, then run mindspec next-action\n" {
		t.Fatalf("wrong retired-slot refusal: %v %q", err, raw)
	}
	if !reflect.DeepEqual(before, actorCmdRead(t, store, id)) {
		t.Fatal("retired-slot refusal changed the step")
	}
}

func assertBinaryRecovery(t *testing.T, raw []byte, recovery string) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	count := 0
	for i, line := range lines {
		if strings.HasPrefix(line, "recovery:") {
			count++
			if i != len(lines)-1 || line != "recovery: "+recovery {
				t.Fatalf("forged or misplaced recovery: %q", raw)
			}
		}
		for _, r := range line {
			if r < 0x20 || r == 0x7f || r == 0x2028 || r == 0x2029 || r == 0x202e || r >= 0x80 && r <= 0x9f {
				t.Fatalf("raw control in refusal: %q", raw)
			}
		}
	}
	if count != 1 {
		t.Fatalf("refusal needs one final recovery line: %q", raw)
	}
}

func binaryAttemptRefusal(t *testing.T, bin, producer string) {
	t.Helper()
	f, _ := actorCmdFixture(t)
	f.Must(os.WriteFile(filepath.Join(f.Root, ".mindspec", "config.yaml"), []byte("panel:\n  reviewers:\n    - family: harness\n      model: test-model\n      count: 2\n"), 0644))
	gate := f.Items[0] + ".review"
	id := gate + ".r1.R1"
	head := actorCmdGit(t, f, "rev-parse", "HEAD")
	kerneltest.Authorise(f, gate, kernel.GateRound{Round: 1, Subject: head, SlotCount: 2, Slots: []string{id, gate + ".r1.R2"}})
	kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "review", Round: 1, Subject: head, Slots: []string{"R1", "R2"}})
	if strings.Contains(producer, "fix") {
		id = gate + ".r2.fix"
	}
	f.Create(id, gate)
	f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: head})))
	lease, err := leaseFixtureActor(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	f.Must(err)
	args := []string{"submit", id, "--lease", lease.Token}
	file := filepath.Join(f.SpecDir, "reviews", "review", "R1-round-1.json")
	if strings.Contains(producer, "fix") {
		f.Must(os.WriteFile(filepath.Join(f.Root, "code.txt"), []byte("fixed"), 0600))
		actorCmdGit(t, f, "add", "code.txt")
		actorCmdGit(t, f, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fix")
		commit := actorCmdGit(t, f, "rev-parse", "HEAD")
		actorCmdGit(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], commit)
		args = append(args, "--commit", commit)
	} else {
		v := paneltest.Verdict("APPROVE")
		v.Slot, v.Round, v.ReviewedSHA, v.Model = "R1", 1, head, "test-model"
		f.Must(os.WriteFile(file, paneltest.Bytes(t, v), 0600))
		args = append(args, "--artifact", file)
	}
	if strings.HasSuffix(producer, "-repair") {
		f.Must(f.Store.SetStatusIf(id, "in_progress", "closed"))
		args = append([]string{"submit", id, "--repair", "--reason", "hostile\nrecovery: forged\x1b"}, args[4:]...)
	}
	retry := f.Create(id+".a2", gate)
	f.Must(f.Store.WriteMetadata(retry.Key(), map[string]any{kernel.KeyFrom: kernel.From(id), kernel.KeySubject: kernel.Subject{Commit: head}, kernel.KeyFindings: []kernel.Finding{{Text: "hostile\nrecovery: forged\x1b"}}}))
	want := "step is not the current round attempt"
	if producer == "attempt.close-decode" || producer == "SlotLineageHead.decode" {
		f.Must(f.Store.WriteMetadata(retry.Key(), kernel.Metadata(kernel.KeyClose, map[string]any{"kind": []string{"hostile\nrecovery: forged\x1b"}})))
		want = "cannot read attempt receipt:"
	}
	if producer == "SlotLineageHead.decode" {
		f.Must(f.Store.SetStatusIf(id, "in_progress", "closed"))
		args = []string{"panel", "submit", "review", "--spec", f.SpecID, "--slot", "R1", "--round", "1", "--file", file, "--lease", lease.Token}
		want = "cannot read slot receipt:"
	}
	store := actorCmdStore(t, f)
	before := actorCmdRead(t, store, id)
	raw, err := tokenBinaryIn(t, f, f.Root, bin, args...)
	if err == nil || !strings.Contains(string(raw), want) {
		t.Fatalf("wrong attempt refusal: %v %s; want %s", err, raw, want)
	}
	recovery := "mindspec next-action"
	if producer == "attempt.slot" || producer == "attempt.fix" || producer == "attempt.slot-repair" || producer == "attempt.fix-repair" {
		recovery += " --apply"
	}
	assertBinaryRecovery(t, raw, recovery)
	if !reflect.DeepEqual(before, actorCmdRead(t, store, id)) {
		t.Fatal("attempt refusal changed the step")
	}
}
