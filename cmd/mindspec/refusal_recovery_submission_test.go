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
			var f *kerneltest.Fixture
			var o kernel.SubmitOptions
			var cleanPayload []byte
			slot := row.shape == "no-evidence" || row.shape == "no-panel" || row.shape == "slot-target" || row.shape == "runner"
			if slot || row.shape == "invalid-token" || row.shape == "credential" {
				kind := "review-slot"
				if !slot {
					kind = "lens"
				}
				if row.shape == "credential" {
					kind = "implement"
				}
				var args []string
				f, args = sharedRefusalBase(t, kind, func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, kind) })
				o = kernel.SubmitOptions{Step: args[0], Token: args[2]}
				if slot {
					o.Artifact = args[4]
				} else if row.shape == "credential" {
					cleanPayload = refusalJSON(t, map[string]string{"step": o.Step, "commit": args[4]})
				} else {
					o.Record = args[4]
				}
				s135Runner(t, f)
				actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			} else {
				var step string
				var seed []string
				f, seed = sharedRefusalBase(t, "actor", func(t *testing.T) (*kerneltest.Fixture, []string) {
					f, step := actorCmdFixture(t)
					return f, []string{step}
				})
				step = seed[0]
				withTestChdir(t, f.Root)
				s135Runner(t, f)
				o = kernel.SubmitOptions{Step: step, Token: "submission-secret"}
				f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeyLease, kernel.LeaseRecord{Generation: 1, TokenHash: "sha256:lease", Expires: kernel.Now().Add(time.Hour)})))
			}
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			switch row.shape {
			case "no-lease":
				delete(f.Fake.Records[f.ID(o.Step)].Metadata, kernel.KeyLease)
			case "lease-token":
				o.Lease = "wrong-credential"
			case "evidence-kind":
				o.Record = "wrong-kind.json"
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
					_, err := kernel.StepToolSubmit(state, panel.ToolTarget{Kind: "step", Step: "foreign"}, "", nil)
					return err
				}
				if row.shape == "wrong-tool" {
					_, err := kernel.StepToolSubmit(state, panel.ToolTarget{Kind: "slot", Step: o.Step}, "", nil)
					return err
				}
				_, err := kernel.Submit(state, o)
				return err
			}, recover: func(line string) error {
				switch row.shape {
				case "no-lease":
					if line != "mindspec lease '"+o.Step+"'" {
						t.Fatalf("wrong recovery: %s", line)
					}
					_, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: o.Step}, kernel.LeaseDeps{EnsureWorktree: func(string, string, string) (string, error) { return f.Root, nil }})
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
