package kernel_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kernelid"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
)

func TestS135ScopedIndex(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f := kerneltest.Enrolled(t, kerneltest.WithFake(false))
	f.Store.ResetIndex()
	f.Fake.Calls = nil
	for i := 0; i < 5; i++ {
		rows, err := f.Store.All()
		f.Must(err)
		for _, r := range rows {
			_, err = f.Store.Lookup(r.Key())
			f.Must(err)
		}
	}
	if len(f.Fake.Calls) != 1 {
		t.Fatalf("read index made %d calls: %v", len(f.Fake.Calls), f.Fake.Calls)
	}
	if !reflect.DeepEqual(f.Fake.Calls[0], []string{"list", "--label", "spec:" + f.SpecID, "--all", "--json", "-n", "0"}) {
		t.Fatal(f.Fake.Calls)
	}
	id := f.Items[0] + ".impl.a1"
	f.Create(id, f.Items[0])
	r, err := f.Store.Lookup(id)
	f.Must(err)
	if r == nil {
		t.Fatal("create did not update index")
	}
	f.Must(f.Store.WriteMetadata(id, map[string]any{"test": "value"}))
	r, err = f.Store.Lookup(id)
	f.Must(err)
	if r.Metadata["test"] != "value" {
		t.Fatal("metadata did not update index")
	}
	f.Must(f.Store.SetStatusIf(id, "open", "in_progress"))
	r, err = f.Store.Lookup(id)
	f.Must(err)
	if r.Status != "in_progress" {
		t.Fatal("status did not update index")
	}
}

func TestS135TwoSpecs(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f := kerneltest.Enrolled(t, kerneltest.WithFake(false))
	f.Fake.Records["other-abc"] = kernel.Record{ID: "other-abc", Type: "epic", Labels: []string{"mindspec", "spec:002-other"}, Metadata: map[string]any{"spec_id": "002-other"}}
	f.Store.ResetIndex()
	rows, err := f.Store.All()
	f.Must(err)
	if len(rows) == 0 {
		t.Fatal("empty scoped read")
	}
	for _, r := range rows {
		if r.ID == "other-abc" {
			t.Fatal("scoped read leaked another spec")
		}
	}
	// The fake must reject an exact-label mismatch, not a prefix match.
	out, err := f.Fake.Run("list", "--label", "spec:001", "--all", "--json", "-n", "0")
	f.Must(err)
	var none []kernel.Record
	f.Must(json.Unmarshal(out, &none))
	if len(none) != 0 {
		t.Fatal("label match is not exact")
	}
}

func s135Snapshot(t *testing.T, f *kerneltest.Fixture) []byte {
	t.Helper()
	data, err := json.Marshal(f.Fake.Records)
	f.Must(err)
	return data
}
func s135Restore(t *testing.T, f *kerneltest.Fixture, data []byte) {
	t.Helper()
	f.Fake.Records = nil
	f.Must(json.Unmarshal(data, &f.Fake.Records))
	f.Fake.Calls = nil
	f.Fake.Writes = 0
	f.Fake.FailWrite = 0
	f.Store.ResetIndex()
}

func s135FailureCase(t *testing.T, receiptOnly bool) {
	t.Run("verify", func(t *testing.T) { s135VerifyFailureCase(t, receiptOnly) })
	f, id, deps := actorFixture(t)
	lease := leaseActor(t, f, id, deps)
	commit := actorCommit(t, f, "proof.json", "{}", "bead/"+f.Items[0])
	options := kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Commit: commit}
	initial := s135Snapshot(t, f)
	f.Fake.Calls = nil
	f.Fake.Writes = 0
	_, err := submitActor(t, f, options)
	f.Must(err)
	expected := s135Snapshot(t, f)
	count := f.Fake.Writes
	if count < 2 {
		t.Fatalf("no non-receipt writes: %d", count)
	}
	last := -1
	for i, c := range f.Fake.Calls {
		if kerneltest.IsWrite(c) {
			last = i
		}
	}
	if f.Fake.MetadataWrites[last][kernel.KeyClose] == nil {
		t.Fatal("receipt is not the last write")
	}
	for fail := 1; fail <= count; fail++ {
		if receiptOnly != (fail == count) {
			continue
		}
		t.Run(fmt.Sprintf("write-%d", fail), func(t *testing.T) {
			s135Restore(t, f, initial)
			f.Fake.FailWrite = fail
			_, err := submitActor(t, f, options)
			if err == nil {
				t.Fatal("injected write did not fail")
			}
			r := f.Fake.Records[f.ID(id)]
			if _, ok := r.Metadata[kernel.KeyClose]; ok {
				t.Fatal("failed command stored a receipt")
			}
			f.Fake.FailWrite = 0
			_, err = submitActor(t, f, options)
			f.Must(err)
			if got := s135Snapshot(t, f); string(got) != string(expected) {
				t.Fatalf("retry differs from clean run\ngot %s\nwant %s", got, expected)
			}
		})
	}
}

