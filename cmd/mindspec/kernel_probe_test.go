package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kernelid"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/spf13/cobra"
)

func s135Probe(t *testing.T, enrolled bool) (*kerneltest.Fixture, string) {
	t.Helper()
	var f *kerneltest.Fixture
	if enrolled {
		f = kerneltest.Enrolled(t, kerneltest.WithFake(true))
	} else {
		f = kerneltest.PreKernelSpec(t, kerneltest.WithFake(true))
	}
	withTestChdir(t, f.Root)
	rebindWrite(t, f.Root, ".beads/config.yaml", "types.custom: gate,step\n")
	actorCmdStore(t, f)
	fake := filepath.Join(strings.Split(os.Getenv("PATH"), string(os.PathListSeparator))[0], "bd")
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> %q\nif [ \"$1\" = list ] && [ \"$PROBE_FAIL\" = yes ]; then echo scoped-fault >&2; exit 1; fi\nif [ \"$3\" = closed ] && [ \"$PROBE_CLOSED_FAIL\" = yes ]; then echo closed-fault >&2; exit 1; fi\ncase \"$PROBE_BOUNDED:$*\" in yes:list*) case \"$*\" in *\"--label spec:\"*|*\"--type epic\"*|*\"--parent \"*) ;; *) echo refused-list >&2; exit 1;; esac;; esac\nexec %q \"$@\"\n", log, fake)
	f.Must(os.WriteFile(filepath.Join(dir, "bd"), []byte(script), 0700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return f, log
}

func TestS135Probe_UnlabelledTarget(t *testing.T) {
	f, _ := s135Probe(t, true)
	for id, r := range f.Fake.Records {
		r.Labels = nil
		f.Fake.Records[id] = r
	}
	actorCmdStore(t, f)
	handled, err := runKernelNext(&cobra.Command{}, f.Root, "", f.Items[0], 0, nil, false, "")
	if !handled || err == nil || !strings.Contains(err.Error(), "no epic found for spec "+f.SpecID) || !strings.HasSuffix(err.Error(), "recovery: finish the spec with the release that started it") {
		t.Fatalf("unlabelled target: handled=%v error=%v", handled, err)
	}
}

func TestS135Probe_BoundedDiscovery(t *testing.T) {
	for _, size := range []int{1, 11, 101} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			f, log := s135Probe(t, true)
			for i := 1; i < size; i++ {
				slug := fmt.Sprintf("%03d-old", 500+i)
				rebindWrite(t, f.Root, ".mindspec/specs/"+slug+"/spec.md", "# Spec\n")
				f.Fake.Records["old-"+slug] = kernel.Record{ID: "old-" + slug, Type: "epic", Status: "open", Metadata: map[string]any{"spec_id": slug, kernel.KeyRun: kernel.DefaultPolicy}}
			}
			actorCmdGit(t, f, "add", ".")
			actorCmdGit(t, f, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "specs")
			for _, mode := range []string{"snapshot", "items", "closed"} {
				if mode != "snapshot" {
					delete(f.Fake.Records[f.Epic].Metadata, kernel.KeyRun)
				}
				if mode == "closed" {
					for id, r := range f.Fake.Records {
						delete(r.Metadata, kernel.KeyRun)
						if r.Type != "epic" {
							r.Status = "closed"
						}
						f.Fake.Records[id] = r
					}
				}
				data, err := json.Marshal(f.Fake.Records)
				f.Must(err)
				f.Must(os.WriteFile(os.Getenv("MINDSPEC_TEST_FAKE_STORE"), data, 0600))
				for _, panel := range []bool{false, true} {
					f.Must(os.WriteFile(log, nil, 0600))
					if panel {
						s, err := readPanelKernelState(f.Root, "")
						if err == nil || s != nil || !strings.Contains(err.Error(), "select a spec") {
							t.Fatalf("mode=%s panel: %v %v", mode, s, err)
						}
					} else {
						handled, err := runKernelNext(&cobra.Command{}, f.Root, "", "", 0, nil, false, "")
						if err == nil || !handled || !strings.Contains(err.Error(), "select a spec") {
							t.Fatalf("mode=%s next: %v %v", mode, handled, err)
						}
					}
					calls, err := os.ReadFile(log)
					f.Must(err)
					want := "list --status open,in_progress,blocked,deferred --json -n 0\n"
					if mode == "closed" {
						want += "list --status closed --json -n 0\n"
					}
					if string(calls) != want {
						t.Errorf("size=%d mode=%s panel=%v calls:\n%s", size, mode, panel, calls)
					}
				}
			}
		})
	}
}

