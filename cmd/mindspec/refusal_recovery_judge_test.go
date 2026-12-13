package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

func judgementRecoveryRows() []refusalRecoveryRow {
	cases := []struct{ shape, message string }{
		{"gate", "judgement needs a passing gate or an open review"},
		{"ended", "review subject has already finished"},
		{"subject", "judgement subject is stale"},
		{"registration", "judgement needs a registered panel directory"},
		{"carry", "carry-over needs a reason and no round scope"},
		{"count", "re-panel slot_count 1 is outside"},
		{"paths", "re-panel needs paths; name every changed path"},
		{"relative", "re-panel paths must be repository-relative files"},
		{"coverage", "re-panel paths miss changed paths"},
		{"value", "judgement must be carry-over or re-panel"},
	}
	var rows []refusalRecoveryRow
	for i, row := range cases {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/judge.go:validateJudgement:%d", i+1), row.message, func(t *testing.T) refusalRecoveryFixture {
			f, args := sharedRefusalBase(t, "change-judge", func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, "change-judge") })
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			gate := f.Items[0] + ".review"
			originalRegistration := f.State().Records[gate].Metadata[kernel.KeyRegistration]
			data, err := os.ReadFile(args[4])
			f.Must(err)
			var judgement kernel.Judgement
			f.Must(json.Unmarshal(data, &judgement))
			switch row.shape {
			case "gate":
				r := f.Fake.Records[f.ID(gate)]
				r.Status = "closed"
				r.Metadata[kernel.KeyClose] = kernel.Receipt{Kind: "refused"}
				f.Fake.Records[r.ID] = r
			case "ended":
				r := f.Fake.Records[f.Epic]
				r.Status = "closed"
				f.Fake.Records[r.ID] = r
			case "subject":
				judgement.NewSubject = "other"
			case "registration":
				r := f.Fake.Records[f.ID(gate)]
				r.Status = "open"
				delete(r.Metadata, kernel.KeyRegistration)
				f.Fake.Records[r.ID] = r
			case "carry":
				judgement.Reason = ""
			case "count":
				judgement.Value = "re-panel"
				judgement.SlotCount = 1
			case "paths":
				judgement.Value = "re-panel"
				judgement.SlotCount = 2
			case "relative":
				judgement.Value = "re-panel"
				judgement.SlotCount = 2
				judgement.Paths = []string{"../outside"}
			case "coverage":
				judgement.Value = "re-panel"
				judgement.SlotCount = 2
				judgement.Paths = []string{"other.txt"}
			case "value":
				judgement.Value = "unknown"
			}
			o := kernel.SubmitOptions{Step: args[0], Token: args[2], Record: refusalExternalRecord(t, f, refusalJSON(t, judgement))}
			// Keep the malformed gate shape intact until the actor validates it.
			state := f.State()
			retrying := false
			return refusalRecoveryFixture{fixture: f,
				repeatReason: map[string]string{
					"ended": "The spec is closed. No supported command can reopen this finished review subject for a judgement.",
				}[row.shape],
				refuse: func() error {
					if retrying {
						state = refreshRefusalState(f, state)
					}
					retrying = true

					restore := kernel.ReplaceRulesForTest(kernel.NewRegistry())
					defer restore()
					_, err := kernel.Submit(state, o)
					return err
				}, recover: func(line string) error {
					if row.shape == "gate" {
						return runRefusalRecovery(t, f, line)
					}
					if row.shape == "ended" {
						return permanentRefusalRecovery(t, f, line, "mindspec next-action", o.Step)
					}
					const restore = "restore the gate registration from a valid backup, then run "
					if row.shape == "registration" && strings.HasPrefix(line, restore) {
						f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRegistration, originalRegistration)))
						line = strings.TrimPrefix(line, restore)
					}
					const correction = "correct the record, then run "
					if strings.HasPrefix(line, correction) {
						line = strings.TrimPrefix(line, correction)
						line = strings.ReplaceAll(line, "<step>", shellQuoteTarget(o.Step))
						line = strings.ReplaceAll(line, "<token>", shellQuoteTarget(o.Token))
						line = strings.ReplaceAll(line, "<file>", shellQuoteTarget(args[4]))
						o.Record = args[4]
					}
					return runRefusalRecovery(t, f, line)
				}}
		}})
	}
	return rows
}
