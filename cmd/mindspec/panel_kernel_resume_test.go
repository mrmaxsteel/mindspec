package main

import (
	"bytes"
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
	"github.com/mrmaxsteel/mindspec/internal/phase"
)

func TestS134PanelKernelCreateResume(t *testing.T) {
	for _, row := range []struct {
		name          string
		orphans, fail int
	}{
		{"first-orphan-write", 2, 1},
		{"second-orphan-write", 2, 2},
		{"registration-write", 2, 3},
		{"plain-registration-write", 0, 1},
	} {
		t.Run(row.name, func(t *testing.T) {
			f, gate, head := kernelPanelFixtureIDs(t, false)
			kernelPanelAuthorise(f, gate, head, 1, 2)
			s135Runner(t, f)
			args := []string{"--bead", f.Items[0]}
			if row.orphans > 0 {
				args = append(args, "--reuse-orphan-slots")
			}
			for i := 1; i <= row.orphans; i++ {
				step := fmt.Sprintf("%s.r1.R%d", gate, i)
				f.Create(step, gate)
				f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeyLease, kernel.LeaseRecord{Generation: 3, TokenHash: "old", SubmissionSHA256: "old-submission", Expires: kernel.Now().Add(time.Hour)})))
			}
			f.Fake.FailWrite = f.Fake.Writes + row.fail
			_, err := kernelPanelCreate(t, f, "review", args...)
			if err == nil || !strings.Contains(err.Error(), "injected write failure") {
				t.Fatalf("did not reach the write fault: %v", err)
			}
			f.Fake.FailWrite = 0
			state := f.State()
			if _, has, err := kernel.Decode[kernel.RegistrationRecord](state.Records[gate].Metadata, kernel.KeyRegistration); err != nil || has {
				t.Fatalf("failed create wrote the receipt: %t %v", has, err)
			}
			dir := filepath.Join(f.SpecDir, "reviews", "review")
			files := map[string][]byte{}
			for _, name := range []string{panel.FileName, "dispositions.jsonl", "BRIEF.md"} {
				files[name], err = os.ReadFile(filepath.Join(dir, name))
				f.Must(err)
			}
			start := len(f.Fake.Calls)
			out, err := kernelPanelCreate(t, f, "review", args...)
			if err != nil {
				t.Fatalf("same-command retry did not converge: %s %v", out, err)
			}
			state = f.State()
			reg, has, err := kernel.Decode[kernel.RegistrationRecord](state.Records[gate].Metadata, kernel.KeyRegistration)
			f.Must(err)
			if !has || reg.Round != 1 || reg.Slug != "review" || reg.Subject != head || !reflect.DeepEqual(reg.Slots, []string{"R1", "R2"}) || !reflect.DeepEqual(reg.Directories, []string{".mindspec/specs/" + f.SpecID + "/reviews/review"}) {
				t.Fatalf("wrong registration: %+v", reg)
			}
			registered := false
			for call := start; call < len(f.Fake.Calls); call++ {
				metadata := f.Fake.MetadataWrites[call]
				if metadata[kernel.KeyRegistration] != nil {
					if registered {
						t.Fatal("duplicate registration write")
					}
					registered = true
				}
				if !registered || metadata[kernel.KeyRegistration] == nil {
					continue
				}
				for i := 1; i <= row.orphans; i++ {
					step := fmt.Sprintf("%s.r1.R%d", gate, i)
					// Each orphan write must precede the receipt write.
					found := false
					for previous := start; previous < call; previous++ {
						argv := f.Fake.Calls[previous]
						found = found || len(argv) > 1 && argv[0] == "update" && argv[1] == f.ID(step)
					}
					if !found {
						t.Fatalf("registration preceded slot %s", step)
					}
				}
			}
			if !registered {
				t.Fatal("retry did not write the registration")
			}
			for name, before := range files {
				after, err := os.ReadFile(filepath.Join(dir, name))
				f.Must(err)
				if !bytes.Equal(before, after) {
					t.Fatalf("retry rewrote %s", name)
				}
			}
			steps := 0
			for _, id := range state.Steps {
				tuple, _, _ := state.Records[id].Tuple()
				if tuple.Gate == gate && tuple.Kind == "review-slot" {
					steps++
					if tuple.Round != 1 {
						t.Fatalf("unexpected round: %s", id)
					}
				}
			}
			if steps != 2 {
				t.Fatalf("want two slots, got %d", steps)
			}
			for i := 1; i <= row.orphans; i++ {
				step := fmt.Sprintf("%s.r1.R%d", gate, i)
				lease, _, err := kernel.Decode[kernel.LeaseRecord](state.Records[step].Metadata, kernel.KeyLease)
				f.Must(err)
				subject, _, err := kernel.Decode[kernel.Subject](state.Records[step].Metadata, kernel.KeySubject)
				f.Must(err)
				if subject.Commit != head || lease.Generation != 3 || lease.TokenHash != "" || lease.SubmissionSHA256 != "" || lease.Ended == "" {
					t.Fatalf("old lease survived: subject=%+v lease=%+v", subject, lease)
				}
				next, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: step}, kernel.LeaseDeps{})
				f.Must(err)
				if next.Lease.Generation != 4 {
					t.Fatalf("reused old generation: %+v", next.Lease)
				}
			}
			before := kerneltest.Snapshot(t, f)
			_, err = kernelPanelCreate(t, f, "review", args...)
			if err == nil || kerneltest.Snapshot(t, f) != before {
				t.Fatal("registered round was reused or changed")
			}
			lines, err := panel.ReadLedger(dir)
			f.Must(err)
			rounds := 0
			for _, line := range lines {
				var event panel.RoundRecord
				f.Must(json.Unmarshal(line, &event))
				if event.Record == panel.RecordRound {
					rounds++
				}
			}
			if rounds != 1 {
				t.Fatalf("duplicate panel rounds: %d", rounds)
			}
		})
	}
}

