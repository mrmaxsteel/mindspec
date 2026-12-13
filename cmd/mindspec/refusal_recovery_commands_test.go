package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/testroot"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
	"github.com/spf13/cobra"
)

// Commands run against fixture stores. The few commands that call os.Exit run
// in a child process with the serialized fake tracker on PATH.
func invokeRefusalCommand(t *testing.T, cmd *cobra.Command, args ...string) (string, error) {
	t.Helper()
	original := cmd.RunE
	parsed := false
	cmd.RunE = func(c *cobra.Command, a []string) error {
		parsed = true
		if c.Args != nil {
			if err := c.Args(c, a); err != nil {
				return err
			}
		}
		return original(c, a)
	}
	defer func() { cmd.RunE = original }()
	out, err := kernelPanelRun(t, cmd, args...)
	if !parsed && err != nil {
		err = cmd.FlagErrorFunc()(cmd, err)
	}
	return out, err
}

func recoveryCommand(t *testing.T, cmd *cobra.Command, args ...string) error {
	t.Helper()
	out, err := invokeRefusalCommand(t, cmd, args...)
	if err != nil {
		return fmt.Errorf("%s%w", out, err)
	}
	return nil
}

func runRefusalRecovery(t *testing.T, f *kerneltest.Fixture, line string) error {
	t.Helper()
	commands := recoveryCommandParts(t, line)
	if len(commands) == 0 {
		return fmt.Errorf("recovery names no command: %s", line)
	}
	for _, command := range commands {
		if err := runRefusalRecoveryCommand(t, f, command); err != nil {
			return err
		}
	}
	return nil
}

// Split shell command sequences without splitting a quoted argument. Prose can
// explain an action, but it cannot hide another named command from this runner.
func recoveryCommandParts(t *testing.T, line string) []string {
	t.Helper()
	var parts []string
	start, quote, escaped := 0, rune(0), false
	for i, c := range line {
		if i < start {
			continue
		}
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		separator := 0
		if c == ';' {
			separator = 1
		}
		if c == '&' && i+1 < len(line) && line[i+1] == '&' {
			separator = 2
		}
		if separator > 0 {
			parts = append(parts, line[start:i])
			start = i + separator
		}
	}
	parts = append(parts, line[start:])
	var commands []string
	for _, part := range parts {
		part = strings.TrimPrefix(strings.TrimSpace(part), "run ")
		if strings.HasPrefix(part, "mindspec ") || strings.HasPrefix(part, "bd ") || strings.HasPrefix(part, "git ") {
			commands = append(commands, part)
		} else if strings.Contains(part, "mindspec ") || strings.Contains(part, "bd ") || strings.Contains(part, "git ") {
			t.Fatalf("recovery command needs an explicit runner: %s", part)
		}
	}
	return commands
}

func runRefusalRecoveryCommand(t *testing.T, f *kerneltest.Fixture, line string) error {
	t.Helper()
	words := recoveryWords(t, line)
	commands := []struct {
		prefix string
		cmd    *cobra.Command
	}{
		{"mindspec repair lens", repairLensCmd},
		{"mindspec bead override-adr", beadOverrideADRCmd},
		{"mindspec setup", setupCmd},
		{"mindspec next", nextCmd},
		{"mindspec repair spec-title", repairSpecTitleCmd},
		{"mindspec repair phase", repairPhaseCmd},
		{"mindspec repair requirements-digest", repairRequirementsCmd},
		{"mindspec state show", stateShowCmd},
		{"mindspec spec list", specListCmd},
		{"mindspec spec approve", specApproveCmd},
		{"mindspec panel create", panelCreateCmd},
		{"mindspec panel launch", panelLaunchCmd},
		{"mindspec panel prompt", panelPromptCmd},
		{"mindspec brief", briefCmd},
		{"mindspec lease", leaseCmd},
		{"mindspec submit", submitCmd},
		{"mindspec next-action", nextActionCmd},
	}
	for _, entry := range commands {
		prefix := strings.Fields(entry.prefix)
		if len(words) >= len(prefix) && strings.Join(words[:len(prefix)], " ") == entry.prefix {
			return executeRecovery(t, entry.cmd, words[len(prefix):]...)
		}
	}
	if len(words) >= 2 && words[0] == "git" {
		out, err := f.Command(words[0], words[1:]...)
		if err != nil {
			return fmt.Errorf("%s%w", out, err)
		}
		return nil
	}
	if len(words) >= 2 && words[0] == "bd" {
		out, err := f.Fake.Run(words[1:]...)
		if err != nil {
			return fmt.Errorf("%s%w", out, err)
		}
		return nil
	}
	t.Fatalf("no recovery command runner for %q", line)
	return nil
}

