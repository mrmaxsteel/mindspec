package kernel_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/phase"
)

func s135Completion(t *testing.T, path string) (*kerneltest.Fixture, string, string) {
	t.Helper()
	f, id, deps := actorFixture(t)
	s135Write(t, filepath.Join(f.Root, ".beads/config.yaml"), "types.custom: gate,step\n")
	s135Write(t, filepath.Join(f.SpecDir, "spec.md"), "# Spec\n\n## Impacted Domains\n- core\n")
	s135Write(t, filepath.Join(f.SpecDir, "plan.md"), "---\nstatus: Approved\nadr_citations: []\n---\n# Plan\n")
	s135Write(t, filepath.Join(f.Root, ".mindspec/domains/core/OWNERSHIP.yaml"), "paths:\n  - internal/core/**\n  - feature.txt\n")
	s135Write(t, filepath.Join(f.Root, ".mindspec/domains/core/architecture.md"), "Core.\n")
	base := s135Commit(t, f)
	actorCommand(t, f, "update-ref", "refs/heads/spec/"+f.SpecID, base)
	actorCommand(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], base)
	lease := leaseActor(t, f, id, deps)
	commit := actorCommit(t, f, path, "package core\n", "bead/"+f.Items[0])
	_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Commit: commit})
	f.Must(err)
	if actorRecord(t, f, id).Status != "closed" {
		t.Fatal("submission did not close implement")
	}
	return f, id, commit
}
func s135CheckRecord(t *testing.T, f *kerneltest.Fixture, id string) kernel.CompletionCheck {
	t.Helper()
	check, ok, err := kernel.Decode[kernel.CompletionCheck](actorRecord(t, f, id).Metadata, kernel.KeyCompletionCheck)
	f.Must(err)
	if !ok {
		t.Fatal("no completion check recorded")
	}
	return check
}
func TestS135KernelCheckOpensFix(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, id, _ := s135Completion(t, "internal/core/change.go")
	_, err := kernel.NextAction(f.State(), true)
	f.Must(err)
	check := s135CheckRecord(t, f, id)
	if check.Status != "FAIL" || check.Fix == "" || !strings.Contains(check.Output, "doc-sync") {
		t.Fatalf("wrong result: %+v", check)
	}
	r := actorRecord(t, f, check.Fix)
	if r.Status != "open" {
		t.Fatal("no open fix")
	}
	body, err := kernel.Brief(f.State(), check.Fix)
	f.Must(err)
	if !strings.Contains(body, check.Output) {
		t.Fatal("fix brief lost the gate output")
	}
	// A fix is checked as well, under its own lease and submitted commit.
	lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: check.Fix}, kernel.LeaseDeps{})
	f.Must(err)
	commit := actorCommit(t, f, ".mindspec/domains/core/interfaces.md", "Updated interfaces.\n", "bead/"+f.Items[0])
	_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: check.Fix, Token: lease.SubmissionToken, Commit: commit})
	f.Must(err)
	_, err = kernel.NextAction(f.State(), true)
	f.Must(err)
	if got := s135CheckRecord(t, f, check.Fix); got.Status != "FAIL" || got.Fix == check.Fix {
		t.Fatalf("fix did not run its check: %+v", got)
	}
	failedFix := s135CheckRecord(t, f, check.Fix)
	f.Must(kernel.OverrideADR(f.State(), f.Items[0], "intentional architecture change"))
	lease, err = kernel.Lease(f.State(), kernel.LeaseOptions{Step: failedFix.Fix}, kernel.LeaseDeps{})
	f.Must(err)
	commit = actorCommit(t, f, ".mindspec/domains/core/interfaces.md", "Updated interfaces and behavior.\n", "bead/"+f.Items[0])
	_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: failedFix.Fix, Token: lease.SubmissionToken, Commit: commit})
	f.Must(err)
	_, err = kernel.NextAction(f.State(), true)
	f.Must(err)
	if got := s135CheckRecord(t, f, failedFix.Fix); got.Status != "PASS" {
		t.Fatalf("repaired work did not pass: %+v", got)
	}
	round, ok, err := kernel.Decode[kernel.GateRound](f.State().Records[f.Items[0]+".review"].Metadata, kernel.KeyRound)
	f.Must(err)
	if !ok || round.Subject != commit {
		t.Fatalf("passing fix did not release review: %+v", round)
	}

}
func TestS135KernelCheckUnverified(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, kind := range []string{"tool", "store"} {
		t.Run(kind, func(t *testing.T) {
			f, id, _ := s135Completion(t, "note.txt")
			calls := 0
			f.Store.CompletionChecker = func(s kernel.State, item, commit string) (string, error) {
				calls++
				phase.ObserveOperation("gate")
				if kind == "tool" && calls == 1 {
					return "", errors.New("store read failed")
				}
				return "", nil
			}
			if kind == "store" {
				f.Fake.FailWrite = f.Fake.Writes + 1
			}
			_, err := kernel.NextAction(f.State(), true)
			if kind == "store" && err == nil {
				t.Fatal("write fault did not fail")
			}
			if kind == "tool" {
				f.Must(err)
			}
			if got := s135CheckRecord(t, f, id); got.Status != "UNVERIFIED" || got.Fix != "" {
				t.Fatalf("infrastructure classified as failure: %+v", got)
			}
			f.Fake.FailWrite = 0
			_, err = kernel.NextAction(f.State(), true)
			f.Must(err)
			if calls != 2 || s135CheckRecord(t, f, id).Status != "PASS" {
				t.Fatal("unverified check was not retried")
			}
		})
	}
	t.Run("store-after-create", func(t *testing.T) {
		f, id, _ := s135Completion(t, "internal/core/change.go")
		f.Fake.FailWrite = f.Fake.Writes + 2
		_, err := kernel.NextAction(f.State(), true)
		if err == nil {
			t.Fatal("write fault did not fire after fix creation")
		}
		failed := s135CheckRecord(t, f, id)
		if failed.Status != "UNVERIFIED" || failed.Fix == "" {
			t.Fatalf("partial write was not recorded: %+v", failed)
		}
		f.Fake.FailWrite = 0
		_, err = kernel.NextAction(f.State(), true)
		f.Must(err)
		retried := s135CheckRecord(t, f, id)
		if retried.Status != "FAIL" || retried.Fix != failed.Fix {
			t.Fatalf("retry created a different fix: %+v", retried)
		}
	})

}

