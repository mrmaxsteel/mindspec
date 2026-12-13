package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
)

func kernelStateRecoveryRows() []refusalRecoveryRow {
	var rows []refusalRecoveryRow
	for i, shape := range []string{"witness", "panel", "ledger"} {
		message := map[string]string{"witness": "read panel witnesses in", "panel": "read panel in", "ledger": "read panel ledger in"}[shape]
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/state.go:ReadState:%d", i+1), message, func(t *testing.T) refusalRecoveryFixture {
			f, _ := refusalCommandFixture(t)
			switch shape {
			case "witness":
				rebindWrite(t, f.Root, ".mindspec/specs/"+f.SpecID+"/reviews/broken/panel.json", "{")
			case "panel":
				// A separate valid witness makes panel parsing, rather than enrolment
				// discovery, own the malformed registration's refusal.
				rebindWrite(t, f.Root, ".mindspec/specs/"+f.SpecID+"/witness/panel.json", `{"orchestrated":true}`)
				rebindWrite(t, f.Root, ".mindspec/specs/"+f.SpecID+"/reviews/broken/panel.json", "{")
			case "ledger":
				rebindWrite(t, f.Root, ".mindspec/specs/"+f.SpecID+"/reviews/broken/dispositions.jsonl", "{\n")
			}
			return refusalRecoveryFixture{f, func() error {
				f.Store.ResetIndex()
				_, err := kernel.ReadState(f.Store, f.SpecID, f.SpecDir)
				return err
			}, func(line string) error {
				line, _, _ = strings.Cut(line, ";")
				return runRefusalRecovery(t, f, line)
			}}
		}})
	}
	return rows
}
