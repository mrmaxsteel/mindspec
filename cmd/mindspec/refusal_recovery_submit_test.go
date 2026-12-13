package main

import (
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

func submitRecoveryRows() []refusalRecoveryRow {
	cases := []struct {
		fn             string
		ordinal        int
		shape, message string
	}{
		{"submitOnce", 1, "answer-evidence", "submit needs one evidence flag"},
		{"submitOnce", 2, "store", "operation needs a store"},
		{"submitOnce", 3, "slot-repair-record", "slot has no mindspec_record"},
		{"submitOnce", 4, "repair-record", "repair --record differs from mindspec_record"},
		{"submitOnce", 5, "repair-artifact", "repair --artifact differs from mindspec_record"},
		{"submitOnce", 6, "repair-pin", "repair record differs from mindspec_closing"},
		{"submitOnce", 7, "evidence-count", "submit needs one record, artifact or commit"},
		{"submitOnce", 8, "slot-kind", "artifact does not fit the step kind"},
		{"submitOnce", 9, "evidence-kind", "artifact does not fit the step kind"},
		{"submitOnce", 10, "superseded", "step was superseded by a new subject or round"},
		{"submitOnce", 11, "different-result", "step already has a different result"},
		{"submitOnce", 12, "expired", "lease has expired"},
		{"resolveArtifact", 1, "short-commit", "submit needs a full commit object id"},
		{"resolveArtifact", 2, "empty-tree", "commit needs a durable artifact blob"},
		{"commitPast", 1, "same-base", "commit is not past the claim base or round subject"},
		{"commitPast", 2, "unrelated", "commit is not past the claim base or round subject"},
		{"commitPast", 3, "other-branch", "commit must be on bead/"},
		{"activeActorRound", 1, "no-gate", "gate is absent"},
		{"activeActorRound", 2, "round-stale", "step subject or round is stale"},
		{"activeActorRound", 3, "subject-stale", "step subject is stale"},
		{"activeActorRound", 4, "lens-attempt", "step is not the current round attempt"},
		{"activeActorRound", 5, "fix-attempt", "step is not the current round attempt"},
		{"checkFix", 1, "panel-only", "fix commit must change a path outside panel directories"},
		{"checkVerdict", 1, "verdict-subject", "verdict slot, round or subject does not match the step"},
		{"checkVerdict", 2, "unlisted-slot", "slot is not in the active gate round"},
		{"answerLocked", 1, "different-answer", "decision already has a different answer"},
		{"answerLocked", 2, "closed-answer", "decision is closed without an answer"},
		{"answerLocked", 3, "bad-answer", "answer must be a listed decision option"},
		{"checkRepairFlags", 1, "repair-reason", "submit --repair requires --reason"},
		{"checkRepairFlags", 2, "repair-lease", "submit --repair requires --reason"},
		{"checkRepairFlags", 3, "stray-reason", "submit --repair requires --reason"},
	}
	var rows []refusalRecoveryRow
	for _, row := range cases {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/submit.go:%s:%d", row.fn, row.ordinal), row.message, func(t *testing.T) refusalRecoveryFixture {
			kind := "lens"
			switch row.shape {
			case "evidence-count", "evidence-kind", "short-commit", "empty-tree", "same-base", "unrelated", "other-branch":
				kind = "implement"
			case "slot-repair-record", "repair-artifact", "slot-kind", "unlisted-slot", "verdict-subject":
				kind = "review-slot"
			case "fix-attempt", "panel-only":
				kind = "fix"
			case "repair-pin":
				kind = "verify"
			case "different-answer", "closed-answer", "bad-answer":
				kind = "decision"
			}
			f, args := sharedRefusalBase(t, kind, func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, kind) })
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			o := kernel.SubmitOptions{Step: args[0]}
			if kind == "decision" {
				o.Answer = args[2]
			} else {
				o.Token = args[2]
				switch kind {
				case "implement", "fix":
					o.Commit = args[4]
				case "review-slot":
					o.Artifact = args[4]
				default:
					o.Record = args[4]
				}
			}
			original := o
			gate := f.Items[0] + ".review"
			originalGate := f.Fake.Records[f.ID(gate)]
			originalSubject := f.State().Records[o.Step].Metadata[kernel.KeySubject]
			switch row.shape {
			case "answer-evidence":
				o.Answer = "fix"
			case "slot-repair-record":
				closeUnreceiptedActor(t, f, o.Step)
				o.Repair = true
				o.Reason = "Recover the record"
				o.Artifact = ""
				data, err := os.ReadFile(args[4])
				f.Must(err)
				o.Record = refusalExternalRecord(t, f, data)
			case "repair-record", "repair-pin":
				data, err := os.ReadFile(o.Record)
				f.Must(err)
				closeUnreceiptedActor(t, f, o.Step)
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyRecord, string(data))))
				o.Repair = true
				o.Reason = "Recover the record"
				if row.shape == "repair-record" {
					o.Record = refusalExternalRecord(t, f, append(data, ' '))
				} else {
					o.Record = ""
					f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyClosing, kernel.Closing{Generation: 1, RecordSHA256: "other", At: kernel.Now()})))
				}
			case "repair-artifact":
				data, err := os.ReadFile(o.Artifact)
				f.Must(err)
				stored, _, err := panel.NormaliseVerdict(data, func(short string) (string, error) { return actorCmdGit(t, f, "rev-parse", short+"^{commit}"), nil })
				f.Must(err)
				closeUnreceiptedActor(t, f, o.Step)
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyRecord, string(stored)+" ")))
				o.Repair = true
				o.Reason = "Recover the verdict"
			case "evidence-count":
				o.Commit = ""
			case "evidence-kind":
				o.Commit = ""
				o.Artifact = "proof.txt"
			case "slot-kind":
				data, err := os.ReadFile(o.Artifact)
				f.Must(err)
				stored, _, err := panel.NormaliseVerdict(data, func(short string) (string, error) { return actorCmdGit(t, f, "rev-parse", short+"^{commit}"), nil })
				f.Must(err)
				closeUnreceiptedActor(t, f, o.Step)
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyRecord, string(stored))))
				o.Repair = true
				o.Reason = "Recover the verdict"
				o.Commit = actorCmdGit(t, f, "rev-parse", "HEAD")
				o.Artifact = ""
			case "superseded", "different-result":
				_, err := kernel.Submit(f.State(), o)
				f.Must(err)
				data, err := os.ReadFile(o.Record)
				f.Must(err)
				o.Record = refusalExternalRecord(t, f, append(data, ' '))
				if row.shape == "superseded" {
					r := f.Fake.Records[f.ID(o.Step)]
					receipt, _, err := kernel.Decode[kernel.Receipt](r.Metadata, kernel.KeyClose)
					f.Must(err)
					receipt.Kind = "superseded"
					f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyClose, receipt)))
				}
			case "expired":
				r := f.Fake.Records[f.ID(o.Step)]
				lease, _, err := kernel.Decode[kernel.LeaseRecord](r.Metadata, kernel.KeyLease)
				f.Must(err)
				lease.Expires = kernel.Now().Add(-time.Hour)
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyLease, lease)))
			case "short-commit":
				o.Commit = "abc"
			case "empty-tree":
				tree := actorCmdGit(t, f, "mktree")
				o.Commit = actorCmdGit(t, f, "-c", "user.name=Refusal Test", "-c", "user.email=refusal@example.invalid", "commit-tree", tree, "-m", "empty evidence")
			case "same-base":
				lease, _, err := kernel.Decode[kernel.LeaseRecord](f.Fake.Records[f.ID(o.Step)].Metadata, kernel.KeyLease)
				f.Must(err)
				o.Commit = lease.ClaimBase
			case "unrelated":
				tree := actorCmdGit(t, f, "rev-parse", o.Commit+"^{tree}")
				o.Commit = actorCmdGit(t, f, "-c", "user.name=Refusal Test", "-c", "user.email=refusal@example.invalid", "commit-tree", tree, "-m", "unrelated evidence")
			case "other-branch":
				lease, _, err := kernel.Decode[kernel.LeaseRecord](f.Fake.Records[f.ID(o.Step)].Metadata, kernel.KeyLease)
				f.Must(err)
				actorCmdGit(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], lease.ClaimBase)
				t.Cleanup(func() { actorCmdGit(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], original.Commit) })
			case "no-gate":
				delete(f.Fake.Records, f.ID(gate))
			case "round-stale", "lens-attempt", "unlisted-slot":
				round, _, err := kernel.Decode[kernel.GateRound](f.Fake.Records[f.ID(gate)].Metadata, kernel.KeyRound)
				f.Must(err)
				switch row.shape {
				case "round-stale":
					round.Round++
				case "lens-attempt":
					round.Lens = "other"
				case "unlisted-slot":
					round.Slots = []string{gate + ".r1.R2"}
				}
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, round)))
			case "verdict-subject":
				old := actorCmdGit(t, f, "rev-parse", "HEAD")
				tree := actorCmdGit(t, f, "rev-parse", old+"^{tree}")
				head := actorCmdGit(t, f, "-c", "user.name=Refusal Test", "-c", "user.email=refusal@example.invalid", "commit-tree", tree, "-p", old, "-m", "another subject")
				round, _, err := kernel.Decode[kernel.GateRound](f.Fake.Records[f.ID(gate)].Metadata, kernel.KeyRound)
				f.Must(err)
				round.Subject = head
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, round)))
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: head})))
			case "subject-stale":
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: "other"})))
			case "fix-attempt":
				f.Create(o.Step+".a2", gate)
			case "panel-only":
				subject, _, err := kernel.Decode[kernel.Subject](f.Fake.Records[f.ID(o.Step)].Metadata, kernel.KeySubject)
				f.Must(err)
				actorCmdGit(t, f, "checkout", "--detach", subject.Commit)
				actorCmdGit(t, f, "read-tree", "--reset", "-u", subject.Commit)
				path := filepath.Join(".mindspec", "specs", f.SpecID, "reviews", "review", "only.txt")
				rebindWrite(t, f.Root, path, "panel evidence\n")
				actorCmdGit(t, f, "add", "--", path)
				actorCmdGit(t, f, "-c", "user.name=Refusal Test", "-c", "user.email=refusal@example.invalid", "commit", "-qm", "panel evidence")
				o.Commit = actorCmdGit(t, f, "rev-parse", "HEAD")
				actorCmdGit(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], o.Commit)
			case "different-answer":
				_, err := kernel.Answer(f.State(), o.Step, "fix")
				f.Must(err)
				o.Answer = "halt"
			case "closed-answer":
				r := f.Fake.Records[f.ID(o.Step)]
				r.Status = "closed"
				f.Fake.Records[r.ID] = r
			case "bad-answer":
				o.Answer = "unknown"
			case "repair-reason":
				data, err := os.ReadFile(o.Record)
				f.Must(err)
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyRecord, string(data))))
				closeUnreceiptedActor(t, f, o.Step)
				o.Repair = true
			case "repair-lease":
				data, err := os.ReadFile(o.Record)
				f.Must(err)
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyRecord, string(data))))
				closeUnreceiptedActor(t, f, o.Step)
				o.Repair = true
				o.Reason = "Recover"
				o.Lease = "unused"
			case "stray-reason":
				o.Reason = "Recover"
			}
			isolatedRules := row.shape == "no-gate" || row.shape == "lens-attempt" || row.shape == "panel-only" || row.shape == "verdict-subject"
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			state := f.State()
			if row.shape == "store" {
				state.Store = nil
			}
			retrying := false
			return refusalRecoveryFixture{fixture: f,
				repeatReason: map[string]string{
					"repair-pin":    "The closed record conflicts with its immutable closing pin. A retry cannot repair the original attempt.",
					"superseded":    "The receipt permanently retired this attempt. Only the current attempt can accept new evidence.",
					"fix-attempt":   "A newer fix attempt exists. The original attempt cannot accept a new result.",
					"closed-answer": "This decision is already closed without an answer. No supported command can reopen it or invent its lost answer.",
				}[row.shape],
				refuse: func() error {
					if retrying {
						state = refreshRefusalState(f, state)
					}
					retrying = true

					if isolatedRules {
						restore := kernel.ReplaceRulesForTest(kernel.NewRegistry())
						defer restore()
					}
					_, err := kernel.Submit(state, o)
					return err
				}, recover: func(line string) error {
					switch row.shape {
					case "repair-pin", "fix-attempt":
						return permanentRefusalRecovery(t, f, line, "mindspec next-action --apply", o.Step)
					case "superseded", "closed-answer":
						return permanentRefusalRecovery(t, f, line, "mindspec next-action", o.Step)
					case "round-stale", "subject-stale", "lens-attempt":
						return runRefusalRecovery(t, f, line)
					case "verdict-subject", "unlisted-slot":
						prefix := "restore the gate round slot list from a valid backup, then run "
						if row.shape == "verdict-subject" {
							prefix = "restore the slot subject and gate round from a valid backup, then run "
						}
						if !strings.HasPrefix(line, prefix) {
							return runRefusalRecovery(t, f, line)
						}
						f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, originalGate.Metadata[kernel.KeyRound])))
						if row.shape == "verdict-subject" {
							f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeySubject, originalSubject)))
						}
						return runRefusalRecovery(t, f, strings.TrimPrefix(line, prefix))
					case "store":
						if err := runRefusalRecovery(t, f, line); err != nil {
							return err
						}
						if line == "mindspec next-action" {
							state = f.State()
						}
						return nil
					case "no-gate":
						const prefix = "restore the parent gate from a valid backup, then run "
						if !strings.HasPrefix(line, prefix) {
							return runRefusalRecovery(t, f, line)
						}
						f.Fake.Records[originalGate.ID] = originalGate
						return runRefusalRecovery(t, f, strings.TrimPrefix(line, prefix))
					case "expired":
						if line != "mindspec lease "+shellQuoteTarget(o.Step) {
							return runRefusalRecovery(t, f, line)
						}
						out, err := invokeRefusalCommand(t, leaseCmd, o.Step)
						if err != nil {
							return err
						}
						tokens := strings.Fields(out)
						if len(tokens) != 4 {
							return fmt.Errorf("lease did not issue both tokens")
						}
						o.Token = tokens[3]
						return nil
					case "answer-evidence", "slot-repair-record", "repair-record", "repair-artifact", "evidence-count", "slot-kind", "evidence-kind", "different-result", "short-commit", "empty-tree", "same-base", "unrelated", "other-branch", "panel-only", "different-answer", "bad-answer":
						want := map[string]string{
							"answer-evidence":    "remove the extra evidence flags, then run the submit command again",
							"slot-repair-record": "replace --record with --artifact and the slot verdict file, then run the repair command again",
							"repair-record":      "omit --record to use the stored record, then run the repair command again",
							"repair-artifact":    "omit --artifact to use the stored verdict, then run the repair command again",
							"evidence-count":     "supply one --record, --artifact or --commit for this step kind, then run the submit command again",
							"slot-kind":          "correct the evidence flags for this step, then run the submit command again",
							"evidence-kind":      "correct the evidence flags for this step, then run the submit command again",
							"different-result":   "use the original evidence and token, then run the submit command again",
							"short-commit":       "set --commit to a full commit object id, then run the submit command again",
							"empty-tree":         "set --commit to a commit with a file, then run the submit command again",
							"same-base":          "commit the change after the claim base or round subject, then run the submit command with --commit and the new commit",
							"unrelated":          "commit the change after the claim base or round subject, then run the submit command with --commit and the new commit",
							"other-branch":       "commit the change on bead/" + f.Items[0] + ", then run the submit command with --commit and the new commit",
							"panel-only":         "commit the fix outside panel directories, then run the submit command with --commit and the new commit",
							"verdict-subject":    "correct the verdict slot, round and subject, then run the submit command again",
							"different-answer":   "use the stored answer, then run the submit command again",
							"bad-answer":         "set --answer to a listed option, then run the submit command again",
						}[row.shape]
						if line != want {
							return runRefusalRecovery(t, f, line)
						}
						switch row.shape {
						case "repair-record":
							o.Record = ""
						case "repair-artifact":
							o.Artifact = ""
						case "slot-repair-record":
							o.Record, o.Artifact = "", original.Artifact
						case "slot-kind":
							o.Commit = ""
							o.Artifact = original.Artifact
						case "other-branch":
							actorCmdGit(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], original.Commit)
						case "panel-only":
							// Make a real fix commit after the reviewed subject on the work branch.
							rebindWrite(t, f.Root, "proof.txt", "corrected fix\n")
							actorCmdGit(t, f, "add", "proof.txt")
							actorCmdGit(t, f, "-c", "user.name=Refusal Test", "-c", "user.email=refusal@example.invalid", "commit", "-qm", "corrected fix")
							o.Commit = actorCmdGit(t, f, "rev-parse", "HEAD")
							actorCmdGit(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], o.Commit)
						case "different-answer":
							o.Answer = "fix"
						default:
							o = original
						}
						return executeRefusalSubmit(t, f, o)
					case "repair-reason", "repair-lease", "stray-reason":
						if !strings.Contains(line, "then run") {
							t.Fatalf("wrong recovery: %s", line)
						}
						next := o
						switch row.shape {
						case "repair-reason":
							next.Reason = "Recover"
						case "repair-lease":
							next.Lease = ""
						case "stray-reason":
							next.Reason = ""
						}
						o = next
						_, err := kernel.Submit(f.State(), o)
						return err
					default:
						return runRefusalRecovery(t, f, line)
					}
				}}
		}})
	}
	return rows
}
func closeUnreceiptedActor(t *testing.T, f *kerneltest.Fixture, step string) {
	t.Helper()
	r := f.Fake.Records[f.ID(step)]
	r.Status = "closed"
	delete(r.Metadata, kernel.KeyClose)
	f.Fake.Records[r.ID] = r
}
func refusalExternalRecord(t *testing.T, f *kerneltest.Fixture, data []byte) string {
	t.Helper()
	path, err := f.RecordFile(data)
	f.Must(err)
	return path
}