func refusalCommandFixture(t *testing.T) (*kerneltest.Fixture, string) {
	t.Helper()
	f, step := actorCmdFixture(t)
	refusalReadyWork(f)
	withTestChdir(t, f.Root)
	s135Runner(t, f)
	f.Must(phase.WithPhaseLock(f.Root, func() error { return nil }))
	actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
	// Phase consumers use the same fault hooks and rows as kernel commands.
	t.Cleanup(phase.SetListJSONForTest(func(args ...string) ([]byte, error) { return f.Fake.Run(phaseListArgs(args)...) }))
	t.Cleanup(phase.SetRunBDForTest(f.Fake.Run))
	return f, step
}

func commandRecoveryRows() []refusalRecoveryRow {
	rows := []refusalRecoveryRow{
		{"cmd/mindspec/brief.go:briefCmd:1", "brief requires exactly one actor step", func(t *testing.T) refusalRecoveryFixture {
			f, step := refusalCommandFixture(t)
			args := []string{}
			return refusalRecoveryFixture{fixture: f, refuse: func() error { return recoveryCommand(t, briefCmd, args...) }, recover: func(line string) error {
				line = strings.ReplaceAll(line, "<step>", step)
				if err := runRefusalRecovery(t, f, line); err != nil {
					return err
				}
				if strings.HasPrefix(line, "mindspec brief ") {
					args = recoveryWords(t, line)[2:]
				}
				return nil
			}}
		}},
		{"cmd/mindspec/brief.go:briefCmd:2", "cannot read brief state:", func(t *testing.T) refusalRecoveryFixture {
			f, step := refusalCommandFixture(t)
			// Force discovery failure even when TMPDIR has a repository ancestor.
			old := kernelFindRoot
			kernelFindRoot = func(string) (string, error) { return "", workspace.ErrNoRoot }
			t.Cleanup(func() { kernelFindRoot = old })
			return refusalRecoveryFixture{fixture: f, refuse: func() error { return recoveryCommand(t, briefCmd, step) }, recover: func(line string) error {
				const prefix = "change into a mindspec repository, then run "
				if !strings.HasPrefix(line, prefix) {
					return fmt.Errorf("wrong root recovery: %s", line)
				}
				kernelFindRoot = old
				withTestChdir(t, f.Root)
				return runRefusalRecovery(t, f, strings.TrimPrefix(line, prefix))
			}}
		}},
		{"cmd/mindspec/brief.go:init:1", "invalid brief flags:", func(t *testing.T) refusalRecoveryFixture {
			f, step := refusalCommandFixture(t)
			args := []string{"--unknown-flag"}
			return refusalRecoveryFixture{fixture: f, refuse: func() error { return recoveryCommand(t, briefCmd, args...) }, recover: func(line string) error {
				line = strings.ReplaceAll(line, "<step>", step)
				if err := runRefusalRecovery(t, f, line); err != nil {
					return err
				}
				if strings.HasPrefix(line, "mindspec brief ") {
					args = recoveryWords(t, line)[2:]
				}
				return nil
			}}
		}},
	}
	for _, group := range [][]refusalRecoveryRow{
		nextActionRecoveryRows(), nextKernelRecoveryRows(), panelRecoveryRows(),
		repairRecoveryRows(), requirementsRecoveryRows(), stateRecoveryRows(),
	} {
		rows = append(rows, group...)
	}
	return rows
}

