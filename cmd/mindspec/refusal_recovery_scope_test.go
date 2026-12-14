package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

func scopeRecoveryRows() []refusalRecoveryRow {
	cases := []struct {
		fn             string
		ordinal        int
		shape, message string
	}{
		{"ResolveScope", 1, "branch", "select one local spec branch"},
		{"ResolveScope", 2, "target", "cannot read target absent"},
		{"ResolveScope", 3, "other", "step belongs to another spec"},
		{"ResolveScope", 4, "orphan", "target has no spec epic"},
		{"ResolveScope", 5, "ambient", "select a spec outside a spec worktree"},
		{"NoEpicFailure", 1, "epic", "no epic found for spec"},
		{"EnrolmentWitness", 1, "witness", "read panel witnesses for spec"},
	}
	var rows []refusalRecoveryRow
	for _, row := range cases {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/scope.go:%s:%d", row.fn, row.ordinal), row.message, func(t *testing.T) refusalRecoveryFixture {
			var f *kerneltest.Fixture
			if row.shape == "witness" || row.shape == "epic" {
				f, _ = refusalCommandFixture(t)
			} else {
				f, _ = sharedRefusalBase(t, "scope", func(t *testing.T) (*kerneltest.Fixture, []string) {
					f, step := refusalCommandFixture(t)
					return f, []string{step}
				})
			}
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			store := kernel.NewStore(f.Root, "", f.Fake.Run)
			store.NativeIDs = false
			spec, target := "", ""
			switch row.shape {
			case "branch":
				spec = "absent"
			case "target":
				target = "absent"
			case "other":
				spec = f.SpecID
				other := f.Fake.Records[f.Epic]
				other.ID = "foreign-1"
				other.Title = "[mindspec] [SPEC 002-y] Other"
				other.Metadata = map[string]any{"spec_id": "002-y"}
				f.Fake.Records[other.ID] = other
				target = other.ID
				actorCmdGit(t, f, "branch", "spec/002-y")
			case "orphan":
				orphan := kernel.Record{ID: "foreign-1", Type: "task", Status: "open"}
				f.Fake.Records[orphan.ID] = orphan
				target = orphan.ID
			case "ambient":
				actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/main")
			case "epic":
				delete(f.Fake.Records, f.Epic)
				refusalDraftSpec(t, f)
			case "witness":
				rebindWrite(t, f.Root, ".mindspec/specs/"+f.SpecID+"/reviews/broken/panel.json", "{")
			}
			return refusalRecoveryFixture{fixture: f, refuse: func() error {
				switch row.shape {
				case "epic":
					_, err := kernelCommandState(f.SpecID, "")
					return err
				case "witness":
					_, err := kernel.EnrolmentWitness(f.Fake.Records[f.Epic], nil, f.SpecDir)
					return err
				default:
					_, err := kernel.ResolveScope(store, f.Root, spec, target)
					return err
				}
			}, recover: func(line string) error {
				if row.shape == "epic" {
					return runDraftApprovalRecovery(t, f, line)
				}
				if strings.HasPrefix(line, "rerun with --spec ") {
					selected := f.SpecID
					if row.shape == "other" {
						selected = "002-y"
					}
					// Bind the placeholders to an existing target and a unique spec.
					spec = selected
					if row.shape != "other" {
						target = ""
						if row.shape == "orphan" {
							target = f.Items[0] + ".impl.a1"
						}
					}
					store = kernel.NewStore(f.Root, "", f.Fake.Run)
					if row.shape == "other" {
						_, err := kernel.ResolveScope(kernel.NewStore(f.Root, "", f.Fake.Run), f.Root, selected, target)
						return err
					}
					_, err := kernel.ResolveScope(kernel.NewStore(f.Root, "", f.Fake.Run), f.Root, selected, target)
					return err
				}
				if row.shape == "witness" {
					if line != "repair the named panel.json file, then rerun the command" {
						return fmt.Errorf("wrong witness recovery: %s", line)
					}
					if err := os.Rename(filepath.Join(f.SpecDir, "reviews", "broken"), filepath.Join(t.TempDir(), "quarantine")); err != nil {
						return err
					}
					_, err := kernel.EnrolmentWitness(f.Fake.Records[f.Epic], nil, f.SpecDir)
					return err
				}
				return runRefusalRecovery(t, f, line)
			}}
		}})
	}
	return rows
}