// Verify publishes both event kinds and must retain one receipt time on retry.
func s135VerifyFailureCase(t *testing.T, receiptOnly bool) {
	f := reducerFixture(t)
	gate := f.Items[0] + ".review"
	refusedPanel(t, f, gate, "review", 1, panel.VerdictRequestChanges)
	reduce(t, f, true)
	id, v := verifyRecord(t, f, gate, 0)
	if len(v.Returns) < 2 {
		t.Fatal("verify needs refutations and a deferral")
	}
	findings, _, err := kernel.Decode[[]kernel.Finding](record(t, f, id).Metadata, kernel.KeyFindings)
	f.Must(err)
	v.Returns[0].Return, v.Returns[0].Target = "deferred", "follow-up"
	v.Returns[0].Ground, v.Returns[0].Evidence = "", ""
	fake := t.TempDir()
	data, err := json.Marshal([]any{map[string]any{"id": "follow-up", "status": "open", "description": findings[0].Text,
		"dependencies": []map[string]string{{"id": f.Epic, "dependency_type": "discovered-from"}}}})
	f.Must(err)
	f.Must(os.WriteFile(filepath.Join(fake, "follow-up.json"), data, 0600))
	t.Setenv("S135_FOLLOW_UP", filepath.Join(fake, "follow-up.json"))
	f.Must(os.WriteFile(filepath.Join(fake, "bd"), []byte("#!/bin/sh\nif [ \"$1\" != show ] || [ \"$2\" != follow-up ]; then exit 1; fi\ncat \"$S135_FOLLOW_UP\"\n"), 0700))
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	lease, err := testLease(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	f.Must(err)
	dir := filepath.Join(f.SpecDir, "reviews", "review")
	paths := []string{filepath.Join(dir, "dispositions.jsonl"), filepath.Join(dir, panel.FileName)}
	initial := s135Snapshot(t, f)
	files := make([][]byte, len(paths))
	for i, path := range paths {
		files[i], err = os.ReadFile(path)
		f.Must(err)
	}
	restore := func() {
		f.Must(os.Chmod(dir, 0700))
		f.Must(os.Chmod(paths[0], 0600))
		for i, path := range paths {
			f.Must(os.WriteFile(path, files[i], 0600))
		}
		s135Restore(t, f, initial)
	}
	f.Fake.Writes = 0
	_, err = submitVerify(t, f, v, lease, nil)
	f.Must(err)
	count := f.Fake.Writes
	// Each tracker write, ledger append and snapshot publication fails in turn.
	for fail := 1; fail <= count+2; fail++ {
		if receiptOnly != (fail == count) {
			continue
		}
		name := fmt.Sprintf("write-%d", fail)
		if fail > count {
			name = []string{"ledger", "snapshot"}[fail-count-1]
		}
		t.Run(name, func(t *testing.T) {
			restore()
			at := fixedTime
			if fail == 1 {
				at = at.Add(time.Second)
			}
			kerneltest.SetClock(t, at)
			_, err := submitVerify(t, f, v, lease, nil)
			f.Must(err)
			want := s135Snapshot(t, f)
			expected := make([][]byte, len(paths))
			for i, path := range paths {
				expected[i], err = os.ReadFile(path)
				f.Must(err)
			}
			restore()
			kerneltest.SetClock(t, fixedTime)
			f.Fake.FailWrite = fail
			if fail > count {
				f.Fake.FailWrite = 0
				undo := panel.SetDispositionLockHookForTest(func(event string, held bool) {
					if event == "store-write" && held {
						if fail == count+1 {
							f.Must(os.Chmod(paths[0], 0400))
						} else {
							f.Must(os.Chmod(dir, 0500))
						}
					}
				})
				defer undo()
			}
			_, err = submitVerify(t, f, v, lease, nil)
			if err == nil {
				t.Fatal("injected write did not fail")
			}
			if record(t, f, id).Metadata[kernel.KeyClose] != nil {
				t.Fatal("failed command stored a receipt")
			}
			// Stop the publication fault before the same evidence is retried.
			undo := panel.SetDispositionLockHookForTest(nil)
			defer undo()
			f.Must(os.Chmod(dir, 0700))
			f.Must(os.Chmod(paths[0], 0600))
			f.Fake.FailWrite = 0
			kerneltest.SetClock(t, fixedTime.Add(time.Second))
			f.Store.ResetIndex()
			_, err = submitVerify(t, f, v, lease, nil)
			f.Must(err)
			receipt, _, err := kernel.Decode[kernel.Receipt](record(t, f, id).Metadata, kernel.KeyClose)
			f.Must(err)
			res, err := panel.Tally(dir)
			f.Must(err)
			if len(res.Panel.Refutations) != len(v.Returns)-1 || len(res.Panel.Deferrals) != 1 {
				t.Fatalf("snapshot counts: refutations=%d deferrals=%d", len(res.Panel.Refutations), len(res.Panel.Deferrals))
			}
			for _, ref := range res.Panel.Refutations {
				if ref.CreatedAt != receipt.At {
					t.Error("refutation time differs from receipt")
				}
			}
			for _, def := range res.Panel.Deferrals {
				if def.CreatedAt != receipt.At {
					t.Error("deferral time differs from receipt")
				}
			}
			lines, err := panel.ReadLedger(dir)
			f.Must(err)
			events := map[string]int{}
			for _, line := range lines {
				var event map[string]any
				f.Must(json.Unmarshal(line, &event))
				if event["verify_step"] == id {
					kind := event["record"].(string)
					events[kind]++
					if event["created_at"] != receipt.At {
						t.Errorf("ledger %s time differs from receipt", kind)
					}
				}
			}
			if events[panel.RecordRefutation] != len(v.Returns)-1 || events[panel.RecordDeferral] != 1 {
				t.Fatalf("ledger counts: %v", events)
			}
			if string(s135Snapshot(t, f)) != string(want) {
				t.Error("resumed store differs from clean run")
			}
			for i, path := range paths {
				got, err := os.ReadFile(path)
				f.Must(err)
				if i == 0 {
					// Ledger JSON field order can change through stored continuations.
					normalize := func(data []byte) any {
						var rows any
						f.Must(json.Unmarshal([]byte("["+strings.ReplaceAll(strings.TrimSpace(string(data)), "\n", ",")+"]"), &rows))
						return rows
					}
					if !reflect.DeepEqual(normalize(got), normalize(expected[i])) {
						t.Error("resumed ledger differs from clean run")
					}
				} else if string(got) != string(expected[i]) {
					t.Error("resumed snapshot differs from clean run")
				}
			}
		})
	}
}

func TestS135ResumeAfterWriteFailure(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}
	s135FailureCase(t, false)
}
func TestS135ReceiptWriteFailure(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}
	s135FailureCase(t, true)
}

