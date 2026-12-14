package kernel

import (
	"errors"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kernelid"
)

func TestS135RepairEvidenceErrors(t *testing.T) {
	t.Parallel()

	for _, row := range []struct {
		name string
		step string
		want error
	}{
		{"closing", "fixture-work.1.review.r1.lens", errRepairClosingRecordMismatch},
		{"commit", "fixture-work.1.impl.a1", errRepairBranchCommitMissing},
		{"kind", "fixture-work.1.review.decide.retry.r1", errRepairEvidenceUnsupportedKind},
	} {
		t.Run(row.name, func(t *testing.T) {
			tuple, err := kernelid.Parse(row.step)
			if err != nil {
				t.Fatal(err)
			}
			r := Record{ID: row.step, Status: "closed", Metadata: map[string]any{
				KeyTuple: tuple,
				KeyLease: LeaseRecord{Generation: 1},
			}}
			if row.name == "closing" {
				r.Metadata[KeyRecord] = "stored record"
				r.Metadata[KeyClosing] = Closing{Generation: 1, RecordSHA256: "different"}
			}
			// No receipt or branch ref: these shapes must select a retry.
			state := State{Records: map[string]Record{row.step: r}}
			if _, err := repairEvidence(state, r); !errors.Is(err, row.want) {
				t.Fatalf("repairEvidence error = %v, want sentinel %v", err, row.want)
			}
		})
	}
}