func nextActionRecoveryRows() []refusalRecoveryRow {
	var rows []refusalRecoveryRow
	for i, message := range []string{"read store: scoped read fault", "select one spec epic", "read kernel state:"} {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("cmd/mindspec/next_action.go:kernelCommandStateAt:%d", i+1), message, func(t *testing.T) refusalRecoveryFixture {
			f, _ := refusalCommandFixture(t)
			links := f.Fake.Records[f.Epic].Metadata[kernel.KeyLinks]
			switch i {
			case 0:
				f.Fake.Hook = refusalFaultOnce(func(args []string) error {
					if args[0] == "list" && slices.Contains(args, "--label") {
						return fmt.Errorf("scoped read fault")
					}
					return nil
				})
			case 1:
				actorCmdGit(t, f, "branch", "spec/002-ambiguous")
				for _, id := range []string{"other-epic", "duplicate-epic"} {
					r := f.Fake.Records[f.Epic]
					r.ID = id
					r.Metadata = maps.Clone(r.Metadata)
					r.Metadata["spec_id"] = "002-ambiguous"
					r.Labels = []string{"mindspec", "spec:002-ambiguous"}
					f.Fake.Records[id] = r
				}
			case 2:
				f.Fake.Records[f.Epic].Metadata[kernel.KeyLinks] = "invalid links"
			}
			spec := f.SpecID
			if i == 1 {
				spec = "002-ambiguous"
			}
			return refusalRecoveryFixture{fixture: f, refuse: func() error {
				return recoveryCommand(t, nextActionCmd, "--spec", spec)
			}, recover: func(line string) error {
				const restore = "restore the spec metadata from a valid backup, then run "
				if i == 2 && strings.HasPrefix(line, restore) {
					f.Must(f.Store.WriteMetadata(f.Epic, kernel.Metadata(kernel.KeyLinks, links)))
					line = strings.TrimPrefix(line, restore)
				}
				line = strings.ReplaceAll(line, "rerun with --spec <id>", "mindspec next-action --spec "+f.SpecID)
				if i == 1 {
					spec = f.SpecID
					return successfulRefusalRecovery(t, f, line, nextActionCmd)
				}
				return runRefusalRecovery(t, f, line)
			}}
		}})
	}
	return rows
}

func nextKernelRecoveryRows() []refusalRecoveryRow {
	return []refusalRecoveryRow{
		{"cmd/mindspec/next_kernel.go:probeKernelStates:1", "select a spec outside a spec worktree", func(t *testing.T) refusalRecoveryFixture {
			f, _ := nextKernelFixture(t)
			nextKernelStatesFn = readNextKernelStates
			s135Runner(t, f)
			t.Cleanup(phase.SetListJSONForTest(func(args ...string) ([]byte, error) { return f.Fake.Run(phaseListArgs(args)...) }))
			t.Cleanup(phase.SetRunBDForTest(f.Fake.Run))
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/main")
			rebindWrite(t, f.Root, ".beads/config.yaml", "types.custom: gate,step\n")
			actorCmdStore(t, f)
			_ = f.State()
			actorCmdGit(t, f, "add", ".gitignore")
			actorCmdGit(t, f, "-c", "user.name=Recovery Test", "-c", "user.email=recovery@example.invalid", "commit", "--allow-empty", "-qm", "kernel ignore entries")
			args := []string{}
			return refusalRecoveryFixture{fixture: f, refuse: func() error { return recoveryCommand(t, nextCmd, args...) }, recover: func(line string) error {
				words := recoveryWords(t, strings.ReplaceAll(line, "rerun with ", ""))
				if len(words) != 2 || words[1] != "<id>" {
					t.Fatalf("unexpected scope recovery: %s", line)
				}
				args = []string{words[0], f.SpecID}
				return executeRecovery(t, nextCmd, args...)
			}}
		}},
		{"cmd/mindspec/next_kernel.go:liveLeaseRefusal:1", "step has a live lease:", func(t *testing.T) refusalRecoveryFixture {
			f, step := nextKernelFixture(t)
			s135Runner(t, f)
			t.Cleanup(phase.SetListJSONForTest(func(args ...string) ([]byte, error) { return f.Fake.Run(phaseListArgs(args)...) }))
			t.Cleanup(phase.SetRunBDForTest(f.Fake.Run))
			_ = f.State()
			actorCmdGit(t, f, "add", ".gitignore")
			actorCmdGit(t, f, "-c", "user.name=Recovery Test", "-c", "user.email=recovery@example.invalid", "commit", "--allow-empty", "-qm", "kernel ignore entries")
			token := "1.known-secret"
			hash := sha256.Sum256([]byte(token))
			f.Must(f.Store.WriteMetadata(step, kernel.Metadata(kernel.KeyLease, kernel.LeaseRecord{Generation: 1, TokenHash: fmt.Sprintf("%x", hash), Expires: time.Now().UTC().Add(time.Hour)})))
			oldStates, oldOrphans := nextKernelStatesFn, nextKernelOrphansFn
			nextKernelStatesFn = func(string, string, ...string) ([]kernel.State, error) { return []kernel.State{f.State()}, nil }
			nextKernelOrphansFn = func(string) error { return nil }
			t.Cleanup(func() { nextKernelStatesFn, nextKernelOrphansFn = oldStates, oldOrphans })
			return refusalRecoveryFixture{fixture: f,
				// The recovery completes next and grants a new lease. A further next
				// request must refuse that new lease until its holder releases it.
				repeatReason: "The recovery selects the work and issues a new live lease. A second next request cannot take that lease.",
				refuse:       func() error { return recoveryCommand(t, nextCmd, "--spec", f.SpecID, f.Items[0]) }, recover: func(line string) error {
					command, tail, ok := strings.Cut(line, ", then ")
					if !ok || !strings.HasPrefix(tail, "run this mindspec next command again;") {
						return fmt.Errorf("missing next step: %s", line)
					}
					// This row has the holder's token. Run the release and the named next
					// command; the alternative takeover is only for a missing token.
					if err := runRefusalRecovery(t, f, strings.ReplaceAll(command, "<token>", token)); err != nil {
						return err
					}
					if err := executeRecovery(t, nextCmd, "--spec", f.SpecID, f.Items[0]); err != nil {
						return err
					}
					state := f.State()
					lease, has, err := kernel.Decode[kernel.LeaseRecord](state.Records[step].Metadata, kernel.KeyLease)
					if err != nil {
						return err
					}
					if !has || lease.Generation <= 1 || lease.TokenHash == "" || lease.SubmissionSHA256 == "" || !lease.Expires.After(state.At) {
						return fmt.Errorf("next did not issue a new live lease")
					}
					return nil
				}}
		}},
	}
}

