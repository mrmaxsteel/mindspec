package kernel_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
)

func TestS135ReceiptMatchesRecord(t *testing.T) {
	for _, kind := range []string{"APPROVE", "VOID", "REQUEST_CHANGES", "REJECT", "hard_block"} {
		t.Run(kind, func(t *testing.T) {
			f, id, lease, subject := slotRecordFixture(t)
			v := paneltest.Verdict(kind)
			if kind == "hard_block" {
				v.Verdict, v.HardBlock = "APPROVE", true
			}
			v.Model, v.ReviewedSHA = "test-model", subject[:7]
			v.Rationale = strings.Repeat("r", 10240) + " /tmp/source"
			v.InputsRead = []string{"source.go"}
			for i := 0; i < 100; i++ {
				v.CommandsRun = append(v.CommandsRun, panel.CommandRun{Cmd: strings.Repeat("c", 4096), Exit: json.Number(fmt.Sprint(i % 2)), Tail: strings.Repeat("t", 4096)})
			}
			data := paneltest.Bytes(t, v)
			file := attemptVerdict(t, f, "R1", string(data))
			_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Lease: lease.Token, Artifact: file})
			f.Must(err)
			row := actorRecord(t, f, id)
			receipt := actorReceipt(t, f, id)
			stored, err := kernel.ReceiptBytes(row, receipt)
			f.Must(err)
			if receipt.RecordSHA256 != digestOf(string(stored)) || receipt.RecordSHA256 == digestOf(string(data)) {
				t.Fatal("receipt did not hash the normalised stored record")
			}
			got, err := panel.ParseVerdictV2(stored)
			f.Must(err)
			if got.ReviewedSHA != subject || bytes.Contains(stored, []byte(`"inputs_read"`)) || len(got.CommandsRun) != 100 {
				t.Fatal("kernel slot did not normalise its record")
			}
			for _, cmd := range got.CommandsRun {
				if len(cmd.Cmd) > 160 || cmd.Tail != "" {
					t.Fatal("kernel slot retained command output or an uncapped command")
				}
			}
			if kind == "APPROVE" || kind == "VOID" {
				if len(got.Rationale) > 500 {
					t.Fatal("kernel rationale exceeds cap")
				}
			} else if got.Rationale != panel.RedactFindingPaths(v.Rationale) {
				t.Fatal("kernel shortened blocking text")
			}
			row.Metadata[kernel.KeyRecord] = string(stored) + " "
			if _, err := kernel.ReceiptBytes(row, receipt); err == nil {
				t.Fatal("receipt accepted altered stored bytes")
			}
		})
	}
}

func TestS135VetoIdentity(t *testing.T) {
	for _, kind := range []string{"REJECT", "REQUEST_CHANGES", "APPROVE", "unparseable"} {
		t.Run(kind, func(t *testing.T) {
			f := reducerFixture(t)
			gate := f.Items[0] + ".review"
			registerGate(t, f, gate, "review", 1)
			dir := filepath.Join(f.SpecDir, "reviews", "review")
			want, wantText := "", ""
			for i := 1; i <= 3; i++ {
				v := paneltest.Verdict("APPROVE")
				v.Slot, v.Model, v.ReviewedSHA = fmt.Sprintf("R%d", i), "test-model", gateHead(t, f, gate)
				if i == 1 && kind != "unparseable" {
					v.Verdict = kind
					v.HardBlock = kind != "REJECT"
					v.Rationale = strings.Repeat("r", 10240) + " /tmp/source"
					texts := []string{panel.RedactFindingPaths(v.Rationale)}
					if kind == "REQUEST_CHANGES" {
						v.ConcreteChangesRequired = []panel.ChangeRequired{{Text: strings.Repeat("c", 10240) + " /tmp/change", Basis: "traced"}}
						texts = append(texts, panel.RedactFindingPaths(v.ConcreteChangesRequired[0].Text))
					}
					if kind == "APPROVE" {
						v.Findings = []string{"minor note is not a veto identity"}
					}
					wantText = strings.Join(texts, "\n")
					want = digestOf(wantText)
				}
				data := paneltest.Bytes(t, v)
				_, err := panel.Submit(panel.SubmitTarget{Dir: dir, Slot: v.Slot, Round: 1}, data, verifyResolution)
				f.Must(err)
				stored, err := os.ReadFile(filepath.Join(dir, v.Slot+"-round-1.json"))
				f.Must(err)
				closeSlotPass(t, f, gate+".r1."+v.Slot, stored)
				if i == 1 && kind != "unparseable" {
					got, err := panel.ParseVerdictV2(stored)
					f.Must(err)
					texts := []string{got.Rationale}
					for _, item := range got.ConcreteChangesRequired {
						texts = append(texts, item.Text)
					}
					if digestOf(strings.Join(texts, "\n")) != want {
						t.Fatal("stored veto identity differs from the payload")
					}
				}
			}
			if kind == "unparseable" {
				data := `{"verdict":"REJECT"}`
				put(t, filepath.Join(dir, "R9-round-1.json"), data)
				want, wantText = digestOf(data), "the verdict file gives no reason"
			}
			reduce(t, f, true)
			id, _ := verifyRecord(t, f, gate, 0)
			findings, _, err := kernel.Decode[[]kernel.Finding](record(t, f, id).Metadata, kernel.KeyFindings)
			f.Must(err)
			if len(findings) != 1 || findings[0].Finding != "veto" || findings[0].FindingSHA256 != want || findings[0].Text != wantText {
				t.Fatalf("veto did not hash the full redacted rationale and changes: %+v", findings)
			}
		})
	}
}

