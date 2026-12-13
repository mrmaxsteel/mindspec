package main

import (
	"fmt"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

func resumeRecoveryRows() []refusalRecoveryRow {
	cases := []struct {
		fn             string
		ordinal        int
		shape, message string
	}{
		{"resumeSubmission", 1, "target", "pending submission has another target"},
		{"resumeSubmission", 2, "identity", "submission differs from the pending result"},
		{"validatePendingWrites", 1, "incomplete", "pending submission is incomplete"},
		{"validatePendingWrites", 2, "receipt", "pending submission has no final receipt"},
	}
	var rows []refusalRecoveryRow
	for _, row := range cases {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/submit_resume.go:%s:%d", row.fn, row.ordinal), row.message, func(t *testing.T) refusalRecoveryFixture {
			f, args := sharedRefusalBase(t, "lens", func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, "lens") })
			o := kernel.SubmitOptions{Step: args[0], Token: args[2], Record: args[4]}
			primary := o.Step
			if row.shape == "target" {
				primary = "other"
			}
			write := map[string]any{"key": primary, "kind": "metadata", "receipt": true, "metadata": kernel.Metadata(kernel.KeyClose, kernel.Receipt{Kind: "passed"})}
			pending := map[string]any{"identity": "another-identity", "primary": primary, "generation": 1, "writes": []any{write}}
			switch row.shape {
			case "incomplete":
				pending["writes"] = []any{}
			case "receipt":
				write["receipt"] = false
			}
			f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyPending, pending)))
			state := f.State()
			retrying := false
			return refusalRecoveryFixture{fixture: f, refuse: func() error {
				if retrying {
					state = refreshRefusalState(f, state)
				}
				retrying = true
				_, err := kernel.Submit(state, o)
				return err
			}, recover: func(line string) error { return renewRefusalSubmission(t, f, line, &o) }}
		}})
	}
	return rows
}