func TestS134PanelKernelResumeGuards(t *testing.T) {
	for _, shape := range []string{"request-model", "request-slug", "snapshot-subject", "brief", "abandon-ledger-only", "stored-record", "stored-close", "stored-closing", "stored-pending", "closed-slot", "verdict-file", "late-slot-change", "late-gate-change", "late-panel-change"} {
		t.Run(shape, func(t *testing.T) {
			f, gate, head := kernelPanelFixtureIDs(t, false)
			kernelPanelAuthorise(f, gate, head, 1, 2)
			s135Runner(t, f)
			step := gate + ".r1.R1"
			f.Create(step, gate)
			f.Fake.FailWrite = f.Fake.Writes + 1
			args := []string{"--bead", f.Items[0], "--reuse-orphan-slots"}
			_, err := kernelPanelCreate(t, f, "review", args...)
			if err == nil || !strings.Contains(err.Error(), "injected write failure") {
				t.Fatalf("missing write fault: %v", err)
			}
			f.Fake.FailWrite = 0
			dir := filepath.Join(f.SpecDir, "reviews", "review")
			slug := "review"
			switch shape {
			case "request-model":
				args = append(args, "--reviewer", "R1=harness:other-model")
			case "request-slug":
				slug = "other-review"
			case "snapshot-subject":
				reg := panel.ReadRegistration(dir)
				f.Must(reg.Err)
				reg.Panel.SubjectDigest = "other-digest"
				f.Must(panel.WriteSnapshot(dir, reg.Panel))
			case "brief":
				f.Must(os.WriteFile(filepath.Join(dir, "BRIEF.md"), []byte("different review request\n"), 0o644))
			case "abandon-ledger-only":
				event := panel.AbandonRecord{Record: panel.RecordAbandon, Spec: f.SpecID, Panel: "review", Reason: "Stop review", By: "operator", CreatedAt: kernel.Now().UTC().Format(time.RFC3339Nano)}
				data, err := json.Marshal(event)
				f.Must(err)
				f.Must(panel.AppendRecords(dir, data))
			case "stored-record", "stored-close", "stored-closing", "stored-pending":
				key := map[string]string{"stored-record": kernel.KeyRecord, "stored-close": kernel.KeyClose, "stored-closing": kernel.KeyClosing, "stored-pending": kernel.KeyPending}[shape]
				f.Must(f.Store.WriteMetadata(step, kernel.Metadata(key, "stored evidence")))
			case "closed-slot":
				f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeyClose, kernel.Receipt{Kind: "superseded", Subject: head})))
				f.Must(f.Store.SetStatusIf(step, "open", "closed"))
			case "verdict-file":
				f.Must(os.WriteFile(filepath.Join(dir, "R1-round-1.json"), []byte("stored evidence"), 0o644))
			}
			before := kerneltest.Snapshot(t, f)
			files := map[string][]byte{}
			for _, name := range []string{panel.FileName, "dispositions.jsonl", "BRIEF.md"} {
				files[name], err = os.ReadFile(filepath.Join(dir, name))
				f.Must(err)
			}
			changed, held := false, false
			if strings.HasPrefix(shape, "late-") {
				t.Cleanup(phase.SetOperationHookForTest(func(_ string, locked bool) { held = locked }))
				f.Fake.Hook = func(argv []string) error {
					if held && !changed && len(argv) > 1 && argv[0] == "show" && argv[1] == f.ID(gate) {
						changed = true
						if shape == "late-panel-change" {
							reg := panel.ReadRegistration(dir)
							if reg.Err != nil {
								return reg.Err
							}
							reg.Panel.SubjectDigest = "late-digest"
							if err := panel.WriteSnapshot(dir, reg.Panel); err != nil {
								return err
							}
							files[panel.FileName], err = os.ReadFile(filepath.Join(dir, panel.FileName))
							return err
						}
						id := step
						if shape == "late-gate-change" {
							id = gate
						}
						r := f.Fake.Records[f.ID(id)]
						r.Metadata["late_change"] = true
						f.Fake.Records[r.ID] = r
					}
					return nil
				}
			}
			writes := f.Fake.Writes
			_, err = kernelPanelCreate(t, f, slug, args...)
			if err == nil || f.Fake.Writes != writes {
				t.Fatalf("unsafe resume: writes=%d err=%v", f.Fake.Writes-writes, err)
			}
			if strings.HasPrefix(shape, "late-") && !changed {
				t.Fatal("test did not change the input under the lock")
			}
			if !strings.HasPrefix(shape, "late-") && kerneltest.Snapshot(t, f) != before {
				t.Fatal("refused resume changed stored evidence")
			}
			for name, before := range files {
				after, err := os.ReadFile(filepath.Join(dir, name))
				f.Must(err)
				if !bytes.Equal(before, after) {
					t.Fatalf("refused resume rewrote %s", name)
				}
			}
		})
	}
}