func TestS135LensStoredOnce(t *testing.T) {
	f, gate, id := lensFixture(t)
	lease := leaseActor(t, f, id, kernel.LeaseDeps{})
	lens := lensRecordFor(t, f, gate, id, "inspect this exact focus")
	_, err := submitLens(t, f, id, lease, lens, nil)
	f.Must(err)
	round := tallyRound(t, f, gate)
	data, err := json.Marshal(record(t, f, gate).Metadata[kernel.KeyRound])
	f.Must(err)
	var fields map[string]any
	f.Must(json.Unmarshal(data, &fields))
	if _, copied := fields["lenses"]; copied || round.Lens != id {
		t.Fatalf("round copied the lens list: %s", data)
	}
	got, err := kernel.RoundLenses(f.State(), round)
	f.Must(err)
	if !reflect.DeepEqual(got, lens.Lenses) {
		t.Fatal("round did not read the named lens record")
	}
	// A newer unused attempt must not replace the record this round names.
	other := lens
	other.Step = id + ".a2"
	other.Lenses = []kernel.SlotLens{{Slot: "R1", Lens: "wrong attempt"}}
	f.Create(other.Step, gate)
	encoded, err := json.Marshal(other)
	f.Must(err)
	f.Must(f.Store.WriteMetadata(other.Step, kernel.Metadata(kernel.KeyRecord, string(encoded))))
	got, err = kernel.RoundLenses(f.State(), round)
	f.Must(err)
	if !reflect.DeepEqual(got, lens.Lenses) {
		t.Fatal("round selected another lens attempt")
	}
	missing := round
	missing.Lens = "absent"
	if _, err := kernel.RoundLenses(f.State(), missing); err == nil {
		t.Fatal("missing lens record was accepted")
	}
	// The shared seeder must produce the same shape as a real lens close.
	seed := reducerFixture(t)
	kerneltest.Authorise(seed, seed.Items[0]+".review", gateRound(t, seed, seed.Items[0]+".review", 1, gateHead(t, seed, seed.Items[0]+".review")))
	metadata := record(t, seed, seed.Items[0]+".review").Metadata[kernel.KeyRound]
	data, err = json.Marshal(metadata)
	f.Must(err)
	f.Must(json.Unmarshal(data, &fields))
	if _, copied := fields["lenses"]; copied {
		t.Fatal("seeder copied the lens list")
	}
}

func TestS135NormaliseGrowth(t *testing.T) {
	f, id, lease, subject := slotRecordFixture(t)
	v := paneltest.Verdict("REQUEST_CHANGES")
	v.Model, v.ReviewedSHA, v.Rationale = "test-model", subject, ""
	room := panel.MaxVerdictBytes - len(paneltest.Bytes(t, v)) - 1
	v.Rationale = strings.Repeat("/tmp/ ", room/6) + strings.Repeat("x", room%6)
	raw := paneltest.Bytes(t, v)
	if len(raw) != panel.MaxVerdictBytes-1 {
		t.Fatal("payload is not just below the incoming limit")
	}
	_, err := panel.ParseVerdictV2(raw)
	f.Must(err)
	file := attemptVerdict(t, f, "R1", string(raw))
	_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Lease: lease.Token, Artifact: file})
	f.Must(err)
	row, receipt := actorRecord(t, f, id), actorReceipt(t, f, id)
	stored, err := kernel.ReceiptBytes(row, receipt)
	f.Must(err)
	if row.Status != "closed" || len(stored) <= panel.MaxVerdictBytes {
		t.Fatal("kernel did not store the growing verdict")
	}
	got, err := panel.ParseStoredVerdictV2(stored)
	f.Must(err)
	if got.Rationale != panel.RedactFindingPaths(v.Rationale) || !reflect.DeepEqual(got.ConcreteChangesRequired, v.ConcreteChangesRequired) {
		t.Fatal("kernel shortened blocking text")
	}
	// An identical retry reads and validates the stored record.
	_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Lease: lease.Token, Artifact: file})
	f.Must(err)
}

