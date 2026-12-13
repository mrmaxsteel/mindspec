package main

import (
	"fmt"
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
					_, err = kernel.RoundReviewerSlots(cfg, "bead", kernel.GateRound{SlotCount: 1, Paths: []string{"proof.txt"}})
					return err
				case "RoundLenses":
					_, err := kernel.RoundLenses(state, round)
					return err
				default:
					return kernel.CheckRoundLens(state, round)
				}
			}, recover: func(line string) error {
				if err := runRefusalRecovery(t, f, line); err != nil {
					return err
				}
				if row.shape == "open" && line == "mindspec next-action" {
					// next-action selects the unfinished lens. Complete that
					// work with the fixture's valid record, then replay the check.
					lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: round.Lens, Take: true, Reason: "Complete the lens"}, kernel.LeaseDeps{})
					if err != nil {
						return err
					}
					path, err := f.RecordFile([]byte(validLensRecord))
					if err != nil {
						return err
					}
					_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: round.Lens, Token: lease.SubmissionToken, Record: path})
					return err
				}
				return nil
			}}
		}})
	}
	return rows
}