func TestS135Probe_ScopedReadError(t *testing.T) {
	f, _ := s135Probe(t, true)
	actorCmdGit(t, f, "branch", "spec/"+f.SpecID)
	t.Setenv("PROBE_FAIL", "yes")
	handled, err := runKernelNext(&cobra.Command{}, f.Root, "", "", 0, nil, false, "")
	if !handled || err == nil || !strings.Contains(err.Error(), "scoped-fault") {
		t.Errorf("next hid read error: %v %v", handled, err)
	}
	if _, err := readPanelKernelState(f.Root, ""); err == nil || !strings.Contains(err.Error(), "scoped-fault") {
		t.Errorf("panel hid read error: %v", err)
	}
}

func TestS135Probe_LeftoverDirectory(t *testing.T) {
	f, _ := s135Probe(t, false)
	actorCmdGit(t, f, "branch", "spec/"+f.SpecID)
	s, err := readPanelKernelState(f.Root, "")
	if err != nil || s != nil {
		t.Fatalf("legacy control: %v %v", s, err)
	}
	f.Must(os.MkdirAll(filepath.Join(f.Root, ".mindspec/specs/999-leftover"), 0700))
	s, err = readPanelKernelState(f.Root, "")
	if err != nil || s != nil {
		t.Fatalf("leftover directory: %v %v", s, err)
	}
}

func TestS135Probe_NonSpecEpic(t *testing.T) {
	f, _ := s135Probe(t, false)
	f.Fake.Records["foreign-epic"] = kernel.Record{ID: "foreign-epic", Type: "epic", Status: "open"}
	f.Fake.Records["foreign-task"] = kernel.Record{ID: "foreign-task", Parent: "foreign-epic", Type: "task", Status: "open"}
	actorCmdStore(t, f)
	handled, err := runKernelNext(&cobra.Command{}, f.Root, "", "foreign-task", 0, nil, false, "")
	if handled || err != nil {
		t.Fatalf("non-spec epic: handled=%v error=%v", handled, err)
	}
	r := f.Fake.Records["foreign-epic"]
	r.Metadata = kernel.Metadata(kernel.KeyRun, kernel.DefaultPolicy)
	r.Status = "closed"
	f.Fake.Records[r.ID] = r
	actorCmdStore(t, f)
	handled, err = runKernelNext(&cobra.Command{}, f.Root, "", "foreign-task", 0, nil, false, "")
	if !handled || err == nil {
		t.Fatalf("enrolled epic with no slug: handled=%v error=%v", handled, err)
	}

}

func TestS135Probe_EnrolmentRule(t *testing.T) {
	for _, status := range []string{"open", "in_progress", "blocked", "deferred", "paused"} {
		for _, marker := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/marker=%v", status, marker), func(t *testing.T) {
				f, _ := s135Probe(t, true)
				rebindWrite(t, f.Root, ".beads/config.yaml", "types.custom: gate,step\nstatus.custom: paused\n")
				r := f.Fake.Records[f.Epic]
				r.Status = status
				if !marker {
					delete(r.Metadata, kernel.KeyRun)
				}
				f.Fake.Records[f.Epic] = r
				actorCmdStore(t, f)
				control := f.State()
				if !control.Enrolled || control.MarkerMissing == marker {
					t.Fatalf("control: enrolled=%v missing=%v", control.Enrolled, control.MarkerMissing)
				}
				for _, target := range []string{f.Items[0], ""} {
					handled, err := runKernelNext(&cobra.Command{}, f.Root, "", target, 0, nil, false, "")
					if !handled {
						t.Errorf("target=%q fell through: %v", target, err)
					}
				}
				if s, err := readPanelKernelState(f.Root, ""); s != nil || err == nil || !strings.Contains(err.Error(), "select a spec") {
					t.Errorf("panel lost selection refusal: state=%v error=%v", s, err)
				}
			})
		}
	}
}

