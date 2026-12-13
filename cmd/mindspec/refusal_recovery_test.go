package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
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
}

var refusalRecoveryRows = func() []refusalRecoveryRow {
	rows := lensRepairRecoveryRows()
	for _, group := range [][]refusalRecoveryRow{
		commandRecoveryRows(), append(leaseRecoveryRows(), leaseCacheRecoveryRow()),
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
			switch shape {
			case "reason":
				reason = ""
			case "kind":
				step = f.Items[0] + ".impl.a1"
			case "open", "record":
				r := f.Fake.Records[f.ID(step)]
				if shape == "open" {
					r.Status = "open"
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
			return refusalRecoveryFixture{f, func() error { return kernel.RepairLens(state, step, reason) }, func(line string) error {
				line = strings.ReplaceAll(line, "<step>", shellQuoteTarget(round.Lens))
				line = strings.ReplaceAll(line, "<text>", shellQuoteTarget("Correct the focus"))
				return runRefusalRecovery(t, f, line)
			}}
		}})
	}
	return rows
}

func TestS135RefusalRecovery(t *testing.T) {
	refusalRecoveryParent = t
	refusalRecoveryBases = map[string]refusalRecoveryBase{}
	t.Cleanup(func() { refusalRecoveryParent = nil; refusalRecoveryBases = nil })
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv("GIT_ASKPASS", "/usr/bin/false")
	for _, row := range refusalRecoveryRows {
		t.Run(row.site, func(t *testing.T) {
			c := row.setup(t)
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
			if err := checkRefusalRecovery(c, recovery[0]); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func checkRefusalRecovery(c refusalRecoveryFixture, line string) error {
	if err := c.recover(line); err != nil {
		return fmt.Errorf("recovery must succeed: %w", err)
	}
	return nil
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
			if err := c.refuse(); err == nil || !strings.Contains(err.Error(), row.message) {
				t.Fatalf("missing fork refusal: %v", err)
			}
			command := strings.ReplaceAll(wrong, "%s", c.fixture.Epic)
			round, _, err := kernel.Decode[kernel.GateRound](c.fixture.State().Records[c.fixture.Epic+".final"].Metadata, kernel.KeyRound)
			c.fixture.Must(err)
			command = strings.ReplaceAll(command, "<subject>", round.Subject)
			if err := checkRefusalRecovery(c, command); err == nil {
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
			if err := checkRefusalRecovery(c, "bd show '"+c.fixture.Epic+"'"+separator+recovery); err != nil {
				t.Fatalf("complete recovery failed: %v", err)
			}
		})
	}
}
