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
	f := kerneltest.PreKernelSpec(t, kerneltest.WithFake(true))
	if enrolled {
		f = kerneltest.Enrolled(t, kerneltest.WithFake(true))
	}
	withTestChdir(t, f.Root)
	rebindWrite(t, f.Root, ".beads/config.yaml", "types.custom: gate,step\n")
	actorCmdStore(t, f)
	fake := filepath.Join(strings.Split(os.Getenv("PATH"), string(os.PathListSeparator))[0], "bd")
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> %q\nif [ \"$1\" = list ] && [ \"$PROBE_FAIL\" = yes ]; then echo scoped-fault >&2; exit 1; fi\nif [ \"$3\" = closed ] && [ \"$PROBE_CLOSED_FAIL\" = yes ]; then echo closed-fault >&2; exit 1; fi\nexec %q \"$@\"\n", log, fake)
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
						if partial && id == f.Epic {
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
