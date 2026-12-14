package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/guard"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/testroot"
)

// Each row owns its setup and identifies one constructor call independently of
// source line numbers. Setup finishes before the shared snapshot assertion.
type refusalRecoveryRow struct {
	site, message string
	setup         func(*testing.T) refusalRecoveryFixture
}

type refusalRecoveryFixture struct {
	fixture *kerneltest.Fixture
	refuse  func() error
	recover func(string) error
	// A permanent guard or a completed one-shot action may refuse another call.
	// Its row must explain why that second request is invalid.
	repeatReason string
}

var refusalRecoveryRows = func() []refusalRecoveryRow {
	rows := lensRepairRecoveryRows()
	for _, group := range [][]refusalRecoveryRow{
		toolServerRecoveryRows(), commandRecoveryRows(), append(leaseRecoveryRows(), leaseCacheRecoveryRow()),
		submissionTokenRecoveryRows(), recordSubmitRecoveryRows(), submitRecoveryRows(),
		resumeRecoveryRows(), slotRecordRecoveryRows(), lineageRecoveryRows(), judgementRecoveryRows(), briefRecoveryRows(), repairEvidenceRecoveryRows(), scopeRecoveryRows(), lensRecoveryRows(), verifyRecoveryRows(), kernelStateRecoveryRows(), completionRecoveryRows(), suppliedPathRecoveryRows(), storeRecoveryRows(),
		[]refusalRecoveryRow{rejectedRoundRecoveryRow(), passRecoveryRow(), metadataRecoveryRow(), contractRecoveryRow(), submitChangedRecoveryRow()},
	} {
		rows = append(rows, group...)
	}
	return rows
}()

func lensRepairRecoveryRows() []refusalRecoveryRow {
	var rows []refusalRecoveryRow
	for i, shape := range []string{"reason", "kind", "open", "store", "record", "gate", "used"} {
		message := []string{"lens repair needs a non-empty reason", "repair lens requires a lens step", "lens repair requires a closed step", "operation needs a store", "lens repair needs a prior record", "gate is absent", "lens step is used by a panel round"}[i]
		rows = append(rows, refusalRecoveryRow{fmt.Sprintf("internal/next/kernel/repair.go:RepairLens:%d", i+1), message, func(t *testing.T) refusalRecoveryFixture {
			f, gate, head := kernelPanelFixtureIDs(t, false)
			kernelPanelAuthorise(f, gate, head, 1, 2)
			s135Runner(t, f)
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
			f.Must(err)
			step, reason := round.Lens, "Correct the focus"
			priorGate := f.State().Records[gate]
			validRecord, _, err := kernel.Decode[string](f.State().Records[round.Lens].Metadata, kernel.KeyRecord)
			f.Must(err)
			switch shape {
			case "reason":
				reason = ""
			case "kind":
				step = f.Items[0] + ".impl.a1"
			case "open", "record":
				r := f.Fake.Records[f.ID(step)]
				if shape == "open" {
					r.Status = "open"
					for _, key := range []string{kernel.KeyRecord, kernel.KeyClose, kernel.KeyClosing, kernel.KeyPending} {
						delete(r.Metadata, key)
					}
				} else {
					delete(r.Metadata, kernel.KeyRecord)
				}
				f.Fake.Records[r.ID] = r
			case "gate":
				delete(f.Fake.Records, f.ID(gate))
			case "used":
				out, err := kernelPanelCreate(t, f, "review", "--bead", f.Items[0])
				kernelPanelRequire(t, out, err)
			}
			state := f.State()
			if shape == "store" {
				state.Store = nil
			}
			retrying := false
			return refusalRecoveryFixture{fixture: f,
				// Publication is permanent. No command can make a used lens unused.
				repeatReason: map[string]string{"used": "A registered round has used this lens. The original repair must always refuse."}[shape],
				refuse: func() error {
					if retrying {
						state = refreshRefusalState(f, state)
					}
					retrying = true
					return kernel.RepairLens(state, step, reason)
				}, recover: func(line string) error {
					line = strings.ReplaceAll(line, "<step>", shellQuoteTarget(round.Lens))
					line = strings.ReplaceAll(line, "<text>", shellQuoteTarget("Correct the focus"))
					if shape == "used" && line != "run mindspec next-action --spec "+shellQuoteTarget(f.SpecID)+" --apply" {
						return fmt.Errorf("wrong used-lens recovery command: %s", line)
					}
					if shape == "gate" && strings.HasPrefix(line, "restore the parent gate from a valid backup, then run ") {
						f.Fake.Records[priorGate.ID] = priorGate
						line = strings.TrimPrefix(line, "restore the parent gate from a valid backup, then run ")
					}
					if shape == "kind" {
						line = strings.TrimPrefix(line, "select a lens step, then run ")
					}
					if shape == "open" && strings.HasPrefix(strings.TrimPrefix(line, "run "), "mindspec lease ") {
						words := recoveryWords(t, strings.TrimPrefix(line, "run "))
						out, err := invokeRefusalCommand(t, leaseCmd, words[2:]...)
						if err != nil {
							return err
						}
						tokens := strings.Fields(out)
						if len(tokens) != 4 {
							return fmt.Errorf("lease did not issue both tokens")
						}
						path, err := f.RecordFile([]byte(validRecord))
						if err != nil {
							return err
						}
						_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: round.Lens, Token: tokens[3], Record: path})
						return err
					}
					if err := runRefusalRecovery(t, f, line); err != nil {
						return err
					}
					if shape == "used" {
						lens := f.State().Records[round.Lens]
						if lens.Status != "closed" || lens.Metadata[kernel.KeyRecord] != validRecord {
							return fmt.Errorf("the working recovery changed the used lens")
						}
					}
					if shape == "store" && strings.HasPrefix(strings.TrimPrefix(line, "run "), "mindspec next-action") {
						state = f.State()
					}
					if shape == "record" && strings.HasPrefix(strings.TrimPrefix(line, "run "), "mindspec next-action") {
						nextRound, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
						if err != nil {
							return err
						}
						step = nextRound.Lens
					}
					// The repair command corrects the request's reason. Re-read the
					// store, then replay that same corrected operation below.
					if (shape == "reason" || shape == "kind" || shape == "gate") && strings.HasPrefix(strings.TrimPrefix(line, "run "), "mindspec repair lens ") {
						words := recoveryWords(t, strings.TrimPrefix(line, "run "))
						step, reason = words[3], words[5]
						state = f.State()
					}
					return nil
				}}
		}})
	}
	return rows
}

