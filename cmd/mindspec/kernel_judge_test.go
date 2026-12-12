package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
)

func judgeCmdFixture(t *testing.T) (*kerneltest.Fixture, string, string, string) {
	t.Helper()
	f, _ := actorCmdFixture(t)
	base := actorCmdGit(t, f, "rev-parse", "HEAD")
	subjectCLIWrite(t, f.Root, ".mindspec/specs/"+f.SpecID+"/spec.md", "# Spec\n\n## Acceptance Criteria\n- [ ] Review the changed paths.\n")
	actorCmdGit(t, f, "add", "--", ".mindspec/specs/"+f.SpecID+"/spec.md")
	actorCmdGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "spec fixture")
	head := actorCmdGit(t, f, "rev-parse", "HEAD")
	actorCmdGit(t, f, "update-ref", "refs/heads/spec/"+f.SpecID, head)
	actorCmdGit(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], head)
	f.Must(f.Store.WriteMetadata(f.Epic, map[string]any{"mindspec_fork_sha": base}))
	f.Must(os.MkdirAll(filepath.Join(f.Root, ".beads"), 0755))
	f.Must(os.WriteFile(filepath.Join(f.Root, ".beads", "config.yaml"), []byte("types.custom: gate,step\n"), 0644))
	branch, err := workspace.BeadBranch(f.Items[0])
	f.Must(err)
	actorCmdGit(t, f, "switch", branch)
	old := judgeCmdCommit(t, f, ".mindspec/config.yaml", "panel:\n  reviewers:\n    - family: harness\n      count: 3\n")
	gate := f.Items[0] + ".review"
	kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "panel", Round: 1, Subject: old, Slots: []string{"R1", "R2", "R3"}})
	kerneltest.Authorise(f, gate, kernel.GateRound{Round: 1, Subject: old, SlotCount: 3, Slots: []string{}})
	// Close the implement step so the fixture models a completed passing round.
	f.Must(f.Store.WriteReceipt(f.Items[0]+".impl.a1", kernel.Receipt{Kind: "passed", Retally: "seeded-implementation"}))
	f.Must(f.Store.SetStatusIf(f.Items[0]+".impl.a1", "open", "closed"))
	kerneltest.PassGate(f, gate, old)
	newest := judgeCmdCommit(t, f, ".mindspec/config.yaml", "panel:\n  reviewers:\n    - family: harness\n      count: 3\n  lease_ttl: 3h\n")
	return f, gate, old, newest
}
func judgeCmdCommit(t *testing.T, f *kerneltest.Fixture, path, content string) string {
	t.Helper()
	file := filepath.Join(f.Root, path)
	f.Must(os.MkdirAll(filepath.Dir(file), 0755))
	f.Must(os.WriteFile(file, []byte(content), 0644))
	actorCmdGit(t, f, "add", "--", path)
	actorCmdGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "judge fixture")
	return actorCmdGit(t, f, "rev-parse", "HEAD")
}
func judgeCmdApply(t *testing.T, f *kerneltest.Fixture, bin string) kernel.Output {
	t.Helper()
	raw, code := actorCmdRun(t, f, bin, "next-action", f.SpecID, "--apply", "--json")
	if code != 0 {
		t.Fatalf("apply: %d %s", code, raw)
	}
	var out kernel.Output
	f.Must(json.Unmarshal([]byte(raw), &out))
	return out
}
func judgeCmdLease(t *testing.T, f *kerneltest.Fixture, bin, id string) string {
	t.Helper()
	out, code := actorCmdRun(t, f, bin, "lease", id)
	fields := strings.Fields(out)
	if code != 0 || len(fields) != 3 {
		t.Fatalf("lease: %d %s", code, out)
	}
	return fields[2]
}
func judgeCmdArtifact(t *testing.T, f *kerneltest.Fixture, j kernel.Judgement, slugs ...string) string {
	t.Helper()
	data, err := json.Marshal(j)
	f.Must(err)
	path := filepath.Join(t.TempDir(), "judgement.json")
	f.Must(os.WriteFile(path, data, 0600))
	return path
}
func TestS134JudgeCmd_CreateSupersedeAndCarry(t *testing.T) {
	bin := buildMindspecBinary(t)
	f, gate, old, newest := judgeCmdFixture(t)
	store := actorCmdStore(t, f)
	out := judgeCmdApply(t, f, bin)
	id := gate + ".judge.a1"
	if len(out.Actions) != 1 || out.Actions[0].Step != id || out.Actions[0].Subject.Commit != newest || !out.Actions[0].Exists || len(out.Run) != 0 {
		t.Fatalf("judge action: %+v", out)
	}
	token := judgeCmdLease(t, f, bin, id)
	newest = judgeCmdCommit(t, f, "app.go", "package app\n")
	judgeCmdApply(t, f, bin)
	receipt, _, err := kernel.Decode[kernel.Receipt](actorCmdRead(t, store, id).Metadata, kernel.KeyClose)
	f.Must(err)
	if receipt.Kind != "superseded" || receipt.Subject != newest {
		t.Fatalf("superseded receipt: %+v", receipt)
	}
	artifact := judgeCmdArtifact(t, f, kernel.Judgement{Value: "carry-over", OldSubject: old, NewSubject: newest, Reason: "review covers the new change"})
	raw, code := actorCmdRun(t, f, bin, "submit", id, "--lease", token, "--record", artifact)
	if code == 0 {
		t.Fatalf("stale submit: %s", raw)
	}
	id = gate + ".judge.a2"
	token = judgeCmdLease(t, f, bin, id)
	raw, code = actorCmdRun(t, f, bin, "submit", id, "--lease", token, "--record", artifact)
	if code != 0 {
		t.Fatalf("carry-over: %d %s", code, raw)
	}
	row := actorCmdRead(t, store, gate)
	receipt, _, err = kernel.Decode[kernel.Receipt](row.Metadata, kernel.KeyClose)
	f.Must(err)
	if row.Status != "closed" || receipt.Kind != "passed" || len(receipt.CarryOvers) != 1 || receipt.CarryOvers[0].OldSubject != old || receipt.CarryOvers[0].NewSubject != newest || receipt.CarryOvers[0].Receipt == nil {
		t.Fatalf("carry receipt: %+v", receipt)
	}
	out = judgeCmdApply(t, f, bin)
	if len(out.Actions) != 0 {
		t.Fatalf("judgement artifact created a judge: %+v", out)
	}
	before, err := os.ReadFile(store)
	f.Must(err)
	raw, code = actorCmdRun(t, f, bin, "submit", id, "--lease", token, "--record", artifact)
	after, err := os.ReadFile(store)
	f.Must(err)
	if code != 0 || string(before) != string(after) {
		t.Fatalf("retry wrote: %d %s", code, raw)
	}
}
func TestS134JudgeCmd_InvalidThenRepanel(t *testing.T) {
	bin := buildMindspecBinary(t)
	for _, n := range []int{2, 3} {
		t.Run(string(rune('0'+n)), func(t *testing.T) {
			f, gate, old, newest := judgeCmdFixture(t)
			store := actorCmdStore(t, f)
			judgeCmdApply(t, f, bin)
			id := gate + ".judge.a1"
			token := judgeCmdLease(t, f, bin, id)
			for _, bad := range []kernel.Judgement{
				{Value: "re-panel", SlotCount: 1, Paths: []string{".mindspec/config.yaml"}},
				{Value: "re-panel", SlotCount: 4, Paths: []string{".mindspec/config.yaml"}},
				{Value: "other"}, {Value: "carry-over"}, {Value: "re-panel", SlotCount: 2},
			} {
				bad.OldSubject = old
				bad.NewSubject = newest
				artifact := judgeCmdArtifact(t, f, bad)
				before, err := os.ReadFile(store)
				f.Must(err)
				raw, code := actorCmdRun(t, f, bin, "submit", id, "--lease", token, "--record", artifact)
				after, err := os.ReadFile(store)
				f.Must(err)
				if code == 0 || string(before) != string(after) || actorCmdRead(t, store, id).Status != "in_progress" {
					t.Fatalf("bad judgement changed step: %d %s", code, raw)
				}
			}
			paths := []string{".mindspec/config.yaml"}
			artifact := judgeCmdArtifact(t, f, kernel.Judgement{Value: "re-panel", OldSubject: old, NewSubject: newest, SlotCount: n, Paths: paths})
			raw, code := actorCmdRun(t, f, bin, "submit", id, "--lease", token, "--record", artifact)
			if code != 0 {
				t.Fatalf("re-panel: %d %s", code, raw)
			}
			var out kernel.Output
			f.Must(json.Unmarshal([]byte(raw), &out))
			row := actorCmdRead(t, store, gate+".a2")
			from, _, err := kernel.Decode[kernel.From](row.Metadata, kernel.KeyFrom)
			f.Must(err)
			round, _, err := kernel.Decode[kernel.GateRound](row.Metadata, kernel.KeyRound)
			f.Must(err)
			if len(out.Run) != 0 || len(out.Actions) != 1 || out.Actions[0].Step != round.Lens {
				t.Fatalf("re-panel skipped lens: %+v", out)
			}
			out = judgeCmdDraftLens(t, f, bin, store, out)
			if string(from) != gate || round.Round != 2 || round.Subject != newest || round.SlotCount != n || !reflect.DeepEqual(round.Paths, paths) || len(out.Run) != 1 || !reflect.DeepEqual(out.Run[0].Paths, paths) || !reflect.DeepEqual(out.Run[0].Argv, []string{"mindspec", "panel", "create", f.Items[0]}) {
				t.Fatalf("wrong re-panel authorisation: %+v %+v", row, out)
			}
		})
	}
}

