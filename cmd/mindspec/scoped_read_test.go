package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
	"github.com/mrmaxsteel/mindspec/internal/phase"
)

func s135Runner(t *testing.T, f *kerneltest.Fixture) {
	t.Helper()
	old := kernelStoreRunner
	kernelStoreRunner = f.Fake.Run
	t.Cleanup(func() { kernelStoreRunner = old })
}
func s135Bulk(f *kerneltest.Fixture, size int) {
	for len(f.Fake.Records) < size {
		n := len(f.Fake.Records)
		slug := f.SpecID
		if n%2 == 0 {
			slug = "002-other"
		}
		id := fmt.Sprintf("bulk-%d", n)
		f.Fake.Records[id] = kernel.Record{ID: id, Type: "task", Status: "closed", Labels: []string{"mindspec", "spec:" + slug}, Metadata: map[string]any{"spec_id": slug}}
	}
}
func s135RecordFile(t *testing.T, f *kerneltest.Fixture, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	f.Must(err)
	path, err := f.RecordFile(data)
	f.Must(err)
	return path
}
func s135Commit(t *testing.T, f *kerneltest.Fixture) string {
	t.Helper()
	rebindWrite(t, f.Root, "change.txt", "new evidence\n")
	actorCmdGit(t, f, "add", "--", "change.txt")
	actorCmdGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "evidence")
	head := actorCmdGit(t, f, "rev-parse", "HEAD")
	actorCmdGit(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], head)
	return head
}

type submitCaseTemplate struct {
	sync.Once
	image  *kerneltest.Template
	args   []string
	record []byte
}

var submitCaseTemplates sync.Map

func s135SubmitCase(t *testing.T, kind string) (*kerneltest.Fixture, []string) {
	t.Helper()
	if kind == "review-slot" {
		return buildSubmitCase(t, kind)
	}
	kerneltest.SetClock(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	value, _ := submitCaseTemplates.LoadOrStore(kind, &submitCaseTemplate{})
	cached := value.(*submitCaseTemplate)
	cached.Do(func() {
		f, args := buildSubmitCase(t, kind)
		cached.args = append([]string(nil), args...)
		if kind != "decision" && kind != "implement" && kind != "fix" {
			var err error
			cached.record, err = os.ReadFile(args[len(args)-1])
			f.Must(err)
		}
		cached.image = kerneltest.Capture(f)
	})
	f := cached.image.New(t)
	withTestChdir(t, f.Root)
	bindKernelPanelFixture(t, f)
	args := append([]string(nil), cached.args...)
	if kind != "decision" {
		// Each repository needs its own submission credential.
		row := f.Record(args[0])
		lease, _, err := kernel.Decode[kernel.LeaseRecord](row.Metadata, kernel.KeyLease)
		f.Must(err)
		args[2], lease.SubmissionSHA256, err = panel.MintToken()
		f.Must(err)
		f.Must(f.Store.WriteMetadata(args[0], kernel.Metadata(kernel.KeyLease, lease)))
	}
	if cached.record != nil {
		args[len(args)-1] = s135RecordFile(t, f, json.RawMessage(cached.record))
	}
	return f, args
}

func buildSubmitCase(t *testing.T, kind string) (*kerneltest.Fixture, []string) {
	t.Helper()
	kerneltest.SetClock(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	f, gate, head := kernelPanelFixtureIDs(t, false)
	if kind == "decision" {
		id := kerneltest.OpenDecision(f, gate, "reject", 1, "fix", "halt")
		return f, []string{id, "--answer", "fix"}
	}
	var id, flag, value string
	switch kind {
	case "implement":
		id = f.Items[0] + ".impl.a1"
		r := f.Fake.Records[f.ID(id)]
		r.Status = "open"
		delete(r.Metadata, kernel.KeyClose)
		delete(r.Metadata, kernel.KeyLease)
		f.Fake.Records[r.ID] = r
		lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{EnsureWorktree: func(_, _, _ string) (string, error) { return f.Root, nil }})
		f.Must(err)
		return f, []string{id, "--token", lease.SubmissionToken, "--commit", s135Commit(t, f)}
	case "lens":
		kernelPanelAuthorise(f, gate, head, 1, 2)
		round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
		f.Must(err)
		id = round.Lens
		r := f.Fake.Records[f.ID(id)]
		value, _, err = kernel.Decode[string](r.Metadata, kernel.KeyRecord)
		f.Must(err)
		r.Status = "open"
		delete(r.Metadata, kernel.KeyClose)
		delete(r.Metadata, kernel.KeyRecord)
		delete(r.Metadata, kernel.KeyLease)
		f.Fake.Records[r.ID] = r
		flag = "--record"
		path, err := f.RecordFile([]byte(value))
		f.Must(err)
		value = path
	case "review-slot", "verify", "fix", "change-judge":
		kernelPanelAuthorise(f, gate, head, 1, 2)
		kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "review", Round: 1, Subject: head, Slots: []string{"R1", "R2"}})
		if kind == "review-slot" {
			id = gate + ".r1.R1"
			f.Create(id, gate)
			f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: head})))
			v := paneltest.Verdict("APPROVE")
			v.Slot = "R1"
			v.Round = 1
			v.ReviewedSHA = head
			v.Model = "test-model"
			value = filepath.Join(f.SpecDir, "reviews", "review", "R1-round-1.json")
			f.Must(os.WriteFile(value, paneltest.Bytes(t, v), 0600))
			flag = "--artifact"
		} else if kind == "change-judge" {
			for _, slot := range []string{"R1", "R2"} {
				kernelPanelVerdict(t, f, gate, head, "review", slot, "APPROVE", 1)
			}
			_, err := kernel.NextAction(f.State(), true)
			f.Must(err)
			newest := s135Commit(t, f)
			_, err = kernel.NextAction(f.State(), true)
			f.Must(err)
			id = gate + ".judge.a1"
			flag = "--record"
			value = s135RecordFile(t, f, kernel.Judgement{Value: "carry-over", OldSubject: head, NewSubject: newest, Reason: "same behavior"})
		} else {
			for _, slot := range []string{"R1", "R2"} {
				kernelPanelVerdict(t, f, gate, head, "review", slot, "REQUEST_CHANGES", 1)
			}
			if kind == "verify" {
				v := kernelPanelVerifyRecord(t, f, gate, 1)
				id = v.Step
				flag = "--record"
				value = s135RecordFile(t, f, v)
			} else {
				kernelPanelReproduce(t, f, gate)
				id = gate + ".r2.fix"
				flag = "--commit"
				value = s135Commit(t, f)
			}
		}
	default:
		t.Fatalf("unknown submit kind %s", kind)
	}
	lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	f.Must(err)
	if kind == "review-slot" {
		lease.SubmissionToken = paneltest.Dispatch(t, filepath.Dir(value), "R1", id, lease.Lease.Generation)
	}
	return f, []string{id, "--token", lease.SubmissionToken, flag, value}
}