func TestS135LockScope(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, name := range []string{"next-action-apply", "lease"} {
		t.Run(name, func(t *testing.T) {
			f, id, deps := actorFixture(t)
			put(t, filepath.Join(f.Root, ".beads", "config.yaml"), "types.custom: gate,step\n")
			if name == "next-action-apply" {
				delete(f.Fake.Records, f.ID(id))
			}
			events, writes, gits := 0, 0, 0
			t.Cleanup(phase.SetOperationHookForTest(func(event string, held bool) {
				events++
				if event == "git" {
					gits++
				}
				if held && event != "bd:key-read" && event != "bd:show" && event != "bd:update" && event != "bd:create" && event != "bd:dep" && event != "token-check" {
					t.Errorf("%s ran with lock held", event)
				}
				if event == "bd:update" || event == "bd:create" || event == "bd:dep" {
					writes++
					if !held {
						t.Errorf("%s ran without lock", event)
					}
				}
			}))
			if name == "lease" {
				_, err := testLease(t, f, kernel.LeaseOptions{Step: id}, deps)
				f.Must(err)
			} else {
				_, err := kernel.NextAction(f.State(), true)
				f.Must(err)
			}
			if events == 0 || gits == 0 || writes == 0 {
				t.Fatalf("missing real events: %d git %d writes %d", events, gits, writes)
			}
		})
	}
}