func TestS135KernelCheckDraftPrior(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, gate, _ := tallyJudgeFixture(t, true)
	reproduceVerify(t, f, gate)
	fix := gate + ".r2.fix"
	lease := leaseActor(t, f, fix, kernel.LeaseDeps{})
	commit := judgeCommit(t, f, "fix.txt", "fix")
	_, err := submitActor(t, f, kernel.SubmitOptions{Step: fix, Token: lease.SubmissionToken, Commit: commit})
	f.Must(err)
	prior := tallyRound(t, f, gate).Prior
	if prior == nil || prior.Verify != gate+".r1.verify" {
		t.Fatal("fix lost the verified prior")
	}
	f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) {
		return "update the content", nil
	}
	_, err = kernel.NextAction(f.State(), true)
	f.Must(err)
	check := s135CheckRecord(t, f, fix)
	if check.Status != "FAIL" || check.Fix == "" {
		t.Fatalf("content check did not open a fix: %+v", check)
	}
	lease = leaseActor(t, f, check.Fix, kernel.LeaseDeps{})
	commit = judgeCommit(t, f, "fix.txt", "updated")
	_, err = submitActor(t, f, kernel.SubmitOptions{Step: check.Fix, Token: lease.SubmissionToken, Commit: commit})
	f.Must(err)
	f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "", nil }
	out, err := kernel.NextAction(f.State(), true)
	f.Must(err)
	round := tallyRound(t, f, gate)
	if s135CheckRecord(t, f, check.Fix).Status != "PASS" || round.Subject != commit || !reflect.DeepEqual(round.Prior, prior) || !action(out, round.Lens) {
		t.Fatalf("content fix lost the prior or lens: %+v %+v", round, out)
	}
}

func TestS135KernelCheckLease(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, route := range []string{"current", "absent", "zero", "unrelated", "superseded"} {
		t.Run(route, func(t *testing.T) {
			f, id, _ := s135Completion(t, "note.txt")
			r := actorRecord(t, f, id)
			lease, _, err := kernel.Decode[kernel.LeaseRecord](r.Metadata, kernel.KeyLease)
			f.Must(err)
			receipt := actorReceipt(t, f, id)
			switch route {
			case "absent":
				delete(f.Fake.Records[r.ID].Metadata, kernel.KeyLease)
			case "zero":
				lease.Generation = 0
			case "unrelated", "superseded":
				lease.Generation++
				if route == "superseded" {
					receipt.SupersededGeneration = lease.Generation
				}
			}
			if route != "absent" {
				f.Must(f.Store.WriteMetadata(id, map[string]any{kernel.KeyLease: lease, kernel.KeyClose: receipt}))
			}
			calls := 0
			f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { calls++; return "", nil }
			_, err = kernel.NextAction(f.State(), true)
			f.Must(err)
			_, checked := actorRecord(t, f, id).Metadata[kernel.KeyCompletionCheck]
			want := route == "current" || route == "superseded"
			if checked != want || (calls == 1) != want || calls > 1 {
				t.Fatalf("wrong check scope: calls=%d checked=%t", calls, checked)
			}
		})
	}
}