type s135Trace struct {
	locked map[int]bool
	pass   map[int]int
}

func s135StartTrace(t *testing.T, f *kerneltest.Fixture) *s135Trace {
	t.Helper()
	f.Fake.Calls = nil
	f.Fake.Writes = 0
	tr := &s135Trace{locked: map[int]bool{}, pass: map[int]int{}}
	held := false
	pass := 0
	t.Cleanup(phase.SetAcquireAttemptHookForTest(func() { pass++ }))
	t.Cleanup(phase.SetOperationHookForTest(func(event string, locked bool) {
		if !locked {
			held = false
		}
		if strings.HasPrefix(event, "bd:") {
			held = locked
		}
	}))
	old := f.Fake.Hook
	f.Fake.Hook = func(args []string) error {
		tr.locked[len(f.Fake.Calls)-1] = held
		tr.pass[len(f.Fake.Calls)-1] = pass
		if old != nil {
			return old(args)
		}
		return nil
	}
	t.Cleanup(func() { f.Fake.Hook = old })
	return tr
}
func s135CheckTrace(t *testing.T, f *kerneltest.Fixture, tr *s135Trace, receipt string) int {
	t.Helper()
	seen := map[string]bool{}
	listed := false
	writes, last := 0, -1
	writeIDs := map[int]map[string]bool{}
	createKeys := map[int]map[string]bool{}
	checked := map[int]map[string]bool{}
	for i, args := range f.Fake.Calls {
		p := tr.pass[i]
		if writeIDs[p] == nil {
			writeIDs[p] = map[string]bool{}
			createKeys[p] = map[string]bool{}
			checked[p] = map[string]bool{}
		}
		if kerneltest.IsWrite(args) {
			if args[0] == "create" {
				key, _ := f.Fake.MetadataWrites[i][kernel.KeyID].(string)
				if key == "" {
					t.Fatalf("create has no computed identity: %v", args)
				}
				createKeys[p][key] = true
			}
			if args[0] == "dep" {
				writeIDs[p][args[2]] = true
			} else if args[0] != "create" {
				writeIDs[p][args[1]] = true
			}
		}
	}
	for i, args := range f.Fake.Calls {
		t.Logf("bd %s", strings.Join(args, " "))
		if args[0] == "list" {
			if len(args) == 9 && args[3] == "--label" && strings.HasPrefix(args[4], "mindspec-key:") {
				key := strings.TrimPrefix(args[4], "mindspec-key:")
				want := []string{"list", "--label", "spec:" + f.SpecID, "--label", "mindspec-key:" + key, "--all", "--json", "-n", "0"}
				p := tr.pass[i]
				if !reflect.DeepEqual(args, want) || !tr.locked[i] || !createKeys[p][key] || checked[p][key] {
					t.Fatalf("invalid create identity read: %v", args)
				}
				checked[p][key] = true
				for _, id := range f.Fake.ReadIDs[i] {
					if !writeIDs[p][id] {
						t.Fatalf("create read unrelated record: %s", id)
					}
				}
				continue
			}
			if !reflect.DeepEqual(args, []string{"list", "--label", "spec:" + f.SpecID, "--all", "--json", "-n", "0"}) {
				t.Fatalf("unscoped list: %v", args)
			}
			if tr.locked[i] {
				t.Fatal("list ran under the phase lock")
			}
			if listed {
				t.Fatal("command listed twice")
			}
			listed = true
		}
		if args[0] == "show" {
			if tr.locked[i] {
				p, id := tr.pass[i], args[1]
				if !writeIDs[p][id] || checked[p][id] {
					t.Fatalf("invalid under-lock read: %v", args)
				}
				checked[p][id] = true
				continue
			}
			if !listed {
				continue
			}
		}
		if tr.locked[i] && !kerneltest.IsWrite(args) {
			t.Fatalf("unexpected under-lock read: %v", args)
		}
		for _, id := range f.Fake.ReadIDs[i] {
			if seen[id] {
				t.Fatalf("duplicate read of %s", id)
			}
			seen[id] = true
		}
		if kerneltest.IsWrite(args) {
			writes++
			last = i
			if !tr.locked[i] {
				t.Fatalf("write without phase lock: %v", args)
			}
		}
	}
	if !listed {
		t.Fatal("command did not read the scoped index")
	}
	if receipt != "" && (last < 0 || f.Fake.MetadataWrites[last][kernel.KeyClose] == nil) {
		t.Fatal("receipt was not the last write")
	}
	if receipt != "" {
		var target string
		for id, r := range f.Fake.Records {
			if r.Key() == receipt {
				target = id
			}
		}
		if target == "" || f.Fake.Calls[last][1] != target {
			t.Fatalf("last write receipts %s, want %s", f.Fake.Calls[last][1], target)
		}
	}
	return writes
}

