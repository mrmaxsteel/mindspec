package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/phase"
)

func leaseCacheRecoveryRow() refusalRecoveryRow {
	return refusalRecoveryRow{"internal/next/kernel/lease.go:Lease:10", "epic is missing", func(t *testing.T) refusalRecoveryFixture {
		kerneltest.SetClock(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		f, step := refusalCommandFixture(t)
		item := f.Fake.Records[f.Items[0]]
		item.Status = "in_progress"
		f.Fake.Records[item.ID] = item
		stubRepairFindRoot(t, f.Root)
		oldMerge := repairMergeMetadataFn
		repairMergeMetadataFn = f.Store.WriteMetadata
		t.Cleanup(func() { repairMergeMetadataFn = oldMerge })
		t.Cleanup(phase.SetMergeMetadataForTest(f.Store.WriteMetadata))
		deps := kernel.LeaseDeps{EnsureWorktree: func(string, string, string) (string, error) { return f.Root, nil }}
		first, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: step}, deps)
		f.Must(err)
		state := f.State()
		armed := false
		f.Fake.Hook = refusalFaultOnce(func(a []string) error {
			if len(a) > 1 && a[0] == "show" && a[1] == f.Epic {
				f.Store.ResetIndex()
				armed = true
			}
			if armed && a[0] == "list" {
				for _, arg := range a {
					if arg == "--label" {
						return fmt.Errorf("cache read fault")
					}
				}
			}
			return nil
		})
		retrying := false
		return refusalRecoveryFixture{fixture: f, refuse: func() error {
			if retrying {
				state = refreshRefusalState(f, state)
			}
			retrying = true

			// With a fixed clock, renewing this lease writes the same values. The
			// cache warning is reachable without changing store records or git state.
			result, err := kernel.Lease(state, kernel.LeaseOptions{Step: step, Renew: first.Token}, deps)
			if err != nil {
				return err
			}
			if len(result.Warnings) == 0 {
				return nil
			}
			if len(result.Warnings) != 1 {
				t.Fatalf("want cache warning: %+v", result)
			}
			return fmt.Errorf("%s", strings.Join(result.Warnings, "\n"))
		}, recover: func(line string) error { return successfulRefusalRecovery(t, f, line, repairPhaseCmd) }}
	}}
}
