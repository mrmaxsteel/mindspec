package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

func lensRecoveryRows() []refusalRecoveryRow {
	cases := []struct {
		fn             string
		ordinal        int
		shape, message string
	}{
		{"RoundReviewerSlots", 1, "roster", "scoped round slot count exceeds"},
		{"RoundLenses", 1, "absent", "the round's lens record is missing"},
		{"RoundLenses", 2, "record", "lens record does not match the round's lens step"},
		{"CheckRoundLens", 1, "open", "must be closed passed before panel create"},
		{"CheckRoundLens", 2, "subject", "the authorized subject moved after it"},
		{"CheckRoundLens", 3, "judge", "a change judge of its gate is open"},
	}
	var rows []refusalRecoveryRow
	for _, row := range cases {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/lens.go:%s:%d", row.fn, row.ordinal), row.message, func(t *testing.T) refusalRecoveryFixture {
			f, args := sharedRefusalBase(t, "round-lens", func(t *testing.T) (*kerneltest.Fixture, []string) {
				f, gate, head := kernelPanelFixtureIDs(t, false)
				kernelPanelAuthorise(f, gate, head, 1, 2)
				return f, []string{gate}
			})
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			gate := args[0]
			round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
			f.Must(err)
			validRound := round
			rosterRound := kernel.GateRound{SlotCount: 1, Paths: []string{"proof.txt"}}
			validLensRecord, _, err := kernel.Decode[string](f.State().Records[round.Lens].Metadata, kernel.KeyRecord)
			f.Must(err)
			switch row.shape {
			case "absent":
				round.Lens = "absent"
			case "record":
				f.Must(f.Store.WriteMetadata(round.Lens, kernel.Metadata(kernel.KeyRecord, string(refusalJSON(t, kernel.LensRecord{Step: "other", Lenses: []kernel.SlotLens{}})))))
			case "open":
				r := f.Fake.Records[f.ID(round.Lens)]
				r.Status = "open"
				for _, key := range []string{kernel.KeyRecord, kernel.KeyClose, kernel.KeyClosing, kernel.KeyPending} {
					delete(r.Metadata, key)
				}
				f.Fake.Records[r.ID] = r
			case "subject":
				f.Must(f.Store.WriteMetadata(round.Lens, kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: "other"})))
			case "judge":
				f.Create(gate+".judge.a1", gate)
				f.Must(f.Store.WriteMetadata(gate+".judge.a1", kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: round.Subject})))
			}
			state := f.State()
			retrying := false
			return refusalRecoveryFixture{fixture: f, refuse: func() error {
				if retrying {
					state = refreshRefusalState(f, state)
				}
				retrying = true

				switch row.fn {
				case "RoundReviewerSlots":
					cfg, err := config.Load(f.Root)
					f.Must(err)
					_, err = kernel.RoundReviewerSlots(cfg, "bead", rosterRound)
					return err
				case "RoundLenses":
					_, err := kernel.RoundLenses(state, round)
					return err
				default:
					return kernel.CheckRoundLens(state, round)
				}
			}, recover: func(line string) error {
				switch row.shape {
				case "roster":
					if line != "set slot_count from 2 through the configured roster size, then run the command again" {
						return runRefusalRecovery(t, f, line)
					}
					rosterRound.SlotCount = 2
					cfg, err := config.Load(f.Root)
					if err != nil {
						return err
					}
					_, err = kernel.RoundReviewerSlots(cfg, "bead", rosterRound)
					return err
				case "absent":
					const prefix = "restore the lens step and the round lens link from a valid backup, then run "
					if !strings.HasPrefix(line, prefix) {
						return runRefusalRecovery(t, f, line)
					}
					round.Lens = validRound.Lens
					f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, round)))
					return runRefusalRecovery(t, f, strings.TrimPrefix(line, prefix))
				case "record":
					const prefix = "restore the lens record from a valid backup, then run "
					if !strings.HasPrefix(line, prefix) {
						return runRefusalRecovery(t, f, line)
					}
					f.Must(f.Store.WriteMetadata(round.Lens, kernel.Metadata(kernel.KeyRecord, validLensRecord)))
					return runRefusalRecovery(t, f, strings.TrimPrefix(line, prefix))
				case "open", "subject":
					const suffix = "; complete the lens step it lists, then run panel create again"
					if !strings.HasSuffix(line, suffix) {
						return runRefusalRecovery(t, f, line)
					}
					if err := runRefusalRecovery(t, f, strings.TrimSuffix(line, suffix)); err != nil {
						return err
					}
					var err error
					round, _, err = kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
					if err != nil {
						return err
					}
					lens := f.State().Records[round.Lens]
					if lens.Status != "closed" {
						lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: round.Lens, Take: true, Reason: "Complete the lens"}, kernel.LeaseDeps{})
						if err != nil {
							return err
						}
						var record kernel.LensRecord
						f.Must(json.Unmarshal([]byte(validLensRecord), &record))
						record.Step = round.Lens
						path, err := f.RecordFile(refusalJSON(t, record))
						if err != nil {
							return err
						}
						_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: round.Lens, Token: lease.SubmissionToken, Record: path})
						if err != nil {
							return err
						}
					}
					return kernel.CheckRoundLens(f.State(), round)
				case "judge":
					const suffix = "; complete any open change judge, then run panel create again"
					if !strings.HasSuffix(line, suffix) {
						return runRefusalRecovery(t, f, line)
					}
					if err := runRefusalRecovery(t, f, strings.TrimSuffix(line, suffix)); err != nil {
						return err
					}
					if f.State().Records[gate+".judge.a1"].Status != "closed" {
						return fmt.Errorf("stale judge did not close")
					}
				default:
					return runRefusalRecovery(t, f, line)
				}
				return nil
			}}
		}})
	}
	return rows
}