func s135SubmitFaults(t *testing.T, f *kerneltest.Fixture, args []string, initial []byte) {
	t.Helper()
	want, err := json.Marshal(f.Fake.Records)
	f.Must(err)
	count := f.Fake.Writes
	if count == 0 {
		t.Fatal("submit made no writes")
	}
	for fail := 1; fail <= count; fail++ {
		t.Run(fmt.Sprintf("fail-write-%d", fail), func(t *testing.T) {
			f.Fake.Records = nil
			f.Must(json.Unmarshal(initial, &f.Fake.Records))
			f.Store.ResetIndex()
			f.Fake.Calls = nil
			f.Fake.Writes = 0
			f.Fake.FailWrite = fail
			_, err := kernelPanelRun(t, submitCmd, args...)
			if err == nil {
				t.Fatalf("write %d did not fail", fail)
			}
			for _, r := range f.Fake.Records {
				if r.Key() == args[0] {
					if _, has := r.Metadata[kernel.KeyClose]; has {
						t.Fatal("failed submit stored its receipt")
					}
				}
			}
			f.Fake.FailWrite = 0
			out, err := kernelPanelRun(t, submitCmd, args...)
			if err != nil {
				t.Fatalf("retry: %s %v", out, err)
			}
			got, err := json.Marshal(f.Fake.Records)
			f.Must(err)
			if string(got) != string(want) {
				t.Fatalf("resumed store differs from no-failure run\ngot %s\nwant %s", got, want)
			}
		})
	}
}