func TestS135KernelCheckOverride(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, id, _ := s135Completion(t, "feature.txt")
	s := f.State()
	output, err := kernel.CheckCompletion(s, f.Items[0], actorReceipt(t, f, id).Commit)
	f.Must(err)
	if !strings.Contains(output, "adr-divergence-uncovered") {
		t.Fatalf("negative control needs an uncovered domain: %s", output)
	}
	f.Must(kernel.OverrideADR(s, f.Items[0], "intentional change"))
	_, err = kernel.NextAction(f.State(), true)
	f.Must(err)
	if got := s135CheckRecord(t, f, id); got.Status != "PASS" {
		t.Fatalf("stored override ignored: %+v", got)
	}
}
func TestS135KernelCheckLockScope(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, id, _ := s135Completion(t, "internal/core/change.go")
	seen := map[string]int{}
	writes := 0
	restore := phase.SetOperationHookForTest(func(event string, held bool) {
		seen[event]++
		if held && event != "bd:key-read" && event != "bd:show" && event != "bd:create" && event != "bd:update" && event != "bd:dep" && event != "token-check" {
			t.Errorf("%s ran with phase lock held", event)
		}
		if event == "bd:create" || event == "bd:update" || event == "bd:dep" {
			writes++
			if !held {
				t.Errorf("write outside phase lock: %s", event)
			}
		}
	})
	defer restore()
	_, err := kernel.NextAction(f.State(), true)
	f.Must(err)
	if s135CheckRecord(t, f, id).Status != "FAIL" {
		t.Fatal("check did not run")
	}
	for _, event := range []string{"gate", "git", "bd:show"} {
		if seen[event] == 0 {
			t.Fatalf("missing %s event: %v", event, seen)
		}
	}
	if writes == 0 {
		t.Fatal("no writes")
	}
}
func TestS135BriefNoCompleteCheck(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, id, _ := s135Completion(t, "internal/core/change.go")
	r := f.Fake.Records[f.Items[0]]
	r.Description = "**Steps**\nBuild.\n\n**Verification**\n- [ ] `go test ./internal/core/ -run TestWorks -v`\n\n**Acceptance Criteria**\nWorks."
	f.Fake.Records[r.ID] = r
	s135Write(t, filepath.Join(f.SpecDir, "plan.md"), r.Description)
	for _, step := range []string{id, f.Items[0] + ".review.r1.fix", f.Epic + ".final.r2.fix"} {
		if step != id {
			parent := f.Items[0] + ".review"
			if strings.HasPrefix(step, f.Epic+".final") {
				parent = f.Epic + ".final"
			}
			f.Create(step, parent)
			f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeyReproduced, []kernel.Finding{{Finding: "gate", Text: "fix it"}})))
		}
		body, err := kernel.Brief(f.State(), step)
		f.Must(err)
		if (strings.Contains(body, "\nmindspec complete") || strings.Contains(body, "`mindspec complete")) || !strings.Contains(body, "go test ./internal/core/ -run TestWorks -v") || !strings.Contains(body, "make your commit") {
			t.Fatalf("wrong brief: %s", body)
		}
	}
}
func TestS135ClosedBeadNoComplete(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, route := range []string{"override", "resolve"} {
		t.Run(route, func(t *testing.T) {
			f := kerneltest.Enrolled(t, kerneltest.WithFake(true))
			item := f.Items[0]
			head := actorCommand(t, f, "rev-parse", "HEAD")
			actorCommand(t, f, "branch", "spec/"+f.SpecID)
			actorCommand(t, f, "branch", "bead/"+item)
			kerneltest.PassGate(f, item+".review", head)
			f.Must(f.Store.SetStatusIf(item, "open", "closed"))
			if route == "override" {
				f.Must(f.Store.WriteMetadata(item, kernel.Metadata(kernel.KeyADROverride, "reason")))
			}
			// Deliberately omit KeyCompletion: merged+closed must suppress the verb
			// even if the final receipt write was interrupted.
			out, err := kernel.NextAction(f.State(), false)
			f.Must(err)
			raw, _ := json.Marshal(out.Run)
			if strings.Contains(string(raw), `"complete","`+item+`"`) {
				t.Fatalf("closed bead still lists complete: %s", raw)
			}
		})
	}
}

func TestS135KernelCheckFinalFix(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, _, _ := actorFixture(t)
	s135Write(t, filepath.Join(f.Root, ".beads/config.yaml"), "types.custom: gate,step\n")
	for _, item := range f.Items {
		f.Must(f.Store.SetStatusIf(item, "open", "closed"))
	}
	base := actorCommand(t, f, "rev-parse", "HEAD")
	f.Must(f.Store.WriteMetadata(f.Epic, map[string]any{"mindspec_fork_sha": base}))
	gate := f.Epic + ".final"
	id := gate + ".r2.fix"
	f.Create(id, gate)
	kerneltest.Authorise(f, gate, kernel.GateRound{Round: 1, Subject: base, Slots: []string{gate + ".r1.R1", gate + ".r1.R2"}, SlotCount: 2})
	kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "final-review", Round: 1, Subject: base, Slots: []string{"R1", "R2"}})
	finding := kernel.Finding{Slot: "R1", Round: 1, Finding: "ccr[0]", FindingSHA256: strings.Repeat("a", 64), Text: "fix the final finding"}
	verify := gate + ".r1.verify"
	kerneltest.Verify(f, gate, kernel.VerifyRecord{Step: verify, Subject: base, Returns: []kernel.VerifyReturn{{Slot: finding.Slot, Round: 1, Finding: finding.Finding, FindingSHA256: finding.FindingSHA256, Return: "reproduced"}}}, []kernel.Finding{finding}, map[string]string{})
	f.Must(f.Store.WriteMetadata(id, map[string]any{kernel.KeySubject: kernel.Subject{Commit: base}, kernel.KeyFrom: kernel.From(verify)}))
	_, err := kernel.Pass(kernel.Rules(), f.State(), true)
	f.Must(err)
	lease := leaseActor(t, f, id, kernel.LeaseDeps{})
	commit := actorCommit(t, f, "internal/core/final.go", "package core\n", "spec/"+f.SpecID)
	_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Commit: commit})
	f.Must(err)
	_, err = kernel.NextAction(f.State(), true)
	f.Must(err)
	check := s135CheckRecord(t, f, id)
	if check.Status != "FAIL" || check.Fix != gate+".r3.fix" || !strings.Contains(check.Output, "doc-sync") {
		t.Fatalf("final fix escaped the check: %+v", check)
	}
}