func TestS135LeaseTTLHalt(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, id, deps := actorFixture(t)
	put(t, filepath.Join(f.Root, ".beads", "config.yaml"), "types.custom: gate,step\n")
	lease := leaseActor(t, f, id, deps)
	kerneltest.SetClock(t, fixedTime.Add(30*time.Minute))
	d := kerneltest.OpenDecision(f, f.Items[0]+".review", "reject", 1, "fix", "halt")
	_, err := kernel.Answer(f.State(), d, "halt")
	f.Must(err)
	kerneltest.SetClock(t, fixedTime.Add(24*time.Hour))
	s := f.State()
	current, has, err := kernel.CurrentLease(s, s.Records[id])
	f.Must(err)
	if !has || current.TokenHash != lease.Lease.TokenHash || current.Expires.Sub(s.At) != 90*time.Minute {
		t.Fatalf("halt consumed TTL: %+v", current)
	}
	// Clear the halt witness, as an operator resume does, and apply once.
	row := f.Fake.Records[f.ID(d)]
	delete(row.Metadata, kernel.KeyClose)
	delete(row.Metadata, kernel.KeyAnswer)
	row.Status = "open"
	f.Fake.Records[row.ID] = row
	row = f.Fake.Records[f.ID(id)]
	delete(row.Metadata, kernel.KeyClose)
	row.Status = "in_progress"
	f.Fake.Records[row.ID] = row
	restore := kernel.ReplaceRulesForTest(kernel.NewRegistry())
	defer restore()
	_, err = kernel.NextAction(f.State(), true)
	f.Must(err)
	kerneltest.SetClock(t, fixedTime.Add(24*time.Hour+15*time.Minute))
	s = f.State()
	current, _, err = kernel.CurrentLease(s, s.Records[id])
	f.Must(err)
	if current.PausedAt != nil || current.Expires.Sub(s.At) != 75*time.Minute {
		t.Fatalf("resume did not restart TTL: %+v", current)
	}
}

func TestS135ConcurrentWriteRefused(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, id, deps := actorFixture(t)
	deps.EnsureWorktree = func(_, _, _ string) (string, error) {
		r := f.Fake.Records[f.ID(id)]
		r.Title += " concurrent"
		f.Fake.Records[r.ID] = r
		return f.Root, nil
	}
	_, err := testLease(t, f, kernel.LeaseOptions{Step: id}, deps)
	if err == nil || !strings.Contains(err.Error(), "store changed") {
		t.Fatalf("stale inputs were accepted: %v", err)
	}
}

func TestS135LeaseWriteFailure(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, operation := range []string{"grant", "renew", "release", "take"} {
		t.Run(operation, func(t *testing.T) {
			f, id, deps := actorFixture(t)
			options := kernel.LeaseOptions{Step: id}
			if operation != "grant" {
				lease := leaseActor(t, f, id, deps)
				switch operation {
				case "renew":
					options.Renew = lease.Token
				case "release":
					options.Release = lease.Token
				case "take":
					options.Take, options.Reason = true, "replace actor"
				}
			}
			// Require the phase-cache write for all operations that advance it.
			f.Must(f.Store.WriteMetadata(f.Epic, map[string]any{"mindspec_phase": "plan"}))
			initial := s135Snapshot(t, f)
			f.Fake.Writes = 0
			_, err := testLease(t, f, options, deps)
			f.Must(err)
			count := f.Fake.Writes
			normalize := func() string {
				var rows map[string]kernel.Record
				f.Must(json.Unmarshal(s135Snapshot(t, f), &rows))
				for key, r := range rows {
					if r.Key() == id {
						lease, has, err := kernel.Decode[kernel.LeaseRecord](r.Metadata, kernel.KeyLease)
						f.Must(err)
						if has && lease.TokenHash != "" {
							lease.TokenHash = "issued-token"
							lease.SubmissionSHA256 = "issued-submission-token"
							r.Metadata[kernel.KeyLease] = lease
							rows[key] = r
						}
					}
				}
				data, err := json.Marshal(rows)
				f.Must(err)
				return string(data)
			}
			want := normalize()
			for fail := 1; fail <= count; fail++ {
				t.Run(fmt.Sprintf("write-%d", fail), func(t *testing.T) {
					s135Restore(t, f, initial)
					f.Fake.FailWrite = fail
					result, err := testLease(t, f, options, deps)
					if err != nil {
						if result.Token != "" {
							t.Fatal("failed grant returned a token")
						}
						f.Fake.FailWrite = 0
						result, err = testLease(t, f, options, deps)
						f.Must(err)
						if normalize() != want {
							t.Fatal("lease retry differs from clean run")
						}
					} else if len(result.Warnings) == 0 || !strings.Contains(strings.Join(result.Warnings, "\n"), "mindspec repair phase") {
						t.Fatal("cache failure omitted recovery warning")
					}
					s := f.State()
					lease, _, err := kernel.CurrentLease(s, s.Records[id])
					f.Must(err)
					if operation == "grant" || operation == "take" {
						if result.Token == "" || lease.TokenHash != result.Lease.TokenHash || lease.TokenHash == "" {
							t.Fatal("durable grant lost its token")
						}
					} else if operation == "release" && lease.TokenHash != "" {
						t.Fatal("release did not converge")
					}
				})
			}
		})
	}
}