func TestS135ScopedRead(t *testing.T) {
	matrix := newProcessMatrix(t)
	defer matrix.Finish()
	for _, verb := range []string{"repair-lens", "repair-requirements-digest"} {
		matrix.Run(verb, func(t *testing.T) {
			var counts []int
			for _, size := range []int{50, 2000} {
				t.Run(fmt.Sprint(size), func(t *testing.T) {
					f, gate, head := kernelPanelFixtureIDs(t, false)
					kernelPanelAuthorise(f, gate, head, 1, 2)
					s135Bulk(f, size)
					s135Runner(t, f)
					oldRoot, oldRun := repairFindRootFn, repairRequirementsRunBD
					repairFindRootFn = func() (string, error) { return f.Root, nil }
					repairRequirementsRunBD = func(_ string, args ...string) ([]byte, error) {
						phase.ObserveOperation("bd:" + args[0])
						return f.Fake.Run(args...)
					}
					t.Cleanup(func() { repairFindRootFn = oldRoot; repairRequirementsRunBD = oldRun })
					round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
					f.Must(err)
					tr := s135StartTrace(t, f)
					if verb == "repair-lens" {
						_, err = kernelPanelRun(t, repairLensCmd, round.Lens, "--reason", "Correct the focus")
					} else {
						_, err = kernelPanelRun(t, repairRequirementsCmd, f.SpecID)
					}
					f.Must(err)
					count := s135CheckTrace(t, f, tr, "")
					if count == 0 {
						t.Fatal("repair made no writes")
					}
					counts = append(counts, count)
				})
			}
			if len(counts) != 2 || counts[0] != counts[1] {
				t.Fatalf("writes scale with store: %v", counts)
			}
		})
	}

	matrix.Run("completion-check", func(t *testing.T) {
		counts := []int{}
		for _, size := range []int{50, 2000} {
			t.Run(fmt.Sprint(size), func(t *testing.T) {

				f, args := s135SubmitCase(t, "implement")
				s135Runner(t, f)
				rebindWrite(t, f.Root, "internal/core/change.go", "package core\n")
				actorCmdGit(t, f, "add", "internal/core/change.go")
				actorCmdGit(t, f, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "source")
				head := actorCmdGit(t, f, "rev-parse", "HEAD")
				actorCmdGit(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], head)
				id := args[0]
				args[len(args)-1] = head
				_, err := kernelPanelRun(t, submitCmd, args...)
				f.Must(err)
				s135Bulk(f, size)
				withTestChdir(t, f.Root)
				tr := s135StartTrace(t, f)
				_, err = kernelPanelRun(t, nextActionCmd, "--spec", f.SpecID, "--apply")
				if err != nil && otelExitCode(err) != 3 {
					t.Fatal(err)
				}
				counts = append(counts, s135CheckTrace(t, f, tr, ""))
				if counts[len(counts)-1] == 0 {
					t.Fatal("completion check made no writes")
				}
				check, has, err := kernel.Decode[kernel.CompletionCheck](f.State().Records[id].Metadata, kernel.KeyCompletionCheck)
				f.Must(err)
				if !has || check.Status != "FAIL" || check.Fix == "" {
					t.Fatalf("check did not create a fix: %+v", check)
				}
			})
		}
		if len(counts) != 2 || counts[0] != counts[1] {
			t.Fatalf("writes scale with store: %v", counts)
		}
	})

	matrix.Run("token-submit", func(t *testing.T) {
		for _, kind := range []string{"implement", "fix", "lens", "verify", "change-judge", "kernel-gate slot"} {
			t.Run(kind, func(t *testing.T) {
				fixtureKind := kind
				if kind == "kernel-gate slot" {
					fixtureKind = "review-slot"
				}
				counts := []int{}
				for _, size := range []int{50, 2000} {
					t.Run(fmt.Sprint(size), func(t *testing.T) {
						f, args := s135SubmitCase(t, fixtureKind)
						s135Bulk(f, size)
						s135Runner(t, f)
						tr := s135StartTrace(t, f)
						out, err := kernelPanelRun(t, submitCmd, args...)
						if err != nil {
							t.Fatalf("token submit: %s %v", out, err)
						}
						counts = append(counts, s135CheckTrace(t, f, tr, args[0]))
					})
				}
				if len(counts) != 2 || counts[0] != counts[1] {
					t.Fatalf("writes scale with store size: %v", counts)
				}
			})
		}
	})

	for _, kind := range []string{"implement", "fix", "review-slot", "lens", "verify", "change-judge", "decision"} {
		matrix.Run("submit-"+kind, func(t *testing.T) {
			counts := []int{}
			for _, size := range []int{50, 2000} {
				t.Run(fmt.Sprint(size), func(t *testing.T) {
					f, args := s135SubmitCase(t, kind)
					s135Bulk(f, size)
					s135Runner(t, f)
					initial, err := json.Marshal(f.Fake.Records)
					f.Must(err)
					tr := s135StartTrace(t, f)
					out, err := kernelPanelRun(t, submitCmd, args...)
					if err != nil {
						t.Fatalf("submit: %s %v", out, err)
					}
					counts = append(counts, s135CheckTrace(t, f, tr, args[0]))
					if size == 50 {
						s135SubmitFaults(t, f, args, initial)
					}
				})
			}
			if len(counts) == 2 && counts[0] != counts[1] {
				t.Fatalf("writes scale with store size: %v", counts)
			}
		})
	}
	for _, apply := range []bool{false, true} {
		matrix.Run(fmt.Sprintf("next-action-apply=%t", apply), func(t *testing.T) {
			for _, contract := range kernel.RuleContracts {
				if contract.Mode == kernel.FlagOnly {
					continue
				}
				t.Run(contract.Name, func(t *testing.T) {
					counts := []int{}
					for _, size := range []int{50, 2000} {
						t.Run(fmt.Sprint(size), func(t *testing.T) {
							f := s135RuleFixture(t, contract.Name)
							s135Bulk(f, size)
							s135Runner(t, f)
							tr := s135StartTrace(t, f)
							calls := 0
							reg := kernel.NewRegistry(contract.Name)
							rule := kernel.RuleForTest(contract.Name)
							if rule == nil {
								t.Fatal("contract has no rule")
							}
							f.Must(reg.Register(contract.Name, contract.Mode, func(s kernel.State) (kernel.Changes, error) {
								calls++
								c, err := rule(s)
								if calls == 1 && contract.Mode == kernel.Ordinary {
									if contract.Name == "complete-entry" {
										if len(c.Run) == 0 {
											t.Fatal("completion fixture emitted no command")
										}
									} else if len(c.Writes) == 0 {
										t.Fatal("rule fixture emitted no writes")
									}
								}
								return c, err
							}))
							restore := kernel.ReplaceRulesForTest(reg)
							defer restore()
							args := []string{f.SpecID}
							if apply {
								args = append(args, "--apply")
							}
							_, err := kernelPanelRun(t, nextActionCmd, args...)
							if err != nil && err.Error() != "next action: indeterminate" && otelExitCode(err) != 3 && otelExitCode(err) != 4 && otelExitCode(err) != 5 {
								t.Fatal(err)
							}
							if calls == 0 {
								t.Fatal("named rule did not run")
							}
							writes := s135CheckTrace(t, f, tr, "")
							if apply && writes == 0 {
								t.Fatal("apply rule fixture made no writes")
							}
							counts = append(counts, writes)
						})
					}
					if len(counts) == 2 && counts[0] != counts[1] {
						t.Fatalf("writes scale: %v", counts)
					}
				})
			}
		})
	}
	matrix.Run("panel-create", func(t *testing.T) {
		counts := []int{}
		for _, size := range []int{50, 2000} {
			t.Run(fmt.Sprint(size), func(t *testing.T) {
				f, gate, head := kernelPanelFixtureIDs(t, false)
				kernelPanelAuthorise(f, gate, head, 1, 2)
				s135Bulk(f, size)
				tr := s135StartTrace(t, f)
				out, err := kernelPanelCreate(t, f, "review", "--bead", f.Items[0])
				if err != nil {
					t.Fatalf("panel create: %s %v", out, err)
				}
				counts = append(counts, s135CheckTrace(t, f, tr, ""))
			})
		}
		if len(counts) == 2 && counts[0] != counts[1] {
			t.Fatalf("writes scale: %v", counts)
		}
	})
}

