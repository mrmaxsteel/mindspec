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
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			o := kernel.SubmitOptions{Step: args[0], Token: args[2], Artifact: args[4]}
			gate := f.Items[0] + ".review"
			originalRegistration := f.State().Records[gate].Metadata[kernel.KeyRegistration]
			selectedSlot := f.Items[0] + ".impl.a1"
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
					_, err := kernel.SlotVerdictPath(state, selectedSlot)
					return err
				case "no-registration", "no-directory":
					_, err := kernel.SlotVerdictPath(state, o.Step)
					return err
				case "hash":
					_, err := kernel.ReceiptBytes(state.Records[o.Step], kernel.Receipt{RecordSHA256: refusalDigest(originalVerdict)})
					return err
				default:
					_, err := kernel.Submit(state, o)
					return err
				}
			}, recover: func(line string) error {
				switch row.shape {
				case "not-slot":
					const suffix = "; select a review slot and rerun the command"
					if !strings.HasSuffix(line, suffix) {
						return runRefusalRecovery(t, f, line)
					}
					if err := runRefusalRecovery(t, f, strings.TrimSuffix(line, suffix)); err != nil {
						return err
					}
					selectedSlot = o.Step
					_, err := kernel.SlotVerdictPath(f.State(), selectedSlot)
					return err
				case "no-registration", "no-directory":
					const prefix = "restore the gate registration from a valid backup, then run "
					if !strings.HasPrefix(line, prefix) {
						return runRefusalRecovery(t, f, line)
					}
					f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRegistration, originalRegistration)))
					return runRefusalRecovery(t, f, strings.TrimPrefix(line, prefix))
				case "hash":
					const prefix = "restore mindspec_record and its original receipt from a valid backup, then run "
					if !strings.HasPrefix(line, prefix) {
						return runRefusalRecovery(t, f, line)
					}
					f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyRecord, string(originalVerdict))))
					return runRefusalRecovery(t, f, strings.TrimPrefix(line, prefix))
				}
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
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			step := args[0]
			root := step
			var missingAttempt kernel.Record
			switch row.shape {
			case "foreign", "absent":
				step = "absent"
			case "kind":
				step = f.Items[0] + ".impl.a1"
			case "root-from":
				f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeyFrom, kernel.From("other"))))
			case "retry-from", "duplicate", "invalid":
				if row.shape == "duplicate" {
					_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: root, Token: args[2], Artifact: args[4]})
					f.Must(err)
				} else {
					closeUnreceiptedActor(t, f, root)
				}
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
				next := root + ".a2"
				f.Create(next, f.Items[0]+".review")
				f.Must(f.Store.WriteMetadata(next, kernel.Metadata(kernel.KeyFrom, kernel.From(root))))
				missingAttempt = f.Fake.Records[f.ID(next)]
				delete(f.Fake.Records, missingAttempt.ID)
			}
			state := f.State()
			retrying := false
			return refusalRecoveryFixture{fixture: f,
				repeatReason: map[string]string{"duplicate": "The predecessor has a valid immutable vote. No supported command can count a second vote in its retry lineage."}[row.shape],
				refuse: func() error {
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
				}, recover: func(line string) error {
					switch row.shape {
					case "foreign", "kind", "absent":
						const suffix = "; select a registered review slot and rerun the command"
						if !strings.HasSuffix(line, suffix) {
							return runRefusalRecovery(t, f, line)
						}
						if err := runRefusalRecovery(t, f, strings.TrimSuffix(line, suffix)); err != nil {
							return err
						}
						step = root
						if row.fn == "SlotLineageRoot" {
							_, err := kernel.SlotLineageRoot(f.State(), step)
							return err
						}
						_, err := kernel.SlotLineageHead(f.State(), step)
						return err
					case "root-from", "retry-from", "invalid":
						const prefix = "restore the slot lineage from a valid backup, then run "
						if !strings.HasPrefix(line, prefix) {
							return runRefusalRecovery(t, f, line)
						}
						if row.shape == "root-from" {
							delete(f.Fake.Records[f.ID(root)].Metadata, kernel.KeyFrom)
						} else {
							f.Must(f.Store.WriteMetadata(root+".a2", kernel.Metadata(kernel.KeyFrom, kernel.From(root))))
						}
						return runRefusalRecovery(t, f, strings.TrimPrefix(line, prefix))
					case "retired":
						const prefix = "restore the missing slot attempt from a valid backup, then run "
						if !strings.HasPrefix(line, prefix) {
							return runRefusalRecovery(t, f, line)
						}
						f.Fake.Records[missingAttempt.ID] = missingAttempt
						return runRefusalRecovery(t, f, strings.TrimPrefix(line, prefix))
					case "duplicate":
						return permanentRefusalRecovery(t, f, line, "mindspec next-action", root)
					default:
						return runRefusalRecovery(t, f, line)
					}
				}}
		}})
	}
	return rows
}
