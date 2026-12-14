package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

var finalKernelBuild struct {
	sync.Once
	bytes []byte
	err   error
}

func finalKernelBinary(t *testing.T) string {
	t.Helper()
	finalKernelBuild.Do(func() { finalKernelBuild.bytes, finalKernelBuild.err = os.ReadFile(buildMindspecBinary(t)) })
	if finalKernelBuild.err != nil {
		t.Fatal(finalKernelBuild.err)
	}
	path := filepath.Join(t.TempDir(), "mindspec")
	if err := os.WriteFile(path, finalKernelBuild.bytes, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

// finalKernelFixture uses the built command and a serialized, isolated tracker.
func finalKernelFixture(t *testing.T, configs ...string) *kernelE2E {
	t.Helper()
	return newFinalKernelFixture(t, false, configs...)
}

func parallelFinalKernelFixture(t *testing.T, configs ...string) *kernelE2E {
	t.Helper()
	if runtime.GOOS == "windows" {
		return finalKernelFixture(t, configs...)
	}
	t.Parallel()
	return newFinalKernelFixture(t, true, configs...)
}

func parallelFinalKernelTest(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Parallel()
	}
}

func newFinalKernelFixture(t *testing.T, private bool, configs ...string) *kernelE2E {
	t.Helper()
	f := kerneltest.Enrolled(t, kerneltest.WithFake(false))
	f.Fake.Records = map[string]kernel.Record{}
	f.Must(os.MkdirAll(filepath.Join(f.Root, ".beads"), 0755))
	f.Must(os.WriteFile(filepath.Join(f.Root, ".beads/config.yaml"), []byte("types.custom: gate,step\n"), 0600))
	bin, tracker := finalKernelBinary(t), ""
	if private {
		bin, tracker = finalKernelCommands(t, f, bin)
	} else {
		t.Setenv("MINDSPEC_TEST_FULL_BD", "1")
		actorCmdStore(t, f)
	}
	settings := kernelE2EConfig
	if len(configs) != 0 {
		settings = configs[0]
	}
	e := newKernelE2EWithTracker(t, bin, f, ".mindspec", settings, nil, tracker, 1)
	item := e.f.Items[0]
	e.write(e.cwd, ".mindspec/domains/workflow/OWNERSHIP.yaml", "paths:\n  - internal/widget/**\n")
	e.write(e.cwd, ".mindspec/domains/workflow/architecture.md", "Workflow documentation.\n")
	e.git(e.cwd, "add", ".")
	e.git(e.cwd, "commit", "-qm", "content context")
	tree := filepath.Join(e.f.Root, ".worktrees", "worktree-"+item)
	e.git(e.f.Root, "worktree", "add", "-b", "bead/"+item, tree, "spec/"+e.f.SpecID)
	return e
}

// These wrappers set only child environments. Each fixture owns its store.
func finalKernelCommands(t *testing.T, f *kerneltest.Fixture, binary string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	store := filepath.Join(dir, "store.json")
	f.Must(os.WriteFile(store, []byte("{}"), 0600))
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	env := "#!/bin/sh\nexport MINDSPEC_TEST_FULL_BD=1 MINDSPEC_TEST_FAKE_BD=1\nexport MINDSPEC_TEST_FAKE_STORE=" + quote(store) + "\nexport PATH=" + quote(dir) + ":\"$PATH\"\n"
	tracker := filepath.Join(dir, "bd")
	command := filepath.Join(dir, "mindspec")
	f.Must(os.WriteFile(tracker, []byte(env+"exec "+quote(fakeBDBinary(t))+" \"$@\"\n"), 0700))
	f.Must(os.WriteFile(command, []byte(env+"exec "+quote(binary)+" \"$@\"\n"), 0700))
	return command, tracker
}

func TestS134Final_GateCloseNeedsPanelEvidence(t *testing.T) {
	parallelFinalKernelTest(t)
	for _, mode := range []string{"path", "retally", "tally-label", "orphan-panel-file", "gate-attempt", "final-only"} {
		t.Run(mode, func(t *testing.T) {
			e := parallelFinalKernelFixture(t)
			e.apply()
			item := e.f.Items[0]
			out := e.implement(0)
			gate := item + ".review"
			if mode != "final-only" {
				// The authorised round's lens step is a child of the gate. Close
				// it through its verbs, so only the gate close below is forged.
				out = e.draftLenses(out)
			}
			if mode == "final-only" {
				e.create(out)
				e.review("APPROVE")
				e.ok("complete", item)
				gate = e.f.Epic + ".final"
				// The final round's lens step is a child of the final gate.
				e.draftLenses(e.apply())
			}
			head := e.git(e.cwd, "rev-parse", "HEAD")
			path := ".mindspec/specs/001-x/spec.md"
			if mode == "orphan-panel-file" {
				path = ".mindspec/specs/001-x/reviews/unregistered/verdict.json"
				head = e.commit(e.proof, path, `{"kind":"passed"}`)
			}
			blob := e.git(e.cwd, "rev-parse", head+":"+path)
			receipt := kernel.Receipt{Kind: "passed", Path: path, Commit: head, Blob: blob}
			if mode == "retally" || mode == "gate-attempt" {
				receipt = kernel.Receipt{Kind: "passed", Retally: "forged"}
			}
			if mode == "tally-label" {
				receipt = kernel.Receipt{Kind: "passed", Retally: "passing-tally", Subject: head}
			}
			if mode != "final-only" {
				e.git(e.cwd, "merge", "--no-ff", "-m", "raw merge", "bead/"+item)
			}
			forge := func(id string) {
				m := map[string]any{}
				for k, v := range e.row(id).Metadata {
					m[k] = v
				}
				m[kernel.KeyClose] = receipt
				raw, err := json.Marshal(m)
				e.must(err)
				e.tracker("update", e.f.ID(id), "--metadata", string(raw))
				e.tracker("close", e.f.ID(id))
			}
			forge(gate)
			if mode == "gate-attempt" {
				e.apply()
				gate += ".a2"
				forge(gate)
			}
			if mode != "final-only" {
				e.tracker("close", item)
			}
			raw, _ := e.run("next-action", e.f.SpecID, "--json")
			var doc kernel.Output
			e.must(json.Unmarshal([]byte(strings.Split(raw, "\n")[0]), &doc))
			flagged := false
			for _, flag := range doc.Flags {
				flagged = flagged || (flag.Code == "unreceipted-close" && flag.Step == gate)
			}
			if !flagged {
				t.Fatalf("forged gate has no unreceipted-close flag: %s", raw)
			}
			if mode != "final-only" {
				e.refuse("gate "+gate+" has no passing receipt", "complete", item)
				if value := e.row(item).Metadata[kernel.KeyCompletion]; value != nil {
					t.Fatalf("refusal wrote a completed subject: %v", value)
				}
				forge(e.f.Epic + ".final")
			}
			e.refuse("unreceipted-close: "+gate, "impl", "approve", e.f.SpecID)
			if e.row(e.f.Epic).Status == "closed" {
				t.Fatal("forged gate finalized the epic")
			}
		})
	}
}

func TestS134Final_SlotRetryVerbs(t *testing.T) {
	parallelFinalKernelTest(t)
	for _, mode := range []string{"submit", "panel-submit", "request-changes", "reject", "missing-from", "wrong-slot", "wrong-round", "wrong-gate", "valid-original", "multi-hop"} {
		t.Run(mode, func(t *testing.T) {
			e := parallelFinalKernelFixture(t)
			e.apply()
			e.create(e.implement(0))
			slots := e.apply()
			var last kernel.Action
			for _, a := range slots.Actions {
				if strings.HasSuffix(a.Step, ".R3") {
					last = a
					continue
				}
				token := e.lease(a.Step)
				e.ok("submit", a.Step, "--lease", token, "--artifact", e.verdict(a, "APPROVE"))
			}
			if last.Step == "" {
				t.Fatal("no third slot")
			}
			e.tracker("close", e.f.ID(last.Step))
			e.apply()
			retry := last.Step + ".a2"
			if mode == "multi-hop" {
				e.tracker("close", e.f.ID(retry))
				e.apply()
				retry = last.Step + ".a3"
			}
			bad := false
			if mode == "missing-from" || mode == "wrong-slot" || mode == "wrong-round" || mode == "wrong-gate" || mode == "valid-original" {
				bad = true
				from := last.Step
				if mode == "missing-from" {
					from = ""
				}
				if mode == "wrong-slot" {
					from = strings.TrimSuffix(last.Step, "R3") + "R2"
				}
				if mode == "wrong-round" {
					from = strings.Replace(last.Step, ".r1.", ".r2.", 1)
				}
				if mode == "wrong-gate" {
					from = e.f.Epic + ".final.r1.R3"
				}
				m := map[string]any{}
				for k, v := range e.row(retry).Metadata {
					m[k] = v
				}
				m[kernel.KeyFrom] = from
				raw, err := json.Marshal(m)
				e.must(err)
				e.tracker("update", e.f.ID(retry), "--metadata", string(raw))
				if mode == "valid-original" {
					// A valid original slot holds its stored verdict and a
					// receipt that names the hash of that record.
					record := "verdict of " + last.Step
					m := map[string]any{}
					for k, v := range e.row(last.Step).Metadata {
						m[k] = v
					}
					m[kernel.KeyRecord] = record
					m[kernel.KeyClose] = kernel.Receipt{Kind: "passed", RecordSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(record)))}
					raw, err = json.Marshal(m)
					e.must(err)
					e.tracker("update", e.f.ID(last.Step), "--metadata", string(raw))
				}
			}
			token := e.lease(retry)
			a := last
			a.Step = retry
			word := "APPROVE"
			if mode == "request-changes" {
				word = "REQUEST_CHANGES"
			}
			if mode == "reject" {
				word = "REJECT"
			}
			path := e.verdict(a, word)
			args := []string{"submit", retry, "--lease", token, "--artifact", path}
			if mode == "panel-submit" {
				r := e.row(retry)
				reg, _, err := kernel.Decode[kernel.RegistrationRecord](e.row(r.Parent).Metadata, kernel.KeyRegistration)
				e.must(err)
				args = []string{"panel", "submit", reg.Slug, "--spec", e.f.SpecID, "--slot", "R3", "--round", "1", "--lease", token, "--file", path}
			}
			raw, code := e.run(args...)
			if bad {
				want := "slot retry has no valid predecessor"
				if mode == "valid-original" {
					want = "slot retry would duplicate a valid vote"
				}
				if code == 0 || !strings.Contains(raw, want) {
					t.Fatalf("want %q refusal, got code %d: %s", want, code, raw)
				}
				return
			}
			if code != 0 {
				t.Fatalf("retry refused: %d %s", code, raw)
			}
			out := e.apply()
			for _, flag := range out.Flags {
				if flag.Code == "unreceipted-close" {
					t.Fatalf("repair flag remains: %+v", flag)
				}
			}
			if mode == "request-changes" {
				e.verifyReproduced()
				if e.row(e.f.Items[0]+".review.r2.fix").Status != "open" {
					t.Fatal("retry did not release fix")
				}
				return
			}
			if mode == "reject" {
				out = e.verifyReproduced()
				if len(out.Decisions) != 1 {
					t.Fatalf("retry did not release decision: %+v", out)
				}
				return
			}
			complete := false
			for _, run := range out.Run {
				complete = complete || (len(run.Argv) > 1 && run.Argv[1] == "complete")
			}
			if !complete {
				t.Fatalf("retry did not pass gate: %+v", out)
			}
		})
	}
}