func TestS135KernelCheckStartedRound(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, started := range []string{"registered", "slots", "reviewed"} {
		t.Run(started, func(t *testing.T) {
			f, id, commit := s135Completion(t, "note.txt")
			gate := f.Items[0] + ".review"
			if started == "reviewed" {
				kerneltest.PassGate(f, gate, commit)
				f.Must(f.Store.SetStatusIf(gate, "closed", "open"))
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyClose, nil)))
			} else if started == "registered" {
				kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "review", Round: 1, Subject: commit, Slots: []string{"R1", "R2", "R3", "R4"}})
			} else {
				f.Create(gate+".r1.R1", gate)
				f.Must(f.Store.WriteMetadata(gate+".r1.R1", kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: commit})))
			}
			f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "update the content", nil }
			_, err := kernel.NextAction(f.State(), true)
			f.Must(err)
			check := s135CheckRecord(t, f, id)
			if check.Status != "FAIL" || check.Fix == "" {
				t.Fatalf("check did not fail: %+v", check)
			}
			lease := leaseActor(t, f, check.Fix, kernel.LeaseDeps{})
			fixed := actorCommit(t, f, "note2.txt", "fixed\n", "bead/"+f.Items[0])
			_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: check.Fix, Token: lease.SubmissionToken, Commit: fixed})
			f.Must(err)
			f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "", nil }
			_, err = kernel.NextAction(f.State(), true)
			f.Must(err)
			round := tallyRound(t, f, gate)
			if started == "reviewed" && (round.Prior == nil || len(round.Prior.Read) == 0) {
				t.Fatalf("reviewed prior lost its frozen read set: %+v prior=%+v", round, round.Prior)
			}
			if s135CheckRecord(t, f, check.Fix).Status != "PASS" || round.Round != 2 || round.Subject != fixed || round.Prior == nil || round.Prior.Round != 1 || round.Prior.Subject != commit {
				t.Fatalf("passing fix did not replace the started round and keep its prior: %+v", round)
			}
		})
	}
}

func TestS135KernelCheckHoldsPassingRound(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, route := range []string{"tally", "verify"} {
		for _, status := range []string{"UNVERIFIED", "FAIL"} {
			t.Run(route+"/"+status, func(t *testing.T) {
				f, id, commit := s135Completion(t, "note.txt")
				gate := f.Items[0] + ".review"
				kerneltest.PassGate(f, gate, commit)
				if route == "verify" {
					finding := kernel.Finding{Slot: "R1", Round: 1, Finding: "ccr[0]", FindingSHA256: strings.Repeat("a", 64), Text: "check the content"}
					ret := kernel.VerifyReturn{Slot: finding.Slot, Round: 1, Finding: finding.Finding, FindingSHA256: finding.FindingSHA256, Return: "refuted", Evidence: commit}
					kerneltest.Verify(f, gate, kernel.VerifyRecord{Step: gate + ".r1.verify", Subject: commit, Returns: []kernel.VerifyReturn{ret}}, []kernel.Finding{finding}, map[string]string{})
					reg := kernel.NewRegistry("verify-apply", "complete-entry")
					for _, name := range []string{"verify-apply", "complete-entry"} {
						f.Must(reg.Register(name, kernel.Ordinary, kernel.RuleForTest(name)))
					}
					kerneltest.WithRules(t, reg)
				}
				f.Must(f.Store.SetStatusIf(gate, "closed", "open"))
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyClose, nil)))
				calls := 0
				f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) {
					calls++
					if calls > 1 {
						return "", nil
					}
					if status == "UNVERIFIED" {
						return "", errors.New("check unavailable")
					}
					return "update the content", nil
				}
				if status == "FAIL" {
					lease, _, err := kernel.Decode[kernel.LeaseRecord](actorRecord(t, f, id).Metadata, kernel.KeyLease)
					f.Must(err)
					f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyCompletionCheck, kernel.CompletionCheck{Status: status, Commit: commit, Generation: lease.Generation})))
				}
				out, err := kernel.NextAction(f.State(), true)
				f.Must(err)
				check := s135CheckRecord(t, f, id)
				if check.Status != status {
					t.Fatalf("wrong check: %+v", check)
				}
				if f.State().Records[gate].Status != "open" || hasRun(out, "mindspec", "complete", f.Items[0]) || kernel.CheckPassedGate(f.State(), gate) == nil {
					t.Errorf("%s released the gate: %+v", status, out.Run)
				}
				// A stored close receipt must not bypass the same hold.
				f.Must(f.Store.WriteReceipt(gate, kernel.Receipt{Kind: "passed", Subject: commit, Retally: "passing-tally"}))
				f.Must(f.Store.SetStatusIf(gate, f.State().Records[gate].Status, "closed"))
				out, err = kernel.NextAction(f.State(), false)
				f.Must(err)
				if kernel.CheckPassedGate(f.State(), gate) == nil || hasRun(out, "mindspec", "complete", f.Items[0]) {
					t.Errorf("%s passed through stored evidence", status)
				}
				f.Must(f.Store.SetStatusIf(gate, "closed", "open"))
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyClose, nil)))
				if status == "FAIL" {
					// A matching recheck result replaces the failure without changing its binding.
					check.Status = "PASS"
					f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyCompletionCheck, check)))
				}
				out, err = kernel.NextAction(f.State(), true)
				f.Must(err)
				if s135CheckRecord(t, f, id).Status != "PASS" || f.State().Records[gate].Status != "closed" || !hasRun(out, "mindspec", "complete", f.Items[0]) || kernel.CheckPassedGate(f.State(), gate) != nil {
					t.Fatalf("matching pass did not release the gate: %+v", out)
				}
				if route == "verify" {
					receipt, _, err := kernel.Decode[kernel.Receipt](f.State().Records[gate].Metadata, kernel.KeyClose)
					f.Must(err)
					if receipt.Retally != "verify" {
						t.Fatalf("verify did not close the gate: %+v", receipt)
					}
				}
				if status == "UNVERIFIED" && calls != 2 {
					t.Fatalf("unverified check did not retry: %d", calls)
				}
			})
		}
	}
}

