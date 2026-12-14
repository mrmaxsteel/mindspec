package kernel_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
)

func verifyResolution(panel.Panel, panel.RosterSlot) (panel.SubmitResolution, error) {
	return panel.SubmitResolution{Family: "harness", Model: "test-model", RunnerKind: "harness", RunnerSource: "default"}, nil
}

func verifyRecord(t *testing.T, f *kerneltest.Fixture, gate string, reproduced int) (string, kernel.VerifyRecord) {
	t.Helper()
	round, _, err := kernel.Decode[kernel.GateRound](record(t, f, gate).Metadata, kernel.KeyRound)
	f.Must(err)
	step := record(t, f, round.Verify)
	findings, _, err := kernel.Decode[[]kernel.Finding](step.Metadata, kernel.KeyFindings)
	f.Must(err)
	sub, _, err := kernel.Decode[kernel.Subject](step.Metadata, kernel.KeySubject)
	f.Must(err)
	v := kernel.VerifyRecord{Step: step.Key(), Subject: sub.Commit, Returns: []kernel.VerifyReturn{}}
	for i, finding := range findings {
		ret := kernel.VerifyReturn{Slot: finding.Slot, Round: finding.Round, Finding: finding.Finding, FindingSHA256: finding.FindingSHA256, Return: "refuted", Ground: "disproven", Reason: "local check", Evidence: "https://example.invalid/evidence"}
		if i < reproduced {
			ret.Return, ret.Ground, ret.Reason, ret.Evidence = "reproduced", "", "", ""
		}
		v.Returns = append(v.Returns, ret)
	}
	return step.Key(), v
}

func submitVerify(t *testing.T, f *kerneltest.Fixture, v kernel.VerifyRecord, lease kernel.LeaseResult, before func(kernel.State, kernel.Receipt) error) (kernel.Output, error) {
	t.Helper()
	data, err := json.Marshal(v)
	f.Must(err)
	return submitActor(t, f, kernel.SubmitOptions{Step: v.Step, Token: lease.SubmissionToken, Record: recordFile(t, string(data)), BeforeClose: before})
}

func reproduceVerify(t *testing.T, f *kerneltest.Fixture, gate string) kernel.Output {
	t.Helper()
	reduce(t, f, true)
	step, v := verifyRecord(t, f, gate, int(^uint(0)>>1))
	lease, err := testLease(t, f, kernel.LeaseOptions{Step: step}, kernel.LeaseDeps{})
	f.Must(err)
	out, err := submitVerify(t, f, v, lease, nil)
	f.Must(err)
	return out
}