func TestS134Final_CheckAndPrintedSubmit(t *testing.T) {
	e := parallelFinalKernelFixture(t)
	out := e.apply()
	var action kernel.Action
	for _, a := range out.Actions {
		if a.Kind == "implement" {
			action = a
		}
	}
	item := e.f.Items[0]
	for _, kind := range []string{"implement", "fix"} {
		if action.Kind != kind {
			t.Fatalf("no %s action: %+v", kind, action)
		}
		token := e.lease(action.Step)
		head := e.commit(e.tree(item), kind+".txt", "implemented\n")
		before := kerneltest.Snapshot(t, e.f)
		data, err := e.f.BinaryCommandIn(e.tree(item), e.bin, "complete", item, "--check")
		if err != nil {
			t.Fatalf("%s check refused: %v %s", kind, err, data)
		}
		if before != kerneltest.Snapshot(t, e.f) {
			t.Fatal("check wrote state, receipts, or refs")
		}
		e.refuse("gate", "complete", item)
		argv := append([]string{}, action.Submit[1:]...)
		for i, arg := range argv {
			switch arg {
			case "<token>", "-":
				argv[i] = token
			case "<commit>":
				argv[i] = head
			}
		}
		raw := e.ok(argv...)
		var submitted kernel.Output
		e.must(json.Unmarshal([]byte(raw), &submitted))
		if submitted.Revision == "" {
			t.Fatal("submit omitted revision")
		}
		for _, a := range submitted.Actions {
			if !a.Exists {
				t.Fatalf("created action reported absent: %+v", a)
			}
		}
		if kind == "implement" {
			replay := e.ok(argv...)
			var again kernel.Output
			e.must(json.Unmarshal([]byte(replay), &again))
			if len(again.Actions) != 1 || again.Actions[0].Kind != "lens" || again.Status != "work" {
				t.Fatalf("accepted retry misreports state: %s", replay)
			}
			e.create(submitted)
			reviewed := e.review("REQUEST_CHANGES")
			currentRaw, _ := e.run("next-action", e.f.SpecID, "--json")
			var current kernel.Output
			e.must(json.Unmarshal([]byte(strings.Split(currentRaw, "\n")[0]), &current))
			if reviewed.Revision != current.Revision {
				t.Fatalf("submit revision differs from durable state: %s != %s", reviewed.Revision, current.Revision)
			}
			for _, a := range e.verifyReproduced().Actions {
				if a.Kind == "fix" {
					action = a
				}
			}
		}
	}
	// A source change with no domain documentation must still fail.
	e.write(e.tree(item), "internal/widget/widget.go", "package widget\nconst Value = 1\n")
	before := kerneltest.Snapshot(t, e.f)
	data, err := e.f.BinaryCommandIn(e.tree(item), e.bin, "complete", item, "--check")
	if err == nil || !strings.Contains(string(data), "doc-sync:") {
		t.Fatalf("content failure passed check: %v %s", err, data)
	}
	if before != kerneltest.Snapshot(t, e.f) {
		t.Fatal("failed check wrote state")
	}
}