func TestS135SlugResolution(t *testing.T) {
	for _, name := range []string{"short-id", "suffix", "step-key", "bd-id", "worktree-cwd", "branch-cwd", "outside"} {
		t.Run(name, func(t *testing.T) {
			f, id := actorCmdFixture(t)
			withTestChdir(t, f.Root)
			s135Runner(t, f)
			spec, target := "", ""
			switch name {
			case "short-id":
				spec = "001"
			case "suffix":
				spec = "x"
			case "step-key":
				target = id
			case "bd-id":
				target = f.ID(id)
			case "worktree-cwd":
				path := filepath.Join(f.Root, ".worktrees", "worktree-spec-"+f.SpecID)
				actorCmdGit(t, f, "worktree", "add", path, "spec/"+f.SpecID)
				withTestChdir(t, path)
			case "branch-cwd":
				actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			}
			f.Fake.Calls = nil
			s, err := kernelCommandState(spec, target)
			if name == "outside" {
				if err == nil || !strings.Contains(err.Error(), "--spec") {
					t.Fatalf("outside: %v", err)
				}
				for _, c := range f.Fake.Calls {
					if c[0] == "list" {
						t.Fatal("listed before refusing")
					}
				}
				return
			}
			f.Must(err)
			if s.SpecID != f.SpecID {
				t.Fatal(s.SpecID)
			}
			lists := 0
			for _, c := range f.Fake.Calls {
				if c[0] == "list" {
					lists++
					if !slices.Contains(c, "spec:"+f.SpecID) {
						t.Fatal(c)
					}
				}
			}
			if lists != 1 {
				t.Fatalf("lists=%d", lists)
			}
		})
	}
}
func TestS135NoEpicFound(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprint(legacy), func(t *testing.T) {
			f, _ := actorCmdFixture(t)
			withTestChdir(t, f.Root)
			s135Runner(t, f)
			for id, r := range f.Fake.Records {
				if legacy {
					r.Labels = nil
					f.Fake.Records[id] = r
				} else {
					delete(f.Fake.Records, id)
				}
			}
			_, err := kernelCommandState("001", "")
			if err == nil || !strings.Contains(err.Error(), "no epic found for spec "+f.SpecID) || !strings.Contains(err.Error(), "recovery:") {
				t.Fatalf("no epic: %v", err)
			}
			want := "mindspec spec approve " + f.SpecID
			if legacy {
				want = "finish the spec with the release that started it"
			}
			if !strings.Contains(err.Error(), want) {
				t.Fatal(err)
			}
		})
	}
}
func TestS135BriefSpecFlag(t *testing.T) {
	f, id := actorCmdFixture(t)
	withTestChdir(t, f.Root)
	s135Runner(t, f)
	a, err := kernelPanelRun(t, briefCmd, id)
	f.Must(err)
	b, err := kernelPanelRun(t, briefCmd, "--spec", "001", id)
	f.Must(err)
	if a == "" || a != b {
		t.Fatalf("brief selector changed bytes: %q %q", a, b)
	}
}
func TestS135CreateLabels(t *testing.T) {
	for _, kind := range []string{"implement", "lens", "decision"} {
		t.Run(kind, func(t *testing.T) {
			f, args := s135SubmitCase(t, kind)
			s135Runner(t, f)
			f.Fake.Calls = nil
			out, err := kernelPanelRun(t, submitCmd, args...)
			if err != nil {
				t.Fatalf("%s %v", out, err)
			}
			for _, c := range f.Fake.Calls {
				if c[0] == "create" {
					var labels []string
					for i, arg := range c {
						if arg == "--labels" && i+1 < len(c) {
							labels = strings.Split(c[i+1], ",")
						}
					}
					if !slices.Contains(labels, "mindspec") || !slices.Contains(labels, "spec:"+f.SpecID) {
						t.Fatal(c)
					}
				}
			}
			for _, r := range f.Fake.Records {
				if !slices.Contains(r.Labels, "spec:"+f.SpecID) {
					t.Fatalf("unlabelled create: %+v", r)
				}
			}
		})
	}
}
func TestS135NextActionExitNoError(t *testing.T) {
	bin := buildMindspecBinary(t)
	for _, status := range []string{"wait", "halted", "done"} {
		t.Run(status, func(t *testing.T) {
			f, id := actorCmdFixture(t)
			switch status {
			case "wait":
				f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyLease, kernel.LeaseRecord{Generation: 1, TokenHash: "hash", Expires: kernel.Now().Add(time.Hour)})))
			case "halted":
				d := kerneltest.OpenDecision(f, f.Items[0]+".review", "reject", 1, "halt")
				kerneltest.Answer(f, d, "halt")
			case "done":
				head := actorCmdGit(t, f, "rev-parse", "HEAD")
				f.Must(f.Store.WriteReceipt(id, kernel.Receipt{Kind: "superseded", Subject: head}))
				f.Must(f.Store.SetStatusIf(id, "open", "closed"))
				for _, item := range f.Items {
					if item != f.Items[0] {
						actorCmdGit(t, f, "branch", "bead/"+item, head)
					}
					kerneltest.PassGate(f, item+".review", head)
					f.Must(f.Store.WriteMetadata(item, map[string]any{kernel.KeyCompletion: head}))
					f.Must(f.Store.SetStatusIf(item, "open", "closed"))
				}
				kerneltest.PassGate(f, f.Epic+".final", head)
				f.Must(f.Store.SetStatusIf(f.Epic, "open", "closed"))
			}
			actorCmdStore(t, f)
			out, code := actorCmdRun(t, f, bin, "next-action", "--spec", "001")
			want := map[string]int{"wait": 3, "halted": 4, "done": 5}[status]
			if code != want || strings.Contains(out, "Error:") {
				t.Fatalf("status=%s code=%d want=%d: %s", status, code, want, out)
			}
		})
	}
}