// The ledger may narrow the kernel slot set, but it cannot add slot authority.
func TestS134PanelKernelResumeSlotMembership(t *testing.T) {
	for _, field := range []string{"created_slots", "orphan_slots"} {
		for _, suffix := range []string{".r3.R1", ".r1.R3"} {
			t.Run(field+suffix, func(t *testing.T) {
				f, gate, head := kernelPanelFixtureIDs(t, false)
				kernelPanelAuthorise(f, gate, head, 1, 2)
				s135Runner(t, f)
				args := []string{"--bead", f.Items[0]}
				t.Cleanup(panel.SetDispositionLockHookForTest(func(event string, _ bool) {
					if event == "create:ledger" {
						f.Fake.FailWrite = f.Fake.Writes + 1
					}
				}))
				_, err := kernelPanelCreate(t, f, "review", args...)
				if err == nil || !strings.Contains(err.Error(), "injected write failure") {
					t.Fatalf("missing post-publication fault: %v", err)
				}
				f.Fake.FailWrite = 0
				dir := filepath.Join(f.SpecDir, "reviews", "review")
				foreign := gate + suffix
				if field == "orphan_slots" {
					// A same-round extra slot passes the old tuple filter.
					f.Create(foreign, gate)
					args = append(args, "--reuse-orphan-slots")
				}
				appendPanelRoundSlot(t, dir, field, foreign)
				before := kerneltest.Snapshot(t, f)
				writes := f.Fake.Writes
				files := map[string][]byte{}
				for _, name := range []string{panel.FileName, "dispositions.jsonl", "BRIEF.md"} {
					files[name], err = os.ReadFile(filepath.Join(dir, name))
					f.Must(err)
				}
				_, err = kernelPanelCreate(t, f, "review", args...)
				if f.Fake.Writes != writes || kerneltest.Snapshot(t, f) != before {
					t.Errorf("resume with unauthorized %s made tracker writes or changed state: %v", field, err)
				}
				for name, data := range files {
					after, readErr := os.ReadFile(filepath.Join(dir, name))
					f.Must(readErr)
					if !bytes.Equal(data, after) {
						t.Errorf("refused resume changed %s", name)
					}
				}
				if err == nil || !strings.Contains(err.Error(), foreign) || !strings.Contains(err.Error(), "outside the authorized round") || !strings.Contains(err.Error(), "recovery: restore the panel round record from a valid backup, then run mindspec panel create ") {
					t.Fatalf("want named membership refusal and backup recovery, got %v", err)
				}
			})
		}
	}
}

func appendPanelRoundSlot(t *testing.T, dir, field, id string) []byte {
	t.Helper()
	path := filepath.Join(dir, "dispositions.jsonl")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(before), "\n"), "\n")
	var event map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &event); err != nil {
		t.Fatal(err)
	}
	ids, _ := event[field].([]any)
	event[field] = append(ids, id)
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	lines[len(lines)-1] = string(data)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return before
}