func TestS135RefusalRecovery(t *testing.T) {
	matrix := newProcessMatrix(t)
	defer matrix.Finish()
	if matrix.child || matrix.local {
		refusalRecoveryParent = t
		refusalRecoveryBases = map[string]refusalRecoveryBase{}
		t.Cleanup(func() { refusalRecoveryParent = nil; refusalRecoveryBases = nil })
		t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
		t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
		t.Setenv("GIT_TERMINAL_PROMPT", "0")
		t.Setenv("GIT_ASKPASS", "/usr/bin/false")
	}
	for _, row := range refusalRecoveryRows {
		matrix.Run(row.site, func(t *testing.T) {
			c := row.setup(t)
			if c.repeatReason != "" {
				covered := false
				for _, site := range permanentRecoverySites {
					covered = covered || site == row.site
				}
				if !covered {
					t.Fatal("permanent row has no inspection-only negative control")
				}
			}
			before := kerneltest.Snapshot(t, c.fixture)
			err := c.refuse()
			if err == nil || !strings.Contains(err.Error(), row.message) {
				t.Fatalf("fixture did not reach %s (%q): %v", row.site, row.message, err)
			}
			if kerneltest.Snapshot(t, c.fixture) != before {
				t.Fatal("refusal changed the store or git state")
			}
			var recovery []string
			for _, line := range strings.Split(err.Error(), "\n") {
				if strings.HasPrefix(line, "recovery: ") {
					recovery = append(recovery, strings.TrimPrefix(line, "recovery: "))
				}
			}
			if len(recovery) != 1 || !strings.HasSuffix(err.Error(), "\nrecovery: "+recovery[0]) {
				t.Fatalf("want one recovery line: %v", err)
			}
			// Snapshot itself resets the store's read index. It does not change the
			// records, refs or working tree seen by the recovery command.
			if err := checkRefusalRecovery(c, recovery[0], err); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func refusalIdentity(err error) (reflect.Type, string) {
	for current := err; current != nil; current = errors.Unwrap(current) {
		switch failure := current.(type) {
		case *termsafe.Failure:
			return reflect.TypeOf(failure), failure.Message()
		case *guard.Failure:
			return reflect.TypeOf(failure), strings.SplitN(failure.Error(), "\nrecovery:", 2)[0]
		}
	}
	if err == nil {
		return nil, ""
	}
	return reflect.TypeOf(err), strings.SplitN(err.Error(), "\nrecovery:", 2)[0]
}

func TestS135RefusalRecoveryIdentity(t *testing.T) {
	original := termsafe.NewFailure("blocked", "do the work")
	for _, row := range []struct {
		name       string
		after      error
		wantRepeat bool
	}{
		{"same", termsafe.NewFailure("blocked", "a different recovery"), true},
		{"wrapped", fmt.Errorf("context: %w", original), true},
		{"different-message", termsafe.NewFailure("another refusal", "do the work"), false},
		{"different-class", guard.NewFailure("blocked", "do the work"), false},
		{"success", nil, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			replayed := false
			c := refusalRecoveryFixture{refuse: func() error { replayed = true; return row.after }, recover: func(string) error { return nil }}
			err := checkRefusalRecovery(c, "do the work", original)
			if !replayed || (err != nil) != row.wantRepeat {
				t.Fatalf("replayed=%t err=%v", replayed, err)
			}
		})
	}
}

func checkRefusalRecovery(c refusalRecoveryFixture, line string, refused error) error {
	if refused == nil {
		return fmt.Errorf("the original operation did not refuse")
	}
	beforeClass, beforeMessage := refusalIdentity(refused)
	if err := c.recover(line); err != nil {
		return fmt.Errorf("recovery must succeed: %w", err)
	}
	afterClass, afterMessage := refusalIdentity(c.refuse())
	if beforeClass == afterClass && beforeMessage == afterMessage && c.repeatReason == "" {
		return fmt.Errorf("refusal repeated after recovery: %s", beforeMessage)
	}
	return nil
}

func TestS135RefusalRecoveryRejectsInspection(t *testing.T) {
	refusalRecoveryParent = t
	refusalRecoveryBases = map[string]refusalRecoveryBase{}
	t.Cleanup(func() { refusalRecoveryParent = nil; refusalRecoveryBases = nil })
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv("GIT_ASKPASS", "/usr/bin/false")
	for _, site := range []string{"internal/next/kernel/repair.go:RepairLens:1", "internal/next/kernel/lens.go:CheckRoundLens:1", "internal/next/kernel/record_submit.go:strictRecord:1", "internal/next/kernel/judge.go:validateJudgement:5"} {
		t.Run(site, func(t *testing.T) {
			var found bool
			for _, row := range refusalRecoveryRows {
				if row.site != site {
					continue
				}
				found = true
				c := row.setup(t)
				refused := c.refuse()
				if refused == nil || !strings.Contains(refused.Error(), row.message) {
					t.Fatalf("missing refusal: %v", refused)
				}
				err := checkRefusalRecovery(c, "mindspec spec list", refused)
				if err == nil || !strings.Contains(err.Error(), "refusal repeated after recovery") {
					t.Fatalf("inspection must fail on the repeated refusal, got %v", err)
				}
			}
			if !found {
				t.Fatal("negative control row missing")
			}
		})
	}
}

// Keep this explicit: every historical exception has a per-row negative control.
var permanentRecoverySites = []string{
	"internal/next/kernel/repair.go:RepairLens:7",
	"internal/next/kernel/lease.go:refuseHalt:1",
	"cmd/mindspec/panel_kernel.go:panelKernelGuard:1",
	"internal/next/kernel/contract.go:ErrPreKernel:1",
	"cmd/mindspec/next_kernel.go:liveLeaseRefusal:1",
	"internal/next/kernel/submit.go:submitOnce:6",
	"internal/next/kernel/submit.go:submitOnce:10",
	"internal/next/kernel/submit.go:activeActorRound:5",
	"internal/next/kernel/submit.go:answerLocked:2",
	"internal/next/kernel/closes.go:SlotLineageRoot:5",
	"internal/next/kernel/judge.go:validateJudgement:2",
	"internal/next/kernel/repair.go:repairable:4",
}

func TestS135RefusalRecoveryExceptionsRejectInspection(t *testing.T) {
	refusalRecoveryParent = t
	refusalRecoveryBases = map[string]refusalRecoveryBase{}
	t.Cleanup(func() { refusalRecoveryParent = nil; refusalRecoveryBases = nil })
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv("GIT_ASKPASS", "/usr/bin/false")
	for _, site := range permanentRecoverySites {
		t.Run(site, func(t *testing.T) {
			for _, row := range refusalRecoveryRows {
				if row.site != site {
					continue
				}
				c := row.setup(t)
				refused := c.refuse()
				if c.repeatReason == "" || refused == nil || !strings.Contains(refused.Error(), row.message) {
					t.Fatalf("missing exception fixture: %v", refused)
				}
				before := kerneltest.Snapshot(t, c.fixture)
				if err := runRefusalRecovery(t, c.fixture, "mindspec spec list"); err != nil {
					t.Fatalf("inspection did not exit zero: %v", err)
				}
				if before != kerneltest.Snapshot(t, c.fixture) {
					t.Fatal("inspection changed the fixture")
				}
				if err := checkRefusalRecovery(c, "mindspec spec list", refused); err == nil {
					t.Fatal("exception accepted an inspection-only recovery")
				}
				return
			}
			t.Fatal("exception row missing")
		})
	}
}

// refusalSites counts syntax nodes in the complete governed source set.
func refusalSites(t *testing.T) map[string]bool {
	t.Helper()
	root := testroot.Root(t)
	files, err := filepath.Glob(filepath.Join(root, "internal/next/kernel/*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, stem := range []string{"submit", "lease", "brief", "next_action", "next_kernel", "state", "panel_kernel", "repair", "repair_lens", "repair_requirements", "tool_server"} {
		files = append(files, filepath.Join(root, "cmd/mindspec", stem+".go"))
	}
	// Include the bound-token refusal in the protocol handler. The default
	// slot backend refusals predate this command-level recovery table.
	files = append(files, filepath.Join(root, "internal/panel/toolserver.go"))
	sites := map[string]bool{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		visit := func(name string, node ast.Node) {
			ordinal := 0
			ast.Inspect(node, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				matched := false
				switch fun := call.Fun.(type) {
				case *ast.Ident:
					matched = fun.Name == "actorFailure"
				case *ast.SelectorExpr:
					if pkg, ok := fun.X.(*ast.Ident); ok {
						matched = pkg.Name == "termsafe" && (fun.Sel.Name == "NewFailure" || fun.Sel.Name == "NewWrappedFailure") || pkg.Name == "guard" && fun.Sel.Name == "NewFailure"
					}
				}
				if matched {
					ordinal++
					site := fmt.Sprintf("%s:%s:%d", filepath.ToSlash(rel), name, ordinal)
					if sites[site] {
						t.Fatalf("ambiguous refusal identity: %s", site)
					}
					sites[site] = true
				}
				return true
			})
		}
		for _, declaration := range f.Decls {
			switch declaration := declaration.(type) {
			case *ast.FuncDecl:
				if filepath.ToSlash(rel) == "internal/panel/toolserver.go" && declaration.Name.Name != "call" {
					continue
				}
				visit(declaration.Name.Name, declaration)
			case *ast.GenDecl:
				for _, spec := range declaration.Specs {
					if value, ok := spec.(*ast.ValueSpec); ok {
						visit(value.Names[0].Name, value)
					}
				}
			}
		}
	}
	if len(sites) == 0 {
		t.Fatal("source scan found no constructors")
	}
	return sites
}

func TestS135RefusalSetCoverage(t *testing.T) {
	sites := refusalSites(t)
	rows := map[string]bool{}
	for _, row := range refusalRecoveryRows {
		if rows[row.site] || !sites[row.site] || row.setup == nil || row.message == "" {
			t.Fatalf("duplicate, stale, or incomplete row: %+v", row)
		}
		rows[row.site] = true
	}
	var missing []string
	for site := range sites {
		if !rows[site] {
			missing = append(missing, site)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("%d of %d refusal sites have no recovery fixture:\n%s", len(missing), len(sites), strings.Join(missing, "\n"))
	}
	t.Logf("AST source scan: %d refusal sites covered by %d rows", len(sites), len(rows))
}

// Use the same row runner as the table. A successful inspection and an
// unrelated failure both leave the bad fork intact and must fail the row.
func TestS135RefusalRecoveryRejectsWrongCommand(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv("GIT_ASKPASS", "/usr/bin/false")
	var row refusalRecoveryRow
	for _, candidate := range briefRecoveryRows() {
		if candidate.site == "internal/next/kernel/brief.go:briefBase:1" {
			row = candidate
		}
	}
	if row.setup == nil {
		t.Fatal("fork recovery row missing")
	}
	for _, wrong := range []string{"mindspec spec list", "mindspec lease 'no-such-step'", "bd show '%s'; mindspec spec list", "bd show '%s'; mindspec lease 'no-such-step'", "bd update '%s' --set-metadata mindspec_fork_sha='<subject>'"} {
		t.Run(wrong, func(t *testing.T) {
			c := row.setup(t)
			refused := c.refuse()
			if refused == nil || !strings.Contains(refused.Error(), row.message) {
				t.Fatalf("missing fork refusal: %v", refused)
			}
			command := strings.ReplaceAll(wrong, "%s", c.fixture.Epic)
			round, _, err := kernel.Decode[kernel.GateRound](c.fixture.State().Records[c.fixture.Epic+".final"].Metadata, kernel.KeyRound)
			c.fixture.Must(err)
			command = strings.ReplaceAll(command, "<subject>", round.Subject)
			if err := checkRefusalRecovery(c, command, refused); err == nil {
				t.Fatalf("wrong recovery passed the row: %s", command)
			}
		})
	}
	for _, separator := range []string{"; ", " && "} {
		t.Run("all-commands/"+separator, func(t *testing.T) {
			c := row.setup(t)
			err := c.refuse()
			if err == nil {
				t.Fatal("missing fork refusal")
			}
			_, recovery, ok := strings.Cut(err.Error(), "\nrecovery: ")
			if !ok {
				t.Fatal(err)
			}
			if err := checkRefusalRecovery(c, "bd show '"+c.fixture.Epic+"'"+separator+recovery, err); err != nil {
				t.Fatalf("complete recovery failed: %v", err)
			}
		})
	}
}