func TestS135RepairStoredGrowth(t *testing.T) {
	for _, artifact := range []string{"implicit", "explicit", "attempt-alias", "changed", "stale"} {
		t.Run(artifact, func(t *testing.T) {
			f, id, _, subject := slotRecordFixture(t)
			v := paneltest.Verdict("REQUEST_CHANGES")
			v.Model, v.ReviewedSHA = "test-model", subject
			v.Rationale = strings.Repeat("/tmp/ ", 70000)
			raw := paneltest.Bytes(t, v)
			stored, _, err := panel.NormaliseVerdict(raw, nil)
			f.Must(err)
			if len(raw) >= panel.MaxVerdictBytes || len(stored) <= panel.MaxVerdictBytes {
				t.Fatal("fixture does not cross the incoming limit")
			}
			path, err := kernel.SlotVerdictPath(f.State(), id)
			f.Must(err)
			file := filepath.Join(f.Root, path)
			target := panel.SubmitTarget{Dir: filepath.Dir(file), Slot: "R1", Round: 1}
			_, err = panel.Submit(target, raw, verifyResolution)
			f.Must(err)
			published, err := os.ReadFile(file)
			f.Must(err)
			if !bytes.Equal(published, stored) {
				t.Fatal("publication changed the normalised bytes")
			}
			if artifact == "changed" || artifact == "stale" {
				if artifact == "stale" {
					v.Rationale = "later submission"
					_, err = panel.Submit(target, paneltest.Bytes(t, v), verifyResolution)
					f.Must(err)
				} else {
					stored = append(stored, ' ')
				}
				f.Must(os.WriteFile(file, stored, 0600))
				f.Must(f.Store.SetStatusIf(id, "in_progress", "closed"))
				state, err := kernel.ReadState(f.Store, f.SpecID, f.SpecDir)
				f.Must(err)
				_, err = kernel.Submit(state, kernel.SubmitOptions{Step: id, Repair: true, Reason: "recover raw close"})
				if err == nil || !strings.Contains(err.Error(), "resubmit through the slot tool call") {
					t.Fatalf("repair accepted bytes without the latest hash: %v", err)
				}
				if _, has := actorRecord(t, f, id).Metadata[kernel.KeyRecord]; has {
					t.Fatal("refused repair wrote a record")
				}
				return
			}
			f.Must(f.Store.SetStatusIf(id, "in_progress", "closed"))
			if artifact == "attempt-alias" {
				incoming := attemptVerdict(t, f, "R1", string(stored))
				f.Must(os.Rename(incoming, incoming+".incoming"))
				f.Must(os.Symlink(file, incoming))
				_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Repair: true, Reason: "recover raw close", Artifact: incoming})
				if err == nil || !strings.Contains(err.Error(), "verdict file is larger than") {
					t.Fatalf("attempt file bypassed incoming limit: %v", err)
				}
				if _, has := actorRecord(t, f, id).Metadata[kernel.KeyRecord]; has {
					t.Fatal("oversize attempt wrote a record")
				}
				return
			}
			useDefaultRules(t)
			out := reduce(t, f, false)
			if !hasRepairRun(out, id) {
				t.Fatal("stored panel verdict did not offer repair")
			}
			o := kernel.SubmitOptions{Step: id, Repair: true, Reason: "recover raw close"}
			if artifact == "explicit" {
				o.Artifact = file
			}
			_, err = kernel.Submit(f.State(), o)
			f.Must(err)
			row, receipt := actorRecord(t, f, id), actorReceipt(t, f, id)
			got, err := kernel.ReceiptBytes(row, receipt)
			f.Must(err)
			if !bytes.Equal(got, stored) || !receipt.Repaired || row.Status != "closed" {
				t.Fatal("repair changed or did not receipt the stored verdict")
			}
		})
	}
}