func phaseListArgs(args []string) []string {
	out := []string{"list"}
	for _, arg := range args {
		if flag, value, ok := strings.Cut(arg, "="); ok && strings.HasPrefix(flag, "--") {
			out = append(out, flag, value)
		} else {
			out = append(out, arg)
		}
	}
	return out
}

func panelRecoveryRows() []refusalRecoveryRow {
	var rows []refusalRecoveryRow
	cases := []struct {
		fn             string
		ordinal        int
		shape, message string
	}{
		{"panelStoreFailure", 1, "store", "panel tracker store is unavailable:"},
		{"panelKernelGuard", 1, "halt", "spec is halted by"},
		{"panelKernelGuard", 2, "decision", "answer decision"},
		{"tryKernelPanelCreate", 1, "brief-file", "--brief-file is not accepted"},
		{"tryKernelPanelCreate", 2, "unauthorized", "round 1 is not authorized"},
		{"tryKernelPanelCreate", 3, "published-slug", "is published as panel"},
		{"tryKernelPanelCreate", 4, "closed-slot", "is closed"},
		{"tryKernelPanelCreate", 5, "slot", "is open"},
		{"tryKernelPanelCreate", 6, "lens", "must be closed passed before panel create"},
		{"tryKernelPanelCreate", 7, "absent-spec", "is absent at commit"},
		{"tryKernelPanelCreate", 8, "spec-ac", "has no Acceptance Criteria section"},
		{"tryKernelPanelCreate", 9, "stale", "panel inputs changed before the write"},
	}
	for _, row := range cases {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("cmd/mindspec/panel_kernel.go:%s:%d", row.fn, row.ordinal), row.message, func(t *testing.T) refusalRecoveryFixture {
			f, gate, head := kernelPanelFixtureIDs(t, false)
			s135Runner(t, f)
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			args := []string{"1", "--spec", f.SpecID, "--bead", f.Items[0]}
			var savedTracker, trackerPath string
			fileReader := fileAtRefForPanelBriefFn
			if row.shape != "unauthorized" {
				kernelPanelAuthorise(f, gate, head, 1, 2)
			}
			switch row.shape {
			case "store":
				old := panelKernelStateFn
				panelKernelStateFn = readPanelKernelState
				t.Cleanup(func() { panelKernelStateFn = old })
				// A symlink loop is a persistent access failure, even when tests run as root.
				savedTracker, trackerPath = filepath.Join(t.TempDir(), "beads-config"), filepath.Join(f.Root, ".beads", "config.yaml")
				f.Must(os.Rename(trackerPath, savedTracker))
				f.Must(os.Symlink("config.yaml", trackerPath))
			case "halt":
				d := kerneltest.OpenDecision(f, gate, "reject", 1, "fix", "halt")
				kerneltest.Answer(f, d, "halt")
			case "decision":
				kerneltest.OpenDecision(f, gate, "reject", 1, "fix", "halt")
			case "brief-file":
				args = append(args, "--brief-file", "unused.md")
			case "closed-slot", "published-slug":
				step := gate + ".r1.R1"
				f.Create(step, gate)
				args = append(args, "--reuse-orphan-slots")
				f.Fake.FailWrite = f.Fake.Writes + 1
				err := recoveryCommand(t, panelCreateCmd, args...)
				if err == nil || !strings.Contains(err.Error(), "injected write failure") {
					t.Fatalf("missing create fault: %v", err)
				}
				f.Fake.FailWrite = 0
				if row.shape == "closed-slot" {
					f.Must(f.Store.SetStatusIf(step, "open", "closed"))
				} else {
					args[0] = "other-review"
				}
			case "slot":
				f.Create(gate+".r1.R1", gate)
			case "lens":
				round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
				f.Must(err)
				round.Lens = ""
				f.Must(f.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRound, round)))
			case "absent-spec", "spec-ac":
				actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/bead/"+f.Items[0])
				old := fileAtRefForPanelBriefFn
				fileAtRefForPanelBriefFn = func(string, string, string) ([]byte, bool, error) {
					return []byte("# Spec\n"), row.shape != "absent-spec", nil
				}
				t.Cleanup(func() { fileAtRefForPanelBriefFn = old })
			case "stale":
				locked := false
				t.Cleanup(phase.SetOperationHookForTest(func(_ string, held bool) { locked = held }))
				gateID := f.ID(gate)
				f.Fake.Hook = refusalFaultOnce(func(a []string) error {
					if locked && len(a) > 1 && a[0] == "show" && a[1] == gateID {
						return fmt.Errorf("gate read fault")
					}
					return nil
				})
			}
			return refusalRecoveryFixture{fixture: f,
				// A halt answer is final. No command can undo it; next-action reports the terminal status.
				repeatReason: map[string]string{"halt": "The final halt answer blocks all further panel work."}[row.shape],
				refuse:       func() error { return recoveryCommand(t, panelCreateCmd, args...) }, recover: func(line string) error {
					switch row.shape {
					case "brief-file":
						if line != "rerun panel create without --brief-file" {
							t.Fatalf("unexpected recovery: %s", line)
						}
						args = args[:len(args)-2]
						return executeRecovery(t, panelCreateCmd, args...)
					case "store":
						_, command, ok := strings.Cut(line, "then run ")
						if !ok {
							t.Fatalf("missing tracker check: %s", line)
						}
						f.Must(os.Rename(trackerPath, filepath.Join(t.TempDir(), "damaged-config-link")))
						f.Must(os.Rename(savedTracker, trackerPath))
						return runRefusalRecovery(t, f, command)
					case "absent-spec", "spec-ac":
						// These instructions ask for a document change and commit. Execute that
						// those steps on the reviewed branch, then read the repaired file.
						if !strings.Contains(line, "and commit it") {
							t.Fatalf("missing commit step: %s", line)
						}
						rebindWrite(t, f.Root, ".mindspec/specs/"+f.SpecID+"/spec.md", "# Spec\n\n## Acceptance Criteria\n\n- [ ] Check the result.\n")
						actorCmdGit(t, f, "add", ".mindspec/specs/"+f.SpecID+"/spec.md")
						out, err := f.Command("git", "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "--allow-empty", "-qm", "review criteria")
						if err != nil {
							return fmt.Errorf("%s%w", out, err)
						}
						fileAtRefForPanelBriefFn = fileReader
						_, err = kernel.NextAction(f.State(), true)
						return err
					default:
						if row.shape == "stale" {
							return successfulRefusalRecovery(t, f, line, panelCreateCmd)
						}
						err := runRefusalRecovery(t, f, line)
						if row.shape == "halt" {
							return expectRecoveryExit(t, "The recorded halt blocks all work. next-action must report halted.", 4, "next action: halted", err)
						}
						return err
					}
				}}
		}})
	}
	rows = append(rows, refusalRecoveryRow{"cmd/mindspec/panel_kernel.go:checkKernelPanelSlots:1", "outside the authorized round", func(t *testing.T) refusalRecoveryFixture {
		f, gate, head := kernelPanelFixtureIDs(t, false)
		kernelPanelAuthorise(f, gate, head, 1, 2)
		s135Runner(t, f)
		restore := panel.SetDispositionLockHookForTest(func(event string, _ bool) {
			if event == "create:ledger" {
				f.Fake.FailWrite = f.Fake.Writes + 1
			}
		})
		t.Cleanup(restore)
		args := []string{"review", "--spec", f.SpecID, "--bead", f.Items[0]}
		err := recoveryCommand(t, panelCreateCmd, args...)
		restore()
		if err == nil || !strings.Contains(err.Error(), "injected write failure") {
			t.Fatalf("missing post-publication fault: %v", err)
		}
		f.Fake.FailWrite = 0
		dir := filepath.Join(f.SpecDir, "reviews", "review")
		backup := appendPanelRoundSlot(t, dir, "created_slots", gate+".r3.R1")
		return refusalRecoveryFixture{fixture: f, refuse: func() error { return recoveryCommand(t, panelCreateCmd, args...) }, recover: func(line string) error {
			const prefix = "restore the panel round record from a valid backup, then run "
			if !strings.HasPrefix(line, prefix) {
				return fmt.Errorf("wrong panel round recovery: %s", line)
			}
			f.Must(os.WriteFile(filepath.Join(dir, "dispositions.jsonl"), backup, 0600))
			return runRefusalRecovery(t, f, strings.TrimPrefix(line, prefix))
		}}
	}})
	return rows
}

