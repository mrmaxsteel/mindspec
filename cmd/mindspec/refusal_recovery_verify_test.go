package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
)

func verifyRecoveryRows() []refusalRecoveryRow {
	cases := []struct {
		fn             string
		ordinal        int
		shape, message string
	}{
		{"VerifyRetallyFits", 1, "read", "verify read set differs at:"},
		{"VerifyRetallyFits", 2, "coverage", "verify returns do not cover the round findings"},
		{"verifyCloseWrites", 1, "registration", "verify close needs an intact registered panel"},
		{"verifyCloseWrites", 2, "source", "deferred finding has no pinned source verdict"},
		{"verifyCloseWrites", 3, "at", "verify receipt needs a valid at"},
	}
	var rows []refusalRecoveryRow
	for _, row := range cases {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/verify.go:%s:%d", row.fn, row.ordinal), row.message, func(t *testing.T) refusalRecoveryFixture {
			f, args := sharedRefusalBase(t, "verify-close", func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, "verify") })
			kerneltest.SetClock(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			data, err := os.ReadFile(args[4])
			f.Must(err)
			v := kernel.VerifyRecord{}
			f.Must(json.Unmarshal(data, &v))
			gate := f.Items[0] + ".review"
			originalRegistration := f.State().Records[gate].Metadata[kernel.KeyRegistration]
			originalRead := f.State().Records[args[0]].Metadata[kernel.KeyRead]
			originalVerdicts := f.State().Records[args[0]].Metadata[kernel.KeyVerifyVerdicts]
			o := kernel.SubmitOptions{Step: args[0], Token: args[2], Record: args[4]}
			var result *panel.Result
			switch row.shape {
			case "read", "coverage":
				// Close the verify through the public entry point and retain its real
				// persisted outcome, before corrupting the input guarded by this site.
				_, err := kernel.Submit(f.State(), o)
				f.Must(err)
				originalRead = f.State().Records[o.Step].Metadata[kernel.KeyRead]
				result, err = kernel.TallyPanel(f.State(), f.State().Panels[0])
				f.Must(err)
				if row.shape == "read" {
					read, _, err := kernel.Decode[map[string]string](f.State().Records[o.Step].Metadata, kernel.KeyRead)
					f.Must(err)
					read["missing-verdict.json"] = "wrong"
					f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyRead, read)))
				} else {
					result.Verdicts[0].Findings[0].SHA256 = "different"
				}
			case "registration":
				delete(f.Fake.Records[f.ID(gate)].Metadata, kernel.KeyRegistration)
			case "source", "at":
				for i := range v.Returns {
					v.Returns[i].Return = "reproduced"
				}
				v.Returns[0].Return = "deferred"
				v.Returns[0].Reason = "Track this finding"
				v.Returns[0].Target = "follow-up"
				findings, _, err := kernel.Decode[[]kernel.Finding](f.State().Records[o.Step].Metadata, kernel.KeyFindings)
				f.Must(err)
				refusalFollowUp(t, f, findings)
				o.Record = refusalExternalRecord(t, f, refusalJSON(t, v))
				if row.shape == "source" {
					delete(f.Fake.Records[f.ID(o.Step)].Metadata, kernel.KeyRead)
					delete(f.Fake.Records[f.ID(o.Step)].Metadata, kernel.KeyVerifyVerdicts)
				} else {
					closeUnreceiptedActor(t, f, o.Step)
					f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyRecord, string(refusalJSON(t, v)))))
					o.Repair = true
					o.Reason = "Recover the record"
					o.Token = ""
					kerneltest.SetClock(t, time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC))
				}
			}
			t.Cleanup(kernel.ReplaceRulesForTest(kernel.NewRegistry()))
			state := f.State()
			retrying := false
			return refusalRecoveryFixture{fixture: f, refuse: func() error {
				if retrying {
					state = refreshRefusalState(f, state)
				}
				retrying = true

				if result != nil {
					return kernel.VerifyRetallyFits(state, gate, result)
				}
				_, err := kernel.Submit(state, o)
				return err
			}, recover: func(line string) error {
				kernel.ReplaceRulesForTest(kernel.DefaultRegistry)
				switch row.shape {
				case "read", "coverage":
					const prefix = "restore the pinned panel verdicts and read set from a valid backup, then run "
					if !strings.HasPrefix(line, prefix) {
						return runRefusalRecovery(t, f, line)
					}
					f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyRead, originalRead)))
					var err error
					result, err = kernel.TallyPanel(f.State(), f.State().Panels[0])
					if err != nil {
						return err
					}
					line = strings.TrimPrefix(line, prefix)
				case "registration":
					const prefix = "restore the gate registration and panel directory from a valid backup, then run "
					if !strings.HasPrefix(line, prefix) {
						return runRefusalRecovery(t, f, line)
					}
					f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRegistration, originalRegistration)))
					line = strings.TrimPrefix(line, prefix)
				case "source":
					const prefix = "restore the pinned source verdicts and read set from a valid backup, then run "
					if !strings.HasPrefix(line, prefix) {
						return runRefusalRecovery(t, f, line)
					}
					f.Must(f.Store.WriteMetadata(o.Step, map[string]any{kernel.KeyRead: originalRead, kernel.KeyVerifyVerdicts: originalVerdicts}))
					line = strings.TrimPrefix(line, prefix)
				case "at":
					if line != "correct the system clock, then run the submit command again" {
						return runRefusalRecovery(t, f, line)
					}
					kerneltest.SetClock(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
					return executeRefusalSubmit(t, f, o)
				}
				return runRefusalRecovery(t, f, line)
			}}
		}})
	}
	return rows
}

func refusalFollowUp(t *testing.T, f *kerneltest.Fixture, findings []kernel.Finding) {
	t.Helper()
	var texts []string
	for _, finding := range findings {
		texts = append(texts, finding.Text)
	}
	data := refusalJSON(t, []map[string]any{{"id": "follow-up", "status": "open", "description": strings.Join(texts, "\n"), "dependencies": []map[string]string{{"id": f.Epic, "dependency_type": "discovered-from"}}}})
	dir := t.TempDir()
	path := filepath.Join(dir, "follow-up.json")
	f.Must(os.WriteFile(path, data, 0600))
	script := "#!/bin/sh\nset -eu\n[ \"$1\" = show ] && [ \"$2\" = follow-up ]\ncat \"$REFUSAL_FOLLOW_UP\"\n"
	f.Must(os.WriteFile(filepath.Join(dir, "bd"), []byte(script), 0700))
	t.Setenv("REFUSAL_FOLLOW_UP", path)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}