func TestS135Probe_UnlabelledSelection(t *testing.T) {
	for _, enrolled := range []bool{true, false} {
		for _, partial := range []bool{false, true} {
			for _, route := range []string{"flag", "branch", "cwd"} {
				t.Run(fmt.Sprintf("enrolled=%v/partial=%v/%s", enrolled, partial, route), func(t *testing.T) {
					f, _ := s135Probe(t, enrolled)
					actorCmdGit(t, f, "branch", "spec/"+f.SpecID)
					if partial {
						delete(f.Fake.Records[f.Epic].Metadata, kernel.KeyRun)
					}
					for id, r := range f.Fake.Records {
						if partial && id == f.Items[0] {
							continue
						}
						r.Labels = nil
						f.Fake.Records[id] = r
					}
					f.Fake.Records["shadow-epic"] = kernel.Record{ID: "shadow-epic", Type: "epic", Status: "open", Labels: []string{"spec:" + f.SpecID}, Metadata: map[string]any{"spec_id": "900-unrelated"}}
					actorCmdStore(t, f)
					spec := f.SpecID
					if route == "branch" {
						actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
						spec = ""
					}
					if route == "cwd" {
						cwd := filepath.Join(t.TempDir(), ".worktrees", "worktree-spec-"+f.SpecID)
						f.Must(os.MkdirAll(cwd, 0700))
						withTestChdir(t, cwd)
						spec = ""
					}
					handled, err := runKernelNext(&cobra.Command{}, f.Root, spec, "", 0, nil, false, "")
					check := func(err error) bool {
						return err != nil && strings.Contains(err.Error(), "no epic found for spec "+f.SpecID) && strings.Contains(err.Error(), "finish the spec with the release that started it")
					}
					if enrolled && (!handled || !check(err)) || !enrolled && (handled || err != nil) {
						t.Errorf("next: handled=%v error=%v", handled, err)
					}
					if s, err := readPanelKernelState(f.Root, spec); s != nil || enrolled && !check(err) || !enrolled && err != nil {
						t.Errorf("panel: state=%v error=%v", s, err)
					}
					if enrolled && panelCreateKernelGate(f.Root, f.SpecID, spec, "", "") != "final_review" {
						t.Error("panel create lost the kernel gate before its refusal")
					}
				})
			}
		}
	}
}

func TestS135Probe_ClosedWitness(t *testing.T) {
	f, _ := s135Probe(t, true)
	delete(f.Fake.Records[f.Epic].Metadata, kernel.KeyRun)
	for id, r := range f.Fake.Records {
		if kernelid.UnderEpic(r.Key(), f.Epic) {
			r.Status, r.Type = "closed", "chore"
			f.Fake.Records[id] = r
		}
	}
	data, err := json.Marshal(f.Fake.Records)
	f.Must(err)
	f.Must(os.WriteFile(os.Getenv("MINDSPEC_TEST_FAKE_STORE"), data, 0600))
	if s := f.State(); !s.Enrolled || !s.MarkerMissing {
		t.Fatalf("control: enrolled=%v missing=%v", s.Enrolled, s.MarkerMissing)
	}
	for _, fault := range []string{"no", "yes"} {
		t.Setenv("PROBE_CLOSED_FAIL", fault)
		handled, err := runKernelNext(&cobra.Command{}, f.Root, "", "", 0, nil, false, "")
		if !handled || err == nil || fault == "yes" && !strings.Contains(err.Error(), "closed-fault") || fault == "no" && !strings.Contains(err.Error(), "select a spec") {
			t.Errorf("next: fault=%s handled=%v error=%v", fault, handled, err)
		}
		if s, err := readPanelKernelState(f.Root, ""); s != nil || err == nil || fault == "yes" && !strings.Contains(err.Error(), "closed-fault") || fault == "no" && !strings.Contains(err.Error(), "select a spec") {
			t.Errorf("panel: fault=%s state=%v error=%v", fault, s, err)
		}
	}
}