func repairRecoveryRows() []refusalRecoveryRow {
	var rows []refusalRecoveryRow
	for i, message := range []string{"is not a valid epic ID", "reading epic", "has no spec_num metadata", "slugifies to an invalid spec ID", "writing spec_title"} {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("cmd/mindspec/repair.go:repairSpecTitleRunE:%d", i+1), message, func(t *testing.T) refusalRecoveryFixture {
			f, _ := refusalCommandFixture(t)
			oldGet, oldMerge := repairGetMetadataFn, repairMergeMetadataFn
			repairGetMetadataFn = func(id string) (map[string]interface{}, error) {
				data, err := f.Fake.Run("show", id, "--json")
				if err != nil {
					return nil, err
				}
				var rows []kernel.Record
				if err := json.Unmarshal(data, &rows); err != nil {
					return nil, err
				}
				return rows[0].Metadata, nil
			}
			repairMergeMetadataFn = f.Store.WriteMetadata
			t.Cleanup(func() { repairGetMetadataFn, repairMergeMetadataFn = oldGet, oldMerge })
			epic, title := f.Epic, "Correct title"
			f.Fake.Records[f.Epic].Metadata["spec_num"] = 1
			switch i {
			case 0:
				epic = "x;invalid"
			case 1:
				f.Fake.Hook = refusalFaultOnce(func(a []string) error {
					if a[0] == "show" {
						return fmt.Errorf("metadata read fault")
					}
					return nil
				})
			case 2:
				delete(f.Fake.Records[f.Epic].Metadata, "spec_num")
			case 3:
				title = "x;bad"
			case 4:
				f.Fake.Hook = refusalFaultOnce(func(a []string) error {
					if kerneltest.IsWrite(a) {
						return fmt.Errorf("metadata write fault")
					}
					return nil
				})
			}
			return refusalRecoveryFixture{fixture: f, refuse: func() error { return recoveryCommand(t, repairSpecTitleCmd, epic, title) }, recover: func(line string) error {
				switch i {
				case 0:
					line, _, _ = strings.Cut(line, "   (")
					// The fake models list rather than readiness selection; ready is a
					// read-only listed-work query here, with no claim side effects.
					if line != "bd ready" {
						t.Fatalf("unexpected ready command: %s", line)
					}
					if err := runFakeReady(f); err != nil {
						return err
					}
					epic = f.Epic
					return nil
				case 2:
					const prefix = "restore spec_num from a valid backup, then run "
					if !strings.HasPrefix(line, prefix) {
						return fmt.Errorf("wrong metadata recovery: %s", line)
					}
					f.Must(f.Store.WriteMetadata(f.Epic, map[string]any{"spec_num": 1}))
					line = strings.TrimPrefix(line, prefix)
				case 3:
					_, line, _ = strings.Cut(line, "then re-run: ")
					line = strings.ReplaceAll(line, "<corrected-title>", "Correct title")
					words := recoveryWords(t, line)
					if len(words) == 5 && strings.Join(words[:3], " ") == "mindspec repair spec-title" {
						epic, title = words[3], words[4]
					}
				}
				if i == 4 {
					return successfulRefusalRecovery(t, f, line, repairSpecTitleCmd)
				}
				return runRefusalRecovery(t, f, line)
			}}
		}})
	}
	for i, message := range []string{"repair phase: root read fault", "no lifecycle epic found", "v2 phase-semantics reconciliation", "phase write fault", "refusing backward move"} {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("cmd/mindspec/repair.go:repairPhaseRunE:%d", i+1), message, func(t *testing.T) refusalRecoveryFixture {
			f, _ := refusalCommandFixture(t)
			stubRepairFindRoot(t, f.Root)
			oldMerge := repairMergeMetadataFn
			repairMergeMetadataFn = f.Store.WriteMetadata
			t.Cleanup(func() { repairMergeMetadataFn = oldMerge })
			t.Cleanup(phase.SetMergeMetadataForTest(f.Store.WriteMetadata))
			f.Fake.Records[f.Epic].Metadata[phase.PhaseSemanticsV2MarkerKey] = "v2"
			spec := f.SpecID
			switch i {
			case 0:
				failed := false
				repairFindRootFn = func() (string, error) {
					if !failed {
						failed = true
						return "", fmt.Errorf("root read fault")
					}
					return f.Root, nil
				}
			case 1:
				spec = "999-absent"
			case 2:
				f.Fake.Hook = refusalFaultOnce(func(a []string) error {
					if a[0] == "show" {
						return fmt.Errorf("reconciliation read fault")
					}
					return nil
				})
			case 3:
				f.Fake.Hook = refusalFaultOnce(func(a []string) error {
					if kerneltest.IsWrite(a) {
						return fmt.Errorf("phase write fault")
					}
					return nil
				})
			case 4:
				f.Fake.Records[f.Epic].Metadata["mindspec_phase"] = "review"
			}
			return refusalRecoveryFixture{fixture: f, refuse: func() error { return recoveryCommand(t, repairPhaseCmd, spec) }, recover: func(line string) error {
				line = strings.TrimPrefix(line, "change into a mindspec repository, then run ")
				if i != 1 {
					return successfulRefusalRecovery(t, f, line, repairPhaseCmd)
				}
				const suffix = "; select a listed spec and rerun the command"
				if !strings.HasSuffix(line, suffix) {
					return fmt.Errorf("wrong spec selection recovery: %s", line)
				}
				if err := runRefusalRecovery(t, f, strings.TrimSuffix(line, suffix)); err != nil {
					return err
				}
				spec = f.SpecID
				return recoveryCommand(t, repairPhaseCmd, spec)
			}}
		}})
	}
	return rows
}