func TestS135RepairIncomingLimit(t *testing.T) {
	for _, artifact := range []string{"implicit", "explicit"} {
		t.Run(artifact, func(t *testing.T) {
			f, id, lease, subject := slotRecordFixture(t)
			v := paneltest.Verdict("REQUEST_CHANGES")
			v.Model, v.ReviewedSHA, v.Rationale = "test-model", subject, strings.Repeat("r", 2*panel.MaxVerdictBytes)
			raw := paneltest.Bytes(t, v)
			path, err := kernel.SlotVerdictPath(f.State(), id)
			f.Must(err)
			file := filepath.Join(f.Root, path)
			f.Must(os.WriteFile(file, raw, 0600))
			state, err := kernel.ReadState(f.Store, f.SpecID, f.SpecDir)
			f.Must(err)
			_, err = kernel.Submit(state, kernel.SubmitOptions{Step: id, Lease: lease.Token, Artifact: file})
			if err == nil || !strings.Contains(err.Error(), "verdict file is larger than") {
				t.Fatalf("normal submit accepted oversized input: %v", err)
			}
			f.Must(f.Store.SetStatusIf(id, "in_progress", "closed"))
			o := kernel.SubmitOptions{Step: id, Repair: true, Reason: "recover raw close"}
			if artifact == "explicit" {
				o.Artifact = file
			}
			_, err = kernel.Submit(state, o)
			if err == nil || !strings.Contains(err.Error(), "resubmit through the slot tool call") {
				t.Fatalf("repair accepted oversized input without a submission: %v", err)
			}
			row := actorRecord(t, f, id)
			if _, has := row.Metadata[kernel.KeyRecord]; has {
				t.Fatal("refused repair wrote a record")
			}
			if _, has := row.Metadata[kernel.KeyClose]; has {
				t.Fatal("refused repair wrote a receipt")
			}
		})
	}
}

func TestS135RepairStoredNormalise(t *testing.T) {
	for _, kind := range []string{"APPROVE", "REQUEST_CHANGES"} {
		for _, artifact := range []string{"implicit", "explicit", "metadata"} {
			t.Run(kind+"/"+artifact, func(t *testing.T) {
				f, id, _, subject := slotRecordFixture(t)
				v := paneltest.Verdict(kind)
				v.Model, v.ReviewedSHA = "test-model", subject
				v.Rationale = strings.Repeat("r", 10240) + " /Users/" + "private/source"
				v.InputsRead = []string{"source.go"}
				for i := 0; i < 100; i++ {
					v.CommandsRun = append(v.CommandsRun, panel.CommandRun{Cmd: "/Users/" + "private/source " + strings.Repeat("c", 4000), Exit: "0", Tail: strings.Repeat("t", 4096)})
				}
				raw := paneltest.Bytes(t, v)
				path, err := kernel.SlotVerdictPath(f.State(), id)
				f.Must(err)
				file := filepath.Join(f.Root, path)
				f.Must(os.MkdirAll(filepath.Dir(file), 0755))
				f.Must(os.WriteFile(file, raw, 0600))
				if artifact == "metadata" {
					f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyRecord, string(raw))))
				}
				f.Must(f.Store.SetStatusIf(id, "in_progress", "closed"))
				opts := kernel.SubmitOptions{Step: id, Repair: true, Reason: "recover raw close"}
				if artifact == "explicit" {
					opts.Artifact = file
				}
				_, err = kernel.Submit(f.State(), opts)
				f.Must(err)
				row, receipt := actorRecord(t, f, id), actorReceipt(t, f, id)
				stored, err := kernel.ReceiptBytes(row, receipt)
				f.Must(err)
				// Decode the actual bytes, without a reader that can normalise them.
				var got panel.VerdictV2
				f.Must(json.Unmarshal(stored, &got))
				if len(stored) >= len(raw) || strings.Contains(string(stored), "/Users/") || bytes.Contains(stored, []byte(`"inputs_read"`)) {
					t.Fatal("repair did not slim and redact the stored bytes")
				}
				if got.ReviewedSHA != subject || receipt.RecordSHA256 != digestOf(string(stored)) {
					t.Fatal("repair did not resolve the commit or bind the stored bytes")
				}
				if kind == "APPROVE" && len(got.Rationale) > 500 {
					t.Fatal("repair did not cap the rationale")
				}
				if kind == "REQUEST_CHANGES" && got.Rationale != panel.RedactFindingPaths(v.Rationale) {
					t.Fatal("repair shortened blocking text")
				}
				if len(got.CommandsRun) != 100 {
					t.Fatal("repair lost commands")
				}
				for _, cmd := range got.CommandsRun {
					if len(cmd.Cmd) > 160 || cmd.Tail != "" {
						t.Fatal("repair retained command output or an uncapped command")
					}
				}
			})
		}
	}
}

