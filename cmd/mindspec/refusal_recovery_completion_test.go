package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

func completionRecoveryRows() []refusalRecoveryRow {
	var rows []refusalRecoveryRow
	for i, shape := range []string{"reason", "item", "prior"} {
		message := map[string]string{"reason": "an override needs a non-empty reason", "item": "select a work item in this spec", "prior": "this work item already has an override reason"}[shape]
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/completion_check.go:OverrideADR:%d", i+1), message, func(t *testing.T) refusalRecoveryFixture {
			f, _ := sharedRefusalBase(t, "scope", func(t *testing.T) (*kerneltest.Fixture, []string) {
				f, step := refusalCommandFixture(t)
				return f, []string{step}
			})
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			item, reason := f.Items[0], "Accept the design"
			switch shape {
			case "reason":
				reason = ""
			case "item":
				item = f.Epic
			case "prior":
				f.Must(f.Store.WriteMetadata(item, kernel.Metadata(kernel.KeyADROverride, "Original reason")))
			}
			state := f.State()
			retrying := false
			return refusalRecoveryFixture{fixture: f, refuse: func() error {
				if retrying {
					state = refreshRefusalState(f, state)
				}
				retrying = true
				return kernel.OverrideADR(state, item, reason)
			}, recover: func(line string) error {
				const suffix = "; select a work item and rerun the override command"
				if shape == "item" && strings.HasSuffix(line, suffix) {
					if err := runRefusalRecovery(t, f, strings.TrimSuffix(line, suffix)); err != nil {
						return err
					}
					item = f.Items[0]
					return executeRecovery(t, beadOverrideADRCmd, item, "--reason", reason)
				}
				line = strings.ReplaceAll(line, "<bead-id>", f.Items[0])
				line = strings.ReplaceAll(line, "<text>", shellQuoteTarget("Accept the design"))
				if err := runRefusalRecovery(t, f, line); err != nil {
					return err
				}
				words := recoveryWords(t, strings.TrimPrefix(line, "run "))
				if len(words) == 6 && strings.Join(words[:3], " ") == "mindspec bead override-adr" {
					item, reason = words[3], words[5]
				}
				return nil
			}}
		}})
	}
	return rows
}
