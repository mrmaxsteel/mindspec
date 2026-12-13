package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
)

func slotRecordRecoveryRows() []refusalRecoveryRow {
	cases := []struct {
		fn             string
		ordinal        int
		shape, message string
	}{
		{"readSlotRecord", 1, "directory", "verdict file is not a regular file"},
		{"readSlotRecord", 2, "size", "verdict file is larger than"},
		{"readSlotRecord", 3, "utf8", "verdict file is not valid UTF-8"},
		{"slotFileInPanel", 1, "outside", "verdict must be the slot attempt verdict or a file in its registered panel directory"},
		{"SlotVerdictPath", 1, "not-slot", "step is not a review slot"},
		{"slotVerdictPath", 1, "no-registration", "slot gate has no registered panel"},
		{"slotVerdictPath", 2, "no-directory", "slot gate has no registered panel directory"},
		{"ReceiptBytes", 1, "hash", "receipt record_sha256 does not match mindspec_record"},
	}
	var rows []refusalRecoveryRow
	for _, row := range cases {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/slot_record.go:%s:%d", row.fn, row.ordinal), row.message, func(t *testing.T) refusalRecoveryFixture {
			f, args := sharedRefusalBase(t, "review-slot", func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, "review-slot") })
			o := kernel.SubmitOptions{Step: args[0], Token: args[2], Artifact: args[4]}
			gate := f.Items[0] + ".review"
			originalVerdict, err := os.ReadFile(args[4])
			f.Must(err)
			// Register seeds ledger/store evidence; panel prompt also needs its brief file.
			rebindWrite(t, f.Root, ".mindspec/specs/"+f.SpecID+"/reviews/review/BRIEF.md", "Review the change.\n")
			switch row.shape {
			case "directory":
				o.Artifact = filepath.Dir(o.Artifact)
			case "size", "utf8":
				original, err := os.ReadFile(o.Artifact)
				f.Must(err)
				data := []byte{0xff}
				if row.shape == "size" {
					data = []byte(strings.Repeat("x", panel.MaxVerdictBytes+1))
				}
				f.Must(os.WriteFile(o.Artifact, data, 0600))
				t.Cleanup(func() { f.Must(os.WriteFile(o.Artifact, original, 0600)) })
			case "outside":
				data, err := os.ReadFile(o.Artifact)
				f.Must(err)
				o.Artifact = refusalExternalRecord(t, f, data)
			case "no-registration":
				delete(f.Fake.Records[f.ID(gate)].Metadata, kernel.KeyRegistration)
			case "no-directory":
				reg, _, err := kernel.Decode[kernel.RegistrationRecord](f.Fake.Records[f.ID(gate)].Metadata, kernel.KeyRegistration)
				f.Must(err)
				reg.Directories = []string{".."}
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRegistration, reg)))
			case "hash":
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyRecord, "{}")))
			}
			state := f.State()
			retrying := false
			return refusalRecoveryFixture{fixture: f, refuse: func() error {
				if retrying {
					state = refreshRefusalState(f, state)
				}
				retrying = true

				switch row.shape {
				case "not-slot":
					_, err := kernel.SlotVerdictPath(state, f.Items[0]+".impl.a1")
					return err
				case "no-registration", "no-directory":
					_, err := kernel.SlotVerdictPath(state, o.Step)
					return err
				case "hash":
					_, err := kernel.ReceiptBytes(state.Records[o.Step], kernel.Receipt{RecordSHA256: "other"})
					return err
				default:
					_, err := kernel.Submit(state, o)
					return err
				}
			}, recover: func(line string) error {
				if strings.Contains(line, ", then write the verdict") {
					line, _, _ = strings.Cut(line, ", then ")
				}
				if err := runRefusalRecovery(t, f, line); err != nil {
					return err
				}
				if row.shape == "size" || row.shape == "utf8" || row.shape == "directory" || row.shape == "outside" {
					// Follow the prompt with a corrected verdict and its real submit.
					f.Must(os.WriteFile(args[4], originalVerdict, 0600))
					o.Artifact = args[4]
					return executeRecovery(t, submitCmd, o.Step, "--token", o.Token, "--artifact", args[4])
				}
				return nil
			}}
		}})
	}
	return rows
}

func lineageRecoveryRows() []refusalRecoveryRow {
	cases := []struct {
		fn             string
		ordinal        int
		shape, message string
	}{
		{"SlotLineageRoot", 1, "foreign", "slot lineage contains a foreign step"},
		{"SlotLineageRoot", 2, "kind", "slot lineage contains a different kind"},
		{"SlotLineageRoot", 3, "root-from", "root slot has a retry predecessor"},
		{"SlotLineageRoot", 4, "retry-from", "slot retry has no valid predecessor"},
		{"SlotLineageRoot", 5, "duplicate", "slot retry would duplicate a valid vote"},
		{"SlotLineageHead", 1, "absent", "registered slot is absent"},
		{"SlotLineageHead", 2, "retired", "slot has no current attempt"},
		{"SlotLineageHead", 3, "invalid", "slot retry lineage is invalid"},
	}
	var rows []refusalRecoveryRow
	for _, row := range cases {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/closes.go:%s:%d", row.fn, row.ordinal), row.message, func(t *testing.T) refusalRecoveryFixture {
			f, args := sharedRefusalBase(t, "review-slot", func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, "review-slot") })
			step := args[0]
			root := step
			switch row.shape {
			case "foreign", "absent":
				step = "absent"
			case "kind":
				step = f.Items[0] + ".impl.a1"
			case "root-from":
				f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeyFrom, kernel.From("other"))))
			case "retry-from", "duplicate", "invalid":
				step = root + ".a2"
				f.Create(step, f.Items[0]+".review")
				if row.shape == "duplicate" {
					f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeyFrom, kernel.From(root))))
				}
			case "retired":
				r := f.Fake.Records[f.ID(step)]
				r.Status = "closed"
				r.Metadata[kernel.KeyClose] = kernel.Receipt{Kind: "superseded"}
				f.Fake.Records[r.ID] = r
			}
			state := f.State()
			retrying := false
			return refusalRecoveryFixture{fixture: f, refuse: func() error {
				if retrying {
					state = refreshRefusalState(f, state)
				}
				retrying = true

				if row.fn == "SlotLineageRoot" {
					_, err := kernel.SlotLineageRoot(state, step)
					return err
				}
				if row.shape == "invalid" {
					step = root
				}
				_, err := kernel.SlotLineageHead(state, step)
				return err
			}, recover: func(line string) error { return runRefusalRecovery(t, f, line) }}
		}})
	}
	return rows
}