func TestS135KernelCheckMissingResult(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, kind := range []string{"implement", "fix", "verify"} {
		t.Run(kind, func(t *testing.T) {
			f, id, commit := s135Completion(t, "note.txt")
			gate := f.Items[0] + ".review"
			if kind == "fix" {
				f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "update the content", nil }
				_, err := kernel.NextAction(f.State(), true)
				f.Must(err)
				id = s135CheckRecord(t, f, id).Fix
				lease := leaseActor(t, f, id, kernel.LeaseDeps{})
				commit = actorCommit(t, f, "fixed.txt", "fixed\n", "bead/"+f.Items[0])
				_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Commit: commit})
				f.Must(err)
			}
			if _, ok := actorRecord(t, f, id).Metadata[kernel.KeyCompletionCheck]; ok {
				t.Fatal("fixture already checked")
			}
			kerneltest.PassGate(f, gate, commit)
			if kind == "verify" {
				finding := kernel.Finding{Slot: "R1", Round: 1, Finding: "ccr[0]", FindingSHA256: strings.Repeat("a", 64), Text: "check the content"}
				ret := kernel.VerifyReturn{Slot: finding.Slot, Round: 1, Finding: finding.Finding, FindingSHA256: finding.FindingSHA256, Return: "refuted", Evidence: commit}
				kerneltest.Verify(f, gate, kernel.VerifyRecord{Step: gate + ".r1.verify", Subject: commit, Returns: []kernel.VerifyReturn{ret}}, []kernel.Finding{finding}, map[string]string{})
				reg := kernel.NewRegistry("verify-apply", "complete-entry")
				for _, name := range []string{"verify-apply", "complete-entry"} {
					f.Must(reg.Register(name, kernel.Ordinary, kernel.RuleForTest(name)))
				}
				kerneltest.WithRules(t, reg)
			}
			out, err := kernel.NextAction(f.State(), false)
			f.Must(err)
			if kernel.CheckPassedGate(f.State(), gate) == nil || hasRun(out, "mindspec", "complete", f.Items[0]) {
				t.Error("missing completion result passed stored gate evidence")
			}
			f.Must(f.Store.SetStatusIf(gate, "closed", "open"))
			f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyClose, nil)))
			_, err = kernel.Pass(kernel.Rules(), f.State(), true)
			f.Must(err)
			if f.State().Records[gate].Status != "open" {
				t.Error("tally passed before the completion check")
			}
			for _, mismatch := range []string{"commit", "generation"} {
				check := kernel.CompletionCheck{Status: "PASS", Commit: commit, Generation: actorReceipt(t, f, id).Generation}
				if mismatch == "commit" {
					check.Commit = strings.Repeat("f", 40)
				} else {
					check.Generation++
				}
				f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyCompletionCheck, check)))
				_, err = kernel.Pass(kernel.Rules(), f.State(), true)
				f.Must(err)
				if f.State().Records[gate].Status != "open" || kernel.CheckPassedGate(f.State(), gate) == nil {
					t.Errorf("PASS with a different %s released the gate", mismatch)
				}
			}
			f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "", nil }
			out, err = kernel.NextAction(f.State(), true)
			f.Must(err)
			if s135CheckRecord(t, f, id).Status != "PASS" || kernel.CheckPassedGate(f.State(), gate) != nil || !hasRun(out, "mindspec", "complete", f.Items[0]) {
				t.Fatalf("applied check did not release the gate: %+v", out)
			}
		})
	}
}