func TestS135LockScope(t *testing.T) {
	t.Run("panel-create", func(t *testing.T) {
		f, gate, head := kernelPanelFixtureIDs(t, false)
		kernelPanelAuthorise(f, gate, head, 1, 2)
		old := lsTreeForPanelFn
		lsTreeForPanelFn = func(root, sha string) (string, error) { phase.ObserveOperation("git"); return old(root, sha) }
		defer func() { lsTreeForPanelFn = old }()
		seen := map[string]int{}
		writes := 0
		restore := phase.SetOperationHookForTest(func(event string, held bool) {
			seen[event]++
			if held && event != "bd:key-read" && event != "bd:show" && event != "bd:create" && event != "bd:update" && event != "bd:dep" && event != "token-check" {
				t.Errorf("%s ran under phase lock", event)
			}
			if event == "bd:create" || event == "bd:update" || event == "bd:dep" {
				writes++
				if !held {
					t.Errorf("%s ran outside phase lock", event)
				}
			}
		})
		defer restore()
		out, err := kernelPanelCreate(t, f, "review", "--bead", f.Items[0])
		if err != nil {
			t.Fatalf("%s %v", out, err)
		}
		for _, event := range []string{"git", "git:slot-main", "region", "brief", "bd:show"} {
			if seen[event] == 0 {
				t.Fatalf("missing %s event: %v", event, seen)
			}
		}
		if writes == 0 {
			t.Fatal("no writes observed")
		}
	})
}

