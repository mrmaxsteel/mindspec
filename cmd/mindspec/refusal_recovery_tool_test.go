package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/panel"
)

func toolServerRecoveryRows() []refusalRecoveryRow {
	return []refusalRecoveryRow{{"internal/panel/toolserver.go:call:1", "tool server got no MINDSPEC_TOOL_TOKEN", func(t *testing.T) refusalRecoveryFixture {
		f, args := s135SubmitCase(t, "implement")
		rebindWrite(t, f.Root, ".mindspec/config.yaml", "panel:\n  runners:\n    - family: codex\n      kind: process\n      argv: [codex, exec]\n      prompt: stdin\n      tool_attach: codex\n")
		config.ResetCache()
		s135Runner(t, f)
		lease, _, err := kernel.CurrentLease(f.State(), f.State().Records[args[0]])
		f.Must(err)
		target := panel.ToolTarget{Kind: "step", Step: args[0], Spec: f.SpecID, Generation: lease.Generation}
		payload, err := json.Marshal(map[string]string{"step": args[0], "commit": args[len(args)-1]})
		f.Must(err)
		token := ""
		return refusalRecoveryFixture{fixture: f, refuse: func() error {
			return localToolCall(f.Root, target, token, payload)
		}, recover: func(line string) error {
			command, instruction, ok := strings.Cut(line, "; ")
			if !ok || instruction != "set MINDSPEC_TOOL_TOKEN to the submission token it prints, then start the agent with the new attach entry" {
				return fmt.Errorf("missing agent restart instruction")
			}
			words := recoveryWords(t, strings.ReplaceAll(strings.TrimPrefix(command, "run "), "<family>", "codex"))
			if len(words) < 3 || words[0] != "mindspec" || words[1] != "lease" || words[2] != target.Step {
				return fmt.Errorf("recovery must lease the bound step")
			}
			out, err := invokeRefusalCommand(t, leaseCmd, words[2:]...)
			if err != nil {
				return err
			}
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if len(lines) < 4 {
				return fmt.Errorf("lease returned no attach entry")
			}
			var entry struct{ Args []string }
			if err := json.Unmarshal([]byte(lines[3]), &entry); err != nil {
				return err
			}
			if len(entry.Args) != 5 {
				return fmt.Errorf("invalid attach arguments")
			}
			if err := json.Unmarshal([]byte(entry.Args[4]), &target); err != nil {
				return err
			}
			token = lines[2]
			if target.Generation <= lease.Generation {
				return fmt.Errorf("recovery reused the old generation")
			}
			if err := localToolCall(f.Root, target, token, payload); err != nil {
				return err
			}
			if f.State().Records[args[0]].Status != "closed" {
				return fmt.Errorf("recovery did not close the step")
			}
			return nil
		}}
	}}}
}