func TestS135KernelCheckRawClosedFixRetry(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, id, commit := s135Completion(t, "note.txt")
	gate := f.Items[0] + ".review"
	kerneltest.PassGate(f, gate, commit)
	f.Must(f.Store.SetStatusIf(gate, "closed", "open"))
	f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyClose, nil)))
	f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "update the content", nil }
	_, err := kernel.NextAction(f.State(), true)
	f.Must(err)
	check := s135CheckRecord(t, f, id)
	f.Must(f.Store.SetStatusIf(check.Fix, "open", "closed"))
	f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "", nil }
	out, err := kernel.NextAction(f.State(), true)
	f.Must(err)
	retry := check.Fix + ".a2"
	if f.State().Records[gate].Status != "open" || kernel.CheckPassedGate(f.State(), gate) == nil || hasRun(out, "mindspec", "complete", f.Items[0]) || !action(out, retry) {
		t.Errorf("raw-closed fix released the hold or lost its retry: %+v", out)
	}
	lease := leaseActor(t, f, retry, kernel.LeaseDeps{})
	fixed := actorCommit(t, f, "fixed.txt", "fixed\n", "bead/"+f.Items[0])
	_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: retry, Token: lease.SubmissionToken, Commit: fixed})
	f.Must(err)
	out, err = kernel.NextAction(f.State(), true)
	f.Must(err)
	round := tallyRound(t, f, gate)
	if s135CheckRecord(t, f, retry).Status != "PASS" || round.Round != 2 || round.Subject != fixed || !action(out, round.Lens) || hasRun(out, "mindspec", "complete", f.Items[0]) {
		t.Fatalf("passed retry did not open review on its commit: %+v %+v", round, out)
	}
}

func TestS135KernelCheckRegisteredRoundKeepsAsks(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, number := range []int{1, 2, 3} {
		t.Run(fmt.Sprint(number), func(t *testing.T) {
			f, id, commit := s135Completion(t, "note.txt")
			gate := f.Items[0] + ".review"
			round := tallyRound(t, f, gate)
			round.Round, round.Slots, round.Lens = number, nil, ""
			ask := kernel.PriorAsk{Finding: kernel.Finding{Slot: "R1", Round: 1, Finding: "ccr[0]", FindingSHA256: strings.Repeat("a", 64), Text: "round one finding"}}
			if number > 1 {
				round.Prior = &kernel.GateRound{Round: 1, Subject: commit, Asks: []kernel.PriorAsk{ask}, Read: map[string]string{"R1": "frozen"}}
			}
			prior := round.Prior
			reg := kernel.RegistrationRecord{Slug: "review", Round: number, Subject: commit}
			for i := 1; i <= round.SlotCount; i++ {
				round.Slots = append(round.Slots, fmt.Sprintf("%s.r%d.R%d", gate, number, i))
				reg.Slots = append(reg.Slots, fmt.Sprintf("R%d", i))
			}
			kerneltest.Authorise(f, gate, round)
			kerneltest.Register(f, gate, reg)
			f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "update the content", nil }
			_, err := kernel.NextAction(f.State(), true)
			f.Must(err)
			check := s135CheckRecord(t, f, id)
			lease := leaseActor(t, f, check.Fix, kernel.LeaseDeps{})
			fixed := actorCommit(t, f, "fixed.txt", "fixed\n", "bead/"+f.Items[0])
			_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: check.Fix, Token: lease.SubmissionToken, Commit: fixed})
			f.Must(err)
			f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "", nil }
			_, err = kernel.NextAction(f.State(), true)
			f.Must(err)
			got := tallyRound(t, f, gate)
			if got.Round != number+1 || got.Subject != fixed || got.Prior == nil || (prior != nil && !reflect.DeepEqual(got.Prior, prior)) {
				t.Fatalf("replacement lost its frozen prior: round=%+v prior=%+v", got, got.Prior)
			}
			if prior != nil {
				body, err := kernel.ReviewSlotBody(f.State(), gate)
				f.Must(err)
				if !strings.Contains(body, ask.Text) {
					t.Fatal("brief lost the unanswered ask")
				}
			}
		})
	}
}

func TestS135KernelCheckStoreFailureKeepsPass(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, id, commit := s135Completion(t, "note.txt")
	calls := 0
	f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { calls++; return "", nil }
	_, err := kernel.NextAction(f.State(), true)
	f.Must(err)
	before := s135CheckRecord(t, f, id)
	gate := f.Items[0] + ".review"
	kerneltest.PassGate(f, gate, commit)
	f.Must(kernel.CheckPassedGate(f.State(), gate))
	other := f.Items[1] + ".impl.a1"
	f.Create(other, f.Items[1])
	f.Must(f.Store.SetStatusIf(other, "open", "closed"))
	f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { calls++; return "new finding", nil }
	f.Fake.FailWrite = f.Fake.Writes + 1
	_, err = kernel.NextAction(f.State(), true)
	if err == nil || calls != 1 {
		t.Fatalf("fault did not fire without a check: err=%v calls=%d", err, calls)
	}
	if got := s135CheckRecord(t, f, id); got != before {
		t.Errorf("stored PASS changed: before=%+v after=%+v", before, got)
	}
	f.Must(kernel.CheckPassedGate(f.State(), gate))
	f.Fake.FailWrite = 0
	_, err = kernel.NextAction(f.State(), true)
	f.Must(err)
	if calls != 1 || s135CheckRecord(t, f, id) != before {
		t.Fatal("later apply ran an accepted check again")
	}
	f.Must(kernel.CheckPassedGate(f.State(), gate))
}