func runFakeReady(f *kerneltest.Fixture) error {
	_, err := f.Fake.Run("list", "--status", "open", "--json")
	return err
}

// executeRecovery rejects a false pass caused by malformed flags or argument
// counts. A recovery must reach the command body. Its row then checks the exit.
func executeRecovery(t *testing.T, cmd *cobra.Command, args ...string) error {
	t.Helper()
	entered := false
	original := cmd.RunE
	cmd.RunE = func(c *cobra.Command, a []string) error { entered = true; return original(c, a) }
	defer func() { cmd.RunE = original }()
	out, err := invokeRefusalCommand(t, cmd, args...)
	if !entered {
		t.Fatalf("recovery did not reach %s: args=%q error=%v", cmd.Name(), args, err)
	}
	if err != nil {
		return fmt.Errorf("%s%w", out, err)
	}
	if strings.Contains(out, "\nrecovery: ") || strings.HasPrefix(out, "recovery: ") {
		return fmt.Errorf("command printed a refusal: %s", out)
	}
	return nil
}

// recoveryWords reads literal POSIX words, including both quote forms emitted
// by the product. It does not run a shell or expand values from the environment.
func recoveryWords(t *testing.T, line string) []string {
	t.Helper()
	var words []string
	var word strings.Builder
	var quote byte
	active := false
	flush := func() {
		if active {
			words = append(words, word.String())
			word.Reset()
			active = false
		}
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			} else {
				word.WriteByte(c)
			}
		case c == quote && quote != 0:
			quote = 0
		case quote == 0 && (c == '\'' || c == '"'):
			quote = c
			active = true
		case c == '\\' && quote != '\'':
			if i+1 == len(line) {
				t.Fatalf("unfinished recovery escape: %q", line)
			}
			i++
			word.WriteByte(line[i])
			active = true
		case quote == 0 && (c == ' ' || c == '\t'):
			flush()
		case quote == 0 && c == '#' && !active:
			flush()
			return words
		default:
			word.WriteByte(c)
			active = true
		}
	}
	if quote != 0 {
		t.Fatalf("unfinished recovery quote: %q", line)
	}
	flush()
	return words
}

