package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

func leaseRecoveryRows() []refusalRecoveryRow {
	cases := []struct {
		fn             string
		ordinal        int
		shape, message string
	}{
		{"Lease", 1, "store", "operation needs a store"},
		{"Lease", 2, "epic", "epic is missing"},
		{"Lease", 3, "binding-kind", "tool binding requires a new lease"},
		{"Lease", 4, "binding-runner", "runner has no tool attachment"},
		{"Lease", 5, "closed", "step is closed:"},
		{"Lease", 6, "modes", "use one lease operation"},
		{"Lease", 7, "ttl", "pinned lease duration is invalid"},
		{"Lease", 8, "token", "lease token is not current"},
		{"Lease", 9, "adapter", "implementation lease needs a worktree adapter"},
		{"actorFailure", 1, "store", "operation needs a store"},
		{"withActorLock", 1, "write-store", "operation needs a store"},
		{"actorRecord", 1, "foreign", "foreign step:"},
		{"actorRecord", 2, "work-item", "work item is not in the approved plan:"},
		{"actorRecord", 3, "not-actor", "identity is not an actor step:"},
		{"refuseHalt", 1, "halt", "spec is halted by"},
		{"actorBlockers", 1, "held", "step is held or blocked by"},
		{"actorBlockers", 2, "blocker", "cannot read blocker missing"},
		{"actorBlockers", 3, "ancestor", "cannot read ancestor missing"},
		{"actorBlockers", 4, "decision", "answer the decision first:"},
	}
	var rows []refusalRecoveryRow
	for _, row := range cases {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/lease.go:%s:%d", row.fn, row.ordinal), row.message, func(t *testing.T) refusalRecoveryFixture {
			f, step := refusalCommandFixture(t)
			rebindWrite(t, f.Root, ".beads/config.yaml", "types.custom: gate,step\n")
			options := kernel.LeaseOptions{Step: step}
			deps := kernel.LeaseDeps{EnsureWorktree: func(string, string, string) (string, error) { return f.Root, nil }}
			if row.shape == "adapter" {
				deps = kernel.LeaseDeps{}
			}
			originalActor := f.Fake.Records[f.ID(step)]
			originalPolicy := f.Fake.Records[f.Epic].Metadata[kernel.KeyRun]
			oldExecutor := newExecutorFn
			newExecutorFn = func(string) executor.Executor {
				return &executor.MockExecutor{DispatchBeadResult: executor.WorkspaceInfo{Path: f.Root}}
			}
			t.Cleanup(func() { newExecutorFn = oldExecutor })

			switch row.shape {
			case "binding-kind":
				options.ToolBinding, options.Renew = "harness", "wrong-token"
			case "binding-runner":
				options.ToolBinding = "unknown-runner"
				options.Step = f.Items[0] + ".review.r1.lens"
				f.Create(options.Step, f.Items[0]+".review")
			case "closed":
				r := f.Fake.Records[f.ID(step)]
				r.Status = "closed"
				f.Fake.Records[r.ID] = r
			case "modes":
				options.Take = true
			case "ttl":
				policy := kernel.DefaultPolicy
				policy.LeaseTTL = "invalid"
				f.Fake.Records[f.Epic].Metadata[kernel.KeyRun] = policy
			case "token":
				options.Renew = "wrong-token"
			case "foreign":
				options.Step = "foreign"
			case "work-item":
				options.Step = f.Epic + ".999.impl.a1"
				f.Create(options.Step, f.Epic)
			case "not-actor":
				options.Step = f.Items[0] + ".review"
			case "halt":
				d := kerneltest.OpenDecision(f, f.Items[0]+".review", "reject", 1, "fix", "halt")
				kerneltest.Answer(f, d, "halt")
			case "held":
				r := f.Fake.Records[f.ID(step)]
				r.Status = "blocked"
				f.Fake.Records[r.ID] = r
			case "blocker", "ancestor":
				r := f.Fake.Records[f.ID(step)]
				if row.shape == "blocker" {
					r.Dependencies = append(r.Dependencies, kernel.Dependency{ID: "missing", Type: "blocks"})
				} else {
					r.Parent = "missing"
					r.Dependencies = nil
				}
				f.Fake.Records[r.ID] = r
			case "decision":
				gate := f.Items[0] + ".review"
				options.Step = gate + ".r2.fix"
				f.Create(options.Step, gate)
				kerneltest.OpenDecision(f, gate, "reject", 1, "fix", "halt")
			}
			state := f.State()
			switch row.shape {
			case "store", "write-store":
				state.Store = nil
			case "epic":
				state.Epic = "absent-epic"
			}
			retrying := false
			return refusalRecoveryFixture{fixture: f,
				// A halt answer is final. No command can resume work on this spec.
				repeatReason: map[string]string{"halt": "The final halt answer blocks all further leases."}[row.shape],
				refuse: func() error {
					if retrying {
						state = refreshRefusalState(f, state)
					}
					retrying = true

					if row.shape == "write-store" {
						return kernel.WithWritePlan(state, func(kernel.State) error {
							if state.Store == nil {
								t.Fatal("nil store called the write callback")
							}
							return nil
						})
					}
					_, err := kernel.Lease(state, options, deps)
					return err
				}, recover: func(line string) error {
					switch row.shape {
					case "held", "blocker", "ancestor":
						prefix := map[string]string{"held": "clear the hold or finish the named blocker, then run ", "blocker": "correct the missing blocker link or restore the blocker from a valid backup, then run ", "ancestor": "correct the missing parent link or restore the parent from a valid backup, then run "}[row.shape]
						if !strings.HasPrefix(line, prefix) {
							return fmt.Errorf("wrong blocker recovery: %s", line)
						}
						r := f.Fake.Records[f.ID(step)]
						if row.shape == "held" {
							r.Status = "open"
						} else {
							r.Dependencies, r.Parent = originalActor.Dependencies, originalActor.Parent
						}
						f.Fake.Records[r.ID] = r
						line = strings.TrimPrefix(line, prefix)
					case "decision":
						line = strings.ReplaceAll(line, "<option>", "fix")
					}
					const restore = "restore the pinned lease duration from a valid backup, then run "
					if row.shape == "ttl" && strings.HasPrefix(line, restore) {
						f.Must(f.Store.WriteMetadata(f.Epic, kernel.Metadata(kernel.KeyRun, originalPolicy)))
						line = strings.TrimPrefix(line, restore)
					}
					line = strings.ReplaceAll(line, "<text>", shellQuoteTarget("Renew the work"))
					if (row.shape == "binding-kind" || row.shape == "modes" || row.shape == "token" || row.shape == "adapter") && strings.HasPrefix(line, "mindspec lease ") {
						words := recoveryWords(t, line)
						out, err := invokeRefusalCommand(t, leaseCmd, words[2:]...)
						if err != nil {
							return err
						}
						tokens := strings.Fields(out)
						if len(tokens) != 4 {
							return fmt.Errorf("lease did not issue both tokens")
						}
						options.ToolBinding = ""
						if row.shape == "modes" {
							options.Reason = "Renew the work"
						}
						if row.shape == "binding-kind" || row.shape == "token" {
							options.Renew, options.Take, options.Reason = tokens[2], false, ""
						}
						return nil
					}
					if row.shape == "binding-runner" {
						_, command, ok := strings.Cut(line, "or run ")
						if !ok {
							t.Fatalf("missing unbound lease recovery: %s", line)
						}
						command = strings.TrimSuffix(command, " without --tool-binding")
						if err := runRefusalRecovery(t, f, command); err != nil {
							return err
						}
						options.ToolBinding = ""
						return nil
					}
					err := runRefusalRecovery(t, f, line)
					if err == nil && strings.HasSuffix(line, "; select an open actor step from the actions and rerun the command") {
						out, selectionErr := kernel.NextAction(f.State(), false)
						if selectionErr != nil {
							return selectionErr
						}
						if len(out.Actions) == 0 {
							return fmt.Errorf("recovery did not provide an open actor step")
						}
						options.Step = out.Actions[0].Step
					}
					if row.shape == "halt" {
						return expectRecoveryExit(t, "The recorded halt blocks all work. next-action must report halted.", 4, "next action: halted", err)
					}
					if err == nil && strings.HasPrefix(line, "mindspec next-action") && (row.shape == "store" || row.shape == "write-store" || row.shape == "epic") {
						state = f.State()
					}
					return err
				}}
		}})
	}
	rows = append(rows, refusalRecoveryRow{"internal/next/kernel/lease.go:actorChildren:1", "open child prevents close:", func(t *testing.T) refusalRecoveryFixture {
		f, args := s135SubmitCase(t, "lens")
		refusalReadyWork(f)
		s135Runner(t, f)
		actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
		f.Fake.Records["foreign-child"] = kernel.Record{ID: "foreign-child", Parent: f.ID(args[0]), Type: "task", Status: "open", Labels: []string{"mindspec", "spec:" + f.SpecID}, Metadata: map[string]any{}}
		return refusalRecoveryFixture{fixture: f, refuse: func() error {

			_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: args[0], Token: args[2], Record: args[4]})
			return err
		}, recover: func(line string) error {
			const prefix = "finish or close the named child, then run "
			if !strings.HasPrefix(line, prefix) {
				return runRefusalRecovery(t, f, line)
			}
			if _, err := f.Fake.Run("update", "foreign-child", "--status", "closed"); err != nil {
				return err
			}
			return runRefusalRecovery(t, f, strings.TrimPrefix(line, prefix))
		}}
	}})
	return rows
}