func TestS135KernelCheckStoreFailureKeepsFix(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, rawClosed := range []bool{false, true} {
		t.Run(fmt.Sprint(rawClosed), func(t *testing.T) {
			f, id, commit := s135Completion(t, "note.txt")
			gate := f.Items[0] + ".review"
			kerneltest.PassGate(f, gate, commit)
			f.Must(f.Store.SetStatusIf(gate, "closed", "open"))
			f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyClose, nil)))
			calls := 0
			f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { calls++; return "update the content", nil }
			_, err := kernel.NextAction(f.State(), true)
			f.Must(err)
			before := s135CheckRecord(t, f, id)
			fix := before.Fix
			if before.Status != "FAIL" || fix == "" {
				t.Fatalf("no completion fix: %+v", before)
			}
			other := f.Items[1] + ".impl.a1"
			f.Create(other, f.Items[1])
			f.Must(f.Store.SetStatusIf(other, "open", "closed"))
			if rawClosed {
				f.Must(f.Store.SetStatusIf(fix, "open", "closed"))
				fix += ".a2"
			}
			f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { calls++; return "", nil }
			f.Fake.FailWrite = f.Fake.Writes + 1
			_, err = kernel.NextAction(f.State(), true)
			if err == nil || calls != 1 {
				t.Fatalf("fault did not fire without a check: err=%v calls=%d", err, calls)
			}
			if got := s135CheckRecord(t, f, id); got != before {
				t.Errorf("stored FAIL or fix link changed: before=%+v after=%+v", before, got)
			}
			f.Fake.FailWrite = 0
			out, err := kernel.NextAction(f.State(), true)
			f.Must(err)
			if !action(out, fix) || hasRun(out, "mindspec", "complete", f.Items[0]) || kernel.CheckPassedGate(f.State(), gate) == nil {
				t.Errorf("fix lost its action or gate hold: %+v", out)
			}
			lease := leaseActor(t, f, fix, kernel.LeaseDeps{})
			fixed := actorCommit(t, f, "fixed.txt", "fixed\n", "bead/"+f.Items[0])
			_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: fix, Token: lease.SubmissionToken, Commit: fixed})
			f.Must(err)
			out, err = kernel.NextAction(f.State(), true)
			f.Must(err)
			if calls != 2 || s135CheckRecord(t, f, fix).Status != "PASS" || tallyRound(t, f, gate).Subject != fixed || hasRun(out, "mindspec", "complete", f.Items[0]) {
				t.Fatal("passed fix did not open review on its commit")
			}
			kerneltest.PassGate(f, gate, fixed)
			f.Must(kernel.CheckPassedGate(f.State(), gate))
			out, err = kernel.NextAction(f.State(), true)
			f.Must(err)
			if !hasRun(out, "mindspec", "complete", f.Items[0]) {
				t.Fatal("settled fix did not release completion")
			}
		})
	}
}

func TestS135KernelCheckStoreFailureMarksOnlyRun(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, id, _ := s135Completion(t, "note.txt")
	calls := 0
	f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { calls++; return "update the content", nil }
	_, err := kernel.NextAction(f.State(), true)
	f.Must(err)
	before := s135CheckRecord(t, f, id)
	lease := leaseActor(t, f, before.Fix, kernel.LeaseDeps{})
	commit := actorCommit(t, f, "fixed.txt", "still needs work\n", "bead/"+f.Items[0])
	_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: before.Fix, Token: lease.SubmissionToken, Commit: commit})
	f.Must(err)
	f.Fake.FailWrite = f.Fake.Writes + 2
	_, err = kernel.NextAction(f.State(), true)
	if err == nil || calls != 2 {
		t.Fatalf("fault did not follow the new check: err=%v calls=%d", err, calls)
	}
	check := s135CheckRecord(t, f, before.Fix)
	if check.Status != "UNVERIFIED" || check.Commit != commit || check.Generation != actorReceipt(t, f, before.Fix).Generation || check.Fix == "" {
		t.Fatalf("new result lost its retry marker or binding: %+v", check)
	}
	if got := s135CheckRecord(t, f, id); got != before {
		t.Errorf("unchecked result changed: before=%+v after=%+v", before, got)
	}
	f.Fake.FailWrite = 0
	_, err = kernel.NextAction(f.State(), true)
	f.Must(err)
	if got := s135CheckRecord(t, f, before.Fix); calls != 3 || got.Status != "FAIL" || got.Commit != check.Commit || got.Generation != check.Generation || got.Fix != check.Fix {
		t.Fatalf("new check did not retry with its binding and fix: calls=%d result=%+v", calls, got)
	}
}

func TestS135KernelCheckPartialWriteKeepsLink(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	s135PartialLink(t, 2, false)
}

func TestS135KernelCheckFailedCreateConverges(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, bound := range []bool{false, true} {
		t.Run(fmt.Sprint(bound), func(t *testing.T) { s135PartialLink(t, 1, bound) })
	}
}