func TestS134JudgeCmd_RepanelCreateSlots(t *testing.T) {
	bin := buildMindspecBinary(t)
	for _, kind := range []string{"bead", "final"} {
		t.Run(kind, func(t *testing.T) {
			f, gate, old, newest := judgeCmdFixture(t)
			target := f.Items[0]
			slug := "panel"
			if kind == "final" {
				actorCmdGit(t, f, "switch", "spec/"+f.SpecID)
				old = judgeCmdCommit(t, f, ".mindspec/config.yaml", "panel:\n  reviewers:\n    - family: harness\n      count: 3\n")
				for _, item := range f.Items {
					kerneltest.PassGate(f, item+".review", old)
					f.Must(f.Store.SetStatusIf(item, "open", "closed"))
					f.Must(f.Store.WriteMetadata(item, map[string]any{kernel.KeyCompletion: old}))
					actorCmdGit(t, f, "update-ref", "refs/heads/bead/"+item, old)
				}
				gate, target = f.Epic+".final", f.SpecID
				slug = "final-panel"
				kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: slug, Round: 1, Subject: old, Slots: []string{"R1", "R2", "R3"}})
				kerneltest.PassGate(f, gate, old)
				newest = judgeCmdCommit(t, f, "final.go", "package final\n")
			}
			store := actorCmdStore(t, f)
			out := judgeCmdApply(t, f, bin)
			id := gate + ".judge.a1"
			if len(out.Actions) != 1 || out.Actions[0].Step != id {
				t.Fatalf("missing real change judge: %+v", out)
			}
			token := judgeCmdLease(t, f, bin, id)
			paths := []string{".mindspec/config.yaml"}
			if kind == "final" {
				paths = append(paths, "final.go")
			}
			artifact := judgeCmdArtifact(t, f, kernel.Judgement{Value: "re-panel", OldSubject: old, NewSubject: newest, SlotCount: 2, Paths: paths}, slug)
			raw, code := actorCmdRun(t, f, bin, "submit", id, "--lease", token, "--record", artifact)
			if code != 0 {
				t.Fatalf("re-panel: %d %s", code, raw)
			}
			var authorized kernel.Output
			f.Must(json.Unmarshal([]byte(raw), &authorized))
			judgeCmdDraftLens(t, f, bin, store, authorized)
			raw, code = actorCmdRun(t, f, bin, "panel", "create", target, "--spec", f.SpecID)
			if code != 0 {
				t.Fatalf("create re-panel: %d %s", code, raw)
			}
			data, err := os.ReadFile(store)
			f.Must(err)
			var rows map[string]kernel.Record
			f.Must(json.Unmarshal(data, &rows))
			for _, row := range rows {
				tuple, _, _ := row.Tuple()
				if tuple.Kind == "change-judge" && tuple.Gate == gate && row.Key() != id {
					t.Errorf("open successor gate created an extra judge: %s", row.Key())
				}
			}
			raw, code = actorCmdRun(t, f, bin, "next-action", f.SpecID, "--json")
			if code != 0 {
				t.Fatalf("read after create: %d %s", code, raw)
			}
			f.Must(json.Unmarshal([]byte(raw), &out))
			var actions []string
			for _, action := range out.Actions {
				actions = append(actions, action.Step)
				if action.Kind != "review-slot" || action.Round != 2 || !action.Exists {
					t.Errorf("unexpected re-panel action: %+v", action)
				}
			}
			if !reflect.DeepEqual(actions, []string{gate + ".r2.R1", gate + ".r2.R2"}) || len(out.Waiting)+len(out.Decisions)+len(out.Run) != 0 {
				t.Fatalf("expected only round-2 slots: %+v", out)
			}
		})
	}
}

