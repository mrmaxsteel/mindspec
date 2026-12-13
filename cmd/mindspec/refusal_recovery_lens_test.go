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
			switch row.shape {
			case "absent":
				round.Lens = "absent"
			case "record":
				f.Must(f.Store.WriteMetadata(round.Lens, kernel.Metadata(kernel.KeyRecord, string(refusalJSON(t, kernel.LensRecord{Step: "other", Lenses: []kernel.SlotLens{}})))))
			case "open":
				r := f.Fake.Records[f.ID(round.Lens)]
				r.Status = "open"
				f.Fake.Records[r.ID] = r
			case "subject":
				f.Must(f.Store.WriteMetadata(round.Lens, kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: "other"})))
			case "judge":
				f.Create(gate+".judge.a1", gate)
			}
			state := f.State()
			return refusalRecoveryFixture{f, func() error {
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
			}, func(line string) error { return runRefusalRecovery(t, f, line) }}
		}})
	}
	return rows
}