func s135PartialLink(t *testing.T, write int, bound bool) {
	t.Helper()
	f, id, commit := s135Completion(t, "note.txt")
	gate := f.Items[0] + ".review"
	kerneltest.PassGate(f, gate, commit)
	f.Must(f.Store.SetStatusIf(gate, "closed", "open"))
	f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyClose, nil)))
	f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "update the content", nil }
	f.Fake.FailWrite = f.Fake.Writes + write
	_, err := kernel.NextAction(f.State(), true)
	if err == nil {
		t.Fatal("write fault did not fire")
	}
	before := s135CheckRecord(t, f, id)
	fix := before.Fix
	if before.Status != "UNVERIFIED" || fix == "" {
		t.Fatalf("lost partial result: %+v", before)
	}
	_, exists := f.State().Records[fix]
	if exists != (write == 2) {
		t.Fatalf("wrong partial create state: exists=%v write=%d", exists, write)
	}
	f.Fake.FailWrite = 0
	if write == 2 {
		// A clean rerun must retain the finding held by the existing fix.
		f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "", nil }
	} else if bound {
		// Also recover a bound FAIL whose referenced create never landed.
		before.Status, before.Output = "FAIL", "update the content"
		f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyCompletionCheck, before)))
	}
	out, err := kernel.NextAction(f.State(), true)
	f.Must(err)
	got := s135CheckRecord(t, f, id)
	if got.Status != "FAIL" || got.Fix != fix || got.Commit != commit || got.Generation != before.Generation || got.Output != "update the content" {
		t.Fatalf("fix link did not converge: before=%+v after=%+v", before, got)
	}
	out, err = kernel.NextAction(f.State(), true)
	f.Must(err)
	if kernel.CheckPassedGate(f.State(), gate) == nil || hasRun(out, "mindspec", "complete", f.Items[0]) || !action(out, fix) {
		t.Fatal("open fix lost its hold or action")
	}
	for _, step := range f.State().Steps {
		r := actorRecord(t, f, step)
		from, _, _ := kernel.Decode[kernel.From](r.Metadata, kernel.KeyFrom)
		tuple, _, _ := r.Tuple()
		if tuple.Kind == "fix" && string(from) == id && step != fix {
			t.Fatalf("second fix created: %s", step)
		}
	}
	if write == 2 {
		// From must also govern readers when the cached result has lost its link.
		lost := got
		lost.Status, lost.Fix = "PASS", ""
		f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyCompletionCheck, lost)))
		f.Must(f.Store.WriteReceipt(gate, kernel.Receipt{Kind: "passed", Subject: commit, Retally: "passing-tally"}))
		f.Must(f.Store.SetStatusIf(gate, "open", "closed"))
		out, err = kernel.NextAction(f.State(), false)
		f.Must(err)
		if kernel.CheckPassedGate(f.State(), gate) == nil || hasRun(out, "mindspec", "complete", f.Items[0]) {
			t.Fatal("lost cache link bypassed From ownership")
		}
		f.Must(f.Store.SetStatusIf(gate, "closed", "open"))
		f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyClose, nil)))
	}
	lease := leaseActor(t, f, fix, kernel.LeaseDeps{})
	fixed := actorCommit(t, f, "fixed.txt", "fixed\n", "bead/"+f.Items[0])
	_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: fix, Token: lease.SubmissionToken, Commit: fixed})
	f.Must(err)
	f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "", nil }
	_, err = kernel.NextAction(f.State(), true)
	f.Must(err)
	if s135CheckRecord(t, f, id) != got || s135CheckRecord(t, f, fix).Status != "PASS" || tallyRound(t, f, gate).Subject != fixed {
		t.Fatalf("fix did not settle: source=%+v fix=%+v round=%+v fixed=%s", s135CheckRecord(t, f, id), s135CheckRecord(t, f, fix), tallyRound(t, f, gate), fixed)
	}
	kerneltest.PassGate(f, gate, fixed)
	f.Must(kernel.CheckPassedGate(f.State(), gate))
	out, err = kernel.NextAction(f.State(), true)
	f.Must(err)
	if !hasRun(out, "mindspec", "complete", f.Items[0]) {
		t.Fatal("settled fix did not release completion")
	}
}

func TestS135KernelCheckSameStoreApplyKeepsOpenFix(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, id, _ := s135Completion(t, "note.txt")
	nested := false
	var before kernel.CompletionCheck
	f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) {
		if nested {
			return "update the content", nil
		}
		nested = true
		_, err := kernel.NextAction(f.State(), true)
		f.Must(err)
		before = s135CheckRecord(t, f, id)
		return "", nil
	}
	_, err := kernel.NextAction(f.State(), true)
	f.Must(err)
	if before.Status != "FAIL" || before.Fix == "" || s135CheckRecord(t, f, id) != before {
		t.Fatalf("clean apply replaced an open fix: before=%+v after=%+v", before, s135CheckRecord(t, f, id))
	}
	f.Store.CompletionChecker = func(kernel.State, string, string) (string, error) { return "", nil }
	_, err = kernel.NextAction(f.State(), true)
	f.Must(err)
	if s135CheckRecord(t, f, id) != before {
		t.Fatal("later apply dropped the open fix")
	}
}