func TestS135SelectedSpec(t *testing.T) {
	old := nextKernelOrphansFn
	nextKernelOrphansFn = func(string) error { return nil }
	t.Cleanup(func() { nextKernelOrphansFn = old })
	for _, mode := range []string{"fresh", "stray-missing", "stray-invalid", "foreign-panel", "closed-kernel", "closed-legacy"} {
		for _, cwd := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/cwd=%v", mode, cwd), func(t *testing.T) {
				enrolled := strings.HasPrefix(mode, "stray") || mode == "closed-kernel"
				f, log := s135Probe(t, enrolled)
				actorCmdGit(t, f, "branch", "spec/"+f.SpecID)
				t.Setenv("PROBE_BOUNDED", "yes")
				if strings.HasPrefix(mode, "stray") {
					metadata := map[string]any{}
					if mode == "stray-invalid" {
						metadata["spec_id"] = "Not A Slug"
					}
					f.Fake.Records["stray"] = kernel.Record{ID: "stray", Type: "epic", Labels: []string{"spec:" + f.SpecID}, Metadata: metadata}
				}
				if mode == "foreign-panel" {
					f.Fake.Records["other"] = kernel.Record{ID: "other", Type: "epic", Status: "open", Metadata: map[string]any{"spec_id": "777-other"}}
					rebindWrite(t, f.Root, ".mindspec/specs/777-other/reviews/p/panel.json", "")
				}
				closed := strings.HasPrefix(mode, "closed")
				if closed {
					t.Setenv("PROBE_BOUNDED", "")
					delete(f.Fake.Records[f.Epic].Metadata, kernel.KeyRun)
					for id, r := range f.Fake.Records {
						r.Status, r.Labels = "closed", nil
						f.Fake.Records[id] = r
					}
				}
				path := os.Getenv("PATH")
				actorCmdStore(t, f)
				t.Setenv("PATH", path)
				store := kernel.NewStore(f.Root, f.Epic, f.Fake.Run)
				store.Spec = f.SpecID
				f.Fake.Calls = nil
				_, err := store.All()
				missing := closed && enrolled
				check := func(err error) bool {
					return err != nil && strings.Contains(err.Error(), "no epic found for spec "+f.SpecID)
				}
				if missing && !check(err) || !missing && err != nil {
					t.Errorf("All: %v", err)
				}
				reads := 1
				if !enrolled {
					reads = 6
				}
				if !closed && len(f.Fake.Calls) != reads {
					t.Errorf("All reads: %v", f.Fake.Calls)
				}
				if !closed {
					state, err := kernel.ReadState(store, f.SpecID, f.SpecDir)
					if err != nil || state.Enrolled != enrolled {
						t.Errorf("ReadState: enrolled=%v err=%v", state.Enrolled, err)
					}
				}
				spec := f.SpecID
				if cwd {
					dir := filepath.Join(t.TempDir(), ".worktrees", "worktree-spec-"+spec)
					f.Must(os.MkdirAll(dir, 0700))
					withTestChdir(t, dir)
					spec = ""
				}
				f.Must(os.WriteFile(log, nil, 0600))
				handled, err := runKernelNext(&cobra.Command{}, f.Root, spec, "", 0, nil, false, "")
				if missing && (!handled || !check(err)) || !missing && handled != enrolled || !enrolled && err != nil {
					t.Errorf("next: handled=%v err=%v", handled, err)
				}
				if enrolled && !missing && (err == nil || !strings.Contains(err.Error(), "no implementation is ready")) {
					t.Errorf("next lost its normal result: %v", err)
				}
				state, err := readPanelKernelState(f.Root, spec)
				if missing && !check(err) || !missing && err != nil || !missing && (state != nil) != enrolled {
					t.Errorf("panel: state=%v err=%v", state != nil, err)
				}
				calls, err := os.ReadFile(log)
				f.Must(err)
				if !closed && strings.Count(string(calls), "list ") != 2*reads {
					t.Errorf("next and panel must each make %d reads: %s", reads, calls)
				}
				if !closed && strings.Count(string(calls), "--type epic") != 2*min(reads-1, 1) {
					t.Errorf("wrong epic read count: %s", calls)
				}
				for _, call := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
					if strings.HasPrefix(call, "list ") && !strings.Contains(call, "--label spec:"+f.SpecID) && !strings.Contains(call, "--type epic") && !strings.Contains(call, "--parent ") {
						t.Errorf("unbounded list: %s", call)
					}
					if !closed && enrolled && strings.Contains(call, "--type epic") {
						t.Errorf("extra epic read: %s", call)
					}
				}
			})
		}
	}
}

