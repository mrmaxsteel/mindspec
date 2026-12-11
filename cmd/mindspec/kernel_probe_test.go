package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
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
	script := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> %q\nif [ \"$1\" = list ] && [ \"$2\" = --label ] && [ \"$PROBE_FAIL\" = yes ]; then echo scoped-fault >&2; exit 1; fi\nexec %q \"$@\"\n", log, fake)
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
			f, log := s135Probe(t, false)
			for i := 1; i < size; i++ {
				rebindWrite(t, f.Root, fmt.Sprintf(".mindspec/specs/%03d-old/spec.md", 500+i), "# Spec\n")
			}
			actorCmdGit(t, f, "add", ".")
			actorCmdGit(t, f, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "specs")
			for _, panel := range []bool{false, true} {
				f.Must(os.WriteFile(log, nil, 0600))
				if panel {
					s, err := readPanelKernelState(f.Root, "")
					if err != nil || s != nil {
						t.Fatalf("panel: %v %v", s, err)
					}
				} else {
					handled, err := runKernelNext(&cobra.Command{}, f.Root, "", "", 0, nil, false, "")
					if err != nil || handled {
						t.Fatalf("next: %v %v", handled, err)
					}
				}
				calls, err := os.ReadFile(log)
				f.Must(err)
				if string(calls) != "list --type epic --status open,in_progress --json -n 0\n" {
					t.Errorf("size=%d panel=%v calls:\n%s", size, panel, calls)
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
	f.Fake.Records[r.ID] = r
	actorCmdStore(t, f)
	handled, err = runKernelNext(&cobra.Command{}, f.Root, "", "foreign-task", 0, nil, false, "")
	if !handled || err == nil {
		t.Fatalf("enrolled epic with no slug: handled=%v error=%v", handled, err)
	}

}
