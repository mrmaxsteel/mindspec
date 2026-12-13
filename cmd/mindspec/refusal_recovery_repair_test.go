package main

import (
	"fmt"
	"os"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

func repairEvidenceRecoveryRows() []refusalRecoveryRow {
	cases := []struct{ shape, message string }{
		{"open", "repair requires a closed step"},
		{"unleased", "repair refused: step was never leased"},
		{"valid", "repair refused: step already has a valid receipt"},
		{"pin", "repair refused: mindspec_closing has a conflict or a different generation"},
		{"slot", "stored record differs from its receipt"},
	}
	var rows []refusalRecoveryRow
	for i, row := range cases {
		site := fmt.Sprintf("internal/next/kernel/repair.go:repairable:%d", i+1)
		if row.shape == "slot" {
			site = "internal/next/kernel/repair.go:slotRecordReceipted:1"
		}
		rows = append(rows, refusalRecoveryRow{site, row.message, func(t *testing.T) refusalRecoveryFixture {
			kind := "lens"
			if row.shape == "slot" {
				kind = "review-slot"
			}
			f, args := sharedRefusalBase(t, kind, func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, kind) })
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			o := kernel.SubmitOptions{Step: args[0], Repair: true, Reason: "Restore the result"}
			if row.shape != "open" {
				closeUnreceiptedActor(t, f, o.Step)
			}
			switch row.shape {
			case "unleased":
				delete(f.Fake.Records[f.ID(o.Step)].Metadata, kernel.KeyLease)
			case "valid":
				// A normal public submission gives the closed step its valid receipt.
				r := f.Fake.Records[f.ID(o.Step)]
				r.Status = "open"
				f.Fake.Records[r.ID] = r
				_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: args[0], Token: args[2], Record: args[4]})
				f.Must(err)
			case "pin":
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyClosing, kernel.Closing{Generation: 99})))
			case "slot":
				data, err := os.ReadFile(args[4])
				f.Must(err)
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyRecord, string(data))))
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyClose, kernel.Receipt{Kind: "passed", RecordSHA256: "other"})))
			}
			state := f.State()
			retrying := false
			return refusalRecoveryFixture{fixture: f, refuse: func() error {
				if retrying {
					state = refreshRefusalState(f, state)
				}
				retrying = true
				_, err := kernel.Submit(state, o)
				return err
			}, recover: func(line string) error {
				return runRefusalRecovery(t, f, line)
			}}
		}})
	}
	return rows
}

// repairEvidence errors are control inputs to retry-attempt. Its sole caller
// consumes them and creates a retry; it never returns their refusal message.
// Keep the real guards while recording their public behavior separately from
// the refusal table, which requires an observable error for every row.
func TestS135RepairEvidenceUsesRetry(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	for _, shape := range []string{"closing", "commit", "kind"} {
		t.Run(shape, func(t *testing.T) {
			kind := "lens"
			if shape == "commit" {
				kind = "implement"
			}
			if shape == "kind" {
				kind = "decision"
			}
			f, args := s135SubmitCase(t, kind)
			step := args[0]
			closeUnreceiptedActor(t, f, step)
			switch shape {
			case "closing":
				data, err := os.ReadFile(args[4])
				f.Must(err)
				f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeyRecord, string(data))))
				f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeyClosing, kernel.Closing{Generation: 1, RecordSHA256: "different", At: kernel.Now()})))
			case "commit":
				actorCmdGit(t, f, "update-ref", "-d", "refs/heads/bead/"+f.Items[0])
			case "kind":
				f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeyLease, kernel.LeaseRecord{Generation: 1})))
			}
			reg := kernel.NewRegistry("retry-attempt")
			f.Must(reg.Register("retry-attempt", kernel.Ordinary, kernel.RuleForTest("retry-attempt")))
			state := f.State()
			before := kerneltest.Snapshot(t, f)
			result, err := kernel.Pass(reg, state, false)
			f.Must(err)
			retry := false
			for _, write := range result.Writes {
				if write.Kind != "create" {
					continue
				}
				from, _, err := kernel.Decode[kernel.From](write.Create.Metadata, kernel.KeyFrom)
				f.Must(err)
				retry = retry || string(from) == step
			}
			if !retry || len(result.Output.Run) != 0 {
				t.Fatalf("failed repair evidence did not select a retry: %+v", result)
			}
			if kerneltest.Snapshot(t, f) != before {
				t.Fatal("read-only retry selection wrote state")
			}
		})
	}
}