func s135RuleFixture(t *testing.T, name string) *kerneltest.Fixture {
	t.Helper()
	f, gate, head := kernelPanelFixtureIDs(t, false)
	impl := f.Items[0] + ".impl.a1"
	remove := func(id string) { delete(f.Fake.Records, f.ID(id)); f.Store.ResetIndex() }
	clear := func(id string, keys ...string) {
		r := f.Fake.Records[f.ID(id)]
		for _, key := range keys {
			delete(r.Metadata, key)
		}
		f.Fake.Records[r.ID] = r
		f.Store.ResetIndex()
	}
	switch name {
	case "recreate":
		remove(gate)
	case "missing-link":
		r := f.Fake.Records[f.Items[1]]
		r.Dependencies = nil
		f.Fake.Records[r.ID] = r
	case "implement":
		remove(impl)
	case "retry-attempt":
		clear(impl, kernel.KeyClose)
	case "round-open": // Isolate round creation after the completion check passed.
		r := f.State().Records[impl]
		receipt, _, err := kernel.Decode[kernel.Receipt](r.Metadata, kernel.KeyClose)
		f.Must(err)
		lease, _, err := kernel.Decode[kernel.LeaseRecord](r.Metadata, kernel.KeyLease)
		f.Must(err)
		f.Must(f.Store.WriteMetadata(impl, kernel.Metadata(kernel.KeyCompletionCheck, kernel.CompletionCheck{Status: "PASS", Commit: receipt.Commit, Generation: lease.Generation})))
	case "lens-create":
		kernelPanelAuthorise(f, gate, head, 1, 2)
		round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
		f.Must(err)
		remove(round.Lens)
	case "slots", "tally", "refused-round", "verify-apply", "judge-create", "judge-supersede", "judge-apply", "complete-entry":
		kernelPanelAuthorise(f, gate, head, 1, 2)
		kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "review", Round: 1, Subject: head, Slots: []string{"R1", "R2"}})
		if name == "slots" {
			break
		}
		word := "APPROVE"
		if name == "refused-round" || name == "verify-apply" {
			word = "REQUEST_CHANGES"
		}
		for _, slot := range []string{"R1", "R2"} {
			kernelPanelVerdict(t, f, gate, head, "review", slot, word, 1)
		}
		switch name {
		case "verify-apply":
			v := kernelPanelVerifyRecord(t, f, gate, 1)
			// Store the actor result before its reducer outcome.
			r := f.State().Records[v.Step]
			findings, _, err := kernel.Decode[[]kernel.Finding](r.Metadata, kernel.KeyFindings)
			f.Must(err)
			read, _, err := kernel.Decode[map[string]string](r.Metadata, kernel.KeyRead)
			f.Must(err)
			kerneltest.Verify(f, gate, v, findings, read)
		case "judge-create", "judge-apply", "judge-supersede", "complete-entry":
			_, err := kernel.NextAction(f.State(), true)
			f.Must(err)
			if name == "complete-entry" {
				// Completion emits a command. Apply also resumes this paused clock.
				at := kernel.Now().Add(-time.Minute)
				f.Must(f.Store.WriteMetadata(impl, kernel.Metadata(kernel.KeyLease, kernel.LeaseRecord{Generation: 1, ClaimBase: head, Expires: kernel.Now().Add(time.Hour), PausedAt: &at})))
				break
			}
			newest := s135Commit(t, f)
			if name == "judge-create" {
				break
			}
			id := kerneltest.Judge(f, gate, newest, 1)
			if name == "judge-supersede" {
				f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: head})))
			} else {
				lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
				f.Must(err)
				file := s135RecordFile(t, f, kernel.Judgement{Value: "carry-over", OldSubject: head, NewSubject: newest, Reason: "same behavior"})
				restore := kernel.ReplaceRulesForTest(kernel.NewRegistry())
				_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Record: file})
				restore()
				f.Must(err)
			}
		}
	case "final-round":
		for _, id := range f.Items {
			kerneltest.PassGate(f, id+".review", head)
			f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyCompletion, head)))
			f.Must(f.Store.SetStatusIf(id, "open", "closed"))
		}
		// All work-item refs point at the spec tip and are merged.
	case "halt":
		d := kerneltest.OpenDecision(f, gate, "reject", 1, "halt")
		kerneltest.Answer(f, d, "halt")
	default:
		t.Fatalf("missing fixture for %s", name)
	}
	return f
}

func TestS135ActionWriteFailure(t *testing.T) {
	for _, name := range []string{"tally", "halt", "lens-create"} {
		t.Run(name, func(t *testing.T) {
			f := s135RuleFixture(t, name)
			initial, err := json.Marshal(f.Fake.Records)
			f.Must(err)
			f.Fake.Writes = 0
			_, err = kernel.NextAction(f.State(), true)
			f.Must(err)
			want, err := json.Marshal(f.Fake.Records)
			f.Must(err)
			count := f.Fake.Writes
			for fail := 1; fail <= count; fail++ {
				t.Run(fmt.Sprintf("write-%d", fail), func(t *testing.T) {
					f.Fake.Records = nil
					f.Must(json.Unmarshal(initial, &f.Fake.Records))
					f.Fake.Writes, f.Fake.FailWrite = 0, fail
					_, err := kernel.NextAction(f.State(), true)
					if err == nil {
						t.Fatal("write fault was not observed")
					}
					f.Fake.FailWrite = 0
					_, err = kernel.NextAction(f.State(), true)
					f.Must(err)
					got, err := json.Marshal(f.Fake.Records)
					f.Must(err)
					if string(got) != string(want) {
						t.Fatal("action retry differs from clean run")
					}
				})
			}
		})
	}
}