func requirementsRecoveryRows() []refusalRecoveryRow {
	var rows []refusalRecoveryRow
	for i, message := range []string{"no epic found for spec", "cannot refresh requirements digests:"} {
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("cmd/mindspec/repair_requirements.go:repairRequirementsRunE:%d", i+1), message, func(t *testing.T) refusalRecoveryFixture {
			f, _ := refusalCommandFixture(t)
			stubRepairFindRoot(t, f.Root)
			oldRun := repairRequirementsRunBD
			repairRequirementsRunBD = func(_ string, args ...string) ([]byte, error) { return f.Fake.Run(args...) }
			t.Cleanup(func() { repairRequirementsRunBD = oldRun })
			actorCmdGit(t, f, "add", ".")
			actorCmdGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "requirements")
			if i == 0 {
				delete(f.Fake.Records, f.Epic)
				refusalDraftSpec(t, f)
			} else {
				// The tracker write fails once; records and git remain unchanged.
				f.Fake.FailWrite = f.Fake.Writes + 1
			}
			return refusalRecoveryFixture{fixture: f, refuse: func() error { return recoveryCommand(t, repairRequirementsCmd, f.SpecID) }, recover: func(line string) error {
				if i == 0 {
					return runDraftApprovalRecovery(t, f, line)
				}
				if strings.HasPrefix(line, "restore tracker access and run ") {
					line = strings.TrimPrefix(line, "restore tracker access and run ")
				}
				return successfulRefusalRecovery(t, f, line, repairRequirementsCmd)
			}}
		}})
	}
	return rows
}