func TestS135SelectedSpecUnlabelled(t *testing.T) {
	old := nextKernelOrphansFn
	nextKernelOrphansFn = func(string) error { return nil }
	t.Cleanup(func() { nextKernelOrphansFn = old })
	for _, mode := range []string{"open-stray", "closed-stray", "open-orchestrated-stray", "closed-orchestrated-stray", "open-orchestrated-stray-only", "closed-orchestrated-stray-only", "foreign-panel", "foreign-enrolled", "partial-labels"} {
		for _, cwd := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/cwd=%v", mode, cwd), func(t *testing.T) {
				enrolled := strings.Contains(mode, "stray") || mode == "partial-labels"
				f, log := s135Probe(t, enrolled)
				actorCmdGit(t, f, "branch", "spec/"+f.SpecID)
				for id, r := range f.Fake.Records {
					r.Labels = nil
					if strings.HasPrefix(mode, "closed-") {
						r.Status = "closed"
						delete(r.Metadata, kernel.KeyRun)
					}
					if mode == "partial-labels" && id == f.Epic {
						r.Labels = []string{"spec:" + f.SpecID}
						delete(r.Metadata, kernel.KeyRun)
					}
					f.Fake.Records[id] = r
				}
				if mode == "partial-labels" {
					var rows []kernel.Record
					for _, r := range f.Fake.Records {
						rows = append(rows, r)
					}
					if proved, err := kernel.EnrolmentWitness(f.Fake.Records[f.Epic], rows, ""); err != nil || !proved {
						t.Fatalf("raw records must prove enrolment: %v, %v", proved, err)
					}
				}
				other := kernel.Record{ID: "other", Type: "epic", Status: "open", Metadata: map[string]any{"spec_id": "777-other"}}
				if enrolled {
					other.Labels, other.Metadata["spec_id"] = []string{"spec:" + f.SpecID}, f.SpecID
					if strings.HasPrefix(mode, "closed-") {
						other.Status = "closed"
					}
				} else if mode == "foreign-panel" {
					rebindWrite(t, f.Root, ".mindspec/specs/777-other/reviews/p/panel.json", "")
				} else {
					other.Metadata[kernel.KeyRun] = kernel.DefaultPolicy
				}
				if strings.Contains(mode, "orchestrated") {
					rel, err := filepath.Rel(f.Root, filepath.Join(f.SpecDir, "reviews", "p", "panel.json"))
					f.Must(err)
					rebindWrite(t, f.Root, rel, `{"orchestrated":true}`)
				}
				if strings.HasSuffix(mode, "-only") {
					clear(f.Fake.Records)
				}
				if mode != "partial-labels" {
					f.Fake.Records[other.ID] = other
				}
				path := os.Getenv("PATH")
				actorCmdStore(t, f)
				t.Setenv("PATH", path)
				check := func(route string, err error) {
					t.Helper()
					if enrolled && (err == nil || !strings.Contains(err.Error(), "no epic found for spec "+f.SpecID) || !strings.Contains(err.Error(), "recovery: finish the spec with the release that started it")) || !enrolled && err != nil {
						t.Errorf("%s: %v", route, err)
					}
				}
				store := kernel.NewStore(f.Root, "", f.Fake.Run)
				store.Spec = f.SpecID
				_, err := store.All()
				check("All", err)
				spec := f.SpecID
				if cwd {
					dir := filepath.Join(t.TempDir(), ".worktrees", "worktree-spec-"+spec)
					f.Must(os.MkdirAll(dir, 0700))
					withTestChdir(t, dir)
					spec = ""
				}
				f.Must(os.WriteFile(log, nil, 0600))
				handled, err := runKernelNext(&cobra.Command{}, f.Root, spec, "", 0, nil, false, "")
				check("next", err)
				if handled != enrolled {
					t.Errorf("next handled=%v, want %v", handled, enrolled)
				}
				state, err := readPanelKernelState(f.Root, spec)
				check("panel", err)
				if state != nil {
					t.Errorf("panel returned a state: %v", state)
				}
				calls, err := os.ReadFile(log)
				f.Must(err)
				t.Logf("next and panel reads:\n%s", calls)
				reads := map[string]int{"open-stray": 3, "closed-stray": 4, "foreign-panel": 6, "foreign-enrolled": 6, "partial-labels": 3}[mode]
				if strings.Contains(mode, "orchestrated") {
					reads = 2
				}
				if strings.Count(string(calls), "list ") != 2*reads || strings.Count(string(calls), "--type epic") != 2 {
					t.Errorf("next and panel must each make %d reads with one epic list: %s", reads, calls)
				}
				for _, call := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
					if !strings.Contains(call, "--label spec:"+f.SpecID) && !strings.Contains(call, "--type epic") && !strings.Contains(call, "--parent ") {
						t.Errorf("unbounded read: %s", call)
					}
				}
			})
		}
	}
}

func TestS135SelectedSpecPanelError(t *testing.T) {
	for _, route := range []string{"labelled", "unlabelled", "discovery"} {
		t.Run(route, func(t *testing.T) {
			f, _ := s135Probe(t, false)
			path := filepath.Join(f.SpecDir, "reviews", "p", "panel.json")
			rebindWrite(t, f.Root, strings.TrimPrefix(path, f.Root+string(os.PathSeparator)), "")
			spec := f.SpecID
			if route == "discovery" {
				spec = ""
			} else {
				actorCmdGit(t, f, "branch", "spec/"+spec)
			}
			if route == "unlabelled" {
				r := f.Fake.Records[f.Epic]
				r.Labels = nil
				f.Fake.Records[f.Epic] = r
			}
			envPath := os.Getenv("PATH")
			actorCmdStore(t, f)
			t.Setenv("PATH", envPath)
			_, err := readPanelKernelState(f.Root, spec)
			if err == nil || !strings.Contains(err.Error(), f.SpecID) || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "repair") || strings.Contains(err.Error(), "restore the tracker store") {
				t.Fatalf("wrong panel recovery: %v", err)
			}
		})
	}
}
