package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

func recordSubmitRecoveryRows() []refusalRecoveryRow {
	cases := []struct {
		fn             string
		ordinal        int
		shape, message string
	}{
		{"strictRecord", 1, "trailing", "invalid record: expected one JSON value"},
		{"readCheckedRecord", 1, "identity", "record changed after its path was checked"},
		{"readRecordBytes", 1, "file-utf8", "record must be valid UTF-8"},
		{"recordBytes", 1, "record-absent", "mindspec_record is absent or invalid"},
		{"checkLens", 1, "lens-shape", "lens record needs its step and lenses"},
		{"checkLens", 2, "lens-slots", "missing slot R2"},
		{"checkVerify", 1, "verify-shape", "verify record needs its step, subject and returns"},
		{"checkVerify", 2, "verify-findings", "verify step has no mindspec_findings"},
		{"checkVerify", 3, "verify-identity", "verify return needs a finding identity"},
		{"checkVerify", 4, "verify-unknown", "verify record has an unknown or repeated finding"},
		{"checkVerify", 5, "verify-ground", "refuted finding needs a valid ground"},
		{"checkVerify", 6, "verify-ac", "out_of_acceptance_scope needs ac"},
		{"checkVerify", 7, "verify-proof", "refuted finding needs reason and resolving evidence"},
		{"checkVerify", 8, "verify-veto", "a veto cannot be deferred"},
		{"checkVerify", 9, "verify-defer", "deferred finding needs reason and target"},
		{"checkVerify", 10, "verify-return", "verify return must be reproduced, refuted or deferred"},
		{"checkVerify", 11, "verify-missing", "verify record is missing finding"},
		{"recordCloseWrites", 1, "pin-conflict", "mindspec_closing has a conflict"},
		{"recordCloseWrites", 2, "hook-kind", "record close hook must return metadata or panel writes"},
		{"recordCloseWrites", 3, "pin-differs", "mindspec_closing differs from this submission"},
		{"checkClosingConflict", 1, "step-absent", "mindspec_closing step is absent"},
		{"checkClosingConflict", 2, "closing-conflict", "mindspec_closing has a conflict"},
	}
	var rows []refusalRecoveryRow
	for _, row := range cases {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/record_submit.go:%s:%d", row.fn, row.ordinal), row.message, func(t *testing.T) refusalRecoveryFixture {
			kind := "lens"
			if strings.HasPrefix(row.shape, "verify-") || strings.HasPrefix(row.shape, "pin-") || row.shape == "step-absent" || row.shape == "closing-conflict" {
				kind = "verify"
			}
			f, args := sharedRefusalBase(t, kind, func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, kind) })
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			data, err := os.ReadFile(args[4])
			f.Must(err)
			original := append([]byte(nil), data...)
			originalFindings := f.State().Records[args[0]].Metadata[kernel.KeyFindings]
			var restoreHook func()
			o := kernel.SubmitOptions{Step: args[0], Token: args[2]}
			var v kernel.VerifyRecord
			if kind == "verify" {
				f.Must(json.Unmarshal(data, &v))
			}
			switch row.shape {
			case "trailing":
				data = append(data, []byte(" {}")...)
			case "file-utf8":
				data = []byte{0xff}
			case "lens-shape":
				data = []byte(`{"step":"other","lenses":[]}`)
			case "lens-slots":
				var lens kernel.LensRecord
				f.Must(json.Unmarshal(data, &lens))
				lens.Lenses = lens.Lenses[:1]
				data = refusalJSON(t, lens)
			case "verify-shape":
				v.Step = "other"
			case "verify-findings":
				delete(f.Fake.Records[f.ID(o.Step)].Metadata, kernel.KeyFindings)
			case "verify-identity":
				v.Returns[0].Slot = ""
			case "verify-unknown":
				v.Returns[0].FindingSHA256 = "unknown"
			case "verify-ground":
				v.Returns[0].Return = "refuted"
				v.Returns[0].Ground = "unknown"
			case "verify-ac":
				v.Returns[0].Return = "refuted"
				v.Returns[0].Ground = "out_of_acceptance_scope"
				v.Returns[0].AC = "AC-999"
			case "verify-proof":
				v.Returns[0].Return = "refuted"
				v.Returns[0].Ground = "disproven"
				v.Returns[0].Reason = ""
			case "verify-veto":
				findings, _, err := kernel.Decode[[]kernel.Finding](f.Fake.Records[f.ID(o.Step)].Metadata, kernel.KeyFindings)
				f.Must(err)
				findings[0].Finding = "veto"
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyFindings, findings)))
				v.Returns[0].Finding = "veto"
				v.Returns[0].Return = "deferred"
			case "verify-defer":
				v.Returns[0].Return = "deferred"
				v.Returns[0].Reason = ""
				v.Returns[0].Target = ""
			case "verify-return":
				v.Returns[0].Return = "unknown"
			case "verify-missing":
				v.Returns = v.Returns[:1]
			case "pin-conflict":
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyClosing, kernel.Closing{Generation: 1, At: kernel.Now(), Conflict: &kernel.ClosingIdentity{Generation: 2}})))
			case "pin-differs":
				f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyClosing, kernel.Closing{Generation: 1, At: kernel.Now(), RecordSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("different")))})))
			case "hook-kind":
				restoreHook = kernel.ReplaceCloseWriteHookForTest("lens", func(kernel.State, kernel.Record, kernel.Receipt) ([]kernel.Write, error) {
					return []kernel.Write{{Kind: "status", ID: o.Step}}, nil
				})
				t.Cleanup(restoreHook)
			case "step-absent", "closing-conflict":
				injected := false
				o.BeforeClose = func(s kernel.State, _ kernel.Receipt) error {
					if row.shape == "closing-conflict" {
						if injected {
							return nil
						}
						injected = true
					}
					if row.shape == "step-absent" {
						r := s.Records[o.Step]
						r.Metadata = maps.Clone(r.Metadata)
						r.Metadata[kernel.KeyID] = "another-step"
						s.Store.Remember(r)
						return nil
					}
					return s.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyClosing, kernel.Closing{Generation: 1, At: kernel.Now(), Conflict: &kernel.ClosingIdentity{Generation: 2}}))
				}
			}
			if kind == "verify" {
				data = refusalJSON(t, v)
			}
			path, err := f.RecordFile(data)
			f.Must(err)
			o.Record = path
			if row.shape == "identity" {
				refusalSwapRecordOnce(t, path)
			}
			r := f.Fake.Records[f.ID(o.Step)]
			if row.shape == "record-absent" {
				delete(r.Metadata, kernel.KeyRecord)
			}
			state := f.State()
			retrying := false
			return refusalRecoveryFixture{fixture: f,
				refuse: func() error {
					if retrying {
						state = refreshRefusalState(f, state)
					}
					retrying = true

					if strings.HasPrefix(row.shape, "record-") {
						r = state.Records[o.Step]
						_, err := kernel.ReceiptBytes(r, kernel.Receipt{RecordSHA256: refusalDigest(original)})
						return err
					}
					_, err := kernel.Submit(state, o)
					return err
				}, recover: func(line string) error {
					const correction = "correct the record, then run "
					if strings.HasPrefix(line, correction) {
						// Bind the corrected record named by the recovery to valid
						// fixture input. Keep all store and Git changes from the refusal.
						corrected := args[4]
						if row.shape == "verify-veto" {
							v.Returns[0].Return = "reproduced"
							corrected = refusalExternalRecord(t, f, refusalJSON(t, v))
						}
						line = strings.TrimPrefix(line, correction)
						line = strings.ReplaceAll(line, "<step>", shellQuoteTarget(o.Step))
						line = strings.ReplaceAll(line, "<token>", shellQuoteTarget(o.Token))
						line = strings.ReplaceAll(line, "<file>", shellQuoteTarget(corrected))
						o.Record = corrected
						return runRefusalRecovery(t, f, line)
					}
					switch row.shape {
					case "record-absent", "verify-findings":
						key := kernel.KeyRecord
						backup := any(string(original))
						if row.shape == "verify-findings" {
							key, backup = kernel.KeyFindings, originalFindings
						}
						prefix := "restore " + key + " from a valid backup, then run "
						if !strings.HasPrefix(line, prefix) {
							return runRefusalRecovery(t, f, line)
						}
						f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(key, backup)))
						return runRefusalRecovery(t, f, strings.TrimPrefix(line, prefix))
					case "pin-conflict", "pin-differs", "closing-conflict":
						return runRefusalRecovery(t, f, line)
					case "hook-kind":
						if line != "correct the record close hook, then run the submit command again" {
							return runRefusalRecovery(t, f, line)
						}
						restoreHook()
						return executeRefusalSubmit(t, f, o)
					case "step-absent":
						if line != "restore the step from a valid backup, then run the submit command again" {
							return runRefusalRecovery(t, f, line)
						}
						// The fixture's BeforeClose adapter made the cached step unreadable.
						// Restoring access removes that fault; the durable step is intact.
						o.BeforeClose = nil
						return executeRefusalSubmit(t, f, o)
					case "identity":
						if line != "rerun the submit with a record file that is not being changed" {
							t.Fatalf("wrong recovery: %s", line)
						}
						_, err := kernel.Submit(f.State(), o)
						return err
					case "lens-slots":
						if !strings.HasPrefix(line, "in the lens record, give one non-empty lens") {
							t.Fatalf("wrong recovery: %s", line)
						}
						f.Must(os.WriteFile(path, original, 0600))
						_, err := kernel.Submit(f.State(), o)
						return err
					case "verify-ground":
						if !strings.HasPrefix(line, "set ground of the refuted return to ") {
							t.Fatalf("wrong recovery: %s", line)
						}
						v.Returns[0].Ground = "disproven"
						v.Returns[0].Reason = "The evidence disproves the finding"
						v.Returns[0].Evidence = "https://example.invalid/proof"
						f.Must(os.WriteFile(path, refusalJSON(t, v), 0600))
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

func refusalJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Replace the external record once between its path check and open. Both
// inodes hold valid bytes, so the named retry can succeed after the tool fault.
func refusalSwapRecordOnce(t *testing.T, path string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := `#!/bin/sh
set -eu
if [ "$1" = worktree ] && [ "$2" = list ] && [ ! -e "$REFUSAL_RECORD.checked" ]; then
 cp "$REFUSAL_RECORD" "$REFUSAL_RECORD.swap"
 mv "$REFUSAL_RECORD" "$REFUSAL_RECORD.checked"
 mv "$REFUSAL_RECORD.swap" "$REFUSAL_RECORD"
fi
exec "$REFUSAL_GIT" "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REFUSAL_GIT", git)
	t.Setenv("REFUSAL_RECORD", path)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}