func TestS134Verify_Outcomes(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, final := range []bool{false, true} {
		for _, verdict := range []string{panel.VerdictRequestChanges, panel.VerdictReject} {
			for _, reproduced := range []int{0, 1} {
				t.Run(fmt.Sprintf("final=%t/%s/reproduced=%d", final, verdict, reproduced), func(t *testing.T) {
					f := reducerFixture(t)
					gate := f.Items[0] + ".review"
					if final {
						for _, item := range f.Items {
							doneItem(t, f, item)
						}
						gate = f.Epic + ".final"
					}
					refusedPanel(t, f, gate, "review", 1, verdict)
					before := kerneltest.Snapshot(t, f)
					probe := reduce(t, f, false)
					if !action(probe, gate+".r1.verify") || action(probe, gate+".r2.fix") || len(probe.Decisions) != 0 || kerneltest.Snapshot(t, f) != before {
						t.Fatalf("refused round did not propose only a read-only verify: %+v", probe)
					}
					reduce(t, f, true)
					count, err := kernel.RoundsForGate(f.State(), gate)
					f.Must(err)
					id, v := verifyRecord(t, f, gate, reproduced)
					lease, err := testLease(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
					f.Must(err)
					out, err := submitVerify(t, f, v, lease, nil)
					f.Must(err)
					after, err := kernel.RoundsForGate(f.State(), gate)
					f.Must(err)
					if count != after {
						t.Fatalf("verify added a round: %d -> %d", count, after)
					}
					g := record(t, f, gate)
					if reproduced == 0 {
						receipt, _, _ := kernel.Decode[kernel.Receipt](g.Metadata, kernel.KeyClose)
						if g.Status != "closed" || receipt.Kind != "passed" || receipt.Retally != "verify" {
							t.Fatalf("no reproduced findings must pass by verify: %+v", g)
						}
						f.Must(kernel.CheckPassedGate(f.State(), gate))
						fix, err := f.Store.Lookup(gate + ".r2.fix")
						f.Must(err)
						if fix != nil || len(out.Decisions) != 0 {
							t.Fatalf("all-refuted verify created an outcome: %+v", out)
						}
					} else {
						fix := record(t, f, gate+".r2.fix")
						findings, _, err := kernel.Decode[[]kernel.Finding](fix.Metadata, kernel.KeyReproduced)
						f.Must(err)
						if g.Status == "closed" || len(findings) != 1 || findings[0].Slot != v.Returns[0].Slot || findings[0].FindingSHA256 != v.Returns[0].FindingSHA256 {
							t.Fatalf("fix scope is not exactly the reproduced finding: %+v", fix)
						}
						wantDecisions := 0
						if verdict == panel.VerdictReject {
							wantDecisions = 1
						}
						if len(out.Decisions) != wantDecisions {
							t.Fatalf("wrong reject decision: %+v", out)
						}
					}
				})
			}
		}
	}
}

func TestS134Verify_VetoFiles(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, unexpected := range []bool{false, true} {
		t.Run(fmt.Sprint(unexpected), func(t *testing.T) {
			f := reducerFixture(t)
			gate := f.Items[0] + ".review"
			registerGate(t, f, gate, "review", 1)
			dir := filepath.Join(f.SpecDir, "reviews", "review")
			for i := 1; i <= 3; i++ {
				v := paneltest.Verdict(panel.VerdictApprove)
				if !unexpected && i == 1 {
					v = paneltest.Verdict(panel.VerdictRequestChanges)
					v.HardBlock = true
					v.Rationale = "retain this full veto rationale /Users/" + strings.Repeat("x", 8) + "/private/source.go"
					v.ConcreteChangesRequired[0].Text = "retain this full veto change /tmp/private/change.txt"
					v.ConcreteChangesRequired = append(v.ConcreteChangesRequired, v.ConcreteChangesRequired[0])
					v.ConcreteChangesRequired[1].Text = "retain the second full veto change"
				}
				v.Slot, v.ReviewedSHA, v.Model = fmt.Sprintf("R%d", i), gateHead(t, f, gate), "test-model"
				data := paneltest.Bytes(t, v)
				_, err := panel.Submit(authorisePanelTest(t, panel.SubmitTarget{Dir: dir, Spec: f.SpecID, Panel: "review", Slot: v.Slot, Round: 1}), data, verifyResolution)
				f.Must(err)
				closeSlotPass(t, f, gate+".r1."+v.Slot, data)
			}
			if unexpected {
				put(t, filepath.Join(dir, "R9-round-1.json"), `{"verdict":"REJECT","rationale":"stray veto /tmp/private/source.go","concrete_changes_required":["stray change /tmp/private/change.txt"]}`)
			}
			reduce(t, f, true)
			id, v := verifyRecord(t, f, gate, 1)
			findings, _, err := kernel.Decode[[]kernel.Finding](record(t, f, id).Metadata, kernel.KeyFindings)
			f.Must(err)
			if len(findings) != 1 || findings[0].Finding != "veto" || unexpected && findings[0].Slot != "R9" {
				t.Fatalf("veto files did not give exactly one veto: %+v", findings)
			}
			if !unexpected && findings[0].Text != "retain this full veto rationale <path>\nretain this full veto change <path>\nretain the second full veto change" {
				t.Fatalf("veto lost its fix text: %+v", findings)
			}
			if unexpected && findings[0].Text != "stray veto <path>\nstray change <path>" {
				t.Fatalf("stray veto lost its redacted text: %+v", findings)
			}
			data, err := os.ReadFile(filepath.Join(dir, findings[0].Slot+"-round-1.json"))
			f.Must(err)
			wantDigest := fmt.Sprintf("%x", sha256.Sum256(data))
			if !unexpected {
				wantDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(findings[0].Text)))
			}
			if findings[0].FindingSHA256 != wantDigest {
				t.Fatal("veto digest does not pin its redacted text or unparseable bytes")
			}
			lease, err := testLease(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
			f.Must(err)
			bad := v
			bad.Returns = append([]kernel.VerifyReturn{}, v.Returns...)
			bad.Returns[0].Finding = "ccr[0]"
			_, err = submitVerify(t, f, bad, lease, nil)
			if err == nil || !strings.Contains(err.Error(), "unknown") || record(t, f, id).Status == "closed" {
				t.Fatalf("a veto accepted a ccr return: %v", err)
			}
			out, err := submitVerify(t, f, v, lease, nil)
			f.Must(err)
			if unexpected && len(out.Decisions) != 1 || !unexpected && len(out.Decisions) != 0 {
				t.Fatalf("hard-block and REJECT veto decisions differ: %+v", out)
			}
			fix := record(t, f, gate+".r2.fix")
			reproduced, _, err := kernel.Decode[[]kernel.Finding](fix.Metadata, kernel.KeyReproduced)
			f.Must(err)
			if fix.Status != "open" || !reflect.DeepEqual(reproduced, findings) {
				t.Fatalf("fix must keep exactly the full veto finding: got %+v want %+v", reproduced, findings)
			}
		})
	}

	for _, tc := range []struct {
		name string
		body string
	}{
		{"empty-reject", `{"verdict":"REJECT"}`},
		{"empty-object", `{}`},
		{"empty-unknown-verdict", `{"verdict":"BOGUS"}`},
		{"empty-hard-block", `{"verdict":"APPROVE","hard_block":true}`},
		{"empty-ccr-items", `{"verdict":"REJECT","rationale":"","concrete_changes_required":["",""]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := reducerFixture(t)
			gate := f.Items[0] + ".review"
			registerGate(t, f, gate, "review", 1)
			dir := filepath.Join(f.SpecDir, "reviews", "review")
			for i := 1; i <= 3; i++ {
				v := paneltest.Verdict(panel.VerdictApprove)
				v.Slot, v.ReviewedSHA, v.Model = fmt.Sprintf("R%d", i), gateHead(t, f, gate), "test-model"
				data := paneltest.Bytes(t, v)
				_, err := panel.Submit(authorisePanelTest(t, panel.SubmitTarget{Dir: dir, Spec: f.SpecID, Panel: "review", Slot: v.Slot, Round: 1}), data, verifyResolution)
				f.Must(err)
				closeSlotPass(t, f, gate+".r1."+v.Slot, data)
			}
			put(t, filepath.Join(dir, "R9-round-1.json"), tc.body)
			reduce(t, f, true)
			id, v := verifyRecord(t, f, gate, 1)
			findings, _, err := kernel.Decode[[]kernel.Finding](record(t, f, id).Metadata, kernel.KeyFindings)
			f.Must(err)
			want := kernel.Finding{Slot: "R9", Round: 1, Finding: "veto", FindingSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(tc.body))), Text: "the verdict file gives no reason"}
			if !reflect.DeepEqual(findings, []kernel.Finding{want}) {
				t.Fatalf("empty veto must name its missing reason and keep the file digest: got %+v want %+v", findings, want)
			}
			lease, err := testLease(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
			f.Must(err)
			_, err = submitVerify(t, f, v, lease, nil)
			f.Must(err)
			reproduced, _, err := kernel.Decode[[]kernel.Finding](record(t, f, gate+".r2.fix").Metadata, kernel.KeyReproduced)
			f.Must(err)
			if !reflect.DeepEqual(reproduced, findings) {
				t.Fatalf("fix lost the veto reason: got %+v want %+v", reproduced, findings)
			}
		})
	}

	t.Run("stray-malformed-request-changes", func(t *testing.T) {
		f := reducerFixture(t)
		gate := f.Items[0] + ".review"
		registerGate(t, f, gate, "review", 1)
		dir := filepath.Join(f.SpecDir, "reviews", "review")
		for i := 1; i <= 3; i++ {
			v := paneltest.Verdict(panel.VerdictApprove)
			v.Slot, v.ReviewedSHA, v.Model = fmt.Sprintf("R%d", i), gateHead(t, f, gate), "test-model"
			data := paneltest.Bytes(t, v)
			_, err := panel.Submit(authorisePanelTest(t, panel.SubmitTarget{Dir: dir, Spec: f.SpecID, Panel: "review", Slot: v.Slot, Round: 1}), data, verifyResolution)
			f.Must(err)
			closeSlotPass(t, f, gate+".r1."+v.Slot, data)
		}
		put(t, filepath.Join(dir, "R9-round-1.json"), `{"verdict":"REQUEST_CHANGES","rationale":"stray malformed request","concrete_changes_required":5}`)
		res, err := panel.Tally(dir)
		f.Must(err)
		if !res.Complete() || res.PassRule(true) || len(res.Unexpected) != 1 || !res.Unexpected[0].Invalid {
			t.Fatalf("fixture must be refused by one malformed off-roster verdict: %+v", res)
		}
		reduce(t, f, true)
		id, v := verifyRecord(t, f, gate, 1)
		findings, _, err := kernel.Decode[[]kernel.Finding](record(t, f, id).Metadata, kernel.KeyFindings)
		f.Must(err)
		if len(findings) != 1 || findings[0].Slot != "R9" || findings[0].Finding != "veto" || findings[0].Text != "stray malformed request" {
			t.Fatalf("malformed off-roster REQUEST_CHANGES must give exactly one veto: %+v", findings)
		}
		lease, err := testLease(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
		f.Must(err)
		out, err := submitVerify(t, f, v, lease, nil)
		f.Must(err)
		reproduced, _, err := kernel.Decode[[]kernel.Finding](record(t, f, gate+".r2.fix").Metadata, kernel.KeyReproduced)
		f.Must(err)
		if len(out.Decisions) != 0 || !reflect.DeepEqual(reproduced, findings) {
			t.Fatalf("malformed veto must create only its scoped fix: %+v %+v", out, reproduced)
		}
	})
}

func TestS134Verify_CrashAndConflict(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, conflict := range []string{"none", "bytes", "take"} {
		t.Run(conflict, func(t *testing.T) {
			t.Cleanup(kernel.ReplaceCloseWriteHookForTest("verify", func(s kernel.State, r kernel.Record, receipt kernel.Receipt) ([]kernel.Write, error) {
				writes, err := kernel.VerifyCloseWritesForTest(s, r, receipt)
				if err != nil {
					return nil, err
				}
				for _, w := range writes {
					if w.Panel == nil {
						continue
					}
					for _, line := range w.Panel.Records {
						var event struct {
							CreatedAt string `json:"created_at"`
						}
						if err := json.Unmarshal(line, &event); err != nil {
							t.Fatal(err)
						}
						if event.CreatedAt != receipt.At {
							t.Fatalf("prepared record or row created_at %s differs from closing at %s", event.CreatedAt, receipt.At)
						}
					}
				}
				return writes, nil
			}))
			f := reducerFixture(t)
			gate := f.Items[0] + ".review"
			refusedPanel(t, f, gate, "review", 1, panel.VerdictRequestChanges)
			approval := paneltest.Verdict(panel.VerdictApprove)
			approval.Slot, approval.ReviewedSHA, approval.Model = "R3", gateHead(t, f, gate), "test-model"
			data := paneltest.Bytes(t, approval)
			_, err := panel.Submit(authorisePanelTest(t, panel.SubmitTarget{Dir: filepath.Join(f.SpecDir, "reviews", "review"), Spec: f.SpecID, Panel: "review", Slot: "R3", Round: 1}), data, verifyResolution)
			f.Must(err)
			kerneltest.SlotReceipt(f, gate+".r1.R3", data)
			reduce(t, f, true)
			id, v := verifyRecord(t, f, gate, 0)
			lease, err := testLease(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
			f.Must(err)
			killed := errors.New("killed after close writes")
			kerneltest.FailCloseOnce(f, id, killed)
			_, err = submitVerify(t, f, v, lease, nil)
			if !errors.Is(err, killed) {
				t.Fatalf("kill seam did not run: %v", err)
			}
			r := record(t, f, id)
			pin, _, err := kernel.Decode[kernel.Closing](r.Metadata, kernel.KeyClosing)
			f.Must(err)
			if r.Status == "closed" || r.Metadata[kernel.KeyClose] != nil {
				t.Fatalf("crash fixture has a receipt: %+v", r)
			}
			kerneltest.SetClock(t, fixedTime.Add(time.Second))
			if conflict != "none" {
				v.Returns[1].Return = "reproduced"
				v.Returns[0].Evidence = "https://example.invalid/new-evidence"
				if conflict == "bytes" {
					// The pin remains binding at a later commit. A panel-only
					// commit does not replace this round's review subject.
					reducerGit(t, f, "symbolic-ref", "HEAD", "refs/heads/bead/"+f.Items[0])
					reducerGit(t, f, "add", "-f", "--", filepath.Join(f.SpecDir, "reviews", "review"))
					reducerGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "persist crash-era panel evidence")
				}
				if conflict == "take" {
					lease, err = testLease(t, f, kernel.LeaseOptions{Step: id, Take: true, Reason: "retry after crash"}, kernel.LeaseDeps{})
					f.Must(err)
				}
			}
			beforeRetry := kerneltest.Snapshot(t, f)
			_, err = submitVerify(t, f, v, lease, nil)
			if conflict == "none" {
				f.Must(err)
				returns, _, err := kernel.Decode[[]kernel.VerifyReturn](record(t, f, id).Metadata, kernel.KeyReturns)
				f.Must(err)
				if !reflect.DeepEqual(returns, v.Returns) {
					t.Fatal("matching retry did not restore mindspec_returns")
				}
				receipt, _, _ := kernel.Decode[kernel.Receipt](record(t, f, id).Metadata, kernel.KeyClose)
				if receipt.At != pin.At.UTC().Format(time.RFC3339Nano) {
					t.Fatalf("rerun changed closing time: %+v %+v", pin, receipt)
				}
				res, err := panel.Tally(filepath.Join(f.SpecDir, "reviews", "review"))
				f.Must(err)
				if len(res.Panel.Refutations) != len(v.Returns) {
					t.Fatal("matching retry duplicated panel refutations")
				}
				for _, ref := range res.Panel.Refutations {
					if ref.CreatedAt != receipt.At {
						t.Fatal("matching retry changed a panel refutation's created_at")
					}
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), "mindspec_closing") {
					t.Fatalf("conflicting submission accepted: %v", err)
				}
				if kerneltest.Snapshot(t, f) != beforeRetry {
					t.Fatal("conflicting submission changed the store")
				}
				// Change the files so recomputing the pin cannot equal copying it.
				put(t, filepath.Join(f.SpecDir, "reviews", "review", "R9-round-1.json"), `{"verdict":"REJECT","rationale":"late stray veto"}`)
				reduce(t, f, true)
				next := record(t, f, id+".a2")
				from, has, err := kernel.Decode[kernel.From](next.Metadata, kernel.KeyFrom)
				f.Must(err)
				if !has || string(from) != id {
					t.Fatalf("conflict retry mindspec_from = %q, want %q", from, id)
				}
				for _, key := range []string{kernel.KeyFindings, kernel.KeyRead} {
					if !reflect.DeepEqual(r.Metadata[key], next.Metadata[key]) {
						t.Fatalf("conflict retry lost %s", key)
					}
				}
				// Restore the pinned file set before the remaining close assertions.
				f.Must(os.Rename(filepath.Join(f.SpecDir, "reviews", "review", "R9-round-1.json"), filepath.Join(t.TempDir(), "late-veto.json")))
				res, err := panel.Tally(filepath.Join(f.SpecDir, "reviews", "review"))
				f.Must(err)
				if kernel.FilterDispositions(f.State(), gate, res).PassRule(true) {
					t.Fatal("unfinished retired verify discharged findings")
				}
				lease, err = testLease(t, f, kernel.LeaseOptions{Step: next.Key()}, kernel.LeaseDeps{})
				f.Must(err)
				v.Step = next.Key()
				_, err = submitVerify(t, f, v, lease, nil)
				f.Must(err)
				fix := record(t, f, gate+".r2.fix")
				reproduced, _, _ := kernel.Decode[[]kernel.Finding](fix.Metadata, kernel.KeyReproduced)
				if len(reproduced) != 1 || reproduced[0].Slot != v.Returns[1].Slot {
					t.Fatalf("retired records changed fix scope: %+v", reproduced)
				}
			}
			lines, err := panel.ReadLedger(filepath.Join(f.SpecDir, "reviews", "review"))
			f.Must(err)
			counts := map[string]int{}
			for _, line := range lines {
				var event panel.RefutationRecord
				f.Must(json.Unmarshal(line, &event))
				if event.Record == panel.RecordRefutation {
					counts[event.VerifyStep+"/"+event.Slot]++
					if event.VerifyStep == id && event.CreatedAt != pin.At.UTC().Format(time.RFC3339Nano) {
						t.Fatal("rerun changed a record's created_at")
					}
				}
				var row panel.DispositionRow
				f.Must(json.Unmarshal(line, &row))
				if row.Record == panel.RecordDisposition && strings.HasSuffix(row.ID, ":"+id) && row.CreatedAt != pin.At.UTC().Format(time.RFC3339Nano) {
					t.Fatal("rerun changed a row's created_at")
				}
			}
			for _, ret := range v.Returns {
				if counts[id+"/"+ret.Slot] != 1 {
					t.Fatalf("crash retry duplicated or lost records: %+v", counts)
				}
			}
		})
	}
}

func TestS134Verify_FilterTimesAndCopy(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f := reducerFixture(t)
	gate := f.Items[0] + ".review"
	refusedPanel(t, f, gate, "review", 1, panel.VerdictRequestChanges)
	reduce(t, f, true)
	id, v := verifyRecord(t, f, gate, 1)
	lease, err := testLease(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	f.Must(err)
	_, err = submitVerify(t, f, v, lease, nil)
	f.Must(err)
	for _, tc := range []struct {
		created, at string
		keep        bool
	}{{"2026-01-02T03:04:05Z", "2026-01-02T03:04:05.5Z", false}, {"2026-01-02T03:04:05.5Z", "2026-01-02T03:04:05.5Z", false}, {"2026-01-02T03:04:05.6Z", "2026-01-02T03:04:05.5Z", true}} {
		r := record(t, f, id)
		receipt, _, _ := kernel.Decode[kernel.Receipt](r.Metadata, kernel.KeyClose)
		receipt.At = tc.at
		f.Must(f.Store.WriteReceipt(id, receipt))
		if got := kernel.KeepDisposition(f.State(), gate, 1, "", tc.created); got != tc.keep {
			t.Fatalf("parsed time filter(%s, %s)=%t want %t", tc.created, tc.at, got, tc.keep)
		}
	}
	res, err := panel.Tally(filepath.Join(f.SpecDir, "reviews", "review"))
	f.Must(err)
	res.Panel.Refutations = append(res.Panel.Refutations, panel.Refutation{Slot: "R1", Round: 1, VerifyStep: gate + ".r1.verify.a99", Finding: "ccr[0]"})
	before, err := json.Marshal(res.Panel)
	f.Must(err)
	filtered := kernel.FilterDispositions(f.State(), gate, res)
	filtered.Panel.Refutations = nil
	after, err := json.Marshal(res.Panel)
	f.Must(err)
	if string(before) != string(after) || filtered.Panel == res.Panel {
		t.Fatal("filter mutated the tallied panel")
	}
}

func TestS134Verify_Incomplete(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, bad := range []string{"VOID", "INVALID", "edited"} {
		t.Run(bad, func(t *testing.T) {
			f := reducerFixture(t)
			gate := f.Items[0] + ".review"
			registerGate(t, f, gate, "review", 1)
			head := gateHead(t, f, gate)
			dir := filepath.Join(f.SpecDir, "reviews", "review")
			for i := 1; i <= 3; i++ {
				word := panel.VerdictApprove
				if bad == "VOID" && i == 1 {
					word = "VOID"
				}
				v := paneltest.Verdict(word)
				v.Slot, v.ReviewedSHA, v.Model = fmt.Sprintf("R%d", i), head, "test-model"
				data := paneltest.Bytes(t, v)
				_, err := panel.Submit(authorisePanelTest(t, panel.SubmitTarget{Dir: dir, Spec: f.SpecID, Panel: "review", Slot: v.Slot, Round: 1}), data, verifyResolution)
				f.Must(err)
				closeSlotPass(t, f, gate+".r1."+v.Slot, data)
				if i == 1 && bad != "VOID" {
					content := `{"verdict":"INVALID"}`
					if bad == "edited" {
						content = string(paneltest.Bytes(t, v)) + " "
					}
					put(t, filepath.Join(dir, "R1-round-1.json"), content)
					if bad == "edited" {
						reducerGit(t, f, "symbolic-ref", "HEAD", "refs/heads/bead/"+f.Items[0])
						reducerGit(t, f, "add", "-f", "--", dir)
						reducerGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "edit closed verdict before final slot")
					}
				}
			}
			out := reduce(t, f, true)
			if action(out, gate+".r1.verify") || !action(out, gate+".r1.R1.a2") {
				t.Fatalf("incomplete tally gave a verify instead of slot a2: %+v", out)
			}
			v := paneltest.Verdict(panel.VerdictApprove)
			v.ReviewedSHA, v.Model = head, "test-model"
			_, err := panel.Submit(authorisePanelTest(t, panel.SubmitTarget{Dir: dir, Spec: f.SpecID, Panel: "review", Slot: "R1", Round: 1}), paneltest.Bytes(t, v), verifyResolution)
			f.Must(err)
			id := gate + ".r1.R1.a2"
			lease, err := testLease(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
			f.Must(err)
			reducerGit(t, f, "symbolic-ref", "HEAD", "refs/heads/bead/"+f.Items[0])
			reducerGit(t, f, "add", "-f", "--", dir)
			reducerGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "replacement approval")
			_, err = submitActor(t, f, kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Artifact: filepath.Join(dir, "R1-round-1.json")})
			f.Must(err)
			f.Must(kernel.CheckPassedGate(f.State(), gate))
		})
	}
}

func TestS134Verify_ChangedBeforeApply(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f := reducerFixture(t)
	gate := f.Items[0] + ".review"
	refusedPanel(t, f, gate, "review", 1, panel.VerdictRequestChanges)
	reduce(t, f, true)
	id, v := verifyRecord(t, f, gate, 0)
	// Commit names accepted by panel refute are accepted by verify too.
	v.Returns[0].Evidence = "HEAD"
	lease, err := testLease(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	f.Must(err)
	_, err = submitVerify(t, f, v, lease, func(kernel.State, kernel.Receipt) error {
		for i := 1; i <= 3; i++ {
			slot := fmt.Sprintf("R%d", i)
			verdict := paneltest.Verdict(panel.VerdictApprove)
			verdict.Slot, verdict.ReviewedSHA, verdict.Model = slot, v.Subject, "test-model"
			data := paneltest.Bytes(t, verdict)
			_, err := panel.Submit(authorisePanelTest(t, panel.SubmitTarget{Dir: filepath.Join(f.SpecDir, "reviews", "review"), Spec: f.SpecID, Panel: "review", Slot: slot, Round: 1}), data, verifyResolution)
			f.Must(err)
			kerneltest.SlotReceipt(f, gate+".r1."+slot, data)
		}
		return nil
	})
	f.Must(err)
	round, _, err := kernel.Decode[kernel.GateRound](record(t, f, gate).Metadata, kernel.KeyRound)
	f.Must(err)
	if round.Verify != "" || record(t, f, gate).Status == "closed" {
		t.Fatal("changed findings applied the stale verify")
	}
	reduce(t, f, true)
	f.Must(kernel.CheckPassedGate(f.State(), gate))
	receipt, _, _ := kernel.Decode[kernel.Receipt](record(t, f, gate).Metadata, kernel.KeyClose)
	if receipt.Retally == "verify" {
		t.Fatal("stale returns supplied passing evidence")
	}
}

func TestS134Verify_Frozen(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f := reducerFixture(t)
	gate := f.Items[0] + ".review"
	refusedPanel(t, f, gate, "review", 1, panel.VerdictRequestChanges)
	reproduceVerify(t, f, gate)
	fix := gate + ".r2.fix"
	lease, err := testLease(t, f, kernel.LeaseOptions{Step: fix}, kernel.LeaseDeps{})
	f.Must(err)
	before := record(t, f, fix).Metadata[kernel.KeyReproduced]
	dir := filepath.Join(f.SpecDir, "reviews", "review")
	put(t, filepath.Join(dir, "R1-round-1.json"), `{"verdict":"APPROVE"}`)
	put(t, filepath.Join(dir, "R9-round-1.json"), `{"verdict":"REJECT"}`)
	out := reduce(t, f, true)
	if action(out, gate+".r1.verify.a2") || action(out, gate+".r1.R1.a2") || !reflect.DeepEqual(before, record(t, f, fix).Metadata[kernel.KeyReproduced]) {
		t.Fatalf("changed files thawed the applied verify: %+v", out)
	}
	extra := gate + ".r1.R2.a2"
	f.Create(extra, gate)
	reducerGit(t, f, "symbolic-ref", "HEAD", "refs/heads/bead/"+f.Items[0])
	commit := actorCommit(t, f, "fixed.txt", "fixed", "bead/"+f.Items[0])
	_, err = submitActor(t, f, kernel.SubmitOptions{Step: fix, Token: lease.SubmissionToken, Commit: commit})
	f.Must(err)
	round, _, _ := kernel.Decode[kernel.GateRound](record(t, f, gate).Metadata, kernel.KeyRound)
	receipt, _, err := kernel.Decode[kernel.Receipt](record(t, f, extra).Metadata, kernel.KeyClose)
	f.Must(err)
	if round.Round != 2 || round.Prior == nil || round.Prior.Verify != gate+".r1.verify" || record(t, f, extra).Status != "closed" || receipt.Kind != "superseded" {
		t.Fatalf("next round lost the frozen prior or open slot: %+v", round)
	}
}

func TestS134Verify_RetiredAttempt(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f := reducerFixture(t)
	gate := f.Items[0] + ".review"
	refusedPanel(t, f, gate, "review", 1, panel.VerdictRequestChanges)
	reduce(t, f, true)
	id, v := verifyRecord(t, f, gate, 0)
	lease, err := testLease(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	f.Must(err)
	newSubject := ""
	_, err = submitVerify(t, f, v, lease, func(kernel.State, kernel.Receipt) error {
		newSubject = beadCommit(t, f, "bead/"+f.Items[0])
		return nil
	})
	f.Must(err)
	if record(t, f, gate).Status == "closed" {
		t.Fatal("moved subject applied the old verify before judgement")
	}
	judge := gate + ".judge.a1"
	round, _, err := kernel.Decode[kernel.GateRound](record(t, f, gate).Metadata, kernel.KeyRound)
	f.Must(err)
	// The judgement producer is separate from the verify transition. Seed its
	// carry-over result, then exercise the real retirement and close writers.
	f.Must(f.Store.WriteReceipt(judge, kernel.Receipt{Kind: "superseded", Subject: newSubject}))
	f.Must(f.Store.SetStatusIf(judge, "open", "closed"))
	round.Judged = &kernel.Judged{Judge: judge, Value: "carry-over", NewSubject: newSubject}
	f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, round)))
	reduce(t, f, true)
	next, v2 := verifyRecord(t, f, gate, 1)
	if next != id+".a2" || v2.Subject != newSubject {
		t.Fatalf("judged subject did not retire the old verify: %+v", v2)
	}
	lease, err = testLease(t, f, kernel.LeaseOptions{Step: next}, kernel.LeaseDeps{})
	f.Must(err)
	_, err = submitVerify(t, f, v2, lease, nil)
	f.Must(err)
	if record(t, f, gate).Status == "closed" {
		t.Fatal("retired verify refutations discharged the reproduced finding")
	}
	fix := record(t, f, gate+".r2.fix")
	findings, _, err := kernel.Decode[[]kernel.Finding](fix.Metadata, kernel.KeyReproduced)
	f.Must(err)
	if len(findings) != 1 || findings[0].Slot != v2.Returns[0].Slot {
		t.Fatalf("retired verify changed the fix scope: %+v", findings)
	}
	res, err := panel.Tally(filepath.Join(f.SpecDir, "reviews", "review"))
	f.Must(err)
	old := 0
	for _, ref := range res.Panel.Refutations {
		if ref.VerifyStep == id {
			old++
		}
	}
	if old != len(v.Returns) {
		t.Fatal("retirement removed refutations from panel history")
	}
}

func TestS134Verify_MetadataBound(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f := reducerFixture(t)
	put(t, filepath.Join(f.Root, ".mindspec", "config.yaml"), "panel:\n  reviewers:\n    - family: harness\n      count: 9\n")
	gate := f.Items[0] + ".review"
	slots := []string{}
	ids := []string{}
	for i := 1; i <= 9; i++ {
		slots = append(slots, fmt.Sprintf("R%d", i))
		ids = append(ids, fmt.Sprintf("%s.r1.R%d", gate, i))
	}
	head := gateHead(t, f, gate)
	kerneltest.Authorise(f, gate, kernel.GateRound{Round: 1, Subject: head, SlotCount: 9, Slots: ids})
	kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "review", Round: 1, Subject: head, Slots: slots})
	dir := filepath.Join(f.SpecDir, "reviews", "review")
	for i, slot := range slots {
		v := paneltest.Verdict(panel.VerdictRequestChanges)
		v.Slot, v.ReviewedSHA, v.Model = slot, head, "test-model"
		v.ConcreteChangesRequired = []panel.ChangeRequired{}
		for j := 0; j < 100; j++ {
			v.ConcreteChangesRequired = append(v.ConcreteChangesRequired, panel.ChangeRequired{Text: strings.Repeat("x", 4096), Basis: "traced"})
		}
		data := paneltest.Bytes(t, v)
		_, err := panel.Submit(authorisePanelTest(t, panel.SubmitTarget{Dir: dir, Spec: f.SpecID, Panel: "review", Slot: slot, Round: 1}), data, verifyResolution)
		f.Must(err)
		closeSlotPass(t, f, ids[i], data)
	}
	reduce(t, f, true)
	id, v := verifyRecord(t, f, gate, 0)
	findings, _, err := kernel.Decode[[]kernel.Finding](record(t, f, id).Metadata, kernel.KeyFindings)
	f.Must(err)
	if len(findings) != 900 {
		t.Fatalf("wrong finding count: %d", len(findings))
	}
	for _, finding := range findings {
		if len(finding.Text) != 4096 {
			t.Fatalf("stored finding was shortened: %d", len(finding.Text))
		}
	}
	lease, err := testLease(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	f.Must(err)
	// Keep the full continuation within the bound, then decode it on retry.
	run := f.Store.Run
	failed := false
	f.Store.Run = func(args ...string) ([]byte, error) {
		if len(args) > 3 && args[0] == "update" && args[1] == f.ID(id) && args[2] == "--metadata" && hasReceiptMetadata(t, args[3]) {
			failed = true
			return nil, fmt.Errorf("receipt store failed")
		}
		return run(args...)
	}
	_, err = submitVerify(t, f, v, lease, nil)
	f.Store.Run = run
	if !failed || err == nil || !strings.Contains(err.Error(), "receipt store failed") {
		t.Fatalf("receipt write failure did not fire: failed=%v err=%v", failed, err)
	}
	pending := record(t, f, id)
	if pending.Metadata[kernel.KeyClose] != nil || pending.Metadata[kernel.KeyPending] == nil {
		t.Fatal("failed receipt did not leave a continuation without a receipt")
	}
	_, err = kernel.CheckMetadataSize(id, pending.Metadata)
	f.Must(err)
	_, err = submitVerify(t, f, v, lease, nil)
	f.Must(err)
	returns, _, err := kernel.Decode[[]kernel.VerifyReturn](record(t, f, id).Metadata, kernel.KeyReturns)
	f.Must(err)
	if !reflect.DeepEqual(returns, v.Returns) {
		t.Fatal("large verify close lost mindspec_returns")
	}
}

func TestS134SeedMatch_Verify(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	real, seed := reducerFixture(t), reducerFixture(t)
	gate := real.Items[0] + ".review"
	for _, f := range []*kerneltest.Fixture{real, seed} {
		refusedPanel(t, f, gate, "review", 1, panel.VerdictReject)
		reduce(t, f, true)
	}
	id, v := verifyRecord(t, real, gate, 1)
	lease, err := kernel.Lease(real.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	real.Must(err)
	_, err = submitVerify(t, real, v, lease, nil)
	real.Must(err)
	// The seed starts at the same creation boundary and receives the same lease.
	seedLease, err := kernel.Lease(seed.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	seed.Must(err)
	_ = seedLease
	r := record(t, real, id)
	findings, _, _ := kernel.Decode[[]kernel.Finding](r.Metadata, kernel.KeyFindings)
	read, _, _ := kernel.Decode[map[string]string](r.Metadata, kernel.KeyRead)
	kerneltest.Verify(seed, gate, v, findings, read)
	a, b := record(t, real, id), record(t, seed, id)
	// Tokens are the sole random fields; retain all other lease values.
	al, _, _ := kernel.Decode[kernel.LeaseRecord](a.Metadata, kernel.KeyLease)
	bl, _, _ := kernel.Decode[kernel.LeaseRecord](b.Metadata, kernel.KeyLease)
	al.TokenHash, al.SubmissionSHA256 = bl.TokenHash, bl.SubmissionSHA256
	a.Metadata[kernel.KeyLease] = al
	if !jsonEqual(a, b) {
		t.Fatalf("verify seeder differs from real close: real=%+v seed=%+v", a, b)
	}
}

func TestS134Verify_RetallyReadSet(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	t.Run("added-non-veto-file", func(t *testing.T) {
		f := reducerFixture(t)
		gate := f.Items[0] + ".review"
		refusedPanel(t, f, gate, "review", 1, panel.VerdictRequestChanges)
		reproduceVerify(t, f, gate)
		dir := filepath.Join(f.SpecDir, "reviews", "review")
		before, err := panel.Tally(dir)
		f.Must(err)
		f.Must(kernel.VerifyRetallyFits(f.State(), gate, before))
		stray := filepath.Join(dir, "R9-round-1.json")
		put(t, stray, `{"verdict":"APPROVE","rationale":"added non-veto"}`)
		res, err := panel.Tally(dir)
		f.Must(err)
		if len(res.Unexpected) != 1 || res.Unexpected[0].Verdict != panel.VerdictApprove || res.Unexpected[0].Invalid {
			t.Fatalf("fixture must add one non-veto off-roster file: %+v", res.Unexpected)
		}
		relative, err := filepath.Rel(f.Root, stray)
		f.Must(err)
		assertSubmitRefusal(t, kernel.VerifyRetallyFits(f.State(), gate, res), "verify read set differs at: "+filepath.ToSlash(relative), "restore the pinned panel verdicts and read set from a valid backup, then run mindspec next-action")
	})
	f := reducerFixture(t)
	gate := f.Items[0] + ".review"
	refusedPanel(t, f, gate, "review", 1, panel.VerdictRequestChanges)
	dir := filepath.Join(f.SpecDir, "reviews", "review")
	stray := filepath.Join(dir, "R9-round-1.json")
	put(t, stray, `{"verdict":"REQUEST_CHANGES","hard_block":true,"rationale":"stray hard block"}`)
	reproduceVerify(t, f, gate)
	fix := gate + ".r2.fix"
	f.Must(os.Rename(stray, filepath.Join(t.TempDir(), "R9-round-1.json")))
	res, err := panel.Tally(dir)
	f.Must(err)
	// Append a later enrolled verb for each roster finding. The frozen veto
	// remains reproduced even though the current tally can pass without it.
	findings, _, err := kernel.Decode[[]kernel.Finding](record(t, f, fix).Metadata, kernel.KeyReproduced)
	f.Must(err)
	for _, finding := range findings {
		if finding.Finding == "veto" {
			continue
		}
		ref := panel.Refutation{Slot: finding.Slot, Round: 1, Finding: finding.Finding, FindingSHA256: finding.FindingSHA256, FindingText: finding.Text, Ground: "disproven", Reason: "checked", Evidence: "https://example.invalid/proof", By: "operator", CreatedAt: kernel.Now().Add(time.Second).UTC().Format(time.RFC3339Nano), Enrolled: true}
		line, err := json.Marshal(panel.RefutationRecord{Record: panel.RecordRefutation, Spec: f.SpecID, Panel: "review", Refutation: ref})
		f.Must(err)
		f.Must(panel.AppendRecords(dir, line))
		res.Panel.Refutations = append(res.Panel.Refutations, ref)
	}
	f.Must(panel.WriteSnapshot(dir, *res.Panel))
	res, err = panel.Tally(dir)
	f.Must(err)
	if !kernel.FilterDispositions(f.State(), gate, res).PassRule(true) {
		t.Fatal("fixture must pass without the frozen read set")
	}
	reduce(t, f, true)
	if record(t, f, gate).Status == "closed" || record(t, f, fix).Status != "open" {
		t.Fatal("retally closed a gate or fix after its frozen veto file moved")
	}
	// A receipt written by a raw close must also fail the shared gate-pass
	// evidence reader, even when the current tally alone passes.
	s := f.State()
	g := s.Records[gate]
	round, _, err := kernel.Decode[kernel.GateRound](g.Metadata, kernel.KeyRound)
	f.Must(err)
	g.Status = "closed"
	g.Metadata[kernel.KeyClose] = kernel.Receipt{Kind: "passed", Retally: "tally", Subject: round.Subject}
	s.Records[gate] = g
	if err := kernel.CheckPassedGate(s, gate); err == nil || !strings.Contains(err.Error(), "has no passing receipt") {
		t.Fatalf("gatePassEvidence accepted a retally with a changed read set: %v", err)
	}
	assertSubmitRefusal(t, kernel.VerifyRetallyFits(f.State(), gate, res), "verify read set differs at: ", "restore the pinned panel verdicts and read set from a valid backup, then run mindspec next-action")
}

func TestS134Verify_ExcludedOutcome(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f := reducerFixture(t)
	gate := f.Items[0] + ".review"
	refusedPanel(t, f, gate, "review", 1, panel.VerdictRequestChanges)
	reproduceVerify(t, f, gate)
	s := f.State()
	round, _, err := kernel.Decode[kernel.GateRound](s.Records[gate].Metadata, kernel.KeyRound)
	f.Must(err)
	fix := s.Records[gate+".r2.fix"]
	delete(s.Records, fix.Key())
	var steps []string
	for _, id := range s.Steps {
		if id != fix.Key() {
			steps = append(steps, id)
		}
	}
	s.Steps = steps
	s.ExcludedStep = &fix
	if !kernel.VerifyApplied(s, gate, round) {
		t.Fatal("omitting the only fix target thawed the applied verify")
	}
	s.ExcludedStep = nil
	if kernel.VerifyApplied(s, gate, round) {
		t.Fatal("fixture has another verify outcome")
	}
}

// A crashed verify's deferrals are history until that attempt has a valid receipt.
func TestS134Verify_CrashRetiredDeferrals(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	if runtime.GOOS == "windows" {
		t.Skip("follow-up fixture uses a POSIX shell script")
	}
	f := reducerFixture(t)
	gate := f.Items[0] + ".review"
	refusedPanel(t, f, gate, "review", 1, panel.VerdictRequestChanges)
	reduce(t, f, true)
	id, v := verifyRecord(t, f, gate, 0)
	findings, _, err := kernel.Decode[[]kernel.Finding](record(t, f, id).Metadata, kernel.KeyFindings)
	f.Must(err)
	var descriptions []string
	for i := range v.Returns {
		v.Returns[i] = kernel.VerifyReturn{
			Slot: v.Returns[i].Slot, Round: v.Returns[i].Round,
			Finding: v.Returns[i].Finding, FindingSHA256: v.Returns[i].FindingSHA256,
			Return: "deferred", Target: "follow-up", Reason: "track the follow-up",
		}
		descriptions = append(descriptions, findings[i].Text)
	}
	fake := t.TempDir()
	data, err := json.Marshal([]any{map[string]any{
		"id": "follow-up", "status": "open", "description": strings.Join(descriptions, "\n"),
		"dependencies": []map[string]string{{"id": f.Epic, "dependency_type": "discovered-from"}},
	}})
	f.Must(err)
	path := filepath.Join(fake, "follow-up.json")
	f.Must(os.WriteFile(path, data, 0600))
	t.Setenv("S134_VERIFY_FOLLOW_UP", path)
	f.Must(os.WriteFile(filepath.Join(fake, "bd"), []byte("#!/bin/sh\nif [ \"$1\" != show ] || [ \"$2\" != follow-up ]; then exit 1; fi\ncat \"$S134_VERIFY_FOLLOW_UP\"\n"), 0700))
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	lease, err := testLease(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	f.Must(err)
	killed := errors.New("stopped after deferral close writes")
	kerneltest.FailCloseOnce(f, id, killed)
	_, err = submitVerify(t, f, v, lease, nil)
	if !errors.Is(err, killed) {
		t.Fatalf("crash seam did not run: %v", err)
	}
	dir := filepath.Join(f.SpecDir, "reviews", "review")
	res, err := panel.Tally(dir)
	f.Must(err)
	if len(res.Panel.Deferrals) != len(v.Returns) || !res.PassRule(true) {
		t.Fatalf("crashed attempt must leave all passing deferrals: %+v", res.Panel.Deferrals)
	}
	for _, d := range res.Panel.Deferrals {
		if d.VerifyStep != id {
			t.Fatalf("deferral is not bound to the crashed attempt: %+v", d)
		}
	}
	assertFiltered := func() {
		t.Helper()
		filtered := kernel.FilterDispositions(f.State(), gate, res)
		if len(filtered.Panel.Deferrals) != 0 || filtered.PassRule(true) {
			t.Fatalf("retired attempt's deferrals still discharge findings: kept=%d pass=%v", len(filtered.Panel.Deferrals), filtered.PassRule(true))
		}
		if len(res.Panel.Deferrals) != len(v.Returns) {
			t.Fatal("filter deleted deferral audit history")
		}
		if kernel.CheckPassedGate(f.State(), gate) == nil {
			t.Fatal("gate passed on a retired attempt's deferrals")
		}
		if record(t, f, gate).Status == "closed" {
			t.Fatal("retired attempt closed the gate")
		}
	}
	assertFiltered()
	kerneltest.SetClock(t, fixedTime.Add(time.Second))
	lease, err = testLease(t, f, kernel.LeaseOptions{Step: id, Take: true, Reason: "retry after crash"}, kernel.LeaseDeps{})
	f.Must(err)
	v.Returns[0].Return, v.Returns[0].Target, v.Returns[0].Reason = "reproduced", "", ""
	beforeRetry := kerneltest.Snapshot(t, f)
	_, err = submitVerify(t, f, v, lease, nil)
	assertSubmitRefusal(t, err, "mindspec_closing differs from this submission", "mindspec next-action --apply")
	if kerneltest.Snapshot(t, f) != beforeRetry {
		t.Fatal("conflicting submission changed the store")
	}
	reduce(t, f, true)
	next := record(t, f, id+".a2")
	if next.Status != "open" {
		t.Fatalf("retry verify must be open: %+v", next)
	}
	retired := record(t, f, id)
	receipt, _, err := kernel.Decode[kernel.Receipt](retired.Metadata, kernel.KeyClose)
	f.Must(err)
	if retired.Status != "closed" || receipt.Kind != "superseded" {
		t.Fatalf("crashed verify was not retired: %+v", retired)
	}
	res, err = panel.Tally(dir)
	f.Must(err)
	assertFiltered()
}

func TestS134Verify_CrashMatchingDeferrals(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	if runtime.GOOS == "windows" {
		t.Skip("follow-up fixture uses a POSIX shell script")
	}
	f := reducerFixture(t)
	gate := f.Items[0] + ".review"
	refusedPanel(t, f, gate, "review", 1, panel.VerdictRequestChanges)
	reduce(t, f, true)
	id, v := verifyRecord(t, f, gate, 0)
	findings, _, err := kernel.Decode[[]kernel.Finding](record(t, f, id).Metadata, kernel.KeyFindings)
	f.Must(err)
	var descriptions []string
	for i := range v.Returns {
		v.Returns[i] = kernel.VerifyReturn{
			Slot: v.Returns[i].Slot, Round: v.Returns[i].Round,
			Finding: v.Returns[i].Finding, FindingSHA256: v.Returns[i].FindingSHA256,
			Return: "deferred", Target: "follow-up", Reason: "track the follow-up",
		}
		descriptions = append(descriptions, findings[i].Text)
	}
	fake := t.TempDir()
	data, err := json.Marshal([]any{map[string]any{
		"id": "follow-up", "status": "open", "description": strings.Join(descriptions, "\n"),
		"dependencies": []map[string]string{{"id": f.Epic, "dependency_type": "discovered-from"}},
	}})
	f.Must(err)
	path := filepath.Join(fake, "follow-up.json")
	f.Must(os.WriteFile(path, data, 0600))
	t.Setenv("S134_VERIFY_FOLLOW_UP", path)
	f.Must(os.WriteFile(filepath.Join(fake, "bd"), []byte("#!/bin/sh\nif [ \"$1\" != show ] || [ \"$2\" != follow-up ]; then exit 1; fi\ncat \"$S134_VERIFY_FOLLOW_UP\"\n"), 0700))
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	lease, err := testLease(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	f.Must(err)
	killed := errors.New("stopped after deferral close writes")
	kerneltest.FailCloseOnce(f, id, killed)
	_, err = submitVerify(t, f, v, lease, nil)
	if !errors.Is(err, killed) {
		t.Fatalf("crash seam did not run: %v", err)
	}
	r := record(t, f, id)
	if r.Status == "closed" || r.Metadata[kernel.KeyClose] != nil {
		t.Fatalf("crash fixture must have no receipt: %+v", r)
	}
	if len(v.Returns) != 3 {
		t.Fatalf("fixture must defer three findings: %+v", v.Returns)
	}
	kerneltest.SetClock(t, fixedTime.Add(time.Second))
	_, err = submitVerify(t, f, v, lease, nil)
	f.Must(err)
	res, err := panel.Tally(filepath.Join(f.SpecDir, "reviews", "review"))
	f.Must(err)
	if len(res.Panel.Deferrals) != 3 {
		t.Fatalf("matching retry duplicated panel deferrals: got %d want 3", len(res.Panel.Deferrals))
	}
	for _, ret := range v.Returns {
		count := 0
		for _, d := range res.Panel.Deferrals {
			if d.Slot == ret.Slot && d.Round == ret.Round && d.Finding == ret.Finding && d.FindingSHA256 == ret.FindingSHA256 && d.VerifyStep == id {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("matching retry must keep one deferral per finding: %+v has %d", ret, count)
		}
	}
	if !res.PassRule(true) || record(t, f, gate).Status != "closed" {
		t.Fatal("matching retry did not pass the gate")
	}
}
