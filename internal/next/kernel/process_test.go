package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const kernelProcessRowsEnv = "MINDSPEC_KERNEL_TEST_ROWS"

var kernelProcessStart sync.Mutex

var kernelProcesses struct {
	sync.Mutex
	batch *kernelProcessBatch
}

var kernelChildRows struct {
	sync.Mutex
	names []string
	seen  map[*testing.T]bool
}

type kernelProcessBatch struct {
	once    sync.Once
	started bool
	names   []string
	err     error
}

// SerialKernelTest runs tests with shared state in four private processes.
// The test runner pauses each parent before it starts any parallel test.
// This lets the batch collect the full selection before it starts children.
func SerialKernelTest(t *testing.T) bool {
	t.Helper()
	// Some tests call another test function as a helper.
	if strings.Contains(t.Name(), "/") {
		return false
	}
	if rows := os.Getenv(kernelProcessRowsEnv); rows != "" {
		kernelChildRows.Lock()
		if kernelChildRows.seen[t] {
			kernelChildRows.Unlock()
			return false
		}
		if kernelChildRows.seen == nil {
			kernelChildRows.seen = make(map[*testing.T]bool)
		}
		kernelChildRows.seen[t] = true
		kernelChildRows.Unlock()
		t.Cleanup(func() {
			kernelChildRows.Lock()
			defer kernelChildRows.Unlock()
			kernelChildRows.names = append(kernelChildRows.names, t.Name())
			data, err := json.Marshal(kernelChildRows.names)
			if err == nil {
				err = os.WriteFile(rows, data, 0600)
			}
			if err != nil {
				t.Error(err)
			}
		})
		return false
	}
	// Keep subtest filters in the current process.
	if strings.Contains(flag.Lookup("test.run").Value.String(), "/") || strings.Contains(flag.Lookup("test.skip").Value.String(), "/") {
		return false
	}
	kernelProcesses.Lock()
	if kernelProcesses.batch == nil || kernelProcesses.batch.started {
		kernelProcesses.batch = &kernelProcessBatch{}
	}
	batch := kernelProcesses.batch
	batch.names = append(batch.names, t.Name())
	kernelProcesses.Unlock()
	t.Parallel()
	batch.once.Do(func() {
		kernelProcesses.Lock()
		batch.started = true
		kernelProcesses.Unlock()
		batch.err = batch.run(t)
	})
	if batch.err != nil {
		t.Fatal(batch.err)
	}
	return true
}

func (batch *kernelProcessBatch) run(t *testing.T) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	dir := t.TempDir()
	const workers = 4
	groups := make([][]string, workers)
	for _, name := range batch.names {
		hash := fnv.New32a()
		_, _ = hash.Write([]byte(name))
		index := int(hash.Sum32() % workers)
		groups[index] = append(groups[index], name)
	}
	coverDir := ""
	if cover := flag.Lookup("test.gocoverdir"); cover != nil {
		coverDir = cover.Value.String()
	}
	results := make([]error, workers)
	observed := make([][]string, workers)
	var wg sync.WaitGroup
	active := 0
	for index, names := range groups {
		if len(names) == 0 {
			continue
		}
		active++
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[index] = runKernelProcess(t, executable, filepath.Join(dir, strconv.Itoa(index)), coverDir, names, &observed[index])
		}()
	}
	wg.Wait()
	var all []string
	for index, result := range results {
		if result != nil {
			return fmt.Errorf("kernel process %d: %w", index, result)
		}
		all = append(all, observed[index]...)
	}
	if coverDir != "" {
		// Copy counters only after all children exit. Metadata can share a name.
		for index, names := range groups {
			if len(names) == 0 {
				continue
			}
			childCover := filepath.Join(dir, strconv.Itoa(index), "coverage")
			entries, err := os.ReadDir(childCover)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				data, err := os.ReadFile(filepath.Join(childCover, entry.Name()))
				if err == nil {
					err = os.WriteFile(filepath.Join(coverDir, entry.Name()), data, 0600)
				}
				if err != nil {
					return err
				}
			}
		}
	}
	want := slices.Clone(batch.names)
	slices.Sort(want)
	slices.Sort(all)
	if !slices.Equal(want, all) {
		return fmt.Errorf("kernel process tests differ: want %v, got %v", want, all)
	}
	t.Logf("checked %d test rows across %d private processes", len(want), active)
	return nil
}

func runKernelProcess(t *testing.T, executable, dir, coverDir string, names []string, observed *[]string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	rows := filepath.Join(dir, "rows.json")
	escaped := make([]string, len(names))
	for index, name := range names {
		escaped[index] = regexp.QuoteMeta(name)
	}
	args := []string{"-test.run=^(" + strings.Join(escaped, "|") + ")$", "-test.count=1", "-test.short=" + strconv.FormatBool(testing.Short())}
	for _, name := range []string{"test.shuffle", "test.failfast", "test.skip"} {
		if option := flag.Lookup(name); option != nil {
			args = append(args, "-"+name+"="+option.Value.String())
		}
	}
	ctx := context.Background()
	if deadline, ok := t.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
		args = append(args, "-test.timeout="+time.Until(deadline).String())
	}
	childCover := filepath.Join(dir, "coverage")
	if coverDir != "" {
		if err := os.MkdirAll(childCover, 0700); err != nil {
			return err
		}
		args = append(args, "-test.gocoverdir="+childCover)
	}
	command := exec.CommandContext(ctx, executable, args...)
	command.Env = append(os.Environ(), kernelProcessRowsEnv+"="+rows, "GOMAXPROCS=1")
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	kernelProcessStart.Lock()
	err := command.Start()
	kernelProcessStart.Unlock()
	if err == nil {
		err = command.Wait()
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, output.String())
	}
	data, err := os.ReadFile(rows)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, observed); err != nil {
		return err
	}
	return nil
}