func TestS134JudgeCmd_PanelSkipsWithdrawnSuccessor(t *testing.T) {
	bin := buildMindspecBinary(t)
	f, gate, old, j := judgeCmdFixture(t)
	store := actorCmdStore(t, f)
	judgeCmdApply(t, f, bin)
	token := judgeCmdLease(t, f, bin, gate+".judge.a1")
	file := judgeCmdArtifact(t, f, kernel.Judgement{Value: "re-panel", OldSubject: old, NewSubject: j, SlotCount: 2, Paths: []string{".mindspec/config.yaml"}})
	raw, code := actorCmdRun(t, f, bin, "submit", gate+".judge.a1", "--lease", token, "--record", file)
	if code != 0 {
		t.Fatalf("first judgement: %s", raw)
	}
	newest := judgeCmdCommit(t, f, "later.txt", "S")
	judgeCmdApply(t, f, bin)
	token = judgeCmdLease(t, f, bin, gate+".judge.a2")
	file = judgeCmdArtifact(t, f, kernel.Judgement{Value: "carry-over", OldSubject: old, NewSubject: newest, Reason: "same behavior"})
	raw, code = actorCmdRun(t, f, bin, "submit", gate+".judge.a2", "--lease", token, "--record", file)
	if code != 0 {
		t.Fatalf("second judgement: %s", raw)
	}
	successor := actorCmdRead(t, store, gate+".a2")
	receipt, _, err := kernel.Decode[kernel.Receipt](successor.Metadata, kernel.KeyClose)
	f.Must(err)
	if successor.Status != "closed" || receipt.Kind != "superseded" {
		t.Fatalf("successor not withdrawn: %+v", successor)
	}
	out, err := f.BinaryCommand(bin, "panel", "create", f.Items[0], "--spec", f.SpecID)
	raw = string(out)
	want := "Error: gate " + gate + " is closed\nrecovery: correct the panel arguments or registration, then retry the panel verb\n"
	if err == nil || raw != want {
		t.Fatalf("panel selected a withdrawn gate: %v %q, want %q", err, raw, want)
	}
	// The subprocess store is authoritative. Both selectors must use its base
	// receipt after the successor was withdrawn.
	base := actorCmdRead(t, store, gate)
	state := f.State()
	state.Records[gate], state.Records[gate+".a2"] = base, successor
	state.Gates = append(state.Gates, gate+".a2")
	accepted, err := kernel.AcceptedSubject(state, gate)
	f.Must(err)
	if selected := kernelPanelGate(state, panel.Panel{BeadID: &f.Items[0]}); selected != gate || accepted != newest {
		t.Fatalf("panel/kernel gate selection differs: %s, accepted %s", selected, accepted)
	}
	receipt, _, err = kernel.Decode[kernel.Receipt](base.Metadata, kernel.KeyClose)
	f.Must(err)
	if len(receipt.CarryOvers) != 1 || receipt.CarryOvers[0].NewSubject != newest {
		t.Fatalf("kernel did not carry the base gate: %+v (fixture accepted %s)", receipt, accepted)
	}
}
