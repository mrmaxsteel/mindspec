package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

func suppliedPathRecoveryRows() []refusalRecoveryRow {
	var rows []refusalRecoveryRow
	for _, shape := range []string{"alias", "missing"} {
		site, message := "checkSuppliedPath:1", "supplied and cleaned paths name two different files"
		if shape == "missing" {
			site, message = "pathFailure:1", "supplied path is missing or unreadable:"
		}
		rows = append(rows, refusalRecoveryRow{"internal/next/kernel/supplied_path.go:" + site, message, func(t *testing.T) refusalRecoveryFixture {
			f, _ := refusalCommandFixture(t)
			dir := t.TempDir()
			name := filepath.Join(dir, "missing")
			if shape == "alias" {
				f.Must(os.MkdirAll(filepath.Join(dir, "one", "two"), 0700))
				f.Must(os.Mkdir(filepath.Join(dir, "one", "tmp"), 0700))
				f.Must(os.Mkdir(filepath.Join(dir, "tmp"), 0700))
				f.Must(os.Symlink(filepath.Join(dir, "one", "two"), filepath.Join(dir, "alias")))
				name = dir + "/alias/../tmp"
			}
			t.Setenv("TMPDIR", name)
			return refusalRecoveryFixture{fixture: f, refuse: func() error { _, err := kernel.KernelTempDir(f.Root); return err }, recover: func(line string) error {
				if !strings.HasPrefix(line, "set TMPDIR to a private directory outside every worktree") {
					t.Fatalf("unexpected recovery: %s", line)
				}
				// Execute the environment change named by the recovery. It changes no
				// tracker record, repository file or ref.
				good := t.TempDir()
				f.Must(os.Chmod(good, 0700))
				t.Setenv("TMPDIR", good)
				_, err := kernel.KernelTempDir(f.Root)
				if err != nil {
					t.Fatalf("temporary path recovery failed: %v", err)
				}
				return err
			}}
		}})
	}
	return rows
}

func storeRecoveryRows() []refusalRecoveryRow {
	return []refusalRecoveryRow{
		{"internal/next/kernel/store.go:all:1", "select a spec before reading the store", func(t *testing.T) refusalRecoveryFixture {
			f, _ := refusalCommandFixture(t)
			store := kernel.NewStore(f.Root, "", f.Fake.Run)
			return refusalRecoveryFixture{fixture: f, refuse: func() error { _, err := store.All(); return err }, recover: func(line string) error {
				if line != "rerun with --spec <id>" {
					t.Fatal(line)
				}
				store.Spec = f.SpecID
				_, err := store.All()
				return err
			}}
		}},
		{"internal/next/kernel/store.go:RequireStepType:1", "custom issue type step is missing", func(t *testing.T) refusalRecoveryFixture {
			f, _ := refusalCommandFixture(t)
			rebindWrite(t, f.Root, ".beads/config.yaml", "types.custom: gate\n")
			return refusalRecoveryFixture{fixture: f, refuse: func() error { return kernel.RequireStepType(f.Root) }, recover: func(line string) error {
				err := runRefusalRecovery(t, f, line)
				if check := kernel.RequireStepType(f.Root); check != nil {
					t.Fatalf("setup did not register the step type: %v (%v)", check, err)
				}
				return err
			}}
		}},
	}
}

func metadataRecoveryRow() refusalRecoveryRow {
	return refusalRecoveryRow{"internal/next/kernel/metadata.go:metadataSizeFailure:1", "metadata-too-large:", func(t *testing.T) refusalRecoveryFixture {
		f, args := sharedRefusalBase(t, "lens", func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, "lens") })
		record := strings.Repeat("x", kernel.MetadataLimit)
		return refusalRecoveryFixture{fixture: f, refuse: func() error {
			return f.Store.WriteMetadata(args[0], kernel.Metadata(kernel.KeyRecord, record))
		}, recover: func(line string) error {
			if line != "submit a shorter record" {
				t.Fatal(line)
			}
			data, err := os.ReadFile(args[4])
			if err != nil {
				return err
			}
			record = string(data)
			_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: args[0], Token: args[2], Record: args[4]})
			if err != nil {
				t.Fatalf("shorter record submission failed: %v", err)
			}
			return err
		}}
	}}
}
