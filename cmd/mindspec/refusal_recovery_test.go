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
	"github.com/spf13/cobra"
)

type refusalRecoveryRow struct {
	site, shape, message string
}

// Each row identifies one constructor call, independently of source line numbers.
var refusalRecoveryRows = []refusalRecoveryRow{
	{"internal/next/kernel/repair.go:RepairLens:1", "reason", "lens repair needs a non-empty reason"},
	{"internal/next/kernel/repair.go:RepairLens:2", "kind", "repair lens requires a lens step"},
	{"internal/next/kernel/repair.go:RepairLens:3", "open", "lens repair requires a closed step"},
	{"internal/next/kernel/repair.go:RepairLens:4", "store", "operation needs a store"},
	{"internal/next/kernel/repair.go:RepairLens:5", "record", "lens repair needs a prior record"},
	{"internal/next/kernel/repair.go:RepairLens:6", "gate", "gate is absent"},
	{"internal/next/kernel/repair.go:RepairLens:7", "used", "lens step is used by a panel round"},
}

func TestS135RefusalRecovery(t *testing.T) {
	for _, row := range refusalRecoveryRows {
		t.Run(row.site, func(t *testing.T) {
			f, gate, head := kernelPanelFixtureIDs(t, false)
			kernelPanelAuthorise(f, gate, head, 1, 2)
			s135Runner(t, f)
			actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
			round, _, err := kernel.Decode[kernel.GateRound](f.State().Records[gate].Metadata, kernel.KeyRound)
			f.Must(err)
			step, reason := round.Lens, "Correct the focus"
			switch row.shape {
			case "reason":
				reason = ""
			case "kind":
				step = f.Items[0] + ".impl.a1"
			case "open", "record":
				r := f.Fake.Records[f.ID(step)]
				if row.shape == "open" {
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
			if row.shape == "store" {
				state.Store = nil
			}
			before := kerneltest.Snapshot(t, f)
			err = kernel.RepairLens(state, step, reason)
			if err == nil || !strings.Contains(err.Error(), row.message) {
				t.Fatalf("fixture did not reach %s: %v", row.site, err)
			}
			if kerneltest.Snapshot(t, f) != before {
				t.Fatal("refusal changed the store or git state")
			}
			_, recovery, found := strings.Cut(err.Error(), "\nrecovery: ")
			if !found {
				t.Fatal("refusal has no recovery")
			}
			recovery = strings.TrimPrefix(recovery, "run ")
			recovery = strings.ReplaceAll(recovery, "<step>", shellQuoteTarget(round.Lens))
			recovery = strings.ReplaceAll(recovery, "<text>", shellQuoteTarget("Correct the focus"))
			words := shellWords(t, recovery)
			var cmd *cobra.Command
			var args []string
			switch {
			case len(words) >= 3 && strings.Join(words[:3], " ") == "mindspec repair lens":
				cmd, args = repairLensCmd, words[3:]
			case len(words) >= 2 && words[0] == "mindspec" && words[1] == "lease":
				cmd, args = leaseCmd, words[2:]
			case len(words) >= 2 && words[0] == "mindspec" && words[1] == "next-action":
				cmd, args = nextActionCmd, words[2:]
			default:
				t.Fatalf("no command runner for recovery %q", recovery)
			}
			out, recovered := kernelPanelRun(t, cmd, args...)
			if strings.Contains(out, row.message) || recovered != nil && strings.Contains(recovered.Error(), row.message) {
				t.Fatalf("recovery repeats its refusal: %s %v", out, recovered)
			}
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
		if rows[row.site] || !sites[row.site] || row.shape == "" || row.message == "" {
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
}
