package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"gopkg.in/yaml.v3"
)

func submissionTokenRecoveryRows() []refusalRecoveryRow {
	cases := []struct {
		fn             string
		ordinal        int
		shape, message string
	}{
		{"noCurrentLease", 1, "no-lease", "step has no current lease"},
		{"prepareSubmission", 1, "lease-token", "lease tokens do not authorise agent submissions"},
		{"prepareSubmission", 2, "evidence-kind", "artifact does not fit the step kind"},
		{"prepareSubmission", 3, "credential", "payload must not contain the submission credential"},
		{"prepareSubmission", 4, "target-step", "payload target differs from the step"},
		{"prepareSubmission", 5, "target-generation", "submission target is no longer current"},
		{"prepareSubmission", 6, "utf8", "record must be valid UTF-8"},
		{"prepareSubmission", 7, "payload-step", "payload step differs from the target"},
		{"prepareSubmission", 8, "no-evidence", "submit needs one record, artifact or commit"},
		{"prepareSubmission", 9, "invalid-token", "submission token is invalid or missing"},
		{"prepareSlotPublication", 1, "no-panel", "slot has no registered panel"},
		{"prepareSlotPublication", 2, "slot-target", "payload target differs from the slot"},
		{"prepareSlotPublication", 3, "runner", "slot family has no runner"},
		{"SlotLease", 1, "not-slot", "step is not a review slot"},
		{"StepToolSubmit", 1, "foreign-tool", "tool target is not an agent step"},
		{"StepToolSubmit", 2, "wrong-tool", "tool target is not an agent step"},
	}
	var rows []refusalRecoveryRow
	for _, row := range cases {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/submission_token.go:%s:%d", row.fn, row.ordinal), row.message, func(t *testing.T) refusalRecoveryFixture {
			kind := "implement"
			switch row.shape {
			case "no-evidence", "no-panel", "slot-target", "runner", "not-slot":
				kind = "review-slot"
			case "invalid-token":
				kind = "lens"
			}
			f, args := sharedRefusalBase(t, kind, func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, kind) })
			o := kernel.SubmitOptions{Step: args[0], Token: args[2]}
			switch kind {
			case "review-slot":
				o.Artifact = args[4]
			case "lens":
				o.Record = args[4]
			default:
				o.Commit = args[4]
			}
			original := o
			cleanPayload := refusalJSON(t, map[string]string{"step": o.Step, "commit": o.Commit})
			toolTarget := panel.ToolTarget{Kind: "step", Step: o.Step, Spec: f.SpecID}
			gate := f.Items[0] + ".review"
			originalRegistration := f.State().Records[gate].Metadata[kernel.KeyRegistration]
			s135Runner(t, f)
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			switch row.shape {
			case "foreign-tool":
				toolTarget.Step = "foreign"
			case "wrong-tool":
				toolTarget.Kind = "slot"
			case "not-slot":
				o.Step = f.Items[0] + ".impl.a1"
			case "no-lease":
				delete(f.Fake.Records[f.ID(o.Step)].Metadata, kernel.KeyLease)
			case "lease-token":
				o.Lease = "wrong-credential"
			case "evidence-kind":
				o.Record = refusalExternalRecord(t, f, cleanPayload)
			case "credential":
				o.Payload = []byte(`{"credential":"` + o.Token + `"}`)
			case "target-step":
				o.Target = &panel.ToolTarget{Step: "another-step"}
			case "target-generation":
				o.Target = &panel.ToolTarget{Generation: 2}
			case "utf8":
				o.Payload = []byte{0xff}
			case "payload-step":
				o.Payload = []byte(`{"step":"other","commit":""}`)
			case "no-evidence":
				o.Artifact = ""
			case "invalid-token":
				o.Token = "invalid"
			case "no-panel":
				gate := f.Items[0] + ".review"
				delete(f.Fake.Records[f.ID(gate)].Metadata, kernel.KeyRegistration)
			case "slot-target":
				o.Target = &panel.ToolTarget{Kind: "slot", Step: o.Step, Panel: "other"}
			case "runner":
				// A substitution can name a family with no configured runner.
				state := f.State()
				for _, reg := range state.Panels {
					if reg.Slug() != "review" {
						continue
					}
					path := filepath.Join(reg.Dir, "dispositions.jsonl")
					original, err := os.ReadFile(path)
					f.Must(err)
					t.Cleanup(func() { f.Must(os.WriteFile(path, original, 0600)) })
					file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
					f.Must(err)
					data, err := json.Marshal(panel.SubstitutionRecord{Record: panel.RecordSubstitution, Spec: f.SpecID, Panel: reg.Slug(), Round: 1, Slot: "R1", FromFamily: "harness", ToFamily: "unknown", Model: "test-model", CreatedAt: kernel.Now().UTC().Format(time.RFC3339)})
					f.Must(err)
					_, err = file.Write(append(data, '\n'))
					f.Must(err)
					f.Must(file.Close())
				}
			}
			state := f.State()
			retrying := false
			return refusalRecoveryFixture{fixture: f, refuse: func() error {
				if retrying {
					state = refreshRefusalState(f, state)
				}
				retrying = true

				if row.shape == "not-slot" {
					_, err := kernel.SlotLease(state, o.Step)
					return err
				}
				if row.shape == "foreign-tool" {
					_, err := kernel.StepToolSubmit(state, toolTarget, o.Token, cleanPayload)
					return err
				}
				if row.shape == "wrong-tool" {
					_, err := kernel.StepToolSubmit(state, toolTarget, o.Token, cleanPayload)
					return err
				}
				_, err := kernel.Submit(state, o)
				return err
			}, recover: func(line string) error {
				switch row.shape {
				case "evidence-kind", "target-step", "utf8", "payload-step", "no-evidence", "slot-target":
					want := map[string]string{
						"evidence-kind": "correct the evidence flags for this step, then run the submit command again",
						"target-step":   "set the payload target to the leased step, then run the submit command again",
						"utf8":          "write the record as valid UTF-8, then run the submit command again",
						"payload-step":  "set the payload step to the leased step, then run the submit command again",
						"no-evidence":   "add the verdict with --artifact, then run the submit command again",
						"slot-target":   "set the payload target to the registered slot, then run the submit command again",
					}[row.shape]
					if line != want {
						return runRefusalRecovery(t, f, line)
					}
					switch row.shape {
					case "evidence-kind":
						o.Record = ""
					case "target-step", "slot-target":
						o.Target = nil
					case "utf8", "payload-step":
						o.Payload = cleanPayload
					case "no-evidence":
						o.Artifact = original.Artifact
					}
					_, err := kernel.Submit(f.State(), o)
					return err
				case "no-panel":
					const prefix = "restore the gate registration from a valid backup, then run "
					if !strings.HasPrefix(line, prefix) {
						return runRefusalRecovery(t, f, line)
					}
					f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRegistration, originalRegistration)))
					return runRefusalRecovery(t, f, strings.TrimPrefix(line, prefix))
				case "runner":
					const prefix = "configure a runner for the slot family, then run "
					if !strings.HasPrefix(line, prefix) {
						return runRefusalRecovery(t, f, line)
					}
					// Configure the missing family without changing its published substitution.
					configPath := filepath.Join(f.Root, ".mindspec", "config.yaml")
					original, err := os.ReadFile(configPath)
					if err != nil {
						return err
					}
					cfg, err := config.Load(f.Root)
					if err != nil {
						return err
					}
					cfg.Panel.Runners = append(cfg.Panel.Runners, config.Runner{Family: "unknown", Kind: "harness"})
					data, err := yaml.Marshal(cfg)
					if err != nil {
						return err
					}
					f.Must(os.WriteFile(configPath, data, 0600))
					t.Cleanup(func() { f.Must(os.WriteFile(configPath, original, 0600)) })
					return runRefusalRecovery(t, f, strings.TrimPrefix(line, prefix))
				case "not-slot":
					const suffix = "; select a review slot and rerun the command"
					if !strings.HasSuffix(line, suffix) {
						return runRefusalRecovery(t, f, line)
					}
					if err := runRefusalRecovery(t, f, strings.TrimSuffix(line, suffix)); err != nil {
						return err
					}
					o.Step = original.Step
					_, err := kernel.SlotLease(f.State(), o.Step)
					return err
				case "foreign-tool", "wrong-tool":
					const suffix = "; set the tool target to an agent step in this spec and call the submit tool again"
					if !strings.HasSuffix(line, suffix) {
						return runRefusalRecovery(t, f, line)
					}
					if err := runRefusalRecovery(t, f, strings.TrimSuffix(line, suffix)); err != nil {
						return err
					}
					toolTarget = panel.ToolTarget{Kind: "step", Step: o.Step, Spec: f.SpecID}
					_, err := kernel.StepToolSubmit(f.State(), toolTarget, o.Token, cleanPayload)
					return err
				case "no-lease":
					if line != "mindspec lease '"+o.Step+"'" {
						t.Fatalf("wrong recovery: %s", line)
					}
					lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: o.Step}, kernel.LeaseDeps{EnsureWorktree: func(string, string, string) (string, error) { return f.Root, nil }})
					if err == nil {
						o.Token = lease.SubmissionToken
					}
					return err
				case "credential":
					if line != "remove the credential from the payload" {
						t.Fatalf("wrong recovery: %s", line)
					}
					o.Payload = cleanPayload
					_, err := kernel.Submit(f.State(), o)
					return err
				case "lease-token", "target-generation", "invalid-token":
					const prefix = "use --token - with the submission token from "
					if !strings.HasPrefix(line, prefix) {
						t.Fatalf("wrong token recovery: %s", line)
					}
					command := strings.TrimPrefix(line, prefix)
					words := recoveryWords(t, command)
					if len(words) < 3 || words[0] != "mindspec" || words[1] != "lease" {
						return fmt.Errorf("token recovery did not name a lease: %s", line)
					}
					out, err := invokeRefusalCommand(t, leaseCmd, words[2:]...)
					if err != nil {
						return err
					}
					tokens := strings.Fields(out)
					if len(tokens) != 4 {
						return fmt.Errorf("lease did not issue both tokens")
					}
					o.Token, o.Lease = tokens[3], ""
					if o.Target != nil {
						lease, _, err := kernel.Decode[kernel.LeaseRecord](f.State().Records[o.Step].Metadata, kernel.KeyLease)
						if err != nil {
							return err
						}
						o.Target.Generation = lease.Generation
					}
					return nil
				default:
					return runRefusalRecovery(t, f, line)
				}
			}}
		}})
	}
	return rows
}

func TestS135RefusalRecoveryClosedToken(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	f, args := s135SubmitCase(t, "lens")
	o := kernel.SubmitOptions{Step: args[0], Token: args[2], Record: args[4]}
	_, err := kernel.Submit(f.State(), o)
	f.Must(err)
	before := kerneltest.Snapshot(t, f)
	wrong := o
	wrong.Token = "wrong-token"
	_, err = kernel.Submit(f.State(), wrong)
	want := "recovery: use the original submission token; no command can issue a token for a closed step"
	if err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("closed token recovery: %v", err)
	}
	if before != kerneltest.Snapshot(t, f) || f.State().Records[o.Step].Status != "closed" {
		t.Fatal("wrong token changed the closed result")
	}
	// The holder's original token can retry the same result without reopening.
	_, err = kernel.Submit(f.State(), o)
	f.Must(err)
}
