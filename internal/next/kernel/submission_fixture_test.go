package kernel_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
)

var fixtureTokens = map[*kerneltest.Fixture]map[string]string{}

// testLease models the host lease and, for a slot, its separate dispatch.
func testLease(t *testing.T, f *kerneltest.Fixture, o kernel.LeaseOptions, d kernel.LeaseDeps) (kernel.LeaseResult, error) {
	t.Helper()
	result, err := kernel.Lease(f.State(), o, d)
	if err != nil || result.Token == "" {
		return result, err
	}
	if fixtureTokens[f] == nil {
		fixtureTokens[f] = map[string]string{}
		t.Cleanup(func() { delete(fixtureTokens, f) })
	}
	step := o.Step
	r := f.State().Records[step]
	tuple, _, _ := r.Tuple()
	if tuple.Kind == "review-slot" {
		if path, err := kernel.SlotVerdictPath(f.State(), step); err == nil {
			result.SubmissionToken = paneltest.Dispatch(t, filepath.Dir(filepath.Join(f.Root, path)), fmt.Sprintf("R%d", tuple.Slot), step, result.Lease.Generation)
		}
	}
	fixtureTokens[f][step] = result.SubmissionToken
	return result, nil
}

// submitActor passes the credential that the fixture's host retained for repair.
func submitActor(t *testing.T, f *kerneltest.Fixture, o kernel.SubmitOptions) (kernel.Output, error) {
	t.Helper()
	if o.Repair && o.Token == "" {
		o.Token = fixtureTokens[f][o.Step]
	}
	return kernel.Submit(f.State(), o)
}

func authorisePanelTest(t *testing.T, target panel.SubmitTarget) panel.SubmitTarget {
	t.Helper()
	var step string
	generation := 0
	var owner *kerneltest.Fixture
	for f := range fixtureTokens {
		rel, err := filepath.Rel(f.Root, target.Dir)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(target.Dir, panel.FileName))
		if err != nil {
			continue
		}
		var p panel.Panel
		if json.Unmarshal(data, &p) != nil || p.KernelGate == "" {
			continue
		}
		s := f.State()
		for key, r := range s.Records {
			tuple, has, _ := r.Tuple()
			if !has || tuple.Kind != "review-slot" || fmt.Sprintf("R%d", tuple.Slot) != target.Slot || tuple.Round != target.Round {
				continue
			}
			reg, has, _ := kernel.Decode[kernel.RegistrationRecord](s.Records[tuple.Gate].Metadata, kernel.KeyRegistration)
			if !has || reg.Slug != filepath.Base(target.Dir) {
				continue
			}
			lease, _, _ := kernel.Decode[kernel.LeaseRecord](r.Metadata, kernel.KeyLease)
			step, generation, owner = key, lease.Generation, f
		}
	}
	target.Token = paneltest.Dispatch(t, target.Dir, target.Slot, step, generation)
	if owner != nil {
		fixtureTokens[owner][step] = target.Token
	}
	target.Attempt = 0
	return target
}

func readFixtureFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
