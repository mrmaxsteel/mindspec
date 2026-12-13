package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
)

func briefRecoveryRows() []refusalRecoveryRow {
	cases := []struct {
		fn             string
		ordinal        int
		shape, message string
	}{
		{"Brief", 1, "absent", "brief requires an actor step of an enrolled spec"},
		{"Brief", 2, "gate", "brief requires an actor step of an enrolled spec"},
		{"briefBase", 1, "fork", "recorded fork commit is invalid"},
		{"briefBase", 2, "no-ref", "cannot resolve brief base from"},
		{"briefBase", 3, "shallow", "cannot select a brief base: the history is shallow"},
		{"briefBase", 4, "unrelated", "share no history"},
		{"briefBase", 5, "equal", "brief base from refs/remotes/origin/main"},
		{"briefBase", 6, "lease", "implementation claim lease is invalid"},
		{"briefBase", 7, "claim", "work item has no passed implementation claim base"},
		{"briefRequirements", 1, "requirements", "requirements digest does not match the spec branch"},
	}
	var rows []refusalRecoveryRow
	for _, row := range cases {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/brief.go:%s:%d", row.fn, row.ordinal), row.message, func(t *testing.T) refusalRecoveryFixture {
			f, gate, base := kernelPanelFixtureIDs(t, false)
			s135Runner(t, f)
			withTestChdir(t, f.Root)
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			tree := actorCmdGit(t, f, "rev-parse", base+"^{tree}")
			subject := actorCmdGit(t, f, "-c", "user.name=Refusal Test", "-c", "user.email=refusal@example.invalid", "commit-tree", tree, "-p", base, "-m", "brief subject")
			actorCmdGit(t, f, "update-ref", "refs/heads/spec/"+f.SpecID, subject)
			actorCmdGit(t, f, "update-ref", "refs/remotes/origin/main", base)
			final := f.Epic + ".final"
			f.Must(f.Store.WriteMetadata(final, kernel.Metadata(kernel.KeyRound, kernel.GateRound{Round: 1, Subject: subject})))
			step := f.Items[0] + ".impl.a1"
			originalLease := f.Fake.Records[f.ID(step)].Metadata[kernel.KeyLease]
			switch row.shape {
			case "absent":
				step = "absent"
			case "gate":
				step = gate
			case "fork":
				f.Must(f.Store.WriteMetadata(f.Epic, map[string]any{"mindspec_fork_sha": "invalid"}))
			case "no-ref":
				actorCmdGit(t, f, "update-ref", "-d", "refs/remotes/origin/main")
			case "shallow":
				// A local file remote supplies real history to the printed fetch command.
				remote := filepath.Join(t.TempDir(), "remote.git")
				actorCmdGit(t, f, "clone", "--bare", "--no-hardlinks", f.Root, remote)
				actorCmdGit(t, f, "--git-dir", remote, "update-ref", "refs/heads/main", base)
				actorCmdGit(t, f, "--git-dir", remote, "symbolic-ref", "HEAD", "refs/heads/main")
				actorCmdGit(t, f, "remote", "add", "origin", remote)
				rebindWrite(t, f.Root, ".git/shallow", subject+"\n")
			case "unrelated":
				other := actorCmdGit(t, f, "-c", "user.name=Refusal Test", "-c", "user.email=refusal@example.invalid", "commit-tree", tree, "-m", "other history")
				actorCmdGit(t, f, "update-ref", "refs/remotes/origin/main", other)
			case "equal":
				actorCmdGit(t, f, "update-ref", "refs/remotes/origin/main", subject)
			case "lease":
				f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeyLease, "invalid")))
			case "claim":
				r := f.Fake.Records[f.ID(step)]
				delete(r.Metadata, kernel.KeyLease)
				f.Fake.Records[r.ID] = r
			case "requirements":
				rebindWrite(t, f.Root, ".mindspec/specs/"+f.SpecID+"/spec.md", "# Spec\n## Requirements\nCurrent work.\n")
				actorCmdGit(t, f, "add", ".")
				actorCmdGit(t, f, "-c", "user.name=Refusal Test", "-c", "user.email=refusal@example.invalid", "commit", "-qm", "requirements")
				oldRoot, oldRun := repairFindRootFn, repairRequirementsRunBD
				repairFindRootFn = func() (string, error) { return f.Root, nil }
				repairRequirementsRunBD = func(_ string, args ...string) ([]byte, error) { return f.Fake.Run(args...) }
				t.Cleanup(func() { repairFindRootFn = oldRoot; repairRequirementsRunBD = oldRun })
			}
			f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, kernel.GateRound{Round: 1, Subject: subject})))
			state := f.State()
			retrying := false
			return refusalRecoveryFixture{fixture: f, refuse: func() error {
				if retrying {
					state = refreshRefusalState(f, state)
				}
				retrying = true

				if row.fn == "Brief" {
					_, err := kernel.Brief(state, step)
					return err
				}
				target := final
				if row.shape == "lease" || row.shape == "claim" || row.shape == "requirements" {
					target = gate
				}
				_, err := kernel.ReviewSlotBody(state, target)
				return err
			}, recover: func(line string) error {
				switch row.shape {
				case "absent", "gate":
					const suffix = "; select an actor step and rerun brief"
					if !strings.HasSuffix(line, suffix) {
						return runRefusalRecovery(t, f, line)
					}
					if err := runRefusalRecovery(t, f, strings.TrimSuffix(line, suffix)); err != nil {
						return err
					}
					step = f.Items[0] + ".impl.a1"
					return executeRecovery(t, briefCmd, step)
				case "lease", "claim":
					want := "restore the passed implementation claim and its original lease for work item '" + f.Items[0] + "'; no command can recover the original lease"
					if line != want {
						return fmt.Errorf("wrong claim recovery: %s", line)
					}
					// The original lease is supplied from the operator's durable evidence.
					f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeyLease, originalLease)))
				default:
					line = strings.ReplaceAll(line, "<strict-ancestor-commit>", base)
					if err := runRefusalRecovery(t, f, line); err != nil {
						return err
					}
				}
				if row.fn == "briefBase" {
					target := final
					if row.shape == "lease" || row.shape == "claim" {
						target = gate
					}
					_, err := kernel.ReviewSlotBody(f.State(), target)
					if err != nil {
						return fmt.Errorf("brief still refuses after recovery: %w", err)
					}
					return nil
				}
				return nil
			}}
		}})
	}
	return rows
}
