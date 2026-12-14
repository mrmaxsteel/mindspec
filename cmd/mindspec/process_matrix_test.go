package main

import (
	"context"
	"encoding/json"
	"flag"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const matrixProcessEnv = "MINDSPEC_TEST_MATRIX_PROCESS"

// processMatrix keeps command globals private while independent rows run together.
// A subtest filter uses the serial path so individual cases remain easy to run.
type processMatrix struct {
	t            *testing.T
	child, local bool
	index        int
	rows         []string
}

func newProcessMatrix(t *testing.T) *processMatrix {
	t.Helper()
	m := &processMatrix{t: t, local: strings.Contains(flag.Lookup("test.run").Value.String(), "/")}
	if value := os.Getenv(matrixProcessEnv); value != "" {
		parts := strings.Split(value, ":")
		if len(parts) != 2 || parts[0] != t.Name() {
			t.Fatalf("invalid matrix process: %q", value)
		}
		index, err := strconv.Atoi(parts[1])
		if err != nil || index < 0 || index >= 4 {
			t.Fatalf("invalid matrix index: %q", value)
		}
		m.child, m.index = true, index
	}
	return m
}

func (m *processMatrix) Run(name string, run func(*testing.T)) {
	m.t.Helper()
	if m.child {
		hash := fnv.New32a()
		_, _ = hash.Write([]byte(name))
		if int(hash.Sum32()%4) != m.index {
			return
		}
	}
	m.rows = append(m.rows, name)
	if m.child || m.local {
		m.t.Run(name, run)
	}
}

func (m *processMatrix) Finish() {
	t := m.t
	t.Helper()
	if m.local {
		return
	}
	if m.child {
		data, err := json.Marshal(m.rows)
		if err == nil {
			err = os.WriteFile(os.Getenv("MINDSPEC_TEST_MATRIX_ROWS"), data, 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Parallel()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	var observed []string
	coverDirs := make([]string, 4)
	t.Run("processes", func(t *testing.T) {
		for index := range 4 {
			t.Run(strconv.Itoa(index), func(t *testing.T) {
				t.Parallel()
				childDir := filepath.Join(dir, strconv.Itoa(index))
				if err := os.MkdirAll(childDir, 0700); err != nil {
					t.Fatal(err)
				}
				rows := filepath.Join(childDir, "rows.json")
				args := []string{"-test.run=^" + regexp.QuoteMeta(m.t.Name()) + "$", "-test.count=1", "-test.short=" + strconv.FormatBool(testing.Short())}
				ctx := context.Background()
				if deadline, ok := t.Deadline(); ok {
					var cancel context.CancelFunc
					ctx, cancel = context.WithDeadline(ctx, deadline)
					defer cancel()
					args = append(args, "-test.timeout="+time.Until(deadline).String())
				}
				if cover := flag.Lookup("test.gocoverdir"); cover != nil && cover.Value.String() != "" {
					coverDirs[index] = filepath.Join(childDir, "coverage")
					if err := os.MkdirAll(coverDirs[index], 0700); err != nil {
						t.Fatal(err)
					}
					args = append(args, "-test.gocoverdir="+coverDirs[index])
				}
				command := exec.CommandContext(ctx, executable, args...)
				command.Env = append(os.Environ(), matrixProcessEnv+"="+m.t.Name()+":"+strconv.Itoa(index), "MINDSPEC_TEST_MATRIX_ROWS="+rows)
				if output, err := command.CombinedOutput(); err != nil {
					t.Fatalf("matrix process: %v\n%s", err, output)
				}
			})
		}
	})
	if t.Failed() {
		return
	}
	for index := range 4 {
		data, err := os.ReadFile(filepath.Join(dir, strconv.Itoa(index), "rows.json"))
		if err != nil {
			t.Fatal(err)
		}
		var rows []string
		if err := json.Unmarshal(data, &rows); err != nil {
			t.Fatal(err)
		}
		observed = append(observed, rows...)
		// Copy complete counter files after each child has exited. The parent
		// test runner merges them with its own counters at package teardown.
		if coverDirs[index] != "" {
			entries, err := os.ReadDir(coverDirs[index])
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				data, err := os.ReadFile(filepath.Join(coverDirs[index], entry.Name()))
				if err == nil {
					err = os.WriteFile(filepath.Join(flag.Lookup("test.gocoverdir").Value.String(), entry.Name()), data, 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	slices.Sort(m.rows)
	slices.Sort(observed)
	if !slices.Equal(m.rows, observed) {
		t.Fatalf("matrix rows differ: want %v, got %v", m.rows, observed)
	}
}