func TestS135ConcurrentCreate(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, conflict := range []bool{false, true} {
		t.Run(fmt.Sprint(conflict), func(t *testing.T) {
			f := kerneltest.Enrolled(t, kerneltest.WithFake(false))
			id := f.Items[0] + ".impl.a1"
			tuple, err := kernelid.Parse(id)
			f.Must(err)
			c := kernel.CreateRecord{ID: id, Parent: f.Items[0], Type: "step", Title: "implement", Tuple: tuple}
			stage := func() *kernel.Store {
				s := kernel.NewStore(f.Root, f.Epic, f.Fake.Run)
				s.Spec = f.SpecID
				staged, err := s.Stage()
				f.Must(err)
				_, err = staged.Create(c)
				f.Must(err)
				return staged
			}
			a, b := stage(), stage()
			f.Must(a.Commit())
			if conflict {
				for key, r := range f.Fake.Records {
					if r.Key() == id {
						r.Title = "changed"
						f.Fake.Records[key] = r
					}
				}
			}
			err = b.Commit()
			if !errors.Is(err, kernel.ErrCASMismatch) || !strings.Contains(err.Error(), "recovery: rerun") {
				t.Fatalf("concurrent create: %v", err)
			}
			f.Store.ResetIndex()
			r, err := f.Store.Lookup(id)
			f.Must(err)
			if r == nil {
				t.Fatal("missing create")
			}
			_, err = f.Store.Create(c)
			f.Must(err)
		})
	}
}

func TestS135ConcurrentCreatePartialWrite(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f := kerneltest.Enrolled(t, kerneltest.WithFake(false))
	id := f.Items[0] + ".impl.a1"
	tuple, err := kernelid.Parse(id)
	f.Must(err)
	c := kernel.CreateRecord{ID: id, Parent: f.Items[0], Type: "step", Title: "implement", Tuple: tuple}
	// A failed child create can leave its parent marker in the store.
	f.Must(f.Store.WriteMetadata(c.Parent, kernel.Metadata("mindspec_children", map[string]bool{id: true})))
	stage := func() *kernel.Store {
		s := kernel.NewStore(f.Root, f.Epic, f.Fake.Run)
		s.Spec = f.SpecID
		staged, err := s.Stage()
		f.Must(err)
		_, err = staged.Create(c)
		f.Must(err)
		return staged
	}
	a, b := stage(), stage()
	f.Must(a.Commit())
	secondErr := b.Commit()
	matches := 0
	for _, r := range f.Fake.Records {
		if r.Key() == id {
			matches++
		}
	}
	if matches != 1 {
		t.Fatalf("duplicate computed identity: records=%d second error=%v", matches, secondErr)
	}
	if secondErr != nil && !strings.Contains(secondErr.Error(), "recovery: rerun") {
		t.Fatalf("stale create has no recovery: %v", secondErr)
	}
}

func TestS135CreateIdentityLabels(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f := kerneltest.Enrolled(t, kerneltest.WithFake(false))
	gate := f.Items[0] + ".review"
	child := f.Create(gate+".r1.lens", gate)
	parent, err := f.Store.Lookup(gate)
	f.Must(err)
	for _, label := range child.Labels {
		if label == "mindspec-key:"+gate {
			t.Fatal("child inherited parent identity")
		}
	}
	f.Fake.Records["other-1"] = kernel.Record{ID: "other-1", Labels: []string{"spec:other", "mindspec-key:" + gate}}
	out, err := f.Fake.Run("list", "--label", "spec:"+f.SpecID, "--label", "mindspec-key:"+gate, "--all", "--json", "-n", "0")
	f.Must(err)
	var rows []kernel.Record
	f.Must(json.Unmarshal(out, &rows))
	if len(rows) != 1 || rows[0].ID != parent.ID {
		t.Fatalf("identity read returned unrelated records: %+v", rows)
	}
}