func TestS135StateOversizeSlotRecovery(t *testing.T) {
	for _, slot := range []string{"R1", "R2"} {
		for _, size := range []int{2 * panel.MaxVerdictBytes, panel.MaxStoredVerdictBytes + 1} {
			t.Run(fmt.Sprintf("%s/%d", slot, size), func(t *testing.T) {
				f, id, lease, subject := slotRecordFixture(t)
				path, err := kernel.SlotVerdictPath(f.State(), id)
				f.Must(err)
				file := filepath.Join(f.Root, filepath.Dir(path), slot+"-round-1.json")
				v := paneltest.Verdict("REQUEST_CHANGES")
				v.Slot, v.Model, v.ReviewedSHA, v.Rationale = slot, "test-model", subject, strings.Repeat("x", size)
				f.Must(os.WriteFile(file, paneltest.Bytes(t, v), 0600))
				state, err := kernel.ReadState(f.Store, f.SpecID, f.SpecDir)
				f.Must(err)
				if len(state.Verdicts[file]) != 0 {
					t.Fatal("scan accepted an oversized unmatched verdict")
				}
				res, err := kernel.TallyPanel(state, state.Panels[0])
				f.Must(err)
				if res.PassRule(true) {
					t.Fatal("oversized unmatched file passed the panel")
				}
				v = paneltest.Verdict("APPROVE")
				v.Model, v.ReviewedSHA = "test-model", subject
				incoming := attemptVerdict(t, f, "R1", string(paneltest.Bytes(t, v)))
				target := panel.SubmitTarget{Dir: filepath.Dir(file), Slot: "R1", Round: 1}
				_, err = kernel.Submit(state, kernel.SubmitOptions{Step: id, Lease: lease.Token, Artifact: incoming, BeforeClose: func(fresh kernel.State, receipt kernel.Receipt) error {
					stored, err := kernel.ReceiptBytes(fresh.Records[id], receipt)
					if err != nil {
						return err
					}
					_, err = panel.SubmitStored(target, stored, verifyResolution)
					return err
				}})
				f.Must(err)
				_, err = kernel.ReadState(f.Store, f.SpecID, f.SpecDir)
				f.Must(err)
				if actorRecord(t, f, id).Status != "closed" {
					t.Fatal("slot submit did not close")
				}
			})
		}
	}
}

func TestS135StateGrownResubmitRecovery(t *testing.T) {
	f, id, lease, subject := slotRecordFixture(t)
	path, err := kernel.SlotVerdictPath(f.State(), id)
	f.Must(err)
	file := filepath.Join(f.Root, path)
	target := panel.SubmitTarget{Dir: filepath.Dir(file), Slot: "R1", Round: 1}
	v := paneltest.Verdict("REQUEST_CHANGES")
	v.Model, v.ReviewedSHA, v.Rationale = "test-model", subject, strings.Repeat("/tmp/ ", 70000)
	_, err = panel.Submit(target, paneltest.Bytes(t, v), verifyResolution)
	f.Must(err)
	old, err := os.ReadFile(file)
	f.Must(err)
	if len(old) <= panel.MaxVerdictBytes {
		t.Fatal("publication must exceed the incoming limit")
	}
	v.Rationale += "changed"
	raw := paneltest.Bytes(t, v)
	target.AfterAppend = func() error { return fmt.Errorf("injected append failure") }
	_, err = panel.Submit(target, raw, verifyResolution)
	if err == nil || !strings.Contains(err.Error(), "injected append failure") {
		t.Fatalf("append seam did not fail: %v", err)
	}
	state, err := kernel.ReadState(f.Store, f.SpecID, f.SpecDir)
	f.Must(err)
	incoming := attemptVerdict(t, f, "R1", string(raw))
	target.AfterAppend = nil
	_, err = kernel.Submit(state, kernel.SubmitOptions{Step: id, Lease: lease.Token, Artifact: incoming, BeforeClose: func(fresh kernel.State, receipt kernel.Receipt) error {
		stored, err := kernel.ReceiptBytes(fresh.Records[id], receipt)
		if err != nil {
			return err
		}
		_, err = panel.SubmitStored(target, stored, verifyResolution)
		return err
	}})
	f.Must(err)
	_, err = kernel.ReadState(f.Store, f.SpecID, f.SpecDir)
	f.Must(err)
	got, err := os.ReadFile(file)
	f.Must(err)
	want, _, err := panel.NormaliseVerdict(raw, nil)
	f.Must(err)
	if !bytes.Equal(got, want) {
		t.Fatal("retry did not publish the same resubmit")
	}
}
