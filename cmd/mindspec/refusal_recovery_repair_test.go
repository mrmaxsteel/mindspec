package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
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
			if row.shape == "pin" {
				kind = "verify"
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
			return refusalRecoveryFixture{fixture: f,
				repeatReason: map[string]string{"pin": "The closed attempt has a conflicting closing generation. No supported command can replace that original pin."}[row.shape],
				refuse: func() error {
					if retrying {
						state = refreshRefusalState(f, state)
					}
					retrying = true
					_, err := kernel.Submit(state, o)
					return err
				}, recover: func(line string) error {
					switch row.shape {
					case "open", "valid":
						token := "current"
						if row.shape == "valid" {
							token = "original"
						}
						if line != "remove --repair and --reason, then submit with the "+token+" token and evidence" {
							return runRefusalRecovery(t, f, line)
						}
						o = kernel.SubmitOptions{Step: args[0], Token: args[2], Record: args[4]}
						return executeRefusalSubmit(t, f, o)
					case "unleased", "slot":
						expected := "mindspec next-action --apply; select the current actor step and submit its result"
						command := "mindspec next-action --apply"
						if row.shape == "slot" {
							expected = "run mindspec next-action " + shellQuoteTarget(f.SpecID) + " --apply; it opens the retry " + o.Step + ".a2, then submit the verdict of that retry"
							command = "mindspec next-action " + shellQuoteTarget(f.SpecID) + " --apply"
						}
						if line != expected {
							return runRefusalRecovery(t, f, line)
						}
						if err := runRefusalRecovery(t, f, command); err != nil {
							return err
						}
						return completeRefusalRetry(t, f, &o, args[4], kind)
					case "pin":
						return permanentRefusalRecovery(t, f, line, "mindspec next-action --apply", o.Step)
					default:
						return runRefusalRecovery(t, f, line)
					}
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

// Finish the retry that the recovery created. The historical attempt and its
// evidence stay intact, and replay retains the newly selected target.
func completeRefusalRetry(t *testing.T, f *kerneltest.Fixture, o *kernel.SubmitOptions, file, kind string) error {
	t.Helper()
	prior := o.Step
	next := ""
	for _, step := range f.State().Steps {
		from, _, err := kernel.Decode[kernel.From](f.State().Records[step].Metadata, kernel.KeyFrom)
		if err != nil {
			return err
		}
		if string(from) == prior {
			next = step
		}
	}
	if next == "" {
		return fmt.Errorf("recovery did not create a retry of %s", prior)
	}
	lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: next}, kernel.LeaseDeps{})
	if err != nil {
		return err
	}
	*o = kernel.SubmitOptions{Step: next, Token: lease.SubmissionToken}
	if kind == "review-slot" {
		o.Token = paneltest.Dispatch(t, filepath.Dir(file), "R1", next, lease.Lease.Generation)
		o.Artifact = file
	} else {
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		var record kernel.LensRecord
		if err := json.Unmarshal(data, &record); err != nil {
			return err
		}
		record.Step = next
		o.Record = refusalExternalRecord(t, f, refusalJSON(t, record))
	}
	return executeRefusalSubmit(t, f, *o)
}