func TestS135DependencyShapes(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f := kerneltest.Enrolled(t, kerneltest.WithFake(false))
	f.Fake.RealShapes = true
	f.Store.ResetIndex()
	_, err := f.Store.All()
	f.Must(err)
	f.Must(phase.WithPhaseLock(f.Root, func() error { return f.Store.CheckUnchanged(f.Items[1]) }))
	// A real dependency change must still fail the comparison.
	r := f.Fake.Records[f.Items[1]]
	r.Dependencies = nil
	f.Fake.Records[r.ID] = r
	if err := phase.WithPhaseLock(f.Root, func() error { return f.Store.CheckUnchanged(f.Items[1]) }); !errors.Is(err, kernel.ErrCASMismatch) {
		t.Fatalf("changed dependency accepted: %v", err)
	}
}

func TestS135CommandIndex(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f := kerneltest.Enrolled(t, kerneltest.WithFake(false))
	f.State()
	calls := len(f.Fake.Calls)
	_, err := f.Store.ReadKey(f.Epic)
	f.Must(err)
	if len(f.Fake.Calls) != calls {
		t.Fatal("keyed lookup read outside the command index")
	}
	staged, err := f.Store.Stage()
	f.Must(err)
	f.Must(staged.WriteMetadata(f.Epic, map[string]any{"index-test": true}))
	row, err := staged.ReadKey(f.Epic)
	f.Must(err)
	if row.Metadata["index-test"] != true {
		t.Fatal("staged keyed lookup lost an own write")
	}
	row, err = f.Store.ReadKey(f.Epic)
	f.Must(err)
	if row.Metadata["index-test"] != nil {
		t.Fatal("staging changed the source index")
	}
	f.Must(staged.Commit())
	row, err = f.Store.ReadKey(f.Epic)
	f.Must(err)
	if row.Metadata["index-test"] != true {
		t.Fatal("committed keyed lookup lost an own write")
	}
}

func TestS135ResumeAfterLeaseChange(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, change := range []string{"take", "grant"} {
		for _, lateFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/late-first=%t", change, lateFirst), func(t *testing.T) {
				f, id, deps := actorFixture(t)
				a := leaseActor(t, f, id, deps)
				commit := actorCommit(t, f, "proof.json", "{}", "bead/"+f.Items[0])
				f.Fake.Writes, f.Fake.FailWrite = 0, 2
				_, err := submitActor(t, f, kernel.SubmitOptions{Step: id, Token: a.SubmissionToken, Commit: commit})
				if err == nil || f.Fake.Records[f.ID(id)].Metadata[kernel.KeyPending] == nil {
					t.Fatal("partial submit did not leave a continuation")
				}
				f.Fake.FailWrite = 0
				options := kernel.LeaseOptions{Step: id, Take: change == "take"}
				if options.Take {
					options.Reason = "replace actor"
				} else {
					kerneltest.SetClock(t, a.Lease.Expires.Add(time.Minute))
				}
				f.Store.ResetIndex()
				b, err := testLease(t, f, options, deps)
				f.Must(err)
				submit := func(token string) error {
					f.Store.ResetIndex()
					_, err := submitActor(t, f, kernel.SubmitOptions{Step: id, Token: token, Commit: commit})
					return err
				}
				if lateFirst {
					actorRefusal(t, f, func() error { return submit(a.SubmissionToken) }, "submission token")
				}
				f.Must(submit(b.SubmissionToken))
				if err := submit(a.SubmissionToken); err == nil {
					t.Fatal("old actor replaced the new holder's receipt")
				}
				r := f.Fake.Records[f.ID(id)]
				receipt, _, err := kernel.Decode[kernel.Receipt](r.Metadata, kernel.KeyClose)
				f.Must(err)
				if receipt.Generation != b.Lease.Generation || r.Status != "closed" || r.Metadata[kernel.KeyPending] != nil {
					t.Fatal("new holder did not finish its submission")
				}
			})
		}
	}
}