func stateRecoveryRows() []refusalRecoveryRow {
	return []refusalRecoveryRow{{"cmd/mindspec/state.go:stateDiscoveryFailure:1", "state show: querying beads for active specs failed:", func(t *testing.T) refusalRecoveryFixture {
		bin := refusalRecoveryBinary(t)
		f, _ := refusalCommandFixture(t)
		actorCmdStore(t, f)
		actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/main")
		f.Fake.Hook = refusalFaultOnce(func(a []string) error {
			if a[0] == "list" && slices.Contains(a, "--type") {
				return fmt.Errorf("epic discovery fault")
			}
			return nil
		})
		return refusalRecoveryFixture{fixture: f, refuse: func() error { return recoveryCommand(t, stateShowCmd, "--spec", "invalid-spec") }, recover: func(line string) error {
			words := recoveryWords(t, line)
			if len(words) != 2 || words[0] != "mindspec" || words[1] != "doctor" {
				t.Fatalf("unexpected doctor command: %q", line)
			}
			out, err := f.BinaryCommand(bin, words[1:]...)
			if err == nil {
				return fmt.Errorf("doctor accepted the missing project structure: %s", out)
			}
			return expectRecoveryExit(t, "Doctor must report the fixture's missing project structure.", 1, "context-map.md: [MISSING]", fmt.Errorf("%s%w", out, err))
		}}
	}}}
}

func refusalRecoveryBinary(t *testing.T) string {
	t.Helper()
	withTestChdir(t, testroot.Root(t))
	return buildMindspecBinary(t)
}

// A tool fault is not store or git state. Only its first matching call fails.
func refusalFaultOnce(fault func([]string) error) func([]string) error {
	failed := false
	return func(args []string) error {
		if failed {
			return nil
		}
		err := fault(args)
		if err != nil {
			failed = true
		}
		return err
	}
}

// Part A retries must succeed after their one-shot tool fault clears.
func successfulRefusalRecovery(t *testing.T, f *kerneltest.Fixture, line string, cmd *cobra.Command) error {
	t.Helper()
	original := cmd.RunE
	cmd.RunE = func(c *cobra.Command, args []string) error {
		err := original(c, args)
		if err != nil {
			t.Fatalf("recovery retry failed: %v", err)
		}
		return nil
	}
	defer func() { cmd.RunE = original }()
	return runRefusalRecovery(t, f, line)
}
